// Image attachments on owner DMs (chat-1797063672-9eb1): the brain runs
// with VISION=off (specs/engine.md), so a DM that carries a picture cannot
// be "seen" by the model the chat answers with — the engine 500s on image
// input. The fix is the vision worker: download the attachment, keep it
// under the shared artifacts home both the chat container and the
// image-describe workers mount (~/.local/share/jarvis), and describe it
// with `image.describe` (CallCapability — synchronous, the owner waits for
// one answer). The caption travels to Hermes as text, so the chat can
// answer questions about the picture, quote it back, or build on it.
//
// The saved file also outlives the DM: agent rounds and !build/!fix jobs
// get its path and can analyze it themselves (jarvis-mq call
// image.describe --input-ref <path>) — the owner's way of "work off this
// screenshot". Discord's CDN URLs expire; the local copy does not.
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/hermes"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

// imageDescribeTimeout bounds the synchronous image.describe call inside
// one chat turn. The GPU placement answers in ~1 s (docs/benchmarks/
// image-describe-vlm-benchmark.md), but a cold VLM coprocess load or the
// CPU fallback (brain resident → the GPU lease is refused) can take tens
// of seconds; 90 s leaves the rest of maxTimeout (4 min) for classify +
// chat. A var so tests can shorten it.
var imageDescribeTimeout = 90 * time.Second

// chatImagesDir is where DM image attachments are kept:
// ~/.local/share/jarvis/chat-images/<UTC date>/<id>.<ext>. The chat
// container, both image-describe workers and every agent round see this
// tree (the share dir is mounted in all of them), so the path handed to
// a worker resolves everywhere.
func chatImagesDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = "/tmp"
	}
	return filepath.Join(home, ".local", "share", "jarvis", "chat-images")
}

// saveImageAttachment downloads a DM attachment and stores it under
// chatImagesDir, returning the absolute path. msgID (the Discord message
// snowflake) names the file when present; the extension is sniffed from
// the bytes (Discord CDN URLs carry none). Best effort by contract: a
// failure here must never lose the owner's message — callers fall back to
// text-only handling.
func saveImageAttachment(url, msgID string) (string, error) {
	b, err := downloadAttachment(url)
	if err != nil {
		return "", err
	}
	return saveImageBytes(b, msgID)
}

// saveImageBytes writes already-downloaded attachment bytes under
// chatImagesDir. Split out from saveImageAttachment so tests (and any
// future caller with the bytes in hand) skip the network leg.
func saveImageBytes(b []byte, msgID string) (string, error) {
	if len(b) == 0 {
		return "", errors.New("empty attachment")
	}
	ext, ok := sniffImageExt(b)
	if !ok {
		return "", fmt.Errorf("attachment is not a png/jpeg/webp image")
	}
	name := strings.TrimSpace(msgID)
	if name == "" {
		name = fmt.Sprintf("%d", time.Now().UnixNano())
	}
	dayDir := filepath.Join(chatImagesDir(), time.Now().UTC().Format("2006-01-02"))
	if err := os.MkdirAll(dayDir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dayDir, name+ext)
	if err := os.WriteFile(path, b, 0o644); err != nil {
		return "", err
	}
	return path, nil
}

// sniffImageExt maps the leading bytes of an image to its extension.
// Discord records only png/jpeg/webp attachments (internal/chat's
// attachFirstImage), but the bytes are the truth: a mislabeled upload
// still lands with an extension its content supports.
func sniffImageExt(b []byte) (string, bool) {
	switch {
	case len(b) >= 8 && string(b[:8]) == "\x89PNG\r\n\x1a\n":
		return ".png", true
	case len(b) >= 3 && b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF:
		return ".jpg", true
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return ".webp", true
	}
	return "", false
}

// analyzeImageAttachment is the DM pipeline in one call: download + save
// the attachment, describe it synchronously through the vision worker,
// and return the caption plus the saved path. The path comes back even on
// a describe failure (the file is on disk; a later round can still pick it
// up).
func analyzeImageAttachment(url, msgID string) (caption, path string, err error) {
	path, err = saveImageAttachment(url, msgID)
	if err != nil {
		return "", "", err
	}
	conn, err := queue.NewConn()
	if err != nil {
		return "", path, fmt.Errorf("message broker unreachable: %w", err)
	}
	defer conn.Close()
	res, err := hermes.CallCapability(conn, "image.describe", []string{path}, nil, imageDescribeTimeout)
	if err != nil {
		return "", path, err
	}
	if res.Status != queue.ResultOK {
		return "", path, fmt.Errorf("the vision worker reported %s: %s", res.Status, orDash(res.Error))
	}
	return hermes.CaptionFromResult(res), path, nil
}

// imageContextLine renders what Hermes sees for a DM that carried an
// image: the worker's caption plus the saved path (a round can re-analyze
// or quote it), then the owner's own words — empty when they sent the
// picture alone. Pure, so the wiring in handleMessage stays readable.
func imageContextLine(path, caption, content string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[The owner sent an image on Discord. Saved at %s. The vision worker (the brain itself has no vision) describes it as: %s]", path, caption)
	if c := strings.TrimSpace(content); c != "" {
		b.WriteString("\nThe owner says: " + c)
	}
	return b.String()
}

// orDash renders "" as "—" so a missing error is visible, not blank.
func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "—"
	}
	return s
}
