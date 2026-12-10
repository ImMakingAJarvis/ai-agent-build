// rates_test.go covers card L3.6: after every chat stream the loop runs,
// the model's measured tokens-per-second land in the sched rate table
// (Deps.Rates), and a loop built without a table behaves exactly as
// before. Built like tick_test.go: fake engine, scripted one-step reply,
// temp store.
package loop

import (
	"context"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/sched"
)

const ratesModelID = "rate-test-model"

// ratesScript is the one-step reply the tick tests script the fake with.
var ratesScript = fake.Step{
	Reply:        engine.Message{Role: "assistant", Content: "all done"},
	PromptTokens: 100, OutputTokens: 10,
}

// TestRatesRecorded runs one tick with Deps.Rates set: the table holds
// the fake engine's model ID (SetInfo), the rate is positive, and a
// second tick folds into the same entry. Rates.Get exposes the rate, not
// the sample count (rate.go is not this card's to change), so the second
// sample is proven by the EMA folding it in: the rate moves off the
// first sample's value.
func TestRatesRecorded(t *testing.T) {
	eng := fake.New(1)
	eng.SetInfo(engine.ModelInfo{ID: ratesModelID, ContextTokens: 131072})
	l, store, _ := newTickEnv(t, eng)
	rates := sched.NewRates(0.3)
	l.deps.Rates = rates

	eng.Script(tickInstructions, ratesScript)
	if err := l.tick(context.Background(), tickJobID); err != nil {
		t.Fatalf("first tick: %v", err)
	}
	rate, ok := rates.Get(ratesModelID)
	if !ok {
		t.Fatal("no rate recorded for the model after the first tick")
	}
	if rate <= 0 {
		t.Errorf("recorded rate = %v, want > 0", rate)
	}

	if _, err := store.Ingest(agentjob.Spec{
		ID: "j2", Title: "second", Instructions: "say hello",
		Driver: "loop", Workspace: "/ws/j2",
	}); err != nil {
		t.Fatal(err)
	}
	eng.Script("say hello", fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "hello"},
		PromptTokens: 100, OutputTokens: 10,
	})
	if err := l.tick(context.Background(), "j2"); err != nil {
		t.Fatalf("second tick: %v", err)
	}
	rate2, ok := rates.Get(ratesModelID)
	if !ok || rate2 <= 0 {
		t.Fatalf("rate after second tick = %v (ok=%v), want ok and > 0", rate2, ok)
	}
	if rate2 == rate {
		t.Errorf("second sample did not fold into the EMA: rate stayed %v", rate)
	}
}

// TestRatesNilSafe runs a tick with Deps.Rates nil: the loop completes
// normally, recording nothing.
func TestRatesNilSafe(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newTickEnv(t, eng) // Deps.Rates stays nil
	eng.Script(tickInstructions, ratesScript)
	if err := l.tick(context.Background(), tickJobID); err != nil {
		t.Fatalf("tick with nil Rates: %v", err)
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Done || j.Summary != "all done" {
		t.Errorf("job is %q (summary %q), want done (summary %q)", j.Status, j.Summary, "all done")
	}
}