// Package messageboard is the message-board plugin (plg-15,
// docs/work-board/plugins-plan.md): the one writer of the board log. It
// consumes board.# posts and appends each to internal/msgboard (the
// Redis stream + the JSONL record), mirrors mirrored kinds to the Plane
// item the job belongs to, wakes jobs that are waiting on a board post
// addressed to them, and releases a job's claims when its job ends
// (agent done/failed) or when its PR closes (head-branch match). It also
// listens on plane.*.update to turn a human Plane comment into a board
// post — but only when the update carries both the comment text and its
// author. planetask.Event carries the text (Comments) and no author
// field today, so per the plan card that reaction skips and logs rather
// than inventing a fetch; the text+author path is implemented and
// covered by tests for the day the event carries an author.
package messageboard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/boardnote"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/githubevent"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/msgboard"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planetask"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

// ID is the plugin's manifest id: the queue plugin.message-board, the
// settings key and specs/plugin-message-board.md.
const ID = "message-board"

// echoMark is the marker every mirrored board comment carries
// ("board · <from> (<job>): <text>"). A Plane update whose text contains
// it is our own mirror coming back around, and is dropped: the second
// echo guard, the first being planetask.CommentPrefix, which the bridge
// already filters.
const echoMark = "board · "

// planeKind is the event kind plane-bridge publishes through
// planetask (queue.Event has no constant for it).
const planeKind = "plane"

// planeRefRe matches a Plane display ref — the shape of a job's Epic
// when the Epic names a Plane item (PLG-1, T2I-12).
var planeRefRe = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,9}-\d+$`)

// channelBadRe matches the characters a channel name may not carry; a
// channel name is a routing-key segment (plan: normalized to [a-z0-9-]).
var channelBadRe = regexp.MustCompile(`[^a-z0-9-]+`)

// boardStore is the msgboard surface this plugin needs. *msgboard.Board
// satisfies it; the tests substitute a fake.
type boardStore interface {
	Append(ch string, post msgboard.Post) (string, error)
	Release(ch, job string) error
	Leave(ch, identity string) error
}

// Plugin is the message-board plugin. It holds its seams as fields so
// the tests can inject a fake board and a fake job scan; in production
// both are built lazily from the environment.
type Plugin struct {
	// Store is the board writer. nil → built from env.Redis() and
	// agentjob.DataDir() on first use. Exported as a test seam: the
	// tests inject a fake board store.
	Store boardStore
	// ScanJobs lists every known job — the PR-close head-branch match
	// and the Plane-item → job match both need the whole store, which
	// plugin.Env does not offer (Env.Job is by id). nil → the default
	// opens agentjob at DataDir and lists. Exported as a test seam.
	ScanJobs func() ([]agentjob.Job, error)
}

// New returns the message-board plugin instance.
func New() *Plugin { return &Plugin{} }

// Manifest declares the board plugin: the plan card's six settings, the
// five listen patterns, and DefaultEnabled false — the plugin is
// switched on at the plg-19 live run, not before. Concurrency stays 1:
// the plugin is the single writer of the log, and in-order delivery is
// what keeps the JSONL record chronological.
func (p *Plugin) Manifest() plugin.Manifest {
	return plugin.Manifest{
		ID:      ID,
		Name:    "Message board",
		Summary: "the board's one writer: appends posts, mirrors them to Plane, wakes waiting jobs, releases claims when a job or its PR ends",
		Listens: []string{
			"board.#",
			"agent.*.done",
			"agent.*.failed",
			githubevent.KeyPullRequest,
			"plane.*.update",
		},
		Settings: []plugin.Field{
			{
				Key:     "mirror_to_plane",
				Label:   "Mirror to Plane",
				Help:    "post mirrored board comments to the job's Plane item",
				Type:    plugin.TypeBool,
				Default: true,
			},
			{
				Key:     "mirror_kinds",
				Label:   "Mirrored kinds",
				Help:    "post kinds mirrored to Plane (post and claim stay board-only)",
				Type:    plugin.TypeStrings,
				Default: []string{"question", "answer", "result"},
			},
			{
				Key:   "claim_ttl_minutes",
				Label: "Claim TTL (minutes)",
				Help: "intended lifetime of a file claim; the shipped msgboard store " +
					"expires claims on its own fixed TTL, so this is declared for the " +
					"dashboard and enforced here once the store takes it",
				Type:    plugin.TypeInt,
				Default: 120,
				Min:     10,
				Max:     1440,
			},
			{
				Key:     "hook_max_bytes",
				Label:   "Hook post cap (bytes)",
				Help:    "hook-sourced post text (a Plane comment landing on the board) is truncated to this many bytes",
				Type:    plugin.TypeInt,
				Default: 4096,
				Min:     1024,
				Max:     16384,
			},
			{
				Key:     "claim_ignore",
				Label:   "Never-claim prefixes",
				Help:    "path prefixes that are never claimed (the shared append-only notes/); the claiming side enforces this",
				Type:    plugin.TypeStrings,
				Default: []string{"notes/"},
			},
			{
				Key:     "solo_groups",
				Label:   "Solo groups",
				Help:    "groups whose jobs skip the shared epic channel (chat jobs are not lumped together)",
				Type:    plugin.TypeStrings,
				Default: []string{"chat"},
			},
		},
		DefaultEnabled: false,
		Concurrency:    plugin.DefaultConcurrency,
		Timeout:        plugin.DefaultTimeout,
	}
}

// Handle routes one delivery by its routing key. Errors are returned
// only while nothing has happened yet (a bad key, an undecodable body,
// a failed append): the host retries those. Once the post is on the
// board, mirror/wake failures are logged, not returned — a retry would
// duplicate the append.
func (p *Plugin) Handle(ctx context.Context, d plugin.Delivery, env plugin.Env) error {
	kind, subject, state, err := queue.ParseEventRoutingKey(d.RoutingKey)
	if err != nil {
		return err
	}
	switch kind {
	case queue.BoardKind:
		return p.handleBoard(d, subject, state, env)
	case queue.AgentKind:
		if state == agentjob.Done || state == agentjob.Failed {
			return p.handleAgentEnd(subject, env)
		}
		return nil
	case queue.GitHubKind:
		return p.handlePullRequest(d, env)
	case planeKind:
		if state != string(planetask.ActionUpdate) {
			return nil
		}
		return p.handlePlaneUpdate(subject, d.Body, env)
	}
	return nil
}

// handleBoard is the board.<channel>.<kind> reaction (or the
// two-segment board.<channel> form): append the post, mirror it when
// its kind is mirrored, wake a waiting addressee.
func (p *Plugin) handleBoard(d plugin.Delivery, channel, kind string, env plugin.Env) error {
	if channel == "" {
		// The two-segment form: ParseEventRoutingKey put the channel
		// in the state slot and left the subject empty.
		channel, kind = kind, "post"
	}
	in, err := queue.DecodeEvent(d.Body)
	if err != nil {
		return err
	}
	if k := dataString(in.Data, "kind"); k != "" && kind == "post" {
		kind = k
	}
	post := msgboard.Post{
		ID:   dataString(in.Data, "id"),
		From: dataString(in.Data, "from"),
		Kind: kind,
		Text: dataString(in.Data, "text"),
		Job:  dataString(in.Data, "job"),
		Repo: dataString(in.Data, "repo"),
		Path: dataString(in.Data, "path"),
	}
	st, err := p.storeFor(env)
	if err != nil {
		return err
	}
	entryID, err := st.Append(channel, post)
	if err != nil {
		return fmt.Errorf("message-board: append %s: %w", channel, err)
	}
	// The post is on the board; everything below is logged, never
	// returned, so a failed mirror or wake cannot duplicate the append.
	postID := post.ID
	if postID == "" {
		postID = entryID
	}
	p.mirror(post, env)
	p.wake(in.Data, postID, env)
	return nil
}

// mirror posts one BoardComment when the setting says so, the kind is
// mirrored, and the post's job resolves to a Plane ref: the job's Epic
// when it is a Plane ref, else the job's board item (the boardnote
// lookup). No ref means no mirror.
func (p *Plugin) mirror(post msgboard.Post, env plugin.Env) {
	vals := env.Values()
	on, err := vals.Bool("mirror_to_plane")
	if err != nil {
		env.Log().Error("message-board: mirror_to_plane setting", "err", err)
		return
	}
	if !on {
		return
	}
	kinds, err := vals.Strings("mirror_kinds")
	if err != nil {
		env.Log().Error("message-board: mirror_kinds setting", "err", err)
		return
	}
	if !slices.Contains(kinds, post.Kind) {
		return
	}
	if post.Job == "" {
		return // no job, no ref, no mirror
	}
	job, err := env.Job(post.Job)
	if err != nil {
		env.Log().Warn("message-board: mirror: job lookup", "job", post.Job, "err", err)
		return
	}
	ref := ""
	if planeRefRe.MatchString(job.Epic) {
		ref = job.Epic
	} else {
		ref = boardnote.RefFromTitle(job.Title)
	}
	if ref == "" {
		return
	}
	text := planetask.CommentPrefix + echoMark + post.From + " (" + post.Job + "): " + post.Text
	if err := env.BoardComment(ref, text); err != nil {
		env.Log().Error("message-board: mirror comment", "ref", ref, "err", err)
	}
}

// wake wakes the addressee when it is a job parked on a board wait:
// `to` names a job in status waiting whose wait list includes "board".
// `to` may also be an identity or "all" — neither is woken.
func (p *Plugin) wake(data map[string]any, postID string, env plugin.Env) {
	to := dataString(data, "to")
	if to == "" || to == "all" {
		return
	}
	job, err := env.Job(to)
	if err != nil {
		return // an identity, not a job id
	}
	if job.Status != agentjob.Waiting {
		return
	}
	for _, w := range job.WaitOn {
		if w == "board" || strings.HasPrefix(w, "board:") {
			if err := env.Wake(to, "board:"+postID); err != nil {
				env.Log().Error("message-board: wake", "job", to, "err", err)
			}
			return
		}
	}
}

// handleAgentEnd is the agent.<job>.done|failed reaction: release every
// claim the job holds in its channels, then leave those channels. The
// shipped msgboard store keys claims per channel namespace and offers
// no cross-channel enumeration, so "every repo where the job holds
// claims" is covered by releasing in the job's own channels (its task
// channel and its epic channel) — noted in the PR.
func (p *Plugin) handleAgentEnd(jobID string, env plugin.Env) error {
	if jobID == "" {
		return nil
	}
	job, err := env.Job(jobID)
	if err != nil {
		// The store does not know the job (deleted, or another host's):
		// still release in the task channel its id names.
		env.Log().Warn("message-board: agent end, unknown job", "job", jobID, "err", err)
		job = agentjob.Job{Spec: agentjob.Spec{ID: jobID}}
	}
	st, err := p.storeFor(env)
	if err != nil {
		return err
	}
	var firstErr error
	for _, ch := range p.channelsFor(job, env) {
		if err := st.Release(ch, jobID); err != nil {
			env.Log().Error("message-board: release claims", "channel", ch, "job", jobID, "err", err)
			firstErr = errors.Join(firstErr, err)
			continue
		}
		if err := st.Leave(ch, jobID); err != nil {
			env.Log().Error("message-board: leave channel", "channel", ch, "job", jobID, "err", err)
			firstErr = errors.Join(firstErr, err)
		}
	}
	return firstErr
}

// handlePullRequest is the github.pull_request reaction: on close, find
// the job whose Branch equals the head ref (expect one match) and
// release its claims.
func (p *Plugin) handlePullRequest(d plugin.Delivery, env plugin.Env) error {
	pr, err := githubevent.Parse(d.RoutingKey, d.Body)
	if err != nil {
		if errors.Is(err, githubevent.ErrNotPR) {
			return nil // not a PR delivery for us to judge
		}
		return err
	}
	if pr.Action != "closed" {
		return nil
	}
	if pr.HeadRef == "" {
		return nil
	}
	jobs, err := p.jobs()
	if err != nil {
		return err
	}
	var match *agentjob.Job
	for i := range jobs {
		if jobs[i].Branch != pr.HeadRef {
			continue
		}
		if match != nil {
			env.Log().Warn("message-board: PR close matched two jobs on one branch",
				"head_ref", pr.HeadRef, "first", match.ID, "second", jobs[i].ID)
		}
		match = &jobs[i]
	}
	if match == nil {
		env.Log().Info("message-board: PR closed, no job on its head branch",
			"repo", pr.Repo, "number", pr.Number, "head_ref", pr.HeadRef)
		return nil
	}
	st, err := p.storeFor(env)
	if err != nil {
		return err
	}
	for _, ch := range p.channelsFor(*match, env) {
		if err := st.Release(ch, match.ID); err != nil {
			env.Log().Error("message-board: release claims on PR close", "channel", ch, "job", match.ID, "err", err)
		}
	}
	return nil
}

// handlePlaneUpdate is the plane.<item>.update reaction. Order matters:
// the echo guard fires first (our own mirror coming back is dropped even
// when the rest of the payload is unusable), then the text+author check.
// planetask.Event carries the comment text (Comments) but no author —
// the bridge publishes human comments as text only — so in production
// the reaction skips and logs, per the plan card's instruction. The
// author is read from the event's data map, the field the bridge would
// have to add for the nathan-post path below to come alive.
func (p *Plugin) handlePlaneUpdate(itemID string, body []byte, env plugin.Env) error {
	in, err := queue.DecodeEvent(body)
	if err != nil {
		return err
	}
	pe, err := planetaskFromData(in.Data)
	if err != nil {
		return err
	}
	text := ""
	for _, c := range pe.Comments {
		if strings.TrimSpace(c) != "" {
			text = c
			break
		}
	}
	author, _ := in.Data["author"].(string)

	if strings.Contains(text, echoMark) {
		env.Log().Info("message-board: dropping Plane update carrying our own mirror", "item", itemID)
		return nil
	}
	if text == "" || author == "" {
		env.Log().Info("message-board: skipping Plane update reaction: the update carries no comment author (planetask.Event has no author field)",
			"item", itemID, "has_text", text != "")
		return nil
	}

	jobs, err := p.jobs()
	if err != nil {
		return err
	}
	vals := env.Values()
	maxBytes, err := vals.Int("hook_max_bytes")
	if err != nil {
		env.Log().Error("message-board: hook_max_bytes setting", "err", err)
		maxBytes = 0
	}
	if maxBytes > 0 && len(text) > maxBytes {
		text = text[:maxBytes]
	}
	st, err := p.storeFor(env)
	if err != nil {
		return err
	}
	for i := range jobs {
		j := jobs[i]
		ch := ""
		switch {
		case j.Epic != "" && j.Epic == itemID:
			// The item is the job's epic: the comment lands in the epic channel.
			ch = "epic-" + normalizeChannel(j.Group())
		case boardnote.RefFromTitle(j.Title) == itemID:
			// The item is the job's own board item: its task channel.
			ch = "task-" + normalizeChannel(j.ID)
		default:
			continue
		}
		post := msgboard.Post{
			From: "nathan",
			Kind: "note",
			Text: text,
			Job:  j.ID,
		}
		if _, err := st.Append(ch, post); err != nil {
			env.Log().Error("message-board: append Plane comment", "channel", ch, "err", err)
		}
	}
	return nil
}

// planetaskFromData decodes one plane event's Data back into its
// planetask.Event (the publisher wrote the event's JSON as the Data).
func planetaskFromData(data map[string]any) (planetask.Event, error) {
	b, err := json.Marshal(data)
	if err != nil {
		return planetask.Event{}, err
	}
	var pe planetask.Event
	if err := json.Unmarshal(b, &pe); err != nil {
		return planetask.Event{}, fmt.Errorf("message-board: decode planetask event: %w", err)
	}
	return pe, nil
}

// storeFor returns the plugin's board writer, building the default
// (*msgboard.Board on env.Redis + the job data dir) on first use.
func (p *Plugin) storeFor(env plugin.Env) (boardStore, error) {
	if p.Store != nil {
		return p.Store, nil
	}
	rdb := env.Redis()
	if rdb == nil {
		return nil, errors.New("message-board: no redis client (is JARVIS_REDIS off?)")
	}
	p.Store = msgboard.New(rdb, agentjob.DataDir())
	return p.Store, nil
}

// jobs lists the whole job store — the scan the PR-close and
// Plane-item reactions need (plugin.Env only looks jobs up by id).
func (p *Plugin) jobs() ([]agentjob.Job, error) {
	if p.ScanJobs != nil {
		return p.ScanJobs()
	}
	st, err := agentjob.Open(agentjob.DataDir())
	if err != nil {
		return nil, err
	}
	return st.List()
}

// channelsFor lists the channels a job belongs to: always its own
// task channel, plus its epic channel when the job is in an epic (the
// Epic set, or a group that differs from the job id) and the group is
// not a solo group.
func (p *Plugin) channelsFor(job agentjob.Job, env plugin.Env) []string {
	chs := []string{"task-" + normalizeChannel(job.ID)}
	group := job.Group()
	solo, err := env.Values().Strings("solo_groups")
	if err != nil {
		env.Log().Error("message-board: solo_groups setting", "err", err)
	}
	if slices.Contains(solo, group) {
		return chs
	}
	if job.Epic != "" || group != job.ID {
		chs = append(chs, "epic-"+normalizeChannel(group))
	}
	return chs
}

// normalizeChannel makes s safe as a channel name (a routing-key
// segment): lowercase, every other rune becomes "-", trimmed.
func normalizeChannel(s string) string {
	return strings.Trim(channelBadRe.ReplaceAllString(strings.ToLower(s), "-"), "-")
}

// dataString reads one string field of an event's Data.
func dataString(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

var _ plugin.Plugin = (*Plugin)(nil)
