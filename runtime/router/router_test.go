package router

import (
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
)

func job(title, instr string, tags ...string) agentjob.Job {
	return agentjob.Job{Spec: agentjob.Spec{Title: title, Instructions: instr, Tags: tags}}
}

func TestMatchTag(t *testing.T) {
	d, ok := Match([]config.Route{{Tags: []string{"photo"}, Capability: "image.generate"}}, job("x", "y", "Photo"))
	if !ok || d.Capability != "image.generate" {
		t.Fatalf("got %+v %v", d, ok)
	}
}

func TestMatchKeywordTitleAndInstructions(t *testing.T) {
	rs := []config.Route{{Keywords: []string{"Transcribe"}, Capability: "audio.transcribe"}}
	if d, ok := Match(rs, job("please TRANSCRIBE this", "")); !ok || d.Capability != "audio.transcribe" {
		t.Fatalf("title: %+v %v", d, ok)
	}
	if d, ok := Match(rs, job("t", "we must transcribe the clip")); !ok || d.Capability != "audio.transcribe" {
		t.Fatalf("instructions: %+v %v", d, ok)
	}
}

func TestMatchFirstWins(t *testing.T) {
	rs := []config.Route{
		{Keywords: []string{"foo"}, Model: "a"},
		{Keywords: []string{"foo"}, Model: "b"},
	}
	if d, _ := Match(rs, job("foo", "")); d.Model != "a" {
		t.Fatalf("got %+v", d)
	}
}

func TestMatchPartialAction(t *testing.T) {
	d, ok := Match([]config.Route{{Keywords: []string{"foo"}, Class: "fix", Priority: 5}}, job("foo", ""))
	if !ok || d.Class != "fix" || d.Priority != 5 || d.Capability != "" || d.Model != "" {
		t.Fatalf("got %+v %v", d, ok)
	}
}

func TestMatchNoMatchAndEmpty(t *testing.T) {
	if _, ok := Match([]config.Route{{Keywords: []string{"zzz"}, Tags: []string{"q"}}}, job("a", "b", "c")); ok {
		t.Fatal("unexpected match")
	}
	if _, ok := Match(nil, job("a", "b")); ok {
		t.Fatal("empty routes matched")
	}
}
