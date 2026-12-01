package main

import (
	"log/slog"
	"testing"
)

type fakePauser struct {
	paused bool
	calls  int
}

func (f *fakePauser) Pause(string)  { f.paused, f.calls = true, f.calls+1 }
func (f *fakePauser) Resume(string) { f.paused, f.calls = false, f.calls+1 }

// The lane stays paused while either reason holds, and reopens only when
// both are gone.
func TestGPUGateCombinesGameAndBrainHold(t *testing.T) {
	f := &fakePauser{}
	g := &gpuGate{lw: f, log: slog.New(slog.DiscardHandler)}
	g.setBrain("bench")
	if !f.paused {
		t.Fatal("brain hold must pause the GPU lane")
	}
	g.setGame(true)
	g.setBrain("")
	if !f.paused {
		t.Fatal("game still running: the lane must stay paused after the hold ends")
	}
	g.setBrain("bench2")
	g.setGame(false)
	if !f.paused {
		t.Fatal("brain still held: the lane must stay paused after the game ends")
	}
	g.setBrain("")
	if f.paused {
		t.Fatal("no reason left: the lane must resume")
	}
	before := f.calls
	g.setBrain("")
	if f.calls != before {
		t.Fatal("no change must not call Pause/Resume again")
	}
}
