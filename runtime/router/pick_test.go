package router

import (
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
)

// An explicit WantModel is final: a fast pattern that matches the same
// work item cannot move the model the submitter asked for; the fast pass
// still fills the fields the submitter left empty.
func TestPickExplicitWantModelKept(t *testing.T) {
	j := job("Art request", "Please generate a poster image of the house")
	j.WantModel = "qwen3-8b"
	d, ok := Pick(j, nil)
	if !ok || d.Model != "qwen3-8b" {
		t.Fatalf("explicit model not kept: %+v %v", d, ok)
	}
	if d.Capability != "image.generate" || d.Class != "background" {
		t.Fatalf("fast pass should fill the empty fields: %+v", d)
	}
}

// Explicit Class and Priority beat a matching route; the route may still
// fill what the submitter left empty (here the capability).
func TestPickExplicitClassPriorityBeatRoute(t *testing.T) {
	j := job("weekly summary", "summarize the run")
	j.Class = "fix"
	j.Priority = 10
	rs := []config.Route{{Keywords: []string{"summary"}, Class: "background", Priority: 1, Capability: "echo"}}
	d, ok := Pick(j, rs)
	if !ok || d.Class != "fix" || d.Priority != 10 {
		t.Fatalf("explicit class/priority not kept: %+v %v", d, ok)
	}
	if d.Capability != "echo" {
		t.Fatalf("route should fill the empty capability: %+v", d)
	}
}

// An otherwise-empty job: the route fills the class, the fast pass fills
// the capability — routes apply before fast and both may apply.
func TestPickRouteThenFastBothApply(t *testing.T) {
	j := job("generate a poster", "for the art wall")
	rs := []config.Route{{Keywords: []string{"poster"}, Class: "background"}}
	d, ok := Pick(j, rs)
	if !ok || d.Capability != "image.generate" || d.Class != "background" {
		t.Fatalf("route class + fast capability: %+v %v", d, ok)
	}
}

// A plain task — no explicit fields, no matching route, no fast signal —
// ends with nothing at all, so ok is false and the first tick asks the
// brain.
func TestPickPlainTask(t *testing.T) {
	j := job("Write the weekly summary", "Summarize the notes and send them out")
	rs := []config.Route{{Keywords: []string{"poster"}}}
	d, ok := Pick(j, rs)
	if ok {
		t.Fatalf("plain task should not be decided: %+v %v", d, ok)
	}
	if d != (Decision{}) {
		t.Fatalf("decision should be zero: %+v", d)
	}
}