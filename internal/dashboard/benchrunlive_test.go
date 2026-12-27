package dashboard

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

func TestBenchLive(t *testing.T) {
	data := benchData(t)
	run := filepath.Join(data, "runs", "00009-nano")
	if err := os.MkdirAll(run, 0o755); err != nil {
		t.Fatal(err)
	}
	s := newTestServer(t)
	get := func(query string, viewer *users.User) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/benchruns/live"+query, nil)
		if viewer != nil {
			req = req.WithContext(context.WithValue(req.Context(), ctxUserKey{}, *viewer))
		}
		rec := httptest.NewRecorder()
		s.routes().ServeHTTP(rec, req)
		return rec
	}
	queue := filepath.Join(data, "queue.json")
	benchWriteJSON(t, queue, `{"runs":[{"id":10,"recipe":"b","status":"queued"},{"id":9,"recipe":"nano","status":"running"}]}`)
	if rec := get("", nil); rec.Code != http.StatusNoContent {
		t.Errorf("no live.json yet: code=%d, want 204", rec.Code)
	}
	benchWriteJSON(t, filepath.Join(run, "live.json"),
		`{"label":"Coding exercise 01","state":"answering","prompt":"Write it","reply":"def f","updated":1797934428.6561234}`)
	rec := get("", nil)
	var got benchLive
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("code=%d: %v", rec.Code, err)
	}
	if got.Run != 9 || got.Recipe != "nano" || got.Prompt != "Write it" || got.Reply != "def f" || got.Now == 0 {
		t.Errorf("live = %+v", got)
	}
	if rec := get("?since=1797934428.6561234", nil); rec.Code != http.StatusNoContent {
		t.Errorf("unchanged: code=%d, want 204", rec.Code)
	}
	if rec := get("?since=1", nil); rec.Code != http.StatusOK {
		t.Errorf("changed: code=%d, want 200", rec.Code)
	}
	if rec := get("", &users.User{ID: "partner", Role: users.RoleMember}); rec.Code != http.StatusForbidden {
		t.Errorf("member: code=%d, want 403", rec.Code)
	}
	benchWriteJSON(t, queue, `{"runs":[{"id":9,"recipe":"nano","status":"done"}]}`)
	if rec := get("", nil); rec.Code != http.StatusNoContent {
		t.Errorf("run over: code=%d, want 204", rec.Code)
	}
}
