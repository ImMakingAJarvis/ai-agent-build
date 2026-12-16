package dashboard

// Round notes and the transcript sidecar link on the job page
// (plan-jobs-db-part2: runner-job-notes, runner-transcript-ref). The two
// cases the card names: a job with notes and a transcript_ref renders
// both (notes above the link), a job with neither renders no notes and no
// link at all.

import (
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	jobrunner "github.com/ImMakingAJarvis/ai-agent-build/internal/runner"
)

// stubTranscripts is a transcriptLooker over a map: an id the map does not
// hold answers "" — the NULL column case.
type stubTranscripts map[string]string

func (s stubTranscripts) TranscriptRef(_ context.Context, jobID string) (string, error) {
	return s[jobID], nil
}

// failingTranscripts is a looker that always errors: the page must render
// without the link, never fail.
type failingTranscripts struct{}

func (failingTranscripts) TranscriptRef(context.Context, string) (string, error) {
	return "", fmt.Errorf("pg down")
}

func newJobPageServer(t *testing.T, refs transcriptLooker) (*Server, *agentjob.Store, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := agentjob.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	tmpl, err := template.New("").Funcs(jobLogFuncs()).ParseFS(templatesFS, "templates/*.html")
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{historyPath: filepath.Join(dir, "jobs.jsonl"), tmpl: tmpl, transcriptRefs: refs}
	return s, st, dir
}

func getJobPageBody(t *testing.T, s *Server, id string) (int, string) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /jobs/{id}", s.handleJobLog)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/jobs/"+id, nil))
	return rec.Code, rec.Body.String()
}

func TestJobPageNotesAndTranscriptLink(t *testing.T) {
	const path = "/var/lib/jarvis/transcripts/jn-1-2.jsonl.zst"
	s, st, _ := newJobPageServer(t, stubTranscripts{"jn-1": path})
	if _, err := st.Ingest(agentjob.Spec{ID: "jn-1", Title: "Notes job"}); err != nil {
		t.Fatal(err)
	}
	notes := "# decisions\n- stacked on the t16 branch\n- gotcha: none\n"
	if err := st.WriteFile("jn-1", jobrunner.JobNotesFileName, []byte(notes)); err != nil {
		t.Fatal(err)
	}

	code, body := getJobPageBody(t, s, "jn-1")
	if code != http.StatusOK {
		t.Fatalf("code %d", code)
	}
	for _, w := range []string{"Round notes", "stacked on the t16 branch", path} {
		if !strings.Contains(body, w) {
			t.Errorf("page lacks %q", w)
		}
	}
	// The notes block sits above the transcript block.
	n, tr := strings.Index(body, "Round notes"), strings.Index(body, path)
	if n < 0 || tr < 0 || n > tr {
		t.Errorf("notes (%d) must render above the transcript link (%d)", n, tr)
	}
	// Short notes render directly, not in a collapsible block.
	if strings.Contains(body, "<details>") {
		t.Error("short notes must not be wrapped in <details>")
	}
	// The path is copyable: the block carries the path element and the copy
	// button, and the contents are never linked or served.
	if !strings.Contains(body, `id="transcript-path"`) || !strings.Contains(body, "copyTranscriptRef()") {
		t.Error("transcript block lacks the copyable path or its button")
	}
	if strings.Contains(body, path+"?") || strings.Contains(body, "href=\""+path) {
		t.Error("transcript path must not be a link to its contents")
	}
}

func TestJobPageNoNotesNoTranscript(t *testing.T) {
	s, st, _ := newJobPageServer(t, stubTranscripts{})
	if _, err := st.Ingest(agentjob.Spec{ID: "jn-2", Title: "Silent job"}); err != nil {
		t.Fatal(err)
	}
	// A dead database must also render nothing, never fail the page.
	code, body := getJobPageBody(t, s, "jn-2")
	if code != http.StatusOK {
		t.Fatalf("code %d", code)
	}
	for _, w := range []string{"Round notes", "Transcript sidecar", `id="transcript-path"`} {
		if strings.Contains(body, w) {
			t.Errorf("page must not contain %q", w)
		}
	}

	// Same with a failing looker: no link, page still 200.
	s2, st2, _ := newJobPageServer(t, failingTranscripts{})
	if _, err := st2.Ingest(agentjob.Spec{ID: "jn-3", Title: "Broken pg"}); err != nil {
		t.Fatal(err)
	}
	if code, body := getJobPageBody(t, s2, "jn-3"); code != http.StatusOK ||
		strings.Contains(body, "Transcript sidecar") {
		t.Fatalf("failing lookup: code %d, transcript block present=%v", code,
			strings.Contains(body, "Transcript sidecar"))
	}
}

func TestJobPageLongNotesCollapsible(t *testing.T) {
	s, st, _ := newJobPageServer(t, nil)
	if _, err := st.Ingest(agentjob.Spec{ID: "jn-4", Title: "Chatty job"}); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for i := 1; i <= 45; i++ {
		fmt.Fprintf(&b, "note line %d\n", i)
	}
	if err := st.WriteFile("jn-4", jobrunner.JobNotesFileName, []byte(b.String())); err != nil {
		t.Fatal(err)
	}
	code, body := getJobPageBody(t, s, "jn-4")
	if code != http.StatusOK {
		t.Fatalf("code %d", code)
	}
	if !strings.Contains(body, "<details>") || !strings.Contains(body, "45 lines") {
		t.Fatalf("long notes must render in a collapsible block: %s", tail(body))
	}
	// Rendered as-is: the last line is present, the view truncated nothing.
	if !strings.Contains(body, "note line 45") || strings.Contains(body, jobrunner.TruncatedMarker) {
		t.Error("long notes must render in full, without a second truncation")
	}
}

func TestJobPageNotesFallbackResultText(t *testing.T) {
	s, _, dir := newJobPageServer(t, nil)
	// A history record with a summary and no job directory: the notes block
	// falls back to the (capped) result text.
	long := make([]string, 0, 260)
	for i := 1; i <= 250; i++ {
		long = append(long, fmt.Sprintf("result line %d", i))
	}
	rec := JobRecord{ID: "jn-5", Type: "background", Title: "Capped", Status: "completed",
		Summary: strings.Join(long, "\n")}
	b, _ := json.Marshal(rec)
	if err := os.WriteFile(filepath.Join(dir, "jobs.jsonl"), append(b, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	short := JobRecord{ID: "jn-6", Type: "background", Title: "Short", Status: "completed",
		Summary: "final answer from the round"}
	b2, _ := json.Marshal(short)
	f, err := os.OpenFile(filepath.Join(dir, "jobs.jsonl"), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(append(b2, '\n')); err != nil {
		t.Fatal(err)
	}
	f.Close()

	code, body := getJobPageBody(t, s, "jn-5")
	if code != http.StatusOK {
		t.Fatalf("code %d", code)
	}
	if !strings.Contains(body, "Round notes") ||
		!strings.Contains(body, "the round wrote no notes") {
		t.Fatalf("fallback notes block missing: %s", tail(body))
	}
	if !strings.Contains(body, jobrunner.TruncatedMarker) || !strings.Contains(body, "result line 200") {
		t.Error("fallback must be capped at the runner's 200 lines with the marker")
	}
	if strings.Contains(body, "result line 201") {
		t.Error("fallback leaked past the cap")
	}

	code, body = getJobPageBody(t, s, "jn-6")
	if code != http.StatusOK || !strings.Contains(body, "final answer from the round") {
		t.Fatalf("short fallback: code %d body %s", code, tail(body))
	}
	if strings.Contains(body, "<details>") {
		t.Error("short fallback must not be collapsible")
	}
}

func TestLoadJobNotes(t *testing.T) {
	_, st, _ := newJobPageServer(t, nil)
	if _, err := st.Ingest(agentjob.Spec{ID: "jn-7", Title: "Unit"}); err != nil {
		t.Fatal(err)
	}
	// Stored notes win over the summary.
	if err := st.WriteFile("jn-7", jobrunner.JobNotesFileName, []byte("stored note\n")); err != nil {
		t.Fatal(err)
	}
	got := loadJobNotes(st, "jn-7", "some summary")
	if got.Text != "stored note" || got.Fallback || got.Long {
		t.Errorf("stored notes: %+v", got)
	}
	// No notes file, no summary: nothing renders.
	if _, err := st.Ingest(agentjob.Spec{ID: "jn-8", Title: "Empty"}); err != nil {
		t.Fatal(err)
	}
	if got := loadJobNotes(st, "jn-8", "   "); got != (noteLoad{}) {
		t.Errorf("empty: %+v", got)
	}
	// An empty notes file falls through to the summary.
	if err := st.WriteFile("jn-8", jobrunner.JobNotesFileName, []byte("\n")); err != nil {
		t.Fatal(err)
	}
	got = loadJobNotes(st, "jn-8", "final answer")
	if got.Text != "final answer" || !got.Fallback {
		t.Errorf("empty-file fallback: %+v", got)
	}
}

func tail(s string) string {
	if len(s) > 400 {
		return s[len(s)-400:]
	}
	return s
}
