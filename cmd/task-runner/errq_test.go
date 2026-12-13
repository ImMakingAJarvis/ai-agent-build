package main

import (
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/errq"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/taskrunner"
)

func fakeReporter(calls *[]errq.Report) *errq.Reporter {
	return &errq.Reporter{Settings: settings.Default,
		Submit: func(_ *agentjob.Store, _ settings.Settings, r errq.Report) (string, bool, error) {
			*calls = append(*calls, r)
			return "fix-1", false, nil
		}}
}

func TestReportBlockedSubmitsOnce(t *testing.T) {
	var calls []errq.Report
	rp := fakeReporter(&calls)
	rp.Store, _ = agentjob.Open(t.TempDir())
	if !reportBlocked(rp, "card-1", taskrunner.Result{Blocked: true, Summary: "3 attempts failed", Error: "go test failed"}) {
		t.Fatal("not reported")
	}
	if len(calls) != 1 || calls[0].Source != "task-runner" || !calls[0].Anchor || calls[0].SourceJob != "card-1" {
		t.Fatalf("calls: %+v", calls)
	}
}

func TestReportBlockedPolicyBlockNotReported(t *testing.T) {
	var calls []errq.Report
	rp := fakeReporter(&calls)
	rp.Store, _ = agentjob.Open(t.TempDir())
	if reportBlocked(rp, "card-1", taskrunner.Result{Blocked: true, Summary: "no usable model"}) || len(calls) != 0 {
		t.Fatal("policy block reported")
	}
}
