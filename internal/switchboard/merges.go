package switchboard

import (
	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/githubevent"
)

// checkMerges drains the GitHub PR events and wakes the jobs whose question
// a merge settles. The queue is declared again after any error (a broker
// restart, a deleted queue).
func (sb *Switchboard) checkMerges() {
	if sb.cfg.Conn == nil || sb.cfg.Conn.Dead() {
		return // pollQueues reconnects
	}
	if !sb.mergesReady {
		if err := sb.cfg.Conn.EnsureQuestionMergesQueue(); err != nil {
			sb.log.Printf("switchboard: %v", err)
			return
		}
		sb.mergesReady = true
	}
	if err := sb.cfg.Conn.DrainQuestionMerges(sb.handleMerge); err != nil {
		sb.mergesReady = false
		sb.log.Printf("switchboard: PR events, retrying next pass: %v", err)
	}
}

// handleMerge settles the questions waiting for a merged PR. Every other
// event is dropped; an error means retry.
func (sb *Switchboard) handleMerge(d amqp.Delivery) error {
	pr, err := githubevent.Parse(d.RoutingKey, d.Body)
	if err != nil {
		sb.log.Printf("switchboard: skipping a PR event: %v", err)
		return nil
	}
	if pr.Action != "closed" || !pr.Merged {
		return nil
	}
	settled, err := sb.cfg.Jobs.PRMerged(pr.Repo, pr.Number)
	for _, q := range settled {
		sb.cfg.M.WakesTotal.Inc()
		sb.log.Printf("switchboard: PR #%d merged: woke job %s (question %s)", pr.Number, q.Job, q.ID)
		j, jerr := sb.cfg.Jobs.Get(q.Job)
		rec, rerr := sb.cfg.Jobs.ReadWake(q.Job)
		if jerr == nil && rerr == nil {
			sb.fireOnWake(j, rec)
		}
	}
	return err
}
