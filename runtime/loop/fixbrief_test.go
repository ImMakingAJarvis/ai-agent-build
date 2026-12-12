// fixbrief_test.go covers card m8-2c: the packed brief a fix side-task
// is spawned with (packFixBrief) — the failing call and its repeat
// count, the read-back instruction with the error handle, the
// approaches already tried, and the one-result report-back line.
package loop

import (
	"strings"
	"testing"
)

func TestPackFixBrief(t *testing.T) {
	approaches := []string{"retried once", "checked the service is up"}
	got := packFixBrief("run", "err-abc123", 3, approaches)

	for _, want := range []string{
		"Fix side-task.",
		"run",
		"3 times",
		"err-abc123",
		`search_output {"handle": "err-abc123", "pattern": "error"}`,
		"do not re-run the call",
		"Approaches the parent already tried (do not repeat them):",
		"- retried once",
		"- checked the service is up",
		"ONE short result",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("packFixBrief missing %q:\n%s", want, got)
		}
	}
}

func TestPackFixBriefNoApproaches(t *testing.T) {
	got := packFixBrief("read_file", "err-xyz", 1, nil)
	if !strings.Contains(got, "- none recorded") {
		t.Errorf("packFixBrief with no approaches missing \"- none recorded\":\n%s", got)
	}
}
