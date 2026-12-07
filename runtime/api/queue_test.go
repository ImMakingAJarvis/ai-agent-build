// queue_test.go covers the Queue read endpoint (card m5-6g): the token
// guard, the empty answer, the flat Entry order, the title from the
// store, the error path and the redaction of every string.
package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/redact"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/sched"
)

// queueServer builds a Server with the given Queue dep (nil allowed)
// over a fresh temp store, redacting the given known values.
func queueServer(t *testing.T, q func() ([]sched.Entry, error), values ...string) (*Server, *agentjob.Store) {
	t.Helper()
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	return New(Deps{
		Store:    store,
		Redactor: redact.New(values),
		Token:    testToken,
		Version:  "test",
		Queue:    q,
	}), store
}

// sampleEntries is a small ready order for the queue tests.
func sampleEntries() []sched.Entry {
	return []sched.Entry{
		{ID: "j1", Position: 1, Class: "build", Base: 5, Effective: 5, Pin: 0, Starts: true,
			Reason: "priority 5; first in line; starts now"},
		{ID: "j2", Position: 2, Class: "build", Base: 5, Effective: 5.5, Pin: 0, Starts: false,
			Reason: "priority 5; behind j1: the slot is taken; waits"},
	}
}

func TestQueueRequiresToken(t *testing.T) {
	s, _ := queueServer(t, func() ([]sched.Entry, error) { return sampleEntries(), nil })
	rec := getNoToken(t, s.Handler(), "/v1/queue")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("code = %d, want 401 (body %s)", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); body != `{"error":"unauthorized"}` {
		t.Fatalf("body = %q, want the guard's 401 body", body)
	}
}

func TestQueueNilIsEmpty(t *testing.T) {
	s, _ := queueServer(t, nil)
	rec := getWithToken(t, s.Handler(), "/v1/queue")
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); body != `{"queue":[]}` {
		t.Fatalf("body = %q, want %q (queue is [], not null)", body, `{"queue":[]}`)
	}
	// A Queue that returns nil answers the same empty queue.
	s2, _ := queueServer(t, func() ([]sched.Entry, error) { return nil, nil })
	if body := getWithToken(t, s2.Handler(), "/v1/queue").Body.String(); body != `{"queue":[]}` {
		t.Fatalf("nil result: body = %q, want %q", body, `{"queue":[]}`)
	}
}

func TestQueueOrderAndFlatJSON(t *testing.T) {
	s, store := queueServer(t, func() ([]sched.Entry, error) { return sampleEntries(), nil })
	for _, id := range []string{"j1", "j2"} {
		if _, err := store.Ingest(agentjob.Spec{ID: id, Title: "t" + id}); err != nil {
			t.Fatal(err)
		}
	}
	rec := getWithToken(t, s.Handler(), "/v1/queue")
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	var body struct {
		Queue []map[string]any `json:"queue"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal: %v (body %s)", err, rec.Body.String())
	}
	if len(body.Queue) != 2 {
		t.Fatalf("queue = %v, want 2 items", body.Queue)
	}
	wantKeys := []string{"id", "position", "class", "base", "effective", "pin", "starts", "reason", "title"}
	wantSet := make(map[string]bool, len(wantKeys))
	for _, k := range wantKeys {
		wantSet[k] = true
	}
	for i, item := range body.Queue {
		if len(item) != len(wantKeys) {
			t.Fatalf("item %d has keys %v, want exactly %v", i, item, wantKeys)
		}
		for k := range item {
			if !wantSet[k] {
				t.Fatalf("item %d has unexpected key %q (keys %v)", i, k, item)
			}
		}
	}
	if body.Queue[0]["id"] != "j1" || body.Queue[1]["id"] != "j2" {
		t.Fatalf("order = %v, %v, want j1 then j2 (Entry order)", body.Queue[0]["id"], body.Queue[1]["id"])
	}
	if body.Queue[0]["position"] != float64(1) || body.Queue[1]["position"] != float64(2) {
		t.Fatalf("positions = %v, %v, want 1, 2", body.Queue[0]["position"], body.Queue[1]["position"])
	}
	if body.Queue[0]["starts"] != true || body.Queue[1]["starts"] != false {
		t.Fatalf("starts = %v, %v, want true, false", body.Queue[0]["starts"], body.Queue[1]["starts"])
	}
	if body.Queue[1]["reason"] != "priority 5; behind j1: the slot is taken; waits" {
		t.Fatalf("reason = %v, want the second entry's reason", body.Queue[1]["reason"])
	}
}

func TestQueueTitleFromStore(t *testing.T) {
	s, store := queueServer(t, func() ([]sched.Entry, error) { return sampleEntries(), nil })
	if _, err := store.Ingest(agentjob.Spec{ID: "j1", Title: "build the thing"}); err != nil {
		t.Fatal(err)
	}
	// j2 has no job in the store: its title is empty.
	rec := getWithToken(t, s.Handler(), "/v1/queue")
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	var body struct {
		Queue []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"queue"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal: %v (body %s)", err, rec.Body.String())
	}
	if len(body.Queue) != 2 {
		t.Fatalf("queue = %v, want 2 items", body.Queue)
	}
	if body.Queue[0].Title != "build the thing" {
		t.Fatalf("queue[0].title = %q, want the store's title", body.Queue[0].Title)
	}
	if body.Queue[1].Title != "" {
		t.Fatalf("queue[1].title = %q, want empty for a gone job", body.Queue[1].Title)
	}
}

func TestQueueError500(t *testing.T) {
	s, _ := queueServer(t, func() ([]sched.Entry, error) {
		return nil, errors.New("boom")
	})
	rec := getWithToken(t, s.Handler(), "/v1/queue")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("code = %d, want 500 (body %s)", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); body != `{"error":"queue: boom"}` {
		t.Fatalf("body = %q, want %q", body, `{"error":"queue: boom"}`)
	}
}

func TestQueueRedactsReason(t *testing.T) {
	const secret = "queue-secret-value-42"
	entries := sampleEntries()
	entries[0].Reason = "priority 5 with " + secret + " in it; first in line; starts now"
	s, _ := queueServer(t, func() ([]sched.Entry, error) { return entries, nil }, secret)
	rec := getWithToken(t, s.Handler(), "/v1/queue")
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if strings.Contains(body, secret) {
		t.Fatalf("response contains the secret: %s", body)
	}
	if !strings.Contains(body, "[redacted]") {
		t.Fatalf("response does not carry the redaction placeholder: %s", body)
	}
}
