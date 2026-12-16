package agentjob

import (
	"strings"
	"testing"
	"time"
)

// TestRefresh covers B5's repeated re-plan: a finished job is re-triggered
// in place with new instructions, while an in-flight or missing job is
// refused.
func TestRefresh(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	spec := Spec{
		ID:           "j1",
		Title:        "re-plan",
		Instructions: "first instructions",
		Class:        ClassBackground,
		Priority:     100,
		CreatedAt:    time.Now().UTC(),
	}
	if added, err := s.Ingest(spec); err != nil || !added {
		t.Fatalf("ingest: added=%v err=%v", added, err)
	}

	// A fresh (ready) job is not finished: Refresh must refuse.
	if err := s.Refresh(spec); err == nil || !strings.Contains(err.Error(), "not finished") {
		t.Fatalf("refresh ready job: err=%v, want not-finished refusal", err)
	}

	// Same for a claimed job.
	if _, err := s.Claim("j1", "r1", "driver", 0); err != nil {
		t.Fatal(err)
	}
	if err := s.Refresh(spec); err == nil {
		t.Fatal("refresh claimed job: want not-finished refusal")
	}

	// A done job is re-triggered: new instructions, back to ready.
	j, err := s.Get("j1")
	if err != nil {
		t.Fatal(err)
	}
	j.State.Status = Done
	j.State.FinishedAt = time.Now().UTC().Format(time.RFC3339)
	if err := s.SetStatus("j1", j.State); err != nil {
		t.Fatal(err)
	}
	spec.Instructions = "second instructions"
	if err := s.Refresh(spec); err != nil {
		t.Fatalf("refresh done job: %v", err)
	}
	j, err = s.Get("j1")
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != Ready {
		t.Errorf("status = %q, want %q", j.Status, Ready)
	}
	if j.Instructions != "second instructions" {
		t.Errorf("instructions = %q, want the refreshed ones", j.Instructions)
	}

	// A missing job is an error, not a silent ingest.
	if err := s.Refresh(Spec{ID: "nope", CreatedAt: time.Now()}); err == nil {
		t.Fatal("refresh missing job: want error")
	}
}

// TestEdit covers editing the text of a queued (ready) job: the title and
// instructions are replaced field-by-field, non-ready jobs and a missing
// job are refused, and a no-op edit is an error.
func TestEdit(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	spec := Spec{
		ID:           "e1",
		Title:        "original title",
		Instructions: "original instructions",
		Class:        ClassBuild,
		Priority:     5,
		CreatedAt:    time.Now().UTC(),
	}
	if added, err := s.Ingest(spec); err != nil || !added {
		t.Fatalf("ingest: added=%v err=%v", added, err)
	}

	// Editing only the title leaves the instructions alone.
	if err := s.Edit("e1", "new title", ""); err != nil {
		t.Fatalf("edit title: %v", err)
	}
	j, err := s.Get("e1")
	if err != nil {
		t.Fatal(err)
	}
	if j.Title != "new title" {
		t.Errorf("title = %q, want new title", j.Title)
	}
	if j.Instructions != "original instructions" {
		t.Errorf("instructions = %q, want unchanged", j.Instructions)
	}

	// Editing only the instructions leaves the title and everything else
	// (class, priority, state) alone.
	if err := s.Edit("e1", "", "new instructions"); err != nil {
		t.Fatalf("edit instructions: %v", err)
	}
	j, err = s.Get("e1")
	if err != nil {
		t.Fatal(err)
	}
	if j.Title != "new title" {
		t.Errorf("title = %q, want unchanged", j.Title)
	}
	if j.Instructions != "new instructions" {
		t.Errorf("instructions = %q, want new instructions", j.Instructions)
	}
	if j.Class != ClassBuild || j.Priority != 5 || j.Status != Ready {
		t.Errorf("class/priority/status = %s/%d/%s, want build/5/%s", j.Class, j.Priority, j.Status, Ready)
	}

	// Nothing given: an error, no write.
	if err := s.Edit("e1", "", ""); err == nil {
		t.Fatal("empty edit: want error")
	}
	// A not-ready job is refused.
	if _, err := s.Claim("e1", "r1", "driver", 0); err != nil {
		t.Fatal(err)
	}
	if err := s.Edit("e1", "x", "y"); err == nil || !strings.Contains(err.Error(), "not ready") {
		t.Fatalf("edit claimed job: err=%v, want not-ready refusal", err)
	}
	// A missing job is an error.
	if err := s.Edit("nope", "x", "y"); err == nil {
		t.Fatal("edit missing job: want error")
	}
}

// TestIsLongLived covers M8.3c: the long-lived tag tells compaction
// which conversations to protect.
func TestIsLongLived(t *testing.T) {
	ll := Spec{Tags: []string{TagLongLived}}
	if !ll.IsLongLived() {
		t.Error("spec with the tag: want true")
	}
	plain := Spec{}
	if plain.IsLongLived() {
		t.Error("spec without the tag: want false")
	}
	mixed := Spec{Tags: []string{TagPhoto, TagLongLived, TagNightly}}
	if !mixed.IsLongLived() {
		t.Error("spec with the tag among other tags: want true")
	}
}

// TestIsReview covers L1.2: the review tag marks a review-loop child; the
// loop tells review children and fix children apart by tag.
func TestIsReview(t *testing.T) {
	rv := Spec{Tags: []string{TagReview}}
	if !rv.IsReview() {
		t.Error("spec with the tag: want true")
	}
	plain := Spec{}
	if plain.IsReview() {
		t.Error("spec without the tag: want false")
	}
	fix := Spec{Tags: []string{TagReviewFix}}
	if fix.IsReview() {
		t.Error("fix-tagged spec: want IsReview false")
	}
	mixed := Spec{Tags: []string{TagPhoto, TagReview, TagNightly}}
	if !mixed.IsReview() {
		t.Error("spec with the tag among other tags: want true")
	}
}

// TestIsReviewFix covers L1.2: the fix tag marks the fix child queued after
// a request_changes verdict.
func TestIsReviewFix(t *testing.T) {
	fx := Spec{Tags: []string{TagReviewFix}}
	if !fx.IsReviewFix() {
		t.Error("spec with the tag: want true")
	}
	plain := Spec{}
	if plain.IsReviewFix() {
		t.Error("spec without the tag: want false")
	}
	rv := Spec{Tags: []string{TagReview}}
	if rv.IsReviewFix() {
		t.Error("review-tagged spec: want IsReviewFix false")
	}
	mixed := Spec{Tags: []string{TagNightly, TagReviewFix}}
	if !mixed.IsReviewFix() {
		t.Error("spec with the tag among other tags: want true")
	}
}

// TestSetRouting covers M9.4e: the router's decision persists on the spec -
// both fields at once, and a single empty argument leaving the other
// untouched.
func TestSetRouting(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	spec := Spec{
		ID:           "r1",
		Title:        "route me",
		Instructions: "classify me",
		CreatedAt:    time.Now().UTC(),
	}
	if added, err := s.Ingest(spec); err != nil || !added {
		t.Fatalf("ingest: added=%v err=%v", added, err)
	}

	// Both fields set.
	if err := s.SetRouting("r1", "image.generate", "qwen3-8b"); err != nil {
		t.Fatalf("set routing: %v", err)
	}
	j, err := s.Get("r1")
	if err != nil {
		t.Fatal(err)
	}
	if j.Capability != "image.generate" || j.WantModel != "qwen3-8b" {
		t.Errorf("capability/want_model = %q/%q, want image.generate/qwen3-8b", j.Capability, j.WantModel)
	}

	// An empty capability argument leaves the other field to be replaced on
	// its own and the capability untouched.
	if err := s.SetRouting("r1", "", "qwen4-35b"); err != nil {
		t.Fatalf("set routing (empty capability): %v", err)
	}
	j, err = s.Get("r1")
	if err != nil {
		t.Fatal(err)
	}
	if j.Capability != "image.generate" {
		t.Errorf("capability = %q, want unchanged image.generate", j.Capability)
	}
	if j.WantModel != "qwen4-35b" {
		t.Errorf("want_model = %q, want qwen4-35b", j.WantModel)
	}

	// An empty want_model argument leaves the capability untouched.
	if err := s.SetRouting("r1", "echo", ""); err != nil {
		t.Fatalf("set routing (empty want_model): %v", err)
	}
	j, err = s.Get("r1")
	if err != nil {
		t.Fatal(err)
	}
	if j.Capability != "echo" {
		t.Errorf("capability = %q, want echo", j.Capability)
	}
	if j.WantModel != "qwen4-35b" {
		t.Errorf("want_model = %q, want unchanged qwen4-35b", j.WantModel)
	}

	// A missing job is an error, not a silent write.
	if err := s.SetRouting("nope", "echo", "m"); err == nil {
		t.Fatal("set routing missing job: want error")
	}
}
