package scripts

// round_prompt_facts_test.go wires scripts/check-agent-loop-md.sh --templates
// into `go test ./...`, the repo's gate. The local round brief (the STAGE3L
// block in bootstrap.sh) is what tells the model every round that it *is* the
// brain and what it must not kill; when the engine changed under it on
// 2026-12-08 (llama.cpp -> Strata, specs/engine.md) the brief kept saying
// "llama.cpp on port 11434" and `pkill llama-server` for weeks — a stale
// protection over a process that no longer exists, and a stale model
// identity. The check compares the briefs against specs/engine.md and fails
// on retired prose or a missing current fact, so a cutover that forgets the
// brief is a red build instead of a silent drift.
//
// Only the repo templates are checked here. The briefs already installed in
// ~/.config/jarvis are a deploy artefact (bootstrap.sh writes them);
// `check-agent-loop-md.sh --installed` reports on those and is run by hand,
// not by the gate — a checkout must not fail because a machine has not been
// re-bootstrapped yet.

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestRoundPromptEngineFacts(t *testing.T) {
	check, err := filepath.Abs("check-agent-loop-md.sh")
	if err != nil {
		t.Fatalf("resolve check path: %v", err)
	}
	out, err := exec.Command("bash", check, "--templates").CombinedOutput()
	if err != nil {
		t.Errorf("the round-prompt briefs in bootstrap.sh disagree with specs/engine.md:\n%s\n"+
			"Fix the STAGE3 block (or the spec, if the engine moved) and re-run.", out)
	}
}