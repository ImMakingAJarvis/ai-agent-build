package brainlease

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// leaseCapture holds the body of the POST /lease a fake resourced saw.
type leaseCapture struct {
	mu   sync.Mutex
	body map[string]any
}

func (c *leaseCapture) snapshot() map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.body
}

// fakeResourced starts a stand-in for resourced that records the body of
// the one POST /lease it gets and grants a build slot.
func fakeResourced(t *testing.T) (*httptest.Server, *leaseCapture) {
	t.Helper()
	cap := &leaseCapture{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/lease" {
			t.Errorf("fake resourced: got %s %s, want POST /lease", r.Method, r.URL.Path)
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
		}
		got := map[string]any{}
		if err := json.Unmarshal(body, &got); err != nil {
			t.Errorf("decode body %q: %v", body, err)
		}
		cap.mu.Lock()
		cap.body = got
		cap.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"status":"granted","lease":{"id":"L1","device":"brain-slot","slot":0}}`)
	}))
	t.Cleanup(srv.Close)
	return srv, cap
}

// TestJobLeaseKind is card holder-job-client: the dispatcher's lease
// request identifies itself as a job and points back at the job's log,
// and sends no link when it does not know the job's id. Everything else
// about the body — endpoint, holder, capability, device, slot count — is
// unchanged.
func TestJobLeaseKind(t *testing.T) {
	const jobID = "chat-1797412083-abc"

	t.Run("with a job id", func(t *testing.T) {
		srv, cap := fakeResourced(t)
		c := &Client{URL: srv.URL}
		res := c.Acquire(context.Background(), "job:"+jobID, "agent-round", jobID)
		if !res.Granted {
			t.Fatalf("Acquire: not granted: %+v", res)
		}
		got := cap.snapshot()
		if kind, _ := got["kind"].(string); kind != "job" {
			t.Errorf("kind = %v, want \"job\"", got["kind"])
		}
		if link, _ := got["link"].(string); link != "/jobs/"+jobID+"/log" {
			t.Errorf("link = %v, want /jobs/%s/log", got["link"], jobID)
		}
		// The rest of the payload is what it always was.
		for key, want := range map[string]any{
			"holder":     "job:" + jobID,
			"capability": "agent-round",
			"device":     "brain-slot",
			"slots":      float64(1),
		} {
			if got[key] != want {
				t.Errorf("%s = %v, want %v", key, got[key], want)
			}
		}
	})

	t.Run("without a job id", func(t *testing.T) {
		srv, cap := fakeResourced(t)
		c := &Client{URL: srv.URL}
		if res := c.Acquire(context.Background(), "probe", "agent-round", ""); !res.Granted {
			t.Fatalf("Acquire: not granted: %+v", res)
		}
		got := cap.snapshot()
		if kind, _ := got["kind"].(string); kind != "job" {
			t.Errorf("kind = %v, want \"job\" even with no job id", got["kind"])
		}
		if _, ok := got["link"]; ok {
			t.Errorf("link = %v, want the key absent when no job id is known", got["link"])
		}
	})

	if link := JobLink(""); link != "" {
		t.Errorf("JobLink(\"\") = %q, want an empty link (omitempty drops it)", link)
	}
}