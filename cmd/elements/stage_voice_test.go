package elements

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

type voiceCallRecord struct {
	capability string
	input      map[string]any
	refs       []string
	outDir     string
	wait       time.Duration
}

type fakeVoiceCapability struct {
	calls  []voiceCallRecord
	handle func(context.Context, string, map[string]any, []string, string, time.Duration) (*queue.Result, error)
}

func (f *fakeVoiceCapability) Call(ctx context.Context, capability string, input map[string]any, refs []string, outDir string, wait time.Duration) (*queue.Result, error) {
	f.calls = append(f.calls, voiceCallRecord{capability: capability, input: input, refs: refs, outDir: outDir, wait: wait})
	if f.handle != nil {
		return f.handle(ctx, capability, input, refs, outDir, wait)
	}
	return &queue.Result{Status: queue.ResultOK}, nil
}

func voiceTestEpisode(t *testing.T, slug string) *Episode {
	t.Helper()
	t.Setenv("ELEMENTS_DIR", t.TempDir())
	e, err := OpenEpisode(slug)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestVoice(t *testing.T) {
	t.Run("normalisation and word error rate", func(t *testing.T) {
		if got := normalise("  A 12 345 b! "); got != "a num num b" {
			t.Fatalf("normalise = %q, want %q", got, "a num num b")
		}
		if got := normalise("Seventeen sixty six"); got != "num" {
			t.Fatalf("spoken number normalise = %q, want num", got)
		}
		if got := wordErrorRate("In 1766 Cavendish made inflammable air.", "in seventeen sixty six cavendish made inflammable air"); got != 0 {
			t.Fatalf("numeric WER = %v, want 0", got)
		}
		if got := wordErrorRate("a b c d", "a b c d e"); got != 0.2 {
			t.Fatalf("insertion WER = %v, want 0.2", got)
		}
	})

	t.Run("total length gate", func(t *testing.T) {
		passing := []float64{8, 8, 8, 8, 8, 8, 8, 8, 10.9}
		total, err := totalSeconds(passing)
		if err != nil || total != 74.9 {
			t.Fatalf("totalSeconds(%v) = %v, %v; want 74.9, nil", passing, total, err)
		}
		failing := []float64{8, 8, 8, 8, 8, 8, 8, 8, 16}
		total, err = totalSeconds(failing)
		if err == nil || total != 80 || !strings.Contains(err.Error(), "50") || !strings.Contains(err.Error(), "75") {
			t.Fatalf("totalSeconds(%v) = %v, %v; want an error containing 50 and 75", failing, total, err)
		}
	})

	t.Run("flags append once and load", func(t *testing.T) {
		e := voiceTestEpisode(t, "flags")
		if err := addFlag(e, "01", "voice", "bad transcript"); err != nil {
			t.Fatal(err)
		}
		if err := addFlag(e, "01", "voice", "bad transcript"); err != nil {
			t.Fatal(err)
		}
		flags, err := loadFlags(e)
		if err != nil {
			t.Fatal(err)
		}
		if len(flags) != 1 || flags[0].Scene != "01" || flags[0].Stage != "voice" || flags[0].Message != "bad transcript" {
			t.Fatalf("flags = %+v, want one entry", flags)
		}
	})

	t.Run("output detection and cleaning", func(t *testing.T) {
		e := voiceTestEpisode(t, "output")
		data, _ := json.Marshal([]voiceScene{{ID: "01", Narration: "hello"}})
		if err := os.WriteFile(e.Path("script.json"), data, 0o644); err != nil {
			t.Fatal(err)
		}
		if hasVoice(e) {
			t.Fatal("hasVoice accepted a missing audio file")
		}
		if err := os.MkdirAll(e.Path("audio"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(e.Path("audio", "01.wav"), []byte("wav"), 0o644); err != nil {
			t.Fatal(err)
		}
		if !hasVoice(e) {
			t.Fatal("hasVoice rejected a complete script")
		}
		cleanVoice(e)
		if _, err := os.Stat(e.Path("audio")); !os.IsNotExist(err) {
			t.Fatalf("cleanVoice left audio directory: %v", err)
		}
	})

	t.Run("Claudia is designed once and candidate one is selected", func(t *testing.T) {
		t.Setenv("ELEMENTS_DIR", t.TempDir())
		fake := &fakeVoiceCapability{}
		fake.handle = func(_ context.Context, capability string, input map[string]any, _ []string, outDir string, _ time.Duration) (*queue.Result, error) {
			if capability != "audio.speak" || input["mode"] != "design" {
				t.Fatalf("unexpected design call: %s %+v", capability, input)
			}
			if input["text"] != claudiaText || input["instruction"] != claudiaInstruction || input["count"] != 3 {
				t.Fatalf("design input = %+v", input)
			}
			for i := 1; i <= 3; i++ {
				name := filepath.Join(outDir, "voice-"+string(rune('0'+i))+".wav")
				if err := os.WriteFile(name, []byte("candidate"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			return &queue.Result{Status: queue.ResultOK}, nil
		}
		selected, err := ensureClaudia(context.Background(), fake)
		if err != nil {
			t.Fatal(err)
		}
		if selected != filepath.Join(ElementsDir(), "voices", "claudia", "claudia.wav") {
			t.Fatalf("selected voice = %q", selected)
		}
		data, err := os.ReadFile(selected)
		if err != nil || string(data) != "candidate" {
			t.Fatalf("selected voice data = %q, %v", data, err)
		}
		if _, err := ensureClaudia(context.Background(), fake); err != nil {
			t.Fatal(err)
		}
		if len(fake.calls) != 1 {
			t.Fatalf("design calls = %d, want one", len(fake.calls))
		}
	})

	t.Run("bad narration is regenerated twice before flagging", func(t *testing.T) {
		e := voiceTestEpisode(t, "retry")
		data, _ := json.Marshal([]voiceScene{{ID: "01", Narration: "a b c d"}})
		if err := os.WriteFile(e.Path("script.json"), data, 0o644); err != nil {
			t.Fatal(err)
		}
		claudiaDir := filepath.Join(ElementsDir(), "voices", "claudia")
		if err := os.MkdirAll(claudiaDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(claudiaDir, "claudia.wav"), []byte("voice"), 0o644); err != nil {
			t.Fatal(err)
		}
		fake := &fakeVoiceCapability{}
		fake.handle = func(_ context.Context, capability string, input map[string]any, _ []string, _ string, _ time.Duration) (*queue.Result, error) {
			switch capability {
			case "audio.speak":
				lines := input["lines"].([]voiceLine)
				seconds := make(map[string]any, len(lines))
				for _, line := range lines {
					if err := os.MkdirAll(e.Path("audio"), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(e.Path("audio", line.ID+".wav"), []byte("wav"), 0o644); err != nil {
						t.Fatal(err)
					}
					seconds[line.ID] = 60.0
				}
				return &queue.Result{Status: queue.ResultOK, Data: map[string]any{"seconds": seconds}}, nil
			case "audio.transcribe":
				return &queue.Result{Status: queue.ResultOK, Data: map[string]any{"text": "a b c d e"}}, nil
			default:
				t.Fatalf("unexpected capability %s", capability)
				return nil, nil
			}
		}
		old := newVoiceCaps
		t.Cleanup(func() { newVoiceCaps = old })
		newVoiceCaps = func(context.Context) (voiceCapabilityCaller, error) { return fake, nil }
		if err := runVoice(context.Background(), e); err != nil {
			t.Fatal(err)
		}
		if len(fake.calls) != 6 {
			t.Fatalf("capability calls = %d, want 3 speech and 3 transcription calls", len(fake.calls))
		}
		flags, err := loadFlags(e)
		if err != nil {
			t.Fatal(err)
		}
		if len(flags) != 1 || flags[0].Scene != "01" || flags[0].Stage != "voice" {
			t.Fatalf("flags = %+v, want one voice flag", flags)
		}
	})
}
