package reviewround

import (
	"bytes"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/ghreview"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewverdict"
)

func TestRoundDir(t *testing.T) {
	share := t.TempDir()
	wantDir := filepath.Join(share, "review", "pr-9", "round-2")
	if got := Dir(share, 9, 2); got != wantDir {
		t.Fatalf("Dir = %q, want %q", got, wantDir)
	}

	dir := filepath.Join(share, "request")
	wantRequest := Request{
		PR:        9,
		Round:     2,
		MaxRounds: 3,
		HeadSHA:   "head-sha",
		BaseSHA:   "base-sha",
		Title:     "review the round",
		Body:      "PR body",
		CI:        "success",
		Files:     []string{"internal/x/y.go", "internal/z/w.go"},
		Earlier:   []int{1},
	}
	if err := WriteRequest(dir, wantRequest); err != nil {
		t.Fatalf("WriteRequest: %v", err)
	}
	gotRequest, err := ReadRequest(dir)
	if err != nil {
		t.Fatalf("ReadRequest: %v", err)
	}
	if !reflect.DeepEqual(gotRequest, wantRequest) {
		t.Errorf("request = %+v, want %+v", gotRequest, wantRequest)
	}

	verdictDir := filepath.Join(share, "verdict")
	wantVerdict := reviewverdict.Verdict{
		Verdict: reviewverdict.ChangesRequested,
		Summary: "Please fix the blocker.",
		Comments: []ghreview.Comment{{
			Path:     "internal/x/y.go",
			Line:     42,
			Body:     "this is wrong",
			Severity: reviewverdict.SeverityBlocker,
		}},
	}
	if err := WriteVerdict(verdictDir, wantVerdict); err != nil {
		t.Fatalf("WriteVerdict: %v", err)
	}
	gotVerdict, err := ReadVerdict(verdictDir)
	if err != nil {
		t.Fatalf("ReadVerdict: %v", err)
	}
	if len(gotVerdict.Comments) != 1 {
		t.Fatalf("verdict comments = %d, want 1", len(gotVerdict.Comments))
	}
	comment := gotVerdict.Comments[0]
	if comment.ID != "F1" || comment.Severity != reviewverdict.SeverityBlocker {
		t.Errorf("comment ID/severity = %q/%q, want F1/blocker", comment.ID, comment.Severity)
	}

	proposalDir := filepath.Join(share, "proposal")
	patch := []byte("diff --git a/internal/x/y.go b/internal/x/y.go\n")
	if err := WriteProposal(proposalDir, patch); err != nil {
		t.Fatalf("WriteProposal: %v", err)
	}
	gotPatch, err := ReadProposal(proposalDir)
	if err != nil {
		t.Fatalf("ReadProposal: %v", err)
	}
	if !bytes.Equal(gotPatch, patch) {
		t.Errorf("proposal = %q, want %q", gotPatch, patch)
	}

	freshDir := filepath.Join(t.TempDir(), "fresh")
	gotPatch, err = ReadProposal(freshDir)
	if err != nil {
		t.Fatalf("ReadProposal on fresh directory: %v", err)
	}
	if gotPatch != nil {
		t.Errorf("ReadProposal on fresh directory = %q, want nil", gotPatch)
	}
}
