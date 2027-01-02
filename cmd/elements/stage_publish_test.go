package elements

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func TestPublish(t *testing.T) {
	t.Setenv("ELEMENTS_PUBLIC_URL", "")
	if got := episodeURL("hydrogen"); got != "http://111.1.2.27:8080/elements/hydrogen" {
		t.Fatalf("episodeURL(hydrogen) = %q", got)
	}
	t.Run("custom public URL", func(t *testing.T) {
		t.Setenv("ELEMENTS_PUBLIC_URL", "https://elements.example/")
		if got := episodeURL("hydrogen"); got != "https://elements.example/elements/hydrogen" {
			t.Fatalf("episodeURL(hydrogen) = %q", got)
		}
	})

	t.Setenv("ELEMENTS_DIR", t.TempDir())
	e, err := OpenEpisode("hydrogen")
	if err != nil {
		t.Fatal(err)
	}
	e.State.Title = "Hydrogen"
	if err := os.WriteFile(e.Path("hydrogen.mp4"), []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.Path("poster.jpg"), []byte("poster"), 0o644); err != nil {
		t.Fatal(err)
	}

	oldFFprobe, oldSendDiscord := runFFprobe, sendDiscord
	t.Cleanup(func() {
		runFFprobe = oldFFprobe
		sendDiscord = oldSendDiscord
	})
	runFFprobe = func(_ context.Context, _ string) (string, error) {
		return "12.5\n", nil
	}
	var messages []string
	sendDiscord = func(_ context.Context, text string) error {
		messages = append(messages, text)
		return nil
	}

	if err := runPublish(context.Background(), e); err != nil {
		t.Fatalf("runPublish: %v", err)
	}
	data, err := os.ReadFile(e.Path("published.json"))
	if err != nil {
		t.Fatal(err)
	}
	var published struct {
		Slug        string    `json:"slug"`
		Ready       bool      `json:"ready"`
		URL         string    `json:"url"`
		Duration    float64   `json:"duration_s"`
		PublishedAt time.Time `json:"published_at"`
	}
	if err := json.Unmarshal(data, &published); err != nil {
		t.Fatal(err)
	}
	if published.Slug != "hydrogen" || !published.Ready || published.URL != "http://111.1.2.27:8080/elements/hydrogen" {
		t.Fatalf("published.json = %+v", published)
	}
	if published.Duration != 12.5 || published.PublishedAt.IsZero() {
		t.Fatalf("published duration/time = %+v", published)
	}
	if !hasPublished(e) {
		t.Fatal("hasPublished did not recognize published.json")
	}
	if len(messages) != 1 || !strings.Contains(messages[0], published.URL) ||
		!strings.Contains(messages[0], "Hydrogen") || !strings.Contains(messages[0], "8 scenes") {
		t.Fatalf("Discord messages = %q", messages)
	}

	messages = nil
	notifyFailure(e, "assemble", errors.New("ffmpeg failed"))
	if len(messages) != 1 || !strings.Contains(messages[0], "assemble") || !strings.Contains(messages[0], "ffmpeg failed") {
		t.Fatalf("failure Discord messages = %q", messages)
	}

	cleanPublished(e)
	if _, err := os.Stat(e.Path("published.json")); !os.IsNotExist(err) {
		t.Fatalf("cleanPublished left published.json: %v", err)
	}

	t.Run("missing video", func(t *testing.T) {
		missing, err := OpenEpisode("missing")
		if err != nil {
			t.Fatal(err)
		}
		err = runPublish(context.Background(), missing)
		if err == nil || !strings.Contains(err.Error(), "missing.mp4") {
			t.Fatalf("missing video error = %v", err)
		}
	})

	t.Run("missing poster", func(t *testing.T) {
		posterless, err := OpenEpisode("posterless")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(posterless.Path("posterless.mp4"), []byte("video"), 0o644); err != nil {
			t.Fatal(err)
		}
		err = runPublish(context.Background(), posterless)
		if err == nil || !strings.Contains(err.Error(), "poster.jpg") {
			t.Fatalf("missing poster error = %v", err)
		}
	})

	t.Run("Discord failure is non-fatal", func(t *testing.T) {
		discordfail, err := OpenEpisode("discordfail")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(discordfail.Path("discordfail.mp4"), []byte("video"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(discordfail.Path("poster.jpg"), []byte("poster"), 0o644); err != nil {
			t.Fatal(err)
		}
		oldSend := sendDiscord
		sendDiscord = func(_ context.Context, _ string) error { return errors.New("discord down") }
		defer func() { sendDiscord = oldSend }()
		if err := runPublish(context.Background(), discordfail); err != nil {
			t.Fatalf("runPublish failed because Discord was unavailable: %v", err)
		}
		if !hasPublished(discordfail) {
			t.Fatal("published.json was not written after Discord failure")
		}
	})
}
