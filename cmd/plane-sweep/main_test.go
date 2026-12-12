package main

import "testing"

// scratchReals are project names that exist on the jarvis board and must
// never be swept: the legacy project, the workspace project and the epic
// projects (the board standard is one project per epic).
var scratchReals = []string{
	"Jarvis",
	"ai_agent_build",
	"Full e2e test and fix of voice chat",
	"Test",
	"NoBrakes",
	"vram cache benchmarking of MoE models",
	"Own voice channel camera mics direct Sonos/Google speakers no Home Assistant",
	"PR review queues",
	"Event Loop Agent Runtime",
	"Parallel workers and assignee routing",
	// Near misses: a real project that merely mentions a scratch family,
	// or a scratch name that is malformed. The patterns are anchored, so
	// none of these match.
	"p3_test_",
	"p3_test_abc",
	"p4_live",
	"prefix p4_live_1793527768",
	"p4_live_1793527768 suffix",
	"my p3_test_123 plan",
	"p3_live_1793527768", // a family the tests never create
}

func TestIsScratchMatchesOnlyTestProjects(t *testing.T) {
	pats, err := compile(scratchPatterns)
	if err != nil {
		t.Fatalf("compile(scratchPatterns): %v", err)
	}
	scratches := []string{
		"p3_test_1793527768",
		"p4_live_1793527768",
		"p6b_test_1795249126",
		"planlabels_test_1795249126",
		"p4_live_1", // one digit is still the test's shape
	}
	for _, name := range scratches {
		if !isScratch(name, pats) {
			t.Errorf("isScratch(%q) = false, want true", name)
		}
	}
	for _, name := range scratchReals {
		if isScratch(name, pats) {
			t.Errorf("isScratch(%q) = true, want false — a real project must never be swept", name)
		}
	}
}

func TestIsScratchExtraPattern(t *testing.T) {
	base, err := compile(scratchPatterns)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	pats, err := compile(append(append([]string{}, scratchPatterns...), `^ad-hoc-[0-9]+$`))
	if err != nil {
		t.Fatalf("compile with extra: %v", err)
	}
	if !isScratch("ad-hoc-42", pats) {
		t.Error("extra pattern not applied")
	}
	// The base patterns still work alongside the extra one.
	if !isScratch("p4_live_7", pats) {
		t.Error("base pattern lost when an extra one is added")
	}
	if isScratch("ad-hoc-x", pats) {
		t.Error("extra pattern is not anchored")
	}
	if isScratch("ad-hoc-42", base) {
		t.Error("extra pattern leaked into the default set")
	}
}

func TestCompileRejectsBadPattern(t *testing.T) {
	if _, err := compile([]string{`^p4_live_`}); err != nil {
		t.Errorf("compile of a valid pattern: %v", err)
	}
	if _, err := compile([]string{`^p4_live_(`}); err == nil {
		t.Error("compile of an invalid pattern = nil error, want one")
	}
}