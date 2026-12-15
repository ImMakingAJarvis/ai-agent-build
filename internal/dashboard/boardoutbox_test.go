package dashboard

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/boardoutbox"
)

// writeOutboxFile drops one write into the outbox test dir the way the
// syncer and the CLI do: pending|dead/<id>.json holding the marshalled
// Write (list() requires the file name to match the id).
func writeOutboxFile(t *testing.T, dir, sub string, w boardoutbox.Write) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, sub), 0o775); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(w)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, sub, w.ID+".json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestBoardOutboxAPIListsPendingAndDead(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JARVIS_BOARD_OUTBOX", dir)
	now := time.Now().UTC()
	writeOutboxFile(t, dir, "pending", boardoutbox.Write{
		ID: "100-a", Op: boardoutbox.OpComment, Item: "T2I-1",
		HTML: "<p>hi</p>", Source: "jarvis-board", Created: now,
	})
	writeOutboxFile(t, dir, "dead", boardoutbox.Write{
		ID: "200-b", Op: boardoutbox.OpState, Item: "ELR-69", Project: "ELR", State: "Done",
		Created: now.Add(-72 * time.Hour), Attempts: 1,
		LastError: "gave up after 1 attempts: read: connection reset by peer",
		DeadAt:    now,
	})

	s := newTestServer(t)
	w := kanbanDo(t, s, "GET", "/api/board-outbox", "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/board-outbox: %d %s", w.Code, w.Body.String())
	}
	var resp boardOutboxResp
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Dir != dir {
		t.Errorf("dir = %q, want %q", resp.Dir, dir)
	}
	if len(resp.Pending) != 1 || resp.Pending[0].Item != "T2I-1" {
		t.Errorf("pending = %+v", resp.Pending)
	}
	if len(resp.Dead) != 1 {
		t.Fatalf("dead = %+v", resp.Dead)
	}
	dl := resp.Dead[0]
	if dl.Item != "ELR-69" || dl.Attempts != 1 || dl.State != "Done" {
		t.Errorf("dead entry = %+v", dl)
	}
	if dl.LastError == "" {
		t.Error("dead entry lost its error")
	}
	if resp.Depth.Pending != 1 || resp.Depth.Dead != 1 {
		t.Errorf("depth = %+v", resp.Depth)
	}
}

// TestBoardOutboxEmptyReturnsArrays is the null-vs-empty regression test:
// the Dead Letters section iterates the lists in JS, so an empty outbox
// must answer [] rather than null.
func TestBoardOutboxEmptyReturnsArrays(t *testing.T) {
	t.Setenv("JARVIS_BOARD_OUTBOX", t.TempDir())
	s := newTestServer(t)
	body := kanbanGet(t, s, "/api/board-outbox")
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatalf("decode: %v", err)
	}
	for _, key := range []string{"pending", "dead"} {
		if got := string(raw[key]); got != "[]" {
			t.Errorf("%s = %s, want []", key, got)
		}
	}
}