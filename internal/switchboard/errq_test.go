package switchboard

import (
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/errq"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
)

// The timeout pass fails an error-queue waiter whose fix deadline passed.
func TestSweepErrorsFailsTimedOutWaiter(t *testing.T) {
	m, _ := NewMetrics()
	jobs := newJobs(t)
	ls, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sb := New(Config{Jobs: jobs, Listen: ls, M: m, Log: discard()})
	addRunning(t, jobs, "src")
	if _, _, err := errq.Submit(jobs, settings.Default(), errq.Report{SourceJob: "src", Source: "agent-round", Error: "boom 7"}); err != nil {
		t.Fatal(err)
	}
	sb.checkTimeouts(nil) // inside the deadline: still waiting
	if j, _ := jobs.Get("src"); j.Status != agentjob.Waiting {
		t.Fatalf("before deadline: %s", j.Status)
	}
	if err := sb.sweepErrors(time.Now().Add(24 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	if j, _ := jobs.Get("src"); j.Status != agentjob.Failed {
		t.Fatalf("after deadline: %s", j.Status)
	}
}
