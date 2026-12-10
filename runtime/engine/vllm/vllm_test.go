package vllm

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
)

func TestHealth(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			t.Errorf("path = %s, want /health", r.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer ok.Close()
	if err := New(ok.URL).Health(context.Background()); err != nil {
		t.Fatalf("Health on 200: %v", err)
	}

	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "model loading", http.StatusInternalServerError)
	}))
	defer bad.Close()
	if err := New(bad.URL).Health(context.Background()); err == nil {
		t.Fatal("Health on 500: want error, got nil")
	}
}

func TestInfo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Errorf("path = %s, want /v1/models", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"data":[{"id":"moe-a"}]}`))
	}))
	defer srv.Close()

	c := New(srv.URL)
	info, err := c.Info(context.Background())
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	if info.ID != "moe-a" {
		t.Errorf("ID = %q, want moe-a", info.ID)
	}
	if info.Build != "vllm" {
		t.Errorf("Build = %q, want vllm", info.Build)
	}
	if c.Model != "moe-a" {
		t.Errorf("c.Model = %q, want moe-a", c.Model)
	}
	// vLLM reports none of the rest; they stay zero.
	if info.ContextTokens != 0 || info.KVType != "" || info.ModelFile != "" || info.ModelBytes != 0 {
		t.Errorf("unexpected non-zero fields: %+v", info)
	}

	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"data":[]}`))
	}))
	defer empty.Close()
	if _, err := New(empty.URL).Info(context.Background()); err == nil {
		t.Fatal("Info on empty data: want error, got nil")
	}
}

func TestSlots(t *testing.T) {
	c := New("http://example.invalid")
	slots, err := c.Slots(context.Background())
	if err != nil {
		t.Fatalf("Slots: %v", err)
	}
	if len(slots) != 1 {
		t.Fatalf("len(slots) = %d, want 1", len(slots))
	}
	want := engine.SlotState{ID: 0, Busy: false, Tokens: 0}
	if slots[0] != want {
		t.Errorf("slots[0] = %+v, want %+v", slots[0], want)
	}
}

func TestCaps(t *testing.T) {
	caps := New("http://example.invalid").Caps()
	if caps.SlotSave {
		t.Error("SlotSave = true, want false")
	}
	if caps.SleepWake {
		t.Error("SleepWake = true, want false")
	}
	if caps.Priority {
		t.Error("Priority = true, want false")
	}
	if caps.ExpertOffload {
		t.Error("ExpertOffload = true, want false")
	}
	if caps.VariableTickCost {
		t.Error("VariableTickCost = true, want false")
	}
	if caps.MLock {
		t.Error("MLock = true, want false")
	}
}

func TestNoSlotSave(t *testing.T) {
	c := New("http://example.invalid")
	_, err := c.SaveSlot(context.Background(), 0, "snap")
	if !errors.Is(err, ErrNoSlotSave) {
		t.Errorf("SaveSlot err = %v, want ErrNoSlotSave", err)
	}
	if err := c.RestoreSlot(context.Background(), 0, "snap"); !errors.Is(err, ErrNoSlotSave) {
		t.Errorf("RestoreSlot err = %v, want ErrNoSlotSave", err)
	}
	if err := c.EraseSlot(context.Background(), 0); err != nil {
		t.Errorf("EraseSlot err = %v, want nil", err)
	}
}