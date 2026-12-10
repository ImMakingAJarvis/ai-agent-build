package fixmem

import (
	"strings"
	"testing"
	"time"
)

// TestNormalize (card l2-3-match): case is folded, every whitespace run
// collapses to one space (and the ends are trimmed), and a string over 200
// runes is clipped.
func TestNormalize(t *testing.T) {
	if got := Normalize("Timeout   ERROR"); got != "timeout error" {
		t.Errorf("case folding: got %q", got)
	}
	if got := Normalize("  a\t\tb\n  c  "); got != "a b c" {
		t.Errorf("whitespace runs: got %q", got)
	}
	long := strings.Repeat("é", 250) // multi-byte: 200 runes, not bytes
	got := Normalize(long)
	if len([]rune(got)) != maxSymptomRunes {
		t.Errorf("clip: got %d runes, want %d", len([]rune(got)), maxSymptomRunes)
	}
	if got != strings.Repeat("é", maxSymptomRunes) {
		t.Errorf("clip: wrong content")
	}
}

// TestTokensStopwords (card l2-3-match): stopwords and one-rune tokens are
// dropped, punctuation and digits split, real words survive.
func TestTokensStopwords(t *testing.T) {
	got := tokens("The test is not working, it fails with a timeout on the printer!")
	want := []string{"test", "working", "fails", "timeout", "printer"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("tokens: got %v, want %v", got, want)
	}
	if got := tokens("a b cd"); strings.Join(got, ",") != "cd" {
		t.Errorf("short tokens: got %v, want [cd]", got)
	}
	if got := tokens("error 42 code"); strings.Join(got, ",") != "error,code" {
		t.Errorf("digits split: got %v, want [error code]", got)
	}
}

// TestMatchRanksByOverlapAndConfidence (card l2-3-match): rA and rB have
// the same high overlap (their token sets equal the query's), so confidence
// decides — rB (0.9) before rA (0.5); rC is disjoint and absent.
func TestMatchRanksByOverlapAndConfidence(t *testing.T) {
	now := time.Now()
	rA := Record{Symptom: "database timeout connecting", Confidence: 0.5, UpdatedAt: now}
	rB := Record{Symptom: "timeout connecting database", Confidence: 0.9, UpdatedAt: now}
	rC := Record{Symptom: "printer paper jam", Confidence: 0.8, UpdatedAt: now}
	got := Match([]Record{rA, rB, rC}, "timeout connecting to database", 5)
	if len(got) != 2 {
		t.Fatalf("got %d matches, want 2: %+v", len(got), got)
	}
	if got[0].Symptom != rB.Symptom {
		t.Errorf("first match: got %q, want rB %q", got[0].Symptom, rB.Symptom)
	}
	if got[1].Symptom != rA.Symptom {
		t.Errorf("second match: got %q, want rA %q", got[1].Symptom, rA.Symptom)
	}
}

// TestMatchThreshold (card l2-3-match): a Jaccard of 0.1 is excluded, 0.25
// is included (minOverlap = 0.2).
func TestMatchThreshold(t *testing.T) {
	now := time.Now()
	// Query {alpha beta gamma delta epsilon} (5 tokens).
	// Low:  {alpha one two three four five} — shared 1, union 10 → 0.1.
	// High: {alpha beta xray yankee zulu}   — shared 2, union 8  → 0.25.
	low := Record{Symptom: "alpha one two three four five", Confidence: 0.5, UpdatedAt: now}
	high := Record{Symptom: "alpha beta xray yankee zulu", Confidence: 0.5, UpdatedAt: now}
	got := Match([]Record{low, high}, "alpha beta gamma delta epsilon", 5)
	if len(got) != 1 {
		t.Fatalf("got %d matches, want 1 (0.1 out, 0.25 in): %+v", len(got), got)
	}
	if got[0].Symptom != high.Symptom {
		t.Errorf("kept the wrong record: got %q, want %q", got[0].Symptom, high.Symptom)
	}
}

// TestMatchEmptyQuery (card l2-3-match): a query with no tokens (empty, or
// only stopwords and one-rune words) returns nil.
func TestMatchEmptyQuery(t *testing.T) {
	recs := []Record{{Symptom: "timeout error connecting", Confidence: 0.5}}
	if got := Match(recs, "", 5); got != nil {
		t.Errorf("empty query: got %v, want nil", got)
	}
	if got := Match(recs, "the, a, on it", 5); got != nil {
		t.Errorf("stopword-only query: got %v, want nil", got)
	}
}

// TestMatchNCap (card l2-3-match): n caps the result — 2 of four matching
// records, the top two by the sort order; n at or below 0 returns nil. The
// UpdatedAt tie-break is covered by the full ordering.
func TestMatchNCap(t *testing.T) {
	now := time.Now()
	// Same token set as the query ("timeout connecting database"); the
	// confidence and UpdatedAt differ so the full order is r1, r4, r2, r3.
	recs := []Record{
		{Symptom: "database timeout connecting", Confidence: 0.9, UpdatedAt: now},
		{Symptom: "database timeout connecting", Confidence: 0.5, UpdatedAt: now.Add(3 * time.Hour)},
		{Symptom: "database timeout connecting", Confidence: 0.5, UpdatedAt: now.Add(time.Hour)},
		{Symptom: "database timeout connecting", Confidence: 0.7, UpdatedAt: now.Add(2 * time.Hour)},
	}
	got := Match(recs, "timeout connecting database", 2)
	if len(got) != 2 {
		t.Fatalf("n=2: got %d records, want 2", len(got))
	}
	if got[0].Confidence != 0.9 || got[1].Confidence != 0.7 {
		t.Errorf("n=2: got confidences %v/%v, want 0.9/0.7", got[0].Confidence, got[1].Confidence)
	}
	full := Match(recs, "timeout connecting database", 100)
	if len(full) != 4 {
		t.Fatalf("full: got %d records, want 4", len(full))
	}
	want := []float64{0.9, 0.7, 0.5, 0.5}
	for i, w := range want {
		if full[i].Confidence != w {
			t.Errorf("full order [%d]: got confidence %v, want %v", i, full[i].Confidence, w)
		}
	}
	if !full[2].UpdatedAt.After(full[3].UpdatedAt) {
		t.Errorf("UpdatedAt tie-break: %v should follow %v", full[3].UpdatedAt, full[2].UpdatedAt)
	}
	if got := Match(recs, "timeout connecting database", 0); got != nil {
		t.Errorf("n=0: got %v, want nil", got)
	}
	if got := Match(recs, "timeout connecting database", -1); got != nil {
		t.Errorf("n=-1: got %v, want nil", got)
	}
}