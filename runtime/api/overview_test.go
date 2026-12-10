// overview_test.go covers the Overview and Waiting read endpoints (card
// ELR-125, M4.8b): the waiting counts, the next-five list, the slot and
// model hooks, the built-in alerts and the token guard, and the fixed
// group order of /v1/waiting with its seconds and snapshot fields.
package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// readyLoop ingests a ready loop job — the shape the "next" panel lists.
func readyLoop(t *testing.T, s *agentjob.Store, id, title string, pr int) {
	t.Helper()
	if _, err := s.Ingest(agentjob.Spec{ID: id, Title: title, Driver: agentjob.DriverLoop, Class: "build", Priority: pr}); err != nil {
		t.Fatalf("Ingest %s: %v", id, err)
	}
}

// makeWaiting ingests a job and parks it waiting with the given reason,
// start and snapshot.
func makeWaiting(t *testing.T, s *agentjob.Store, id, title, reason, since string, snap *agentjob.SnapshotRef) {
	t.Helper()
	readyLoop(t, s, id, title, 0)
	st, err := s.Get(id)
	if err != nil {
		t.Fatalf("Get %s: %v", id, err)
	}
	st.Status = agentjob.Waiting
	st.WaitReason = reason
	st.WaitingSince = since
	st.Snapshot = snap
	if err := s.SetStatus(id, st.State); err != nil {
		t.Fatalf("SetStatus %s: %v", id, err)
	}
}

// overviewBody is the /v1/overview shape the tests decode.
type overviewBody struct {
	Slots []struct {
		Slot int    `json:"slot"`
		Job  string `json:"job"`
	} `json:"slots"`
	Waiting map[string]int `json:"waiting"`
	Next    []struct {
		ID       string `json:"id"`
		Title    string `json:"title"`
		Priority int    `json:"priority"`
	} `json:"next"`
	Models []ModelInfo `json:"models"`
	Alerts []Alert     `json:"alerts"`
}

func getOverview(t *testing.T, s *Server) overviewBody {
	t.Helper()
	var b overviewBody
	if err := decodeJSON(getWithToken(t, s.Handler(), "/v1/overview"), &b); err != nil {
		t.Fatalf("decode overview: %v", err)
	}
	return b
}

// waitingBody is the /v1/waiting shape the tests decode.
type waitingBody struct {
	Groups []struct {
		Reason string `json:"reason"`
		Tasks  []struct {
			ID           string `json:"id"`
			Title        string `json:"title"`
			WaitingSince string `json:"waiting_since"`
			Seconds      int    `json:"seconds"`
			Snapshot     *struct {
				File   string `json:"file"`
				Tokens int    `json:"tokens"`
				Bytes  int64  `json:"bytes"`
				Tier   string `json:"tier"`
			} `json:"snapshot"`
		} `json:"tasks"`
	} `json:"groups"`
}

func getWaiting(t *testing.T, s *Server) waitingBody {
	t.Helper()
	var b waitingBody
	if err := decodeJSON(getWithToken(t, s.Handler(), "/v1/waiting"), &b); err != nil {
		t.Fatalf("decode waiting: %v", err)
	}
	return b
}

// TestOverviewCountsByReason checks the overview's waiting counts (card
// ELR-125): one key per wait reason, counting only waiting jobs, by
// their WaitReason.
func TestOverviewCountsByReason(t *testing.T) {
	s, store := newTestServer(t)
	makeWaiting(t, store, "o1", "one", agentjob.WaitOperation, "2026-11-28T00:00:00Z", nil)
	makeWaiting(t, store, "o2", "two", agentjob.WaitOperation, "2026-11-28T00:01:00Z", nil)
	makeWaiting(t, store, "m1", "three", agentjob.WaitModel, "2026-11-28T00:02:00Z", nil)
	readyLoop(t, store, "r1", "ready", 10) // not waiting: counted nowhere
	b := getOverview(t, s)
	want := map[string]int{
		"operation": 2, "approval": 0, "model": 1, "child": 0, "user": 0,
	}
	if len(b.Waiting) != len(want) {
		t.Fatalf("waiting = %v, want %v", b.Waiting, want)
	}
	for k, v := range want {
		if b.Waiting[k] != v {
			t.Fatalf("waiting[%q] = %d, want %d", k, b.Waiting[k], v)
		}
	}
}

// TestOverviewNextFiveOnly checks the overview's next list (card ELR-125):
// the ready loop jobs in NextLoop order, cut at five.
func TestOverviewNextFiveOnly(t *testing.T) {
	s, store := newTestServer(t)
	for i, id := range []string{"a", "b", "c", "d", "e", "f", "g"} {
		readyLoop(t, store, id, "t"+id, (7-i)*10)
	}
	b := getOverview(t, s)
	if len(b.Next) != 5 {
		t.Fatalf("len(next) = %d, want 5", len(b.Next))
	}
	want := []string{"a", "b", "c", "d", "e"}
	for i, id := range want {
		if b.Next[i].ID != id {
			t.Fatalf("next[%d].id = %q, want %q", i, b.Next[i].ID, id)
		}
	}
	if b.Next[0].Title != "ta" || b.Next[0].Priority != 70 {
		t.Fatalf("next[0] = %+v, want ta 70", b.Next[0])
	}
}

// TestOverviewSlotsFromHook checks the overview's slots (card ELR-125):
// the Deps.Slots map served sorted by slot id.
func TestOverviewSlotsFromHook(t *testing.T) {
	s, _ := newTestServer(t)
	s.deps.Slots = func() map[int]string { return map[int]string{1: "job-b", 0: "job-a"} }
	b := getOverview(t, s)
	if len(b.Slots) != 2 || b.Slots[0].Slot != 0 || b.Slots[0].Job != "job-a" || b.Slots[1].Slot != 1 || b.Slots[1].Job != "job-b" {
		t.Fatalf("slots = %+v, want [0 job-a 1 job-b]", b.Slots)
	}
	s, _ = newTestServer(t) // no hook: the empty list
	b = getOverview(t, s)
	if len(b.Slots) != 0 {
		t.Fatalf("slots without hook = %+v, want empty", b.Slots)
	}
}

// TestOverviewModelsTPS (card l3-7-wire-docs): the models list carries
// the measured rate — the Deps.Models provider fills tps for a model
// the rate table measured, and an unmeasured model's entry omits the
// field (the provider answers 0, and omitempty drops it).
func TestOverviewModelsTPS(t *testing.T) {
	s, _ := newTestServer(t)
	s.deps.Models = func(context.Context) []ModelInfo {
		return []ModelInfo{
			{Name: "measured-model", Slot: 0, TPS: 12.5},
			{Name: "unmeasured-model", Slot: 0},
		}
	}
	rec := getWithToken(t, s.Handler(), "/v1/overview")
	var body struct {
		Models []map[string]any `json:"models"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode overview: %v", err)
	}
	if len(body.Models) != 2 {
		t.Fatalf("models = %+v, want two entries", body.Models)
	}
	if v, ok := body.Models[0]["tps"]; !ok || v != 12.5 {
		t.Errorf("measured model tps = %v (present: %v), want 12.5", v, ok)
	}
	if _, ok := body.Models[1]["tps"]; ok {
		t.Errorf("unmeasured model carries tps = %v, want the field absent", body.Models[1]["tps"])
	}
}

// TestOverviewRedactsTitles checks that every served string passes the
// Redactor (card ELR-125): the secret in a next-list title comes back
// redacted.
func TestOverviewRedactsTitles(t *testing.T) {
	s, store := newTestServer(t, "sekret-value")
	readyLoop(t, store, "j1", "fix sekret-value now", 10)
	b := getOverview(t, s)
	if len(b.Next) != 1 {
		t.Fatalf("next = %+v, want one job", b.Next)
	}
	if b.Next[0].Title == "fix sekret-value now" {
		t.Fatalf("title not redacted: %q", b.Next[0].Title)
	}
}

// TestOverviewAlertDraining checks the built-in draining alert (card
// ELR-125): a started drain appears in the overview's alerts.
func TestOverviewAlertDraining(t *testing.T) {
	s, _ := newTestServer(t)
	s.deps.Drainer = NewDrainer()
	s.deps.Drainer.Begin()
	b := getOverview(t, s)
	if !hasAlert(b.Alerts, "draining") {
		t.Fatalf("alerts = %+v, want a draining alert", b.Alerts)
	}
}

// TestOverviewAlertLostOp checks the built-in lost-op alert (card
// ELR-125): an op with status lost appears, with its start as the since.
func TestOverviewAlertLostOp(t *testing.T) {
	s, store := newTestServer(t)
	readyLoop(t, store, "j1", "one", 10)
	started := time.Date(2026, 11, 28, 1, 2, 3, 0, time.UTC)
	if err := store.PutOp("j1", agentjob.LoopOp{ID: "op1", Tool: "shell", Status: agentjob.OpLost, StartedAt: &started}); err != nil {
		t.Fatalf("PutOp: %v", err)
	}
	b := getOverview(t, s)
	var found *Alert
	for i, a := range b.Alerts {
		if a.Text == "op op1 of job j1 is lost" {
			found = &b.Alerts[i]
		}
	}
	if found == nil {
		t.Fatalf("alerts = %+v, want the lost op", b.Alerts)
	}
	if found.Level != "error" || found.Since != "2026-11-28T01:02:03Z" {
		t.Fatalf("lost-op alert = %+v, want error since 2026-11-28T01:02:03Z", found)
	}
}

// TestOverviewAlertEngineUnreachable checks the Deps.Alerts hook (card
// ELR-125): the daemon's "engine unreachable" alert — raised by cmd/loopd
// when its /v1/models fetch fails — appears in the overview's alerts.
func TestOverviewAlertEngineUnreachable(t *testing.T) {
	s, _ := newTestServer(t)
	s.deps.Alerts = func() []Alert { return []Alert{{Level: "error", Text: "engine unreachable"}} }
	b := getOverview(t, s)
	if !hasAlert(b.Alerts, "engine unreachable") {
		t.Fatalf("alerts = %+v, want engine unreachable", b.Alerts)
	}
}

// TestWaitingGroupsFixedOrderWithEmptyGroups checks /v1/waiting (card
// ELR-125): the five groups in the fixed order, empty groups present.
func TestWaitingGroupsFixedOrderWithEmptyGroups(t *testing.T) {
	s, store := newTestServer(t)
	makeWaiting(t, store, "m1", "model wait", agentjob.WaitModel, "2026-11-28T00:00:00Z", nil)
	b := getWaiting(t, s)
	want := []string{"operation", "approval", "model", "child", "user"}
	if len(b.Groups) != len(want) {
		t.Fatalf("len(groups) = %d, want %d", len(b.Groups), len(want))
	}
	for i, reason := range want {
		if b.Groups[i].Reason != reason {
			t.Fatalf("groups[%d].reason = %q, want %q", i, b.Groups[i].Reason, reason)
		}
	}
	if len(b.Groups[2].Tasks) != 1 || b.Groups[2].Tasks[0].ID != "m1" {
		t.Fatalf("model group = %+v, want [m1]", b.Groups[2].Tasks)
	}
	for i, g := range b.Groups {
		if i == 2 {
			continue
		}
		if len(g.Tasks) != 0 {
			t.Fatalf("group %s has %d tasks, want 0", g.Reason, len(g.Tasks))
		}
	}
}

// TestWaitingSecondsFromSince checks /v1/waiting's seconds field (card
// ELR-125): whole seconds since WaitingSince.
func TestWaitingSecondsFromSince(t *testing.T) {
	s, store := newTestServer(t)
	since := time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339)
	makeWaiting(t, store, "u1", "user wait", agentjob.WaitUser, since, nil)
	b := getWaiting(t, s)
	tasks := b.Groups[4].Tasks
	if len(tasks) != 1 {
		t.Fatalf("user group = %+v, want one task", tasks)
	}
	// Two hours is 7200 s; allow a minute of slack either way.
	if tasks[0].Seconds < 7140 || tasks[0].Seconds > 7260 {
		t.Fatalf("seconds = %d, want about 7200", tasks[0].Seconds)
	}
	if tasks[0].WaitingSince != since {
		t.Fatalf("waiting_since = %q, want %q", tasks[0].WaitingSince, since)
	}
}

// TestWaitingSnapshotFields checks /v1/waiting's snapshot (card ELR-125):
// the saved ref's file, tokens, bytes and tier — null when the job saved
// none.
func TestWaitingSnapshotFields(t *testing.T) {
	s, store := newTestServer(t)
	since := time.Now().UTC().Format(time.RFC3339)
	makeWaiting(t, store, "w1", "snap", agentjob.WaitChild, since,
		&agentjob.SnapshotRef{File: "snap/w1.md", Tokens: 4321, Bytes: 98765, Tier: "full"})
	makeWaiting(t, store, "w2", "no snap", agentjob.WaitChild, since, nil)
	b := getWaiting(t, s)
	tasks := b.Groups[3].Tasks
	if len(tasks) != 2 {
		t.Fatalf("child group = %+v, want two tasks", tasks)
	}
	snap := tasks[0].Snapshot
	if snap == nil || snap.File != "snap/w1.md" || snap.Tokens != 4321 || snap.Bytes != 98765 || snap.Tier != "full" {
		t.Fatalf("snapshot = %+v, want snap/w1.md 4321 98765 full", snap)
	}
	if tasks[1].Snapshot != nil {
		t.Fatalf("no-snapshot task has snapshot %+v, want null", tasks[1].Snapshot)
	}
}

// TestOverviewNeedsToken checks the guard (card ELR-125): both new routes
// refuse a request without the bearer token.
func TestOverviewNeedsToken(t *testing.T) {
	s, _ := newTestServer(t)
	for _, path := range []string{"/v1/overview", "/v1/waiting"} {
		if code := getNoToken(t, s.Handler(), path).Code; code != http.StatusUnauthorized {
			t.Fatalf("%s without token = %d, want 401", path, code)
		}
	}
}

// decodeJSON decodes a response recorder's body into out.
func decodeJSON(r *httptest.ResponseRecorder, out any) error {
	return json.Unmarshal(r.Body.Bytes(), out)
}

// hasAlert reports whether alerts contains one whose text is text.
func hasAlert(alerts []Alert, text string) bool {
	for _, a := range alerts {
		if a.Text == text {
			return true
		}
	}
	return false
}

// TestOverviewSuspendedAlert checks the built-in suspended-model alert
// (card m6-2l): a Suspender whose model is suspended appears in the
// overview's alerts; without one (or suspended false) it does not.
func TestOverviewSuspendedAlert(t *testing.T) {
	s, _ := newTestServer(t)
	s.deps.Suspender = &fakeSuspender{model: "brain", suspended: true}
	b := getOverview(t, s)
	if !hasAlert(b.Alerts, "model brain is suspended") {
		t.Fatalf("alerts = %+v, want the suspended alert", b.Alerts)
	}

	s, _ = newTestServer(t) // no Suspender: no alert
	if b := getOverview(t, s); hasAlert(b.Alerts, "model brain is suspended") {
		t.Fatalf("alerts without a Suspender = %+v, want none", b.Alerts)
	}
	s, _ = newTestServer(t)
	s.deps.Suspender = &fakeSuspender{model: "brain"} // not suspended: no alert
	if b := getOverview(t, s); hasAlert(b.Alerts, "model brain is suspended") {
		t.Fatalf("alerts for a non-suspended model = %+v, want none", b.Alerts)
	}
}
