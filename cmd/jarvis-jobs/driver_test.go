package main

import "testing"

// A job whose spec names no driver must resolve to the local default, not be
// refused: `jarvis-jobs add` callers that set no driver (plane-bridge, plan
// uploads) would otherwise never dispatch (found live 2026-12-14).
func TestKnownDriverAcceptsAnEmptySpecDriver(t *testing.T) {
	if !knownDriver("", nil) {
		t.Error("knownDriver(\"\") = false; an empty spec driver resolves to the local default")
	}
	if !knownDriver("  ", nil) {
		t.Error("knownDriver(\"  \") = false; whitespace is not a driver name")
	}
	if knownDriver("haikku", nil) {
		t.Error("knownDriver accepted a misspelling")
	}
	if got := driverVocabulary(nil); got != "local, igpu, haiku, sonnet, opus, fable, superagent, loop" {
		t.Errorf("driverVocabulary = %q", got)
	}
}
