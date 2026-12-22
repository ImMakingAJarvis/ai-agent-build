package dashboard

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// ingestWorkerJob adds a ready agent job with an explicit spec driver — the
// field ingestAgentJob leaves unset (so it defaults to local).
func ingestWorkerJob(t *testing.T, id, class string, priority int, driver string) {
	t.Helper()
	st, err := agentjob.Open(agentjob.DataDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Ingest(agentjob.Spec{ID: id, Title: "T-" + id, Class: class, Priority: priority, Driver: driver}); err != nil {
		t.Fatal(err)
	}
}

// setAgentRun marks a job claimed/running on a given driver with a start time,
// as agent-run's claim does (SetStatus with RanWith + StartedAt).
func setAgentRun(t *testing.T, id, status, ranWith, startedAt string) {
	t.Helper()
	st, err := agentjob.Open(agentjob.DataDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetStatus(id, agentjob.State{Status: status, RanWith: ranWith, StartedAt: startedAt}); err != nil {
		t.Fatal(err)
	}
}

func getWorkers(t *testing.T, s *Server) workersResponse {
	t.Helper()
	w := httptest.NewRecorder()
	s.handleWorkers(w, httptest.NewRequest("GET", "/api/workers", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/workers: %d %s", w.Code, w.Body.String())
	}
	var r workersResponse
	if err := json.Unmarshal(w.Body.Bytes(), &r); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return r
}

// workerBy returns the state for one driver (nil if absent).
func workerBy(r workersResponse, driver string) *workerState {
	for i := range r.Workers {
		if r.Workers[i].Driver == driver {
			return &r.Workers[i]
		}
	}
	return nil
}

// TestWorkersGrouping covers the core: live jobs are grouped by the driver
// that runs them (RanWhile for claimed/running, spec driver otherwise), the
// four model workers always show even when idle, sonnet/opus are tagged to
// the cloud lane, held (parked/paused) jobs are counted, and finished jobs
// (done/failed/skipped) are excluded.
func TestWorkersGrouping(t *testing.T) {
	s := newTestServer(t)

	// local: one running, four ready (in run order lq1..lq4), one held.
	ingestWorkerJob(t, "lr", agentjob.ClassBuild, 50, "local")
	setAgentRun(t, "lr", agentjob.Claimed, "local", "2026-12-07T03:00:00Z")
	ingestWorkerJob(t, "lq1", agentjob.ClassBuild, 40, "local")
	ingestWorkerJob(t, "lq2", agentjob.ClassBuild, 30, "local")
	ingestWorkerJob(t, "lq3", agentjob.ClassBuild, 20, "local")
	ingestWorkerJob(t, "lq4", agentjob.ClassBuild, 10, "local")
	ingestWorkerJob(t, "lh", agentjob.ClassBuild, 1, "local")
	setAgentStatus(t, "lh", agentjob.Parked)

	// igpu: one running, one yielded and waiting.
	ingestWorkerJob(t, "ir", agentjob.ClassBuild, 5, "igpu")
	setAgentRun(t, "ir", agentjob.Running, "igpu", "2026-12-07T03:01:00Z")
	ingestWorkerJob(t, "iw", agentjob.ClassFix, 9, "igpu")
	setAgentStatus(t, "iw", agentjob.Waiting)

	// sonnet (cloud): one running, one queued.
	ingestWorkerJob(t, "sr", agentjob.ClassFix, 8, "sonnet")
	setAgentRun(t, "sr", agentjob.Running, "sonnet", "2026-12-07T03:02:00Z")
	ingestWorkerJob(t, "sq", agentjob.ClassFix, 7, "sonnet")

	// opus (cloud): one waiting, two queued.
	ingestWorkerJob(t, "ow", agentjob.ClassBackground, 12, "opus")
	setAgentStatus(t, "ow", agentjob.Waiting)
	ingestWorkerJob(t, "oq2", agentjob.ClassBackground, 11, "opus")
	ingestWorkerJob(t, "oq1", agentjob.ClassBackground, 10, "opus")

	// superagent (an extra driver, not one of the four always-shown): one queued.
	ingestWorkerJob(t, "ag", agentjob.ClassFix, 6, "superagent")

	// Finished jobs are out of scope.
	ingestWorkerJob(t, "done1", agentjob.ClassBuild, 99, "sonnet")
	setAgentStatus(t, "done1", agentjob.Done)
	ingestWorkerJob(t, "fail1", agentjob.ClassBuild, 98, "opus")
	setAgentStatus(t, "fail1", agentjob.Failed)

	r := getWorkers(t, s)

	// The four model workers always show, in order, then the extra driver.
	if len(r.Workers) != 5 {
		t.Fatalf("workers = %d, want 5 (local igpu sonnet opus superagent): %+v", len(r.Workers), r.Workers)
	}
	if got := []string{r.Workers[0].Driver, r.Workers[1].Driver, r.Workers[2].Driver, r.Workers[3].Driver, r.Workers[4].Driver}; strings.Join(got, ",") != "local,igpu,sonnet,opus,superagent" {
		t.Fatalf("worker order = %v, want local,igpu,sonnet,opus,superagent", got)
	}

	// Lanes: sonnet and opus are cloud; the rest local.
	if r.Workers[0].Lane != "local" || r.Workers[1].Lane != "local" ||
		r.Workers[2].Lane != "cloud" || r.Workers[3].Lane != "cloud" || r.Workers[4].Lane != "local" {
		t.Fatalf("lanes = %q,%q,%q,%q,%q, want local,local,cloud,cloud,local",
			r.Workers[0].Lane, r.Workers[1].Lane, r.Workers[2].Lane, r.Workers[3].Lane, r.Workers[4].Lane)
	}

	// local: running lr, queue lq1..lq4 (run order), held 1.
	loc := workerBy(r, "local")
	if loc == nil {
		t.Fatal("local worker missing")
	}
	if len(loc.Running) != 1 || loc.Running[0].ID != "lr" {
		t.Fatalf("local running = %+v, want [lr]", loc.Running)
	}
	// RFC3339, not a server-formatted UTC string: the panel's [data-ts] span
	// is localised in the browser (qLocaliseTimes), which needs the offset.
	if loc.Running[0].StartedAt != "2026-12-07T03:00:00Z" {
		t.Errorf("local running started_at = %q, want 2026-12-07T03:00:00Z", loc.Running[0].StartedAt)
	}
	if got := ids(loc.Queue); strings.Join(got, ",") != "lq1,lq2,lq3,lq4" {
		t.Fatalf("local queue = %v, want [lq1 lq2 lq3 lq4]", got)
	}
	if loc.QueueExtra != 1 {
		t.Errorf("local queue_extra = %d, want 1 (4 queued, 3 shown)", loc.QueueExtra)
	}
	if loc.Held != 1 {
		t.Errorf("local held = %d, want 1 (parked)", loc.Held)
	}

	// igpu: running ir, waiting iw.
	ig := workerBy(r, "igpu")
	if ig == nil {
		t.Fatal("igpu worker missing")
	}
	if len(ig.Running) != 1 || ig.Running[0].ID != "ir" {
		t.Fatalf("igpu running = %+v, want [ir]", ig.Running)
	}
	if got := ids(ig.Waiting); strings.Join(got, ",") != "iw" {
		t.Fatalf("igpu waiting = %v, want [iw]", got)
	}

	// sonnet (cloud): running sr, queued sq.
	sn := workerBy(r, "sonnet")
	if sn == nil {
		t.Fatal("sonnet worker missing")
	}
	if len(sn.Running) != 1 || sn.Running[0].ID != "sr" {
		t.Fatalf("sonnet running = %+v, want [sr]", sn.Running)
	}
	if got := ids(sn.Queue); strings.Join(got, ",") != "sq" {
		t.Fatalf("sonnet queue = %v, want [sq]", got)
	}

	// opus (cloud): waiting ow, queued oq2 then oq1 (priority order).
	op := workerBy(r, "opus")
	if op == nil {
		t.Fatal("opus worker missing")
	}
	if got := ids(op.Waiting); strings.Join(got, ",") != "ow" {
		t.Fatalf("opus waiting = %v, want [ow]", got)
	}
	if got := ids(op.Queue); strings.Join(got, ",") != "oq2,oq1" {
		t.Fatalf("opus queue = %v, want [oq2 oq1]", got)
	}

	// superagent (extra): queued ag.
	ag := workerBy(r, "superagent")
	if ag == nil {
		t.Fatal("superagent worker missing")
	}
	if got := ids(ag.Queue); strings.Join(got, ",") != "ag" {
		t.Fatalf("superagent queue = %v, want [ag]", got)
	}

	// No finished job leaked into any worker.
	for _, w := range r.Workers {
		for _, j := range append(append(w.Running, w.Waiting...), w.Queue...) {
			if j.ID == "done1" || j.ID == "fail1" {
				t.Fatalf("finished job %s shown under %s", j.ID, w.Driver)
			}
		}
	}
}

// TestWorkersIdleAlwaysShown covers that the four model workers appear even
// with zero live work, so the owner always sees the sonnet/opus (cloud)
// workers and their empty queues.
func TestWorkersIdleAlwaysShown(t *testing.T) {
	s := newTestServer(t)
	// Only a finished job exists: no live work at all.
	ingestWorkerJob(t, "d1", agentjob.ClassBuild, 1, "sonnet")
	setAgentStatus(t, "d1", agentjob.Done)

	r := getWorkers(t, s)
	if len(r.Workers) != 4 {
		t.Fatalf("workers = %d, want 4 (the always-shown model workers): %+v", len(r.Workers), r.Workers)
	}
	for _, w := range r.Workers {
		if len(w.Running) != 0 || len(w.Waiting) != 0 || len(w.Queue) != 0 || w.Held != 0 || w.QueueExtra != 0 {
			t.Errorf("worker %s not idle: %+v", w.Driver, w)
		}
	}
}

// TestWorkersEffectiveDriver covers the attribution rule: a claimed/running
// job is attributed to the driver it is actually running on (RanWith), which
// may differ from its spec driver; a ready job is attributed to its spec
// driver, defaulting to local when unset.
func TestWorkersEffectiveDriver(t *testing.T) {
	s := newTestServer(t)

	// A job specced for local but running as the photo code executor (RanWith
	// "photo") must show under the "photo" worker, not local.
	ingestWorkerJob(t, "photo1", agentjob.ClassBuild, 9, "local")
	setAgentRun(t, "photo1", agentjob.Running, "photo", "2026-12-07T03:00:00Z")

	// A job with no spec driver and ready status defaults to local.
	ingestWorkerJob(t, "undr", agentjob.ClassBuild, 5, "")

	// A running job whose spec driver and RanWith agree (sonnet).
	ingestWorkerJob(t, "sn1", agentjob.ClassBuild, 4, "sonnet")
	setAgentRun(t, "sn1", agentjob.Running, "sonnet", "2026-12-07T03:00:00Z")

	r := getWorkers(t, s)

	// photo1 is a live job under the "photo" driver — an extra (not one of
	// the four), so it is appended after the always-shown workers.
	photo := workerBy(r, "photo")
	if photo == nil || len(photo.Running) != 1 || photo.Running[0].ID != "photo1" {
		t.Fatalf("photo worker = %+v, want photo1 running", photo)
	}
	// undr defaults to local.
	loc := workerBy(r, "local")
	if loc == nil {
		t.Fatal("local worker missing")
	}
	if got := ids(loc.Queue); strings.Join(got, ",") != "undr" {
		t.Fatalf("local queue = %v, want [undr] (no spec driver defaults to local)", got)
	}
	// sn1 stays under sonnet (RanWith == spec driver).
	sn := workerBy(r, "sonnet")
	if sn == nil || len(sn.Running) != 1 || sn.Running[0].ID != "sn1" {
		t.Fatalf("sonnet worker = %+v, want sn1 running", sn)
	}
}

// TestWorkersRoutesEndToEnd drives the real ServeMux to confirm both the JSON
// and HTML fragment routes are registered and wired.
func TestWorkersRoutesEndToEnd(t *testing.T) {
	s := newTestServer(t)
	ingestWorkerJob(t, "sn1", agentjob.ClassBuild, 9, "sonnet")
	setAgentRun(t, "sn1", agentjob.Running, "sonnet", "2026-12-07T03:00:00Z")
	ingestWorkerJob(t, "op1", agentjob.ClassBuild, 5, "opus")
	h := s.routes()

	// GET /api/workers returns the JSON body.
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/api/workers", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/workers: %d %s", w.Code, w.Body.String())
	}
	var r workersResponse
	if err := json.Unmarshal(w.Body.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if sn := workerBy(r, "sonnet"); sn == nil || len(sn.Running) != 1 {
		t.Fatalf("sonnet not running sn1: %+v", r.Workers)
	}

	// GET /html/workers renders the fragment with the driver and the running
	// job title (linked).
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/html/workers", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /html/workers: %d %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	for _, want := range []string{"sonnet", "cloud", "T-sn1", `href="/jobs/sn1"`} {
		if !strings.Contains(body, want) {
			t.Errorf("html/workers missing %q", want)
		}
	}

	// The static shell carries the workers section div (so htmx loads it).
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `id="workers-section"`) {
		t.Fatalf("GET /: workers-section div missing (status %d)", w.Code)
	}
}

// ids returns the job ids of a slice of workerJob, in order.
func ids(js []workerJob) []string {
	out := make([]string, len(js))
	for i, j := range js {
		out[i] = j.ID
	}
	return out
}

// TestWorkersUntitledJobIsVisible covers a job the store holds with no
// title (a spawn_task child carries only its brief): the Workers panel must
// still render a visible, identifiable link for it, not an empty anchor.
func TestWorkersUntitledJobIsVisible(t *testing.T) {
	s := newTestServer(t)
	st, err := agentjob.Open(agentjob.DataDir())
	if err != nil {
		t.Fatal(err)
	}
	const id = "loopctl-1797064545-1-c1"
	if _, err := st.Ingest(agentjob.Spec{ID: id, Class: agentjob.ClassBackground, Driver: "local"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetStatus(id, agentjob.State{Status: agentjob.Running, RanWith: "loop", StartedAt: "2026-12-13T00:49:41Z"}); err != nil {
		t.Fatal(err)
	}
	h := s.routes()

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/api/workers", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/workers: %d %s", w.Code, w.Body.String())
	}
	lp := workerBy(getWorkers(t, s), "loop")
	if lp == nil || len(lp.Running) != 1 {
		t.Fatalf("loop worker is not running the untitled job: %+v", s)
	}
	if lp.Running[0].Title != id {
		t.Errorf("title = %q, want the job id %q", lp.Running[0].Title, id)
	}

	// The rendered fragment carries the id as the link text, so the entry is
	// visible where an empty title used to leave an invisible anchor.
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/html/workers", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /html/workers: %d %s", w.Code, w.Body.String())
	}
	if want := `title="` + id + `">` + id + "</a>"; !strings.Contains(w.Body.String(), want) {
		t.Errorf("html/workers missing a visible link for the untitled job; want %q in:\n%s", want, w.Body.String())
	}
}

// TestWorkersCloudOffBadge pins the Workers panel's off badge: while the
// owner's no-cloud flag ($JARVIS_CONF/no-cloud) is set, every paid cloud
// driver row — even an idle one — is marked CloudOff in the API and
// badged in the rendered fragment, because agent-cloud idles on the flag
// and the jobs queued here wait for it. Local drivers are never marked,
// and clearing the flag clears the marks.
func TestWorkersCloudOffBadge(t *testing.T) {
	s := newTestServer(t)
	conf := t.TempDir()
	t.Setenv("JARVIS_CONF", conf)
	flag := filepath.Join(conf, "no-cloud")

	ingestWorkerJob(t, "wco-q", agentjob.ClassBuild, 5, "opus")
	h := s.routes()

	// No flag: nobody is marked.
	for _, w := range getWorkers(t, s).Workers {
		if w.CloudOff {
			t.Errorf("%s worker marked CloudOff without the flag", w.Driver)
		}
	}

	if err := os.WriteFile(flag, []byte("paid drivers off\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := getWorkers(t, s)
	for _, driver := range []string{"sonnet", "opus"} {
		w := workerBy(r, driver)
		if w == nil || !w.CloudOff {
			t.Errorf("%s worker missing or not marked CloudOff: %+v", driver, w)
		}
	}
	for _, driver := range []string{"local", "igpu"} {
		if w := workerBy(r, driver); w != nil && w.CloudOff {
			t.Errorf("%s worker marked CloudOff", driver)
		}
	}

	// The rendered fragment badges the two cloud rows (sonnet, opus) and
	// nothing else; the CSS lives in index.html, not in this fragment.
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/html/workers", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /html/workers: %d %s", w.Code, w.Body.String())
	}
	if n := strings.Count(w.Body.String(), "worker-off"); n != 2 {
		t.Errorf("fragment has %d off badges, want 2 (sonnet, opus):\n%s", n, w.Body.String())
	}

	if err := os.Remove(flag); err != nil {
		t.Fatal(err)
	}
	for _, wk := range getWorkers(t, s).Workers {
		if wk.CloudOff {
			t.Errorf("%s worker still marked after the flag cleared", wk.Driver)
		}
	}
}
