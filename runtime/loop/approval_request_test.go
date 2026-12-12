// approval_request_test.go covers the approval.requested event (card
// ELR-115, M4.4e): the park step publishes it on Deps.Publish with the
// approval id, the stored hash and a one-line request summary, so the
// Discord approver can follow the event stream and ask the owner.
package loop

import (
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
)

// TestRequestedEventPublishedOnPark: a tool call the gate sends to the
// owner parks the job and publishes exactly one approval.requested
// event whose data names the parked approval, its stored hash and a
// one-line summary of the call.
func TestRequestedEventPublishedOnPark(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newSweepEnv(t, eng, captureTool{name: "read_file"})
	var events []struct {
		typ  string
		data map[string]string
	}
	l.deps.Publish = func(jobID, typ string, data map[string]string) {
		events = append(events, struct {
			typ  string
			data map[string]string
		}{typ, data})
	}

	parkTick(t, l, eng)

	if len(events) != 1 {
		t.Fatalf("events: got %d, want 1: %+v", len(events), events)
	}
	if events[0].typ != "approval.requested" {
		t.Fatalf("event type: got %q, want approval.requested", events[0].typ)
	}
	aps, err := store.Approvals(tickJobID)
	if err != nil {
		t.Fatalf("approvals: %v", err)
	}
	if len(aps) != 1 {
		t.Fatalf("approvals: got %d, want 1", len(aps))
	}
	d := events[0].data
	if d["job"] != tickJobID {
		t.Errorf("data job: got %q, want %q", d["job"], tickJobID)
	}
	if d["approval_id"] != aps[0].ID {
		t.Errorf("data approval_id: got %q, want %q", d["approval_id"], aps[0].ID)
	}
	if d["hash"] != aps[0].Hash {
		t.Errorf("data hash: got %q, want the stored hash %q", d["hash"], aps[0].Hash)
	}
	if d["summary"] == "" {
		t.Error("data summary is empty; want a one-line request summary")
	}
	if got, want := d["summary"], "read_file: {\"path\":\"/etc/passwd\"}"; got != want {
		t.Errorf("summary: got %q, want %q", got, want)
	}
}

// TestRequestedSummaryOneLine: a multi-line command collapses to one
// line, and a long one is cut to the summary cap.
func TestRequestedSummaryOneLine(t *testing.T) {
	req := []byte(`{"tool":"shell","args":{"cmd":"echo one\n   two\necho three"}}`)
	if got := requestedSummary(req); got != "shell: echo one two echo three" {
		t.Errorf("summary: got %q", got)
	}
	long := `{"tool":"shell","args":{"cmd":"` + strings.Repeat("x", 400) + `"}}`
	if got := requestedSummary([]byte(long)); len([]rune(got)) > summaryMax {
		t.Errorf("summary not cut to the cap: %d runes", len([]rune(got)))
	}
}
