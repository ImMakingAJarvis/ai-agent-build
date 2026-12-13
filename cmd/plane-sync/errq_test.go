package main

import (
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/errq"
)

func TestReportDeadLetterStableID(t *testing.T) {
	var got []errq.Report
	rep := func(r errq.Report, _, _ string) string { got = append(got, r); return "fix-1" }
	reportDeadLetter(rep, "undecodable", []byte("{bad"))
	reportDeadLetter(rep, "undecodable", []byte("{bad"))
	if len(got) != 2 || got[0].SourceJob != got[1].SourceJob || got[0].Source != "plane-sync" || !got[0].Anchor {
		t.Fatalf("%+v", got)
	}
}
