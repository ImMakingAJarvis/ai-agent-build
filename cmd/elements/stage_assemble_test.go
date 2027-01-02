package elements

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAssemble(t *testing.T) {
	t.Run("scene duration and plan", func(t *testing.T) {
		if got := sceneDuration(4.2); got != 4.5 {
			t.Fatalf("sceneDuration(4.2) = %v, want 4.5", got)
		}
		if got := sceneDuration(3.5); got != 3.8 {
			t.Fatalf("sceneDuration(3.5) = %v, want 3.8", got)
		}
		trim := planScene(6, 4.2)
		if trim.Action != "trim" || trim.Pad != 0 || trim.Target != 4.5 {
			t.Fatalf("long clip plan = %+v, want trim at 4.5 s", trim)
		}
		pad := planScene(2, 4.2)
		if pad.Action != "pad" || pad.Pad != 2.5 || pad.Target != 4.5 {
			t.Fatalf("short clip plan = %+v, want pad 2.5 s", pad)
		}
		if pad.Action == "loop" {
			t.Fatal("a short clip must be padded, never looped")
		}
		if equal := planScene(4.5, 4.2); equal.Action != "none" {
			t.Fatalf("equal clip plan = %+v, want no trim or pad", equal)
		}
	})

	t.Run("SRT timestamps and bodies", func(t *testing.T) {
		// These are explicit target durations for the requested 8.0 s
		// example: the first target is 4.2 + 0.3, the second is 3.5.
		scenes := []Scene{
			{ID: "01", Narration: "First narration", TargetSeconds: 4.5},
			{ID: "02", Narration: "Second narration", TargetSeconds: 3.5},
		}
		want := "1\n00:00:00,000 --> 00:00:04,500\nFirst narration\n\n" +
			"2\n00:00:04,500 --> 00:00:08,000\nSecond narration\n\n"
		if got := buildSRT(scenes); got != want {
			t.Fatalf("buildSRT = %q, want %q", got, want)
		}
	})

	t.Run("ffmpeg arguments", func(t *testing.T) {
		e := &Episode{Slug: "demo", Dir: t.TempDir()}
		scene := &Scene{ID: "01"}
		normalized := strings.Join(normalizedClipArgs(e, scene, 4.5, true), " ")
		if !strings.Contains(normalized, assembleScaleFilter) || !strings.Contains(normalized, "-t 4.5") {
			t.Fatalf("normalized clip args = %q", normalized)
		}
		last := strings.Join(lastFrameArgs(e, scene), " ")
		if !strings.Contains(last, "-sseof -0.1") || !strings.Contains(last, "-frames:v 1") {
			t.Fatalf("last frame args = %q", last)
		}
		padded := strings.Join(padSegmentArgs(e, scene, 2.5), " ")
		if !strings.Contains(padded, "tpad=stop_mode=clone") || !strings.Contains(padded, "zoompan") {
			t.Fatalf("padded scene args = %q", padded)
		}
		if !strings.Contains(padded, "-i "+lastFramePath(e, scene)) {
			t.Fatalf("pad must use the extracted last frame, not the original clip: %q", padded)
		}
		final := strings.Join(finalAssembleArgs(e), " ")
		for _, fragment := range []string{
			"-r 24", "-c:v libx264", "-c:a aac", "-s 1280x720",
			"loudnorm=I=-16", "subtitles=captions.srt", "+faststart",
		} {
			if !strings.Contains(final, fragment) {
				t.Errorf("final args missing %q: %q", fragment, final)
			}
		}
		if posterSeek(0.5) != "0" || posterSeek(1) != "1" {
			t.Fatal("poster seek must fall back to zero for videos shorter than one second")
		}
		if err := verifyOutputDimensions(640, 360); err == nil || err.Error() != "assemble: output is 640x360, want 1280x720" {
			t.Fatalf("dimension error = %v", err)
		}
	})

	t.Run("runAssemble with fake media tools", func(t *testing.T) {
		t.Setenv("ELEMENTS_DIR", t.TempDir())
		e, err := OpenEpisode("demo")
		if err != nil {
			t.Fatal(err)
		}
		script := `[{"id":"01","narration":"First"},{"id":"02","narration":"Second"}]`
		if err := os.WriteFile(e.Path("script.json"), []byte(script), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{
			e.Path("audio", "01.wav"), e.Path("audio", "02.wav"),
			e.Path("clips", "01.mp4"), e.Path("clips", "02.mp4"),
		} {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("input"), 0o644); err != nil {
				t.Fatal(err)
			}
		}

		oldFFmpeg, oldFFprobe, oldDimensions := runFFmpeg, runFFprobe, runFFprobeDimensions
		defer func() {
			runFFmpeg, runFFprobe, runFFprobeDimensions = oldFFmpeg, oldFFprobe, oldDimensions
		}()
		runFFprobe = func(_ context.Context, path string) (string, error) {
			switch filepath.Base(path) {
			case "01.wav":
				return "4.2", nil
			case "02.wav":
				return "3.5", nil
			case "01.mp4":
				return "2", nil
			case "02.mp4":
				return "5", nil
			case "demo.mp4":
				return "8.0", nil
			default:
				return "", fmt.Errorf("unexpected probe path %s", path)
			}
		}
		runFFprobeDimensions = func(_ context.Context, _ string) (int, int, error) {
			return 1280, 720, nil
		}
		var calls [][]string
		runFFmpeg = func(_ context.Context, args ...string) error {
			copied := append([]string(nil), args...)
			calls = append(calls, copied)
			if len(copied) == 0 {
				return fmt.Errorf("empty ffmpeg invocation")
			}
			return os.WriteFile(copied[len(copied)-1], []byte("media"), 0o644)
		}

		if err := runAssemble(context.Background(), e); err != nil {
			t.Fatalf("runAssemble: %v", err)
		}
		if !hasVideo(e) {
			t.Fatal("hasVideo did not recognize the three assemble outputs")
		}
		captions, err := os.ReadFile(e.Path("captions.srt"))
		if err != nil {
			t.Fatal(err)
		}
		wantCaptions := "1\n00:00:00,000 --> 00:00:04,500\nFirst\n\n" +
			"2\n00:00:04,500 --> 00:00:08,300\nSecond\n\n"
		if string(captions) != wantCaptions {
			t.Fatalf("captions.srt = %q, want %q", captions, wantCaptions)
		}

		var sawPad, sawFinal, sawPoster bool
		for _, args := range calls {
			joined := strings.Join(args, " ")
			if strings.Contains(joined, "zoompan") {
				sawPad = strings.Contains(joined, "tpad=stop_mode=clone")
			}
			if strings.Contains(joined, "loudnorm=I=-16") {
				sawFinal = strings.Contains(joined, "-r 24") && strings.Contains(joined, "-c:v libx264") &&
					strings.Contains(joined, "-c:a aac") && strings.Contains(joined, "-s 1280x720")
			}
			if strings.Contains(joined, "-q:v 3") {
				sawPoster = strings.Contains(joined, "-ss 1")
			}
		}
		if !sawPad || !sawFinal || !sawPoster {
			t.Fatalf("recorded commands: pad=%v final=%v poster=%v", sawPad, sawFinal, sawPoster)
		}

		cleanVideo(e)
		for _, name := range []string{"demo.mp4", "captions.srt", "poster.jpg", "build"} {
			if _, err := os.Stat(e.Path(name)); !os.IsNotExist(err) {
				t.Errorf("cleanVideo left %s: %v", name, err)
			}
		}
	})
}
