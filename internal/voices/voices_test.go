package voices

import (
	"strings"
	"testing"
)

func TestGetDefaultVoice(t *testing.T) {
	v := Get("")
	if v == nil {
		t.Fatal("default voice is nil")
	}
	if v.Key != "jarvis" {
		t.Errorf("default voice key = %q; want %q", v.Key, "jarvis")
	}
}

func TestGetGLaDOS(t *testing.T) {
	v := Get("glados")
	if v == nil {
		t.Fatal("glados voice is nil")
	}
	if v.Key != "glados" {
		t.Errorf("glados key = %q; want %q", v.Key, "glados")
	}
	if v.Name != "GLaDOS" {
		t.Errorf("glados name = %q; want %q", v.Name, "GLaDOS")
	}
	if v.SystemPrompt == "" {
		t.Error("glados system prompt is empty")
	}
}

func TestGetUnknownReturnsDefault(t *testing.T) {
	v := Get("nonexistent")
	if v == nil {
		t.Fatal("unknown voice returned nil")
	}
	if v.Key != "jarvis" {
		t.Errorf("unknown voice fell back to %q; want %q", v.Key, "jarvis")
	}
}

func TestKeys(t *testing.T) {
	keys := Keys()
	if len(keys) < 2 {
		t.Errorf("expected at least 2 voices; got %d", len(keys))
	}
	hasJarvis := false
	hasGLaDOS := false
	for _, k := range keys {
		if k == "jarvis" {
			hasJarvis = true
		}
		if k == "glados" {
			hasGLaDOS = true
		}
	}
	if !hasJarvis {
		t.Error("missing jarvis voice in keys")
	}
	if !hasGLaDOS {
		t.Error("missing glados voice in keys")
	}
}

func TestRegisterNewVoice(t *testing.T) {
	Register(&Voice{
		Key:          "test-voice",
		Name:         "Test",
		SystemPrompt: "test prompt",
	})
	v := Get("test-voice")
	if v == nil {
		t.Fatal("registered voice not found")
	}
	if v.SystemPrompt != "test prompt" {
		t.Errorf("prompt = %q; want %q", v.SystemPrompt, "test prompt")
	}
}

// TestEveryVoiceCarriesGroundingRule is the 2026-12-21 fabrication guard: a
// new voice registered without GroundingRule can invent a benchmark result
// again, so the check is over every registered voice, not a hardcoded pair.
func TestEveryVoiceCarriesGroundingRule(t *testing.T) {
	for _, k := range Keys() {
		if strings.HasPrefix(k, "test-") {
			continue // fixture voices this file registers; not shipped
		}
		v := Get(k)
		if v == nil {
			t.Fatalf("voice %q: Get returned nil", k)
		}
		if !strings.Contains(v.SystemPrompt, GroundingRule) {
			t.Errorf("voice %q: SystemPrompt does not carry GroundingRule — it may invent machine facts", k)
		}
	}
}

// TestGroundingRuleContent pins the parts of the rule that do the work: the
// source of truth is the daemon's context, invented numbers/paths are
// forbidden, and a job may not be scheduled on an invented premise.
func TestGroundingRuleContent(t *testing.T) {
	for _, want := range []string{
		"Never quote a number",
		"a file path",
		"Never SCHEDULE a job whose premise is a fact you invented",
		"jarvis-stack-status",
	} {
		if !strings.Contains(GroundingRule, want) {
			t.Errorf("GroundingRule is missing %q", want)
		}
	}
}
