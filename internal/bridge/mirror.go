package bridge

import (
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/plane"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

// mirrorGuard is the loop guard (pf-5, docs/plane-to-queue.md "Loop
// guard"). The job store is the source of truth and the listener
// (internal/planesync) mirrors internal jobs onto Plane, so Plane posts a
// webhook for every write the mirror itself makes. Acting on one would run
// the same work twice: the store already holds the job the item belongs
// to. The bot-actor check catches most of those — the mirror writes as the
// bot — but not all of them (a webhook relayed by another account, a card
// a human opens and moves), so the guard checks the item too.
//
// Two signals, either one enough:
//
//   - the item id is a value in the job→item map the listener keeps
//     (Config.MirrorMapPath): its own record of what it mirrored;
//   - the item's description carries the jarvis-job: marker written into
//     every mirrored item (queue.JobMarker), which still holds when the
//     map has been reset, rebuilt or lives on another path.
//
// The map is re-read when its mtime changes, so the guard follows the
// listener without a restart. A map that cannot be read is not fatal: the
// marker check alone still breaks the loop, and the bridge says so once
// instead of failing to start.
type mirrorGuard struct {
	path string
	log  *slog.Logger

	mu    sync.Mutex
	mod   time.Time
	items map[string]bool
	// warned is set once per unreadable map, so a broken path is one log
	// line, not one per webhook.
	warned bool
}

func newMirrorGuard(path string, log *slog.Logger) *mirrorGuard {
	g := &mirrorGuard{path: path, log: log, items: map[string]bool{}}
	g.reload()
	return g
}

// reload re-reads the map when it has changed on disk. It keeps the last
// good set of items when the read fails, and logs at most once.
func (g *mirrorGuard) reload() {
	if g.path == "" {
		return
	}
	fi, err := os.Stat(g.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// The listener has not mirrored anything yet: an empty map is
			// the normal first state, not a fault worth a log line.
			return
		}
		g.logOnce("cannot read the job→item map", err)
		return
	}
	g.mu.Lock()
	if !g.mod.IsZero() && !fi.ModTime().After(g.mod) {
		g.mu.Unlock()
		return
	}
	g.mod = fi.ModTime()
	g.mu.Unlock()

	b, err := os.ReadFile(g.path)
	if err != nil {
		g.logOnce("cannot read the job→item map", err)
		return
	}
	var m struct {
		Items map[string]string `json:"items"`
	}
	if err := json.Unmarshal(b, &m); err != nil {
		g.logOnce("cannot parse the job→item map", err)
		return
	}
	items := make(map[string]bool, len(m.Items))
	for _, itemID := range m.Items {
		if itemID != "" {
			items[itemID] = true
		}
	}
	g.mu.Lock()
	g.items = items
	g.mu.Unlock()
}

func (g *mirrorGuard) logOnce(what string, err error) {
	g.mu.Lock()
	first := !g.warned
	g.warned = true
	log := g.log
	g.mu.Unlock()
	if first && log != nil {
		log.Warn("bridge: "+what+"; the marker check still breaks the loop",
			"path", g.path, "err", err)
	}
}

// mirrored reports whether item is one the listener mirrored from an
// internal job, and so must not start work of its own.
func (g *mirrorGuard) mirrored(item *plane.WorkItem) (string, bool) {
	if g == nil || item == nil {
		return "", false
	}
	g.reload()
	g.mu.Lock()
	inMap := g.items[item.ID]
	g.mu.Unlock()
	if inMap {
		return "job→item map", true
	}
	if strings.Contains(item.DescriptionHTML, queue.JobMarkerPrefix) {
		return queue.JobMarkerPrefix, true
	}
	return "", false
}
