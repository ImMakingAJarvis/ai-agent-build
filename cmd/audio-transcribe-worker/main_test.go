package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// fakeScript writes a shell script that exits with the given status, so
// runTranscribe's exit-status contract can be tested without whisper.
func fakeScript(t *testing.T, exitStatus int) handler {
	t.Helper()
	dir := t.TempDir()
	script := filepath.Join(dir, "transcribe.sh")
	body := "#!/bin/sh\necho 'transcribe: fake' >&2\nexit " + itoa(exitStatus) + "\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("write script: %v", err)
	}
	return handler{python: "/bin/sh", script: script, threads: 1, beam: 1}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// A video-only clip must surface as errNoAudioStream so Handle can answer
// it with a terminal Result instead of burning the retry budget (the live
// behaviour this replaced: 3 attempts, then a dead-letter reading only
// "exit status 1").
func TestRunTranscribeNoAudioIsDistinct(t *testing.T) {
	h := fakeScript(t, exitNoAudio)
	err := h.runTranscribe(context.Background(), "/tmp/clip-video-only.mp4", "/tmp/out.json")
	if !errors.Is(err, errNoAudioStream) {
		t.Fatalf("runTranscribe error = %v, want it to wrap errNoAudioStream", err)
	}
}

// Any other failure keeps its old shape: a retryable error naming the clip.
func TestRunTranscribeOtherFailureStaysRetryable(t *testing.T) {
	for _, status := range []int{1, 2, 137} {
		h := fakeScript(t, status)
		err := h.runTranscribe(context.Background(), "/tmp/clip.wav", "/tmp/out.json")
		if err == nil {
			t.Fatalf("status %d: want an error", status)
		}
		if errors.Is(err, errNoAudioStream) {
			t.Fatalf("status %d: must not be reported as no-audio", status)
		}
	}
}

func TestRunTranscribeSuccess(t *testing.T) {
	h := fakeScript(t, 0)
	if err := h.runTranscribe(context.Background(), "/tmp/clip.wav", "/tmp/out.json"); err != nil {
		t.Fatalf("runTranscribe: %v", err)
	}
}