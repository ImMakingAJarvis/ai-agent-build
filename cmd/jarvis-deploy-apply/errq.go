package main

import (
	"fmt"
	"log"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/errq"
)

// reportDeployFailure files a failed deploy range with the error queue
// (source "deploy-apply"; the entry is an anchor — the fixer repairs the
// cause, the next merge re-applies the pending range). report is
// (*errq.Reporter).ReportNew in production. It returns the fix job id.
func reportDeployFailure(report func(errq.Report, string, string) string, oldC, newC string, applyErr error, logTail string) string {
	id := fmt.Sprintf("deploy-%s-%s", short(oldC), short(newC))
	return report(errq.Report{
		SourceJob: id, Source: "deploy-apply", Anchor: true,
		Error:   fmt.Sprintf("deploy %s..%s failed: %v", short(oldC), short(newC), applyErr),
		LogTail: logTail,
	}, "Deploy "+short(oldC)+".."+short(newC)+" failed",
		"jarvis-deploy-apply could not apply this commit range; see the error report.")
}

// fileDeployFailure opens the job store and reports; a store that will
// not open is logged, never fatal (the deploy has already failed).
func fileDeployFailure(oldC, newC string, applyErr error, logTail string) {
	store, err := agentjob.Open(agentjob.DataDir())
	if err != nil {
		log.Printf("errq: job store: %v", err)
		return
	}
	if id := reportDeployFailure(errq.NewReporter(store).ReportNew, oldC, newC, applyErr, logTail); id != "" {
		log.Printf("error queue: fix job %s", id)
	}
}

// tailWriter keeps what was logged so a failed deploy's tail can be reported.
type tailWriter struct{ sb strings.Builder }

func (t *tailWriter) Write(p []byte) (int, error) { return t.sb.Write(p) }
func (t *tailWriter) String() string              { return t.sb.String() }
