// metrics.go is the loop's Prometheus collectors (ELR-1, M3.5, card
// ELR-33): the numbers that show whether the runtime does its job, above
// all how long a slot sat idle while a job was ready. Like the
// switchboard (internal/switchboard/metrics.go), the loop keeps them on
// a private registry: loopd serves /metrics from its own registry, so a
// loopd restart never disturbs another service's series. The collectors
// are per-process (they reset on a restart) — the durable state lives in
// the job store and the slot snapshots.
package loop

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// The outcome labels of loopd_ticks_total.
const (
	tickOutcomeFinal     = "final"      // no tool call: the job is done
	tickOutcomeToolCalls = "tool_calls" // the job waits on the calls
	tickOutcomeError     = "error"      // the model round did not finish
	tickOutcomePreempted = "preempted"  // the tick was cancelled mid-stream (card M5.3e)
)

// The outcome labels of jarvis_loop_chat_total (card m5-5f).
const (
	chatOutcomeOK       = "ok"       // the reply streamed to the Done chunk
	chatOutcomeBusy     = "busy"     // no slot came free within ChatWaitMs
	chatOutcomeCanceled = "canceled" // the context ended before the reply
	chatOutcomeError    = "error"    // anything else went wrong
)

// Metrics is the loop's Prometheus collectors, on a private registry.
// Every collector here is touched by the loop's own code path; a loop
// built with a nil *Metrics records nothing.
type Metrics struct {
	reg *prometheus.Registry

	// IdleWhileReadySeconds is the total time jobs sat in the ready
	// list while no tick was running — the number the whole project
	// exists to keep small.
	IdleWhileReadySeconds prometheus.Counter
	// TicksTotal is one model round per tick, labelled by outcome
	// (final, tool_calls, error, preempted).
	TicksTotal *prometheus.CounterVec
	// TickSeconds is the wall time of one tick: slot acquisition, the
	// model round, and the checkpoint.
	TickSeconds prometheus.Histogram
	// PromptTokens and OutputTokens are the tokens the model rounds
	// consumed, prompt and output separately.
	PromptTokens prometheus.Counter
	OutputTokens prometheus.Counter
	// SnapshotSaves counts the KV caches the slot manager saved to a
	// snapshot file (through slot.Config.OnSave); SnapshotRestores
	// counts the slots refilled from one.
	SnapshotSaves    prometheus.Counter
	SnapshotRestores prometheus.Counter
	// WarmHits counts the acquisitions that found the job's KV cache
	// still warm in the slot (no save, no restore, no engine calls).
	WarmHits prometheus.Counter
	// OpsRunning is the number of tool calls running right now in the
	// Runner's goroutines, started by this process.
	OpsRunning prometheus.Gauge
	// ReadyJobs is the number of jobs waiting in the ready list.
	ReadyJobs prometheus.Gauge
	// ClaimAttempts counts the scheduler's ClaimNext runs (card pgq-19):
	// the rate this counter shows is the store-poll pressure the claim
	// gate exists to bound — one attempt per doorbell, per loop_claim_poll
	// interval, or per ended task, not per idle wake.
	ClaimAttempts prometheus.Counter
	// ChatTotal is one chat request per Chat call, labelled by the
	// class ("chat" or "voice") and the outcome (ok, busy, canceled,
	// error) — card m5-5f.
	ChatTotal *prometheus.CounterVec
	// ChatWaitSeconds is the time from the chat request to the slot
	// lease (the whole wait for a busy chat), by class — card m5-5f.
	ChatWaitSeconds *prometheus.HistogramVec
	// ChatPreemptTotal counts the build ticks a chat took back to free
	// a slot (card m5-5e) — card m5-5f.
	ChatPreemptTotal prometheus.Counter
	// ModelSuspended is 1 while the model this loop drives carries its
	// suspend marker in the store, 0 otherwise (card m6-2l).
	ModelSuspended prometheus.Gauge
	// SuspendSeconds is the wall time one Suspend call took: the marker,
	// the grace and preemption, the park, the snapshots (card m6-2l).
	SuspendSeconds prometheus.Histogram
	// SuspendPreemptionsTotal counts the running ticks a Suspend cut
	// short (card m6-2l).
	SuspendPreemptionsTotal prometheus.Counter
	// SuspendSnapshotsTotal counts the KV caches a Suspend saved to a
	// snapshot file (card m6-2l).
	SuspendSnapshotsTotal prometheus.Counter
	// CompactionsTotal counts the conversations compactIfNeeded
	// summarized: the oldest messages replaced by one summary so a
	// long-lived job continues in a smaller context (card m8-3e).
	CompactionsTotal prometheus.Counter
	// ModelTokensPerSecond is the measured tokens per second the sched
	// rate table holds for each model, keyed by model ID; the loop sets
	// it from the table after every recorded stream (card L3.6).
	ModelTokensPerSecond *prometheus.GaugeVec
}

// NewMetrics builds and registers the loop's collectors on a fresh
// registry. The returned registry is the one /metrics serves.
func NewMetrics() (*Metrics, *prometheus.Registry) {
	m := &Metrics{
		reg: prometheus.NewRegistry(),
		IdleWhileReadySeconds: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "loopd_idle_while_ready_seconds_total",
			Help: "Total time jobs sat in the ready list while no tick was running.",
		}),
		TicksTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "loopd_ticks_total",
			Help: "Model rounds run by the loop, by outcome: final, tool_calls, error, preempted.",
		}, []string{"outcome"}),
		TickSeconds: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "loopd_tick_seconds",
			Help:    "Wall time of one tick: slot acquisition, model round, checkpoint.",
			Buckets: prometheus.DefBuckets,
		}),
		PromptTokens: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "loopd_prompt_tokens_total",
			Help: "Prompt tokens the model rounds consumed.",
		}),
		OutputTokens: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "loopd_output_tokens_total",
			Help: "Output tokens the model rounds produced.",
		}),
		SnapshotSaves: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "loopd_snapshot_saves_total",
			Help: "KV caches the slot manager saved to a snapshot file.",
		}),
		SnapshotRestores: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "loopd_snapshot_restores_total",
			Help: "Slots refilled from a saved snapshot.",
		}),
		WarmHits: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "loopd_warm_hits_total",
			Help: "Acquisitions that found the job's KV cache still warm in the slot.",
		}),
		OpsRunning: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "loopd_ops_running",
			Help: "Tool calls running in the runner's goroutines right now.",
		}),
		ReadyJobs: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "loopd_ready_jobs",
			Help: "Jobs waiting in the ready list.",
		}),
		ClaimAttempts: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "loopd_claim_attempts_total",
			Help: "ClaimNext runs by the scheduler: one per doorbell, per loop_claim_poll interval, or per ended task (card pgq-19).",
		}),
		ChatTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "jarvis_loop_chat_total",
			Help: "Chat requests answered by the loop, by class and outcome: ok, busy, canceled, error.",
		}, []string{"class", "outcome"}),
		ChatWaitSeconds: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "jarvis_loop_chat_wait_seconds",
			Help:    "Time from a chat request to its slot lease; the whole wait for a busy chat.",
			Buckets: []float64{.05, .25, 1, 3, 10, 30},
		}, []string{"class"}),
		ChatPreemptTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "jarvis_loop_chat_preempt_total",
			Help: "Build ticks a chat preempted to free a slot.",
		}),
		ModelSuspended: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "loopd_model_suspended",
			Help: "1 while the model this loop drives is suspended, 0 otherwise.",
		}),
		SuspendSeconds: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "loopd_suspend_seconds",
			Help:    "Wall time a Suspend call took: marker, grace and preemption, park, snapshots.",
			Buckets: []float64{0.1, 0.5, 1, 5, 10, 30, 60, 120},
		}),
		SuspendPreemptionsTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "loopd_suspend_preemptions_total",
			Help: "Running ticks a Suspend call cut short.",
		}),
		SuspendSnapshotsTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "loopd_suspend_snapshots_total",
			Help: "KV caches a Suspend call saved to a snapshot file.",
		}),
		CompactionsTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "loopd_compactions_total",
			Help: "Long-lived conversations the loop compacted: the oldest messages replaced by one summary.",
		}),
		ModelTokensPerSecond: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "runtime_model_tokens_per_second",
			Help: "Measured tokens per second per model, from the sched rate table (card L3.6).",
		}, []string{"model"}),
	}
	m.reg.MustRegister(
		m.IdleWhileReadySeconds, m.TicksTotal, m.TickSeconds,
		m.PromptTokens, m.OutputTokens, m.SnapshotSaves, m.SnapshotRestores,
		m.WarmHits, m.OpsRunning, m.ReadyJobs, m.ClaimAttempts,
		m.ChatTotal, m.ChatWaitSeconds, m.ChatPreemptTotal,
		m.ModelSuspended, m.SuspendSeconds,
		m.SuspendPreemptionsTotal, m.SuspendSnapshotsTotal,
		m.CompactionsTotal, m.ModelTokensPerSecond,
	)
	return m, m.reg
}

// recordTick records one tick: its outcome (final, tool_calls, error or
// preempted), its wall time, and the tokens the model round consumed;
// warm and restored mark the lease the tick ran under. A nil receiver
// records nothing, so it is safe to call through a nil Deps.Metrics.
func (m *Metrics) recordTick(outcome string, d time.Duration, promptTokens, outputTokens int, warm, restored bool) {
	if m == nil {
		return
	}
	m.TicksTotal.WithLabelValues(outcome).Inc()
	m.TickSeconds.Observe(d.Seconds())
	m.PromptTokens.Add(float64(promptTokens))
	m.OutputTokens.Add(float64(outputTokens))
	if warm {
		m.WarmHits.Inc()
	}
	if restored {
		m.SnapshotRestores.Inc()
	}
}

// addIdle folds d of ready-list idle time into the idle counter. A nil
// receiver records nothing.
func (m *Metrics) addIdle(d time.Duration) {
	if m == nil {
		return
	}
	m.IdleWhileReadySeconds.Add(d.Seconds())
}

// setReadyJobs sets the ready-list gauge to n. A nil receiver records
// nothing.
func (m *Metrics) setReadyJobs(n int) {
	if m == nil {
		return
	}
	m.ReadyJobs.Set(float64(n))
}

// noteClaimAttempt counts one ClaimNext run (card pgq-19). Nil-safe like
// the other recorders.
func (m *Metrics) noteClaimAttempt() {
	if m == nil {
		return
	}
	m.ClaimAttempts.Inc()
}

// countSnapshotSave records one saved KV-cache snapshot. A nil receiver
// records nothing, so the method is safe to wire to slot.Config.OnSave
// even when the loop has no metrics.
func (m *Metrics) countSnapshotSave() {
	if m == nil {
		return
	}
	m.SnapshotSaves.Inc()
}

// chatDone records one finished chat request: its outcome (ok, busy,
// canceled or error) under its class, and the wait — the time from the
// request to the slot lease, or the whole wait for a busy chat (card
// m5-5f). A nil receiver records nothing, so it is safe to call on
// every return path of Loop.Chat.
func (m *Metrics) chatDone(class, outcome string, wait time.Duration) {
	if m == nil {
		return
	}
	m.ChatTotal.WithLabelValues(class, outcome).Inc()
	m.ChatWaitSeconds.WithLabelValues(class).Observe(wait.Seconds())
}

// chatPreempted records one build tick a chat took back to free a slot
// (cards m5-5e, m5-5f). A nil receiver records nothing.
func (m *Metrics) chatPreempted() {
	if m == nil {
		return
	}
	m.ChatPreemptTotal.Inc()
}

// setModelSuspended sets the suspended-model gauge to 1 or 0: Suspend
// raises it when the marker is set in the store, Resume lowers it when
// the marker is cleared (card m6-2l). A nil receiver records nothing.
func (m *Metrics) setModelSuspended(suspended bool) {
	if m == nil {
		return
	}
	if suspended {
		m.ModelSuspended.Set(1)
	} else {
		m.ModelSuspended.Set(0)
	}
}

// observeSuspend records one finished Suspend call (card m6-2l): its
// wall time, and the preemption and snapshot counters when the call cut
// a tick or saved caches. A nil receiver records nothing, so it is safe
// to defer through every return path of Loop.Suspend.
func (m *Metrics) observeSuspend(d time.Duration, preempted bool, snapshots int) {
	if m == nil {
		return
	}
	m.SuspendSeconds.Observe(d.Seconds())
	if preempted {
		m.SuspendPreemptionsTotal.Inc()
	}
	if snapshots > 0 {
		m.SuspendSnapshotsTotal.Add(float64(snapshots))
	}
}

// countCompaction records one summarized long-lived conversation
// (card m8-3e). A nil receiver records nothing, so it is safe to call
// through a nil Deps.Metrics.
func (m *Metrics) countCompaction() {
	if m == nil {
		return
	}
	m.CompactionsTotal.Inc()
}

// setModelRate mirrors one model's measured tokens per second from the
// sched rate table into the gauge (card L3.6), called after each
// recorded stream. A nil receiver records nothing.
func (m *Metrics) setModelRate(model string, tps float64) {
	if m == nil {
		return
	}
	m.ModelTokensPerSecond.WithLabelValues(model).Set(tps)
}
