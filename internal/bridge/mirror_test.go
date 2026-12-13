package bridge

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

// writeMirrorMap writes a job→item map file the way the listener keeps it.
func writeMirrorMap(t *testing.T, path string, items map[string]string) {
	t.Helper()
	b, err := json.Marshal(map[string]any{"items": items, "applied": map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// setItemDescription sets an item's description HTML on the fake board.
func setItemDescription(t *testing.T, f *fakePlane, projectID, itemID, html string) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.items[projectID] == nil || f.items[projectID][itemID] == nil {
		t.Fatalf("item %s/%s does not exist", projectID, itemID)
	}
	f.items[projectID][itemID]["description_html"] = html
}

// backlogEpic is a Backlog epic with a model label: the shape the bridge
// turns into a plan create, so a guard that skips too much shows up as a
// missing event and a guard that skips too little as an unwanted one.
func backlogEpic(t *testing.T, f *fakePlane, itemID string) {
	t.Helper()
	f.setItem("proj-1", itemID, "job item", "st-backlog", "", 1, "lbl-epic", "lbl-model")
}

// TestMirrorGuardSkipsMapItem is the loop guard (pf-5): a webhook from a
// human account for an item the listener mirrored — its id is a value in
// the job→item map — starts no work. The bot-actor check would have caught
// the mirror's own writes; this is the item half of the guard.
func TestMirrorGuardSkipsMapItem(t *testing.T) {
	dir := t.TempDir()
	mapPath := filepath.Join(dir, "map.json")
	writeMirrorMap(t, mapPath, map[string]string{"job-1": "wi-mirrored"})
	b, f, pub, dir := newBridge(t, "jarvis-bot@x", mapPath)
	backlogEpic(t, f, "wi-mirrored")

	body := listenerWriteBody("wi-mirrored", "proj-1", "nathan@x", "updated", "state")
	if code := postWebhook(t, b, body, sign("s3cret", body)); code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	b.Wait()
	if n := pub.count(); n != 0 {
		t.Errorf("published %d events for a mirrored item, want 0", n)
	}
	// The webhook is still logged (logEvent runs before the trigger
	// check): the guard stops the work, not the record of the event.
	if n := eventLines(t, dir); n != 1 {
		t.Errorf("logged %d event lines, want 1 (the webhook itself)", n)
	}
}

// TestMirrorGuardSkipsMarkedItem: the description marker holds when the map
// has no entry (reset, rebuilt, or on another path).
func TestMirrorGuardSkipsMarkedItem(t *testing.T) {
	dir := t.TempDir()
	b, f, pub, _ := newBridge(t, "", filepath.Join(dir, "missing-map.json"))
	backlogEpic(t, f, "wi-marked")
	setItemDescription(t, f, "proj-1", "wi-marked",
		"<p>The job.</p>"+queue.JobMarker("job-2"))

	body := listenerWriteBody("wi-marked", "proj-1", "nathan@x", "updated", "state")
	if code := postWebhook(t, b, body, sign("s3cret", body)); code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	b.Wait()
	if n := pub.count(); n != 0 {
		t.Errorf("published %d events for a marked item, want 0", n)
	}
}

// TestMirrorGuardLeavesHandMadeCardsAlone: a card no map entry and no
// marker names is the owner's own — Ready + a planner is the plan trigger,
// and a Backlog epic with a model label plans. The guard must not skip it.
func TestMirrorGuardLeavesHandMadeCardsAlone(t *testing.T) {
	dir := t.TempDir()
	b, f, pub, _ := newBridge(t, "", filepath.Join(dir, "map.json"))
	writeMirrorMap(t, dir+"/map.json", map[string]string{"job-1": "wi-other"})
	backlogEpic(t, f, "wi-handmade")

	n, err := b.CheckItem(context.Background(), "proj-1", "wi-handmade")
	if err != nil {
		t.Fatalf("CheckItem: %v", err)
	}
	if n == 0 {
		t.Error("a hand-made card published nothing; the guard is skipping too much")
	}
	if pub.count() == 0 {
		t.Error("a hand-made card published no event")
	}
}

// TestMirrorGuardFollowsMapChanges: the guard re-reads the map when the
// listener writes it, without a bridge restart — an item mirrored after the
// bridge started is skipped from the next webhook on.
func TestMirrorGuardFollowsMapChanges(t *testing.T) {
	dir := t.TempDir()
	mapPath := filepath.Join(dir, "map.json")
	b, f, pub, _ := newBridge(t, "", mapPath)
	backlogEpic(t, f, "wi-late")

	// Not in the map yet: it publishes.
	if n, err := b.CheckItem(context.Background(), "proj-1", "wi-late"); err != nil || n == 0 {
		t.Fatalf("before the mirror: n = %d, err = %v, want a published event", n, err)
	}
	writeMirrorMap(t, mapPath, map[string]string{"job-9": "wi-late"})
	if n, err := b.CheckItem(context.Background(), "proj-1", "wi-late"); err != nil || n != 0 {
		t.Fatalf("after the mirror: n = %d, err = %v, want the item skipped", n, err)
	}
	if pub.count() != 1 {
		t.Errorf("published %d events in total, want only the first check's", pub.count())
	}
}
