package elements

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const defaultElementsPublicURL = "http://111.1.2.27:8080"

func envOr(key, def string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return def
}

// sendDiscord is replaceable in tests; production uses the Discord CLI.
var sendDiscord = sendDiscordCLI

func sendDiscordCLI(ctx context.Context, text string) error {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, envOr("ELEMENTS_DISCORD_BIN", "jarvis-discord"), "notify", text)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("discord notify: %w", err)
	}
	return nil
}

func episodeURL(slug string) string {
	base := strings.TrimRight(envOr("ELEMENTS_PUBLIC_URL", defaultElementsPublicURL), "/")
	return fmt.Sprintf("%s/elements/%s", base, slug)
}

// runFFprobe is replaceable in tests so publication does not need a real video.
var runFFprobe = execFFprobe

func execFFprobe(ctx context.Context, path string) (string, error) {
	cmd := exec.CommandContext(ctx, "ffprobe",
		"-v", "error",
		"-show_entries", "format=duration",
		"-of", "csv=p=0",
		path,
	)
	output, err := cmd.CombinedOutput()
	if err != nil {
		detail := strings.TrimSpace(string(output))
		if detail != "" {
			return "", fmt.Errorf("ffprobe: %w: %s", err, detail)
		}
		return "", fmt.Errorf("ffprobe: %w", err)
	}
	return strings.TrimSpace(string(output)), nil
}

type publishedRecord struct {
	Slug        string    `json:"slug"`
	Ready       bool      `json:"ready"`
	URL         string    `json:"url"`
	Duration    float64   `json:"duration_s"`
	PublishedAt time.Time `json:"published_at"`
}

func runPublish(ctx context.Context, e *Episode) error {
	videoName := e.Slug + ".mp4"
	if err := requirePublishFile(e.Path(videoName), videoName); err != nil {
		return err
	}
	if err := requirePublishFile(e.Path("poster.jpg"), "poster.jpg"); err != nil {
		return err
	}

	durationText, err := runFFprobe(ctx, e.Path(videoName))
	if err != nil {
		return fmt.Errorf("publish: read duration: %w", err)
	}
	durationText = strings.TrimSpace(durationText)
	duration, err := strconv.ParseFloat(durationText, 64)
	if err != nil {
		return fmt.Errorf("publish: invalid ffprobe duration %q: %w", durationText, err)
	}

	record := publishedRecord{
		Slug:        e.Slug,
		Ready:       true,
		URL:         episodeURL(e.Slug),
		Duration:    duration,
		PublishedAt: time.Now(),
	}
	if err := writePublished(e, record); err != nil {
		return err
	}

	title := e.State.Title
	if title == "" {
		title = e.Slug
	}
	message := fmt.Sprintf("Episode ready: %s — %s (%s s, 8 scenes)", title, record.URL, durationText)
	if err := sendDiscord(ctx, message); err != nil {
		log.Printf("publish: Discord message could not be sent: %v", err)
	}
	return nil
}

func requirePublishFile(path, name string) error {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("publish: %s is missing — run the assemble stage", name)
		}
		return fmt.Errorf("publish: stat %s: %w", name, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("publish: %s is not a regular file", name)
	}
	return nil
}

func writePublished(e *Episode, record publishedRecord) error {
	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return fmt.Errorf("publish: encode published.json: %w", err)
	}
	tmp := e.Path("published.json.tmp")
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("publish: write published.json: %w", err)
	}
	if err := os.Rename(tmp, e.Path("published.json")); err != nil {
		return fmt.Errorf("publish: replace published.json: %w", err)
	}
	return nil
}

func hasPublished(e *Episode) bool {
	data, err := os.ReadFile(e.Path("published.json"))
	if err != nil {
		return false
	}
	var record struct {
		Ready bool `json:"ready"`
	}
	if err := json.Unmarshal(data, &record); err != nil {
		return false
	}
	return record.Ready
}

func cleanPublished(e *Episode) {
	_ = os.Remove(e.Path("published.json"))
}

func init() {
	notifyFailure = func(e *Episode, stageName string, err error) {
		_ = sendDiscord(context.Background(), fmt.Sprintf("Element video failed: %s, stage %s: %s", e.State.Title, stageName, err))
	}
	registerStage("publish", runPublish, hasPublished, cleanPublished)
}
