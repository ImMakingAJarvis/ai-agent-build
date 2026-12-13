package main

import (
	"crypto/sha256"
	"fmt"
	"log/slog"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/errq"
)

// deadLetterReporter files a plane.sync delivery that went to dead
// letters with the error queue (source "plane-sync", an anchor entry).
func deadLetterReporter(log *slog.Logger) func(reason string, body []byte) {
	return func(reason string, body []byte) {
		store, err := agentjob.Open(agentjob.DataDir())
		if err != nil {
			log.Warn("errq: job store", "err", err)
			return
		}
		if id := reportDeadLetter(errq.NewReporter(store).ReportNew, reason, body); id != "" {
			log.Info("error queue: fix job", "id", id)
		}
	}
}

// reportDeadLetter submits one dead-lettered write; the entry id is a
// hash of the body so a redelivered poison message maps to one report.
func reportDeadLetter(report func(errq.Report, string, string) string, reason string, body []byte) string {
	id := fmt.Sprintf("plane-dl-%x", sha256.Sum256(body))[:18]
	return report(errq.Report{
		SourceJob: id, Source: "plane-sync", Anchor: true,
		Error:   "plane.sync write dead-lettered: " + reason,
		LogTail: reason,
	}, "plane.sync dead letter", "A plane.sync delivery was rejected without requeue; see the error report.")
}
