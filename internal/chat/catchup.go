package chat

// Missed DMs — catch-up.
//
// Discord does not queue gateway events for a bot that is disconnected: a DM
// Nathan sends while jarvis-chat is down (redeploy, crash, network blip)
// arrives nowhere, and nothing in this repo fetched it back. So on startup
// and on every gateway Ready/Resumed the bot pages the owner DM channel for
// messages newer than the last one it handled and runs them through the same
// path a live MESSAGE_CREATE takes.
//
// The cursor is one small JSON file on a path that is a volume of the chat
// container (~/.local/share/jarvis, mounted in docker-compose.yml), so it
// survives a container recreate — the case that would otherwise replay
// everything on every deploy.
//
// The rules that keep a replay from doing damage:
//
//   - only the owner's own messages are run. The bot's own DMs live in the
//     same channel; without the author check its own confirmations would be
//     fed back as instructions.
//   - a message ID is handled at most once per process. A live event can
//     race the page that also contains it, so both paths go through
//     Discord.claim.
//   - messages older than the catch-up window are counted, never run: a DM
//     from six hours ago must not fire a !build now.
//   - a fetch error is logged and the daemon carries on — the gateway keeps
//     listening, and the next Ready/Resumed tries again.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"time"

	"github.com/bwmarrin/discordgo"
)

const (
	// DefaultCatchUpWindow is how old a missed DM may be and still be run.
	DefaultCatchUpWindow = 6 * time.Hour

	// catchUpPage is the page size for ChannelMessages (Discord caps it at 100).
	catchUpPage = 100
	// catchUpMaxPages bounds one pass (2000 messages); a longer outage is
	// reported as skipped rather than replayed.
	catchUpMaxPages = 20
	// catchUpSeen caps the in-memory "already handled" set. Eviction drops
	// the oldest IDs, which are by definition below the cursor, so a later
	// page can never return them again.
	catchUpSeen = 1024
	// catchUpTimeout bounds one pass; the REST pages are quick, and a hung
	// one must not hold the Ready handler's goroutine forever.
	catchUpTimeout = 30 * time.Second
)

// dmFetcher is the one Discord REST call the catch-up needs. *discordgo.Session
// satisfies it, so nothing in the daemon changes; tests swap in a fake and no
// request leaves the process.
type dmFetcher interface {
	ChannelMessages(channelID string, limit int, beforeID, afterID, aroundID string, options ...discordgo.RequestOption) ([]*discordgo.Message, error)
}

// cursorState is the persisted catch-up state: the ID of the newest owner DM
// the bot has handled, or consciously skipped.
type cursorState struct {
	LastID  string `json:"last_id"`
	Updated string `json:"updated"`
}

// loadCursor reads the cursor file. It returns ("", false, nil) when there is
// no state yet — the first run — and an error only when a file exists but
// cannot be parsed or read, which the caller logs and skips the pass on
// (treating a corrupt file as "no state" would replay the whole history).
func loadCursor(path string) (id string, have bool, err error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	var st cursorState
	if err := json.Unmarshal(b, &st); err != nil {
		return "", false, fmt.Errorf("catch-up state %s: %w", path, err)
	}
	if st.LastID == "" {
		return "", false, nil
	}
	return st.LastID, true, nil
}

// saveCursor writes the cursor atomically: a temp file in the same directory,
// fsync'd, then renamed over the target. A crash mid-write therefore leaves
// either the old file or the new one, never a truncated file that would read
// as corrupt and stop the catch-up.
func saveCursor(path, id string) error {
	b, err := json.Marshal(cursorState{LastID: id, Updated: time.Now().UTC().Format(time.RFC3339)})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".catchup-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op once the rename succeeds
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// catchUp runs one pass. It is called from the gateway Ready and Resumed
// handlers, and is a no-op when no state file is configured.
func (d *Discord) catchUp() {
	if d.statePath == "" || d.fetch == nil {
		return
	}
	// One pass at a time: Ready and Resumed can both fire while a page is in
	// flight, and two passes would fetch the same messages.
	d.catchMu.Lock()
	defer d.catchMu.Unlock()

	last, haveState, err := loadCursor(d.statePath)
	if err != nil {
		log.Printf("jarvis-chat: catch-up: %v", err)
		return
	}
	d.setCursor(last)

	ctx, cancel := context.WithTimeout(context.Background(), catchUpTimeout)
	defer cancel()
	msgs, err := d.fetchNewer(ctx, last)
	if err != nil {
		// Logged, not fatal: the gateway keeps listening either way, and the
		// next Ready/Resumed fetches again from the same cursor.
		log.Printf("jarvis-chat: catch-up: fetch owner DMs: %v", err)
		return
	}
	msgs = ownerFirst(olderFirst(msgs), d.cfg.OwnerID)

	if !haveState {
		// First run on this volume. There is no "since" to fetch from, so
		// record where the channel stands and run nothing: a fresh install
		// must not execute the whole DM history.
		if newest := newestOwner(msgs); newest != "" {
			d.markHandled(newest)
		}
		return
	}

	stale := 0
	for _, m := range msgs {
		if olderThan(d.clock(), m, d.window) {
			stale++
			// Still move the cursor past it, or every later pass re-counts
			// the same old message.
			d.markHandled(m.ID)
			continue
		}
		// onMessage claims the ID, so a live event that raced this page is
		// the one that drops — never the other way round.
		d.onMessage(d.s, &discordgo.MessageCreate{Message: m})
		// Whether it ran or was claimed by a live event, the page moves the
		// cursor past it.
		d.markHandled(m.ID)
	}

	if stale > 0 {
		d.notifyStale(stale)
	}
}

// fetchNewer pages the owner DM channel for messages newer than afterID.
// Discord pages downward from `after`, so each round asks after the oldest ID
// seen so far; the min is taken by snowflake rather than by slice position so
// the loop still moves forward if a response ever comes back ascending.
func (d *Discord) fetchNewer(ctx context.Context, afterID string) ([]*discordgo.Message, error) {
	var (
		all   []*discordgo.Message
		after = afterID
		prev  string
	)
	for page := 0; page < catchUpMaxPages; page++ {
		msgs, err := d.fetch.ChannelMessages(d.dmID, catchUpPage, "", after, "", discordgo.WithContext(ctx))
		if err != nil {
			return all, err
		}
		if len(msgs) == 0 {
			break
		}
		all = append(all, msgs...)
		oldest := msgs[0]
		for _, m := range msgs {
			if snowflakeLess(m.ID, oldest.ID) {
				oldest = m
			}
		}
		if oldest.ID == prev {
			break // no progress: the API is not moving us forward
		}
		prev = oldest.ID
		after = oldest.ID
		if len(msgs) < catchUpPage {
			break
		}
	}
	return all, nil
}

// olderFirst returns the messages oldest first (Discord sends newest first)
// with duplicate IDs removed, so a message that appears on two pages is
// handled once.
func olderFirst(msgs []*discordgo.Message) []*discordgo.Message {
	out := make([]*discordgo.Message, 0, len(msgs))
	seen := make(map[string]bool, len(msgs))
	for _, m := range msgs {
		if m == nil || m.ID == "" || seen[m.ID] {
			continue
		}
		seen[m.ID] = true
		out = append(out, m)
	}
	sort.SliceStable(out, func(i, j int) bool { return snowflakeLess(out[i].ID, out[j].ID) })
	return out
}

// ownerFirst drops everything but the owner's own messages. The bot's own
// confirmations, NEEDS-REPLY questions and photo attachments live in this
// channel too, and replaying them as instructions would be a feedback loop.
func ownerFirst(msgs []*discordgo.Message, ownerID string) []*discordgo.Message {
	out := msgs[:0:0]
	for _, m := range msgs {
		if m.Author != nil && m.Author.ID == ownerID {
			out = append(out, m)
		}
	}
	return out
}

// newestOwner returns the ID of the newest of msgs, or "" when there are none.
func newestOwner(msgs []*discordgo.Message) string {
	newest := ""
	for _, m := range msgs {
		if newest == "" || snowflakeLess(newest, m.ID) {
			newest = m.ID
		}
	}
	return newest
}

// messageTime is when a message was sent: the gateway/API timestamp when it
// carries one, else the time encoded in its snowflake.
func messageTime(m *discordgo.Message) (time.Time, bool) {
	if !m.Timestamp.IsZero() {
		return m.Timestamp, true
	}
	if t, err := discordgo.SnowflakeTimestamp(m.ID); err == nil {
		return t, true
	}
	return time.Time{}, false
}

// olderThan reports whether m is older than the window. A message whose time
// cannot be determined counts as recent: it was not in the cursor, so it is
// new to this process by definition.
func olderThan(now time.Time, m *discordgo.Message, window time.Duration) bool {
	t, ok := messageTime(m)
	if !ok {
		return false
	}
	return now.Sub(t) > window
}

// clock is the catch-up's notion of "now". Tests pin d.now; a Discord built
// by hand without it still works.
func (d *Discord) clock() time.Time {
	if d.now != nil {
		return d.now()
	}
	return time.Now()
}

// markHandled records that id has been dealt with, live or caught up, and
// moves the cursor file to it.
//
// Live messages advance the cursor too. Without that the cursor would only
// move on catch-up passes, so a bot that stays connected for a week would
// still be pointing at a week-old ID; a reconnect would then page back over
// every DM handled in between, and only the in-memory seen set — bounded, and
// gone at restart — would keep them from running twice.
//
// The cursor never goes backwards: an out-of-order event must not rewind it
// and cause a replay.
func (d *Discord) markHandled(id string) {
	if d.statePath == "" || id == "" {
		return
	}
	d.cursorMu.Lock()
	defer d.cursorMu.Unlock()
	d.markHandledLocked(id)
}

// setCursor remembers the cursor a catch-up pass loaded.
func (d *Discord) setCursor(id string) {
	d.cursorMu.Lock()
	defer d.cursorMu.Unlock()
	d.cursorID = id
}

func (d *Discord) markHandledLocked(id string) {
	if d.cursorID == "" {
		// First write since start: read what is on disk so the monotonic
		// check below has something to compare against.
		if last, _, err := loadCursor(d.statePath); err == nil {
			d.cursorID = last
		}
	}
	if d.cursorID != "" && !snowflakeLess(d.cursorID, id) {
		return
	}
	d.cursorID = id
	if err := saveCursor(d.statePath, id); err != nil {
		log.Printf("jarvis-chat: catch-up: save cursor: %v", err)
	}
}

// claim records id as handled and reports whether the caller is the first to
// do so. Both the live handler and the catch-up path go through it, so a
// message that arrives twice — once as a gateway event, once inside a
// catch-up page — is run once. The set is bounded; the oldest IDs go first,
// and those are below the cursor, so no later page can return them again.
func (d *Discord) claim(id string) bool {
	if id == "" {
		return true
	}
	d.seenMu.Lock()
	defer d.seenMu.Unlock()
	if d.seen == nil {
		d.seen = make(map[string]struct{}, catchUpSeen)
	}
	if _, dup := d.seen[id]; dup {
		return false
	}
	d.seen[id] = struct{}{}
	d.seenOrder = append(d.seenOrder, id)
	if len(d.seenOrder) > catchUpSeen {
		drop := d.seenOrder[0]
		d.seenOrder = d.seenOrder[1:]
		delete(d.seen, drop)
	}
	return true
}

// notifyStale tells the owner once how many missed DMs were left alone.
func (d *Discord) notifyStale(n int) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	text := fmt.Sprintf("Caught up on %d DM%s sent while I was down. %d of them were older than %s and were not run.",
		n, plural(n), n, d.window)
	if err := d.Notify(ctx, text); err != nil {
		log.Printf("jarvis-chat: catch-up: notify stale count: %v", err)
	}
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// snowflakeLess compares two Discord snowflakes. They are decimal strings of
// the same width in practice, but comparing numerically keeps the ordering
// right across the width change too; unparsable IDs fall back to lexicographic.
func snowflakeLess(a, b string) bool {
	x, err1 := strconv.ParseUint(a, 10, 64)
	y, err2 := strconv.ParseUint(b, 10, 64)
	if err1 != nil || err2 != nil {
		return a < b
	}
	return x < y
}
