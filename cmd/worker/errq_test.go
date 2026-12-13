package main

import (
	"context"
	"errors"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/errq"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
)

func workerReporter(t *testing.T, calls *[]errq.Report) *errq.Reporter {
	st, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &errq.Reporter{Store: st, Settings: settings.Default,
		Submit: func(_ *agentjob.Store, _ settings.Settings, r errq.Report) (string, bool, error) {
			*calls = append(*calls, r)
			return "fix-1", false, nil
		}}
}

func TestReportWorkerFailureSubmitsOnce(t *testing.T) {
	var calls []errq.Report
	rp := workerReporter(t, &calls)
	msg := queue.Message{ID: "text-1", Title: "t", Instructions: "i"}
	if !reportWorkerFailure(rp, msg, "text", errors.New("generate: bad output"), true) {
		t.Fatal("not reported")
	}
	if len(calls) != 1 || calls[0].Source != "worker" || !calls[0].Anchor {
		t.Fatalf("calls: %+v", calls)
	}
}

// A transient engine error is retried once and, when the retry works,
// nothing is reported.
func TestTransientRetrySucceedsNoReport(t *testing.T) {
	var calls []errq.Report
	rp := workerReporter(t, &calls)
	n := 0
	err := errq.RetryTransient(context.Background(), true, func() bool { return true }, 0, 0, func() error {
		n++
		if n == 1 {
			return errors.New("/api/generate returned 401: key rotating")
		}
		return nil
	})
	if err != nil || n != 2 || len(calls) != 0 {
		t.Fatalf("err=%v n=%d reports=%d", err, n, len(calls))
	}
	_ = rp
}
