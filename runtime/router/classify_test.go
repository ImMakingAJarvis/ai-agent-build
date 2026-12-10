package router

import (
	"context"
	"errors"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
)

// testCatalog stands in for the capability catalog the caller passes.
const testCatalog = "echo - runs anywhere, ~30s\nimage.generate - needs the GPU"

// scriptClassify replies to the exact user message Classify sends, so the
// test never duplicates its text.
func scriptClassify(e *fake.Engine, catalog string, j agentjob.Job, content string) {
	e.Script(classifyUser(catalog, j), fake.Step{
		Reply: engine.Message{Role: "assistant", Content: content},
	})
}

// A valid reply parses into the decision, field for field.
func TestClassifyValidJSON(t *testing.T) {
	e := fake.New(1)
	j := job("summarize the logs", "compress last night's run")
	scriptClassify(e, testCatalog, j, `{"capability":"echo","model":"","class":"background","priority":3}`)
	d, err := Classify(context.Background(), e, 0, testCatalog, j)
	if err != nil {
		t.Fatalf("classify: %v", err)
	}
	want := Decision{Capability: "echo", Class: "background", Priority: 3}
	if d != want {
		t.Fatalf("got %+v, want %+v", d, want)
	}
}

// A class outside fix/build/background is an error, not a decision.
func TestClassifyWrongClass(t *testing.T) {
	e := fake.New(1)
	j := job("do the thing", "who knows")
	scriptClassify(e, testCatalog, j, `{"capability":"echo","class":"urgent"}`)
	d, err := Classify(context.Background(), e, 0, testCatalog, j)
	if err == nil {
		t.Fatalf("wrong class: want error, got %+v", d)
	}
	if d != (Decision{}) {
		t.Fatalf("wrong class: want zero decision, got %+v", d)
	}
}

// A capability that is not [a-z0-9.]+ is an error.
func TestClassifyBadCapability(t *testing.T) {
	e := fake.New(1)
	j := job("do the thing", "who knows")
	scriptClassify(e, testCatalog, j, `{"capability":"Echo!"}`)
	if _, err := Classify(context.Background(), e, 0, testCatalog, j); err == nil {
		t.Fatal("bad capability: want error")
	}
}

// A reply that is not JSON at all is an error.
func TestClassifyNonJSON(t *testing.T) {
	e := fake.New(1)
	j := job("do the thing", "who knows")
	scriptClassify(e, testCatalog, j, `I think this is a background job, maybe echo.`)
	if _, err := Classify(context.Background(), e, 0, testCatalog, j); err == nil {
		t.Fatal("non-JSON reply: want error")
	}
}

// A stream error surfaces as an error (the tick then leaves the job at the
// default - the router is a hint, not a gate).
func TestClassifyStreamError(t *testing.T) {
	e := fake.New(1)
	j := job("do the thing", "who knows")
	e.Script(classifyUser(testCatalog, j), fake.Step{Err: errors.New("engine exploded")})
	if _, err := Classify(context.Background(), e, 0, testCatalog, j); err == nil {
		t.Fatal("stream error: want error")
	}
}

// An all-empty object is a valid "no opinion" answer: the job stays at the
// default, and that is not an error.
func TestClassifyEmptyObject(t *testing.T) {
	e := fake.New(1)
	j := job("do the thing", "who knows")
	scriptClassify(e, testCatalog, j, `{}`)
	d, err := Classify(context.Background(), e, 0, testCatalog, j)
	if err != nil {
		t.Fatalf("empty object: %v", err)
	}
	if d != (Decision{}) {
		t.Fatalf("got %+v, want the zero decision", d)
	}
}