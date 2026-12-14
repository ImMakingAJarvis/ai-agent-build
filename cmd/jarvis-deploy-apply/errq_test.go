package main

import (
	"errors"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/errq"
)

func TestReportDeployFailure(t *testing.T) {
	var got []errq.Report
	id := reportDeployFailure(func(r errq.Report, title, ins string) string {
		got = append(got, r)
		return "fix-1"
	}, "aaaaaaaaaaaa1", "bbbbbbbbbbbb2", errors.New("build x failed"), "tail")
	if id != "fix-1" || len(got) != 1 || got[0].Source != "deploy-apply" || !got[0].Anchor || got[0].LogTail != "tail" {
		t.Fatalf("id=%q got=%+v", id, got)
	}
}
