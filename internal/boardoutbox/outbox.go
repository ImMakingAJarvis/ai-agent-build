// Package boardoutbox is the durable local outbox for Plane board writes
// (ELR-69, M9.2 "Plane as an event-synced UI"). Plane is a view and an
// assignment UI, not the source of truth, so agent rounds never wait on
// it: `jarvis-board comment|state|done` and boardnote append the write
// here (one JSON file per write, renamed into place atomically) and return
// at once. One Syncer — a goroutine in plane-bridge — drains the outbox to
// Plane in order per item, honouring 429 Retry-After, coalescing repeated
// state moves and parking writes Plane rejects in a dead-letter folder.
//
// Layout under Dir():
//
//	pending/<id>.json   waiting to be sent (id sorts by enqueue time)
//	dead/<id>.json      rejected by Plane (4xx other than 429, unknown
//	                    item/state) or stuck past MaxAge; never retried
//	                    unless requeued (`jarvis-board outbox requeue`)
//	tmp/                staging for atomic writes
package boardoutbox

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Write ops.
const (
	OpComment = "comment" // add HTML as a comment
	OpState   = "state"   // move the item to State (by name, case-insensitive)
)

// Write is one board write waiting for the syncer.
type Write struct {
	ID      string    `json:"id"`
	Op      string    `json:"op"`
	Item    string    `json:"item"`              // ref as typed: ELR-69, a UUID or a bare sequence
	Project string    `json:"project,omitempty"` // project for UUID / bare-sequence refs
	State   string    `json:"state,omitempty"`   // OpState: target state name
	HTML    string    `json:"comment_html,omitempty"`
	Source  string    `json:"source,omitempty"` // who queued it (jarvis-board, boardnote)
	Created time.Time `json:"created"`

	// Delivery bookkeeping, kept on the file so a failed write can be
	// inspected and retried.
	Attempts  int       `json:"attempts,omitempty"`
	LastError string    `json:"last_error,omitempty"`
	NextTry   time.Time `json:"next_try,omitempty"`
	DeadAt    time.Time `json:"dead_at,omitempty"`
}

// Key groups writes that must be applied in order: one Plane item. A
// prefixed display id names its own project, so the project field only
// matters for UUIDs and bare sequences.
func (w Write) Key() string {
	item := strings.TrimSpace(w.Item)
	if prefix, seq, ok := strings.Cut(item, "-"); ok && prefix != "" && isDigits(seq) {
		return strings.ToUpper(item)
	}
	return strings.ToUpper(strings.TrimSpace(w.Project)) + "/" + strings.ToLower(item)
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// Validate checks the fields a write needs before it is queued.
func (w Write) Validate() error {
	if strings.TrimSpace(w.Item) == "" {
		return errors.New("boardoutbox: empty item ref")
	}
	switch w.Op {
	case OpComment:
		if strings.TrimSpace(w.HTML) == "" {
			return errors.New("boardoutbox: empty comment")
		}
	case OpState:
		if strings.TrimSpace(w.State) == "" {
			return errors.New("boardoutbox: empty state")
		}
	default:
		return fmt.Errorf("boardoutbox: unknown op %q", w.Op)
	}
	return nil
}

// Dir is the outbox directory: $JARVIS_BOARD_OUTBOX, else
// <data dir>/board-outbox where the data dir is $JARVIS_DATA_DIR or
// ~/.local/share/jarvis (agentjob.DataDir — the same tree jarvis-loopd
// mounts, so rounds in the container and plane-bridge on the host share
// one outbox).
func Dir() string {
	if d := strings.TrimSpace(os.Getenv("JARVIS_BOARD_OUTBOX")); d != "" {
		return d
	}
	data := os.Getenv("JARVIS_DATA_DIR")
	if data == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			home = "/home/agent"
		}
		data = filepath.Join(home, ".local", "share", "jarvis")
	}
	return filepath.Join(data, "board-outbox")
}

// Outbox is a directory of pending and dead-lettered writes. Several
// processes may enqueue at once; only one Syncer should drain it.
type Outbox struct {
	dir string
}

// Open creates (if needed) and opens the outbox at dir.
func Open(dir string) (*Outbox, error) {
	for _, sub := range []string{"pending", "dead", "tmp"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o775); err != nil {
			return nil, fmt.Errorf("boardoutbox: %w", err)
		}
	}
	return &Outbox{dir: dir}, nil
}

// Path is the outbox directory.
func (o *Outbox) Path() string { return o.dir }

var (
	idMu   sync.Mutex
	lastNS int64
)

// newID returns a time-ordered id: zero-padded nanoseconds (strictly
// increasing within a process, so `done`'s state move sorts before its
// comment) plus a random suffix against collisions between processes.
func newID(now time.Time) string {
	idMu.Lock()
	ns := now.UnixNano()
	if ns <= lastNS {
		ns = lastNS + 1
	}
	lastNS = ns
	idMu.Unlock()
	var b [4]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%019d-%s", ns, hex.EncodeToString(b[:]))
}

// Enqueue validates w, stamps its id and creation time, and writes it to
// pending/ atomically (temp file, fsync, rename): the syncer never reads
// a half-written file, and a crash leaves either the whole write or none.
func (o *Outbox) Enqueue(w Write) (Write, error) {
	if err := w.Validate(); err != nil {
		return w, err
	}
	now := time.Now().UTC()
	w.ID = newID(now)
	if w.Created.IsZero() {
		w.Created = now
	}
	return w, o.put("pending", w)
}

// put writes w to sub/<id>.json atomically.
func (o *Outbox) put(sub string, w Write) error {
	b, err := json.MarshalIndent(w, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Join(o.dir, "tmp"), w.ID+"-*.json")
	if err != nil {
		return fmt.Errorf("boardoutbox: %w", err)
	}
	defer os.Remove(tmp.Name()) // no-op after the rename
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return fmt.Errorf("boardoutbox: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("boardoutbox: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("boardoutbox: %w", err)
	}
	_ = os.Chmod(tmp.Name(), 0o664)
	if err := os.Rename(tmp.Name(), o.file(sub, w.ID)); err != nil {
		return fmt.Errorf("boardoutbox: %w", err)
	}
	return nil
}

func (o *Outbox) file(sub, id string) string {
	return filepath.Join(o.dir, sub, id+".json")
}

// list reads every write in sub/, oldest first. Unreadable or corrupt
// files are skipped (and reported through bad) rather than blocking the
// rest of the outbox.
func (o *Outbox) list(sub string) (ws []Write, bad []string, err error) {
	entries, err := os.ReadDir(filepath.Join(o.dir, sub))
	if err != nil {
		return nil, nil, fmt.Errorf("boardoutbox: %w", err)
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(o.dir, sub, name))
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue // drained between ReadDir and ReadFile
			}
			bad = append(bad, name)
			continue
		}
		var w Write
		if err := json.Unmarshal(b, &w); err != nil || w.ID != strings.TrimSuffix(name, ".json") {
			bad = append(bad, name)
			continue
		}
		ws = append(ws, w)
	}
	sort.Slice(ws, func(i, j int) bool { return ws[i].ID < ws[j].ID })
	return ws, bad, nil
}

// Pending lists the writes waiting to be sent, oldest first.
func (o *Outbox) Pending() ([]Write, error) {
	ws, _, err := o.list("pending")
	return ws, err
}

// Dead lists the dead-lettered writes, oldest first.
func (o *Outbox) Dead() ([]Write, error) {
	ws, _, err := o.list("dead")
	return ws, err
}

// update rewrites a pending write in place (attempt bookkeeping).
func (o *Outbox) update(w Write) error { return o.put("pending", w) }

// remove deletes a delivered (or coalesced) pending write.
func (o *Outbox) remove(w Write) error {
	err := os.Remove(o.file("pending", w.ID))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// bury moves a pending write to dead/ with its error.
func (o *Outbox) bury(w Write, reason string, now time.Time) error {
	w.LastError = reason
	w.DeadAt = now
	if err := o.put("dead", w); err != nil {
		return err
	}
	return o.remove(w)
}

// quarantine moves an unreadable pending file to dead/ as-is so it stops
// being re-read every pass but stays inspectable.
func (o *Outbox) quarantine(name string) error {
	return os.Rename(filepath.Join(o.dir, "pending", name), filepath.Join(o.dir, "dead", name))
}

// Requeue moves every dead-lettered write back to pending with its
// attempt bookkeeping cleared (after fixing whatever Plane rejected —
// a missing state, a renamed project). It returns how many moved.
func (o *Outbox) Requeue() (int, error) {
	ws, _, err := o.list("dead")
	if err != nil {
		return 0, err
	}
	n := 0
	for _, w := range ws {
		w.Attempts, w.LastError, w.NextTry, w.DeadAt = 0, "", time.Time{}, time.Time{}
		if err := o.put("pending", w); err != nil {
			return n, err
		}
		if err := os.Remove(o.file("dead", w.ID)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return n, err
		}
		n++
	}
	return n, nil
}

// Depth is a snapshot of the outbox for /healthz and metrics.
type Depth struct {
	Pending int `json:"pending"`
	Dead    int `json:"dead"`
	// OldestPending is the age of the oldest pending write (0 when empty).
	OldestPending time.Duration `json:"oldest_pending_ns"`
}

// Depth counts pending and dead writes. It reads only directory entries
// plus the oldest id (ids are time-ordered), so it is cheap to call per
// health probe.
func (o *Outbox) Depth(now time.Time) (Depth, error) {
	var d Depth
	pending, err := jsonNames(filepath.Join(o.dir, "pending"))
	if err != nil {
		return d, err
	}
	dead, err := jsonNames(filepath.Join(o.dir, "dead"))
	if err != nil {
		return d, err
	}
	d.Pending, d.Dead = len(pending), len(dead)
	if len(pending) > 0 {
		sort.Strings(pending)
		if t, ok := idTime(pending[0]); ok && now.After(t) {
			d.OldestPending = now.Sub(t)
		}
	}
	return d, nil
}

func jsonNames(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("boardoutbox: %w", err)
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			out = append(out, e.Name())
		}
	}
	return out, nil
}

// idTime recovers the enqueue time from an id (or file name).
func idTime(id string) (time.Time, bool) {
	nsPart, _, ok := strings.Cut(id, "-")
	if !ok {
		return time.Time{}, false
	}
	var ns int64
	if _, err := fmt.Sscanf(nsPart, "%d", &ns); err != nil {
		return time.Time{}, false
	}
	return time.Unix(0, ns), true
}
