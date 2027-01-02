package elements

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/facts"
)

const (
	defaultBrainURL     = "http://127.0.0.1:11434/v1"
	defaultBrainKeyFile = "~/.config/jarvis/brain.key"
	defaultBrainWait    = 15 * time.Second
	maxBrainAttempts    = 3
)

// Brain calls only the configured local OpenAI-compatible brain endpoint.
type Brain struct {
	URL, Key string
	Model    string
	HTTP     *http.Client
}

// NewBrain reads the local endpoint settings and the bearer key once.
func NewBrain() *Brain {
	model, _ := facts.Default().Get("brain.model")
	keyFile := expandBrainHome(envOr("ELEMENTS_BRAIN_KEY_FILE", defaultBrainKeyFile))
	key, err := os.ReadFile(keyFile)
	if err != nil {
		log.Printf("elements brain: key file %s unavailable (%v); sending no Authorization header", keyFile, err)
	}
	return &Brain{
		URL:   envOr("ELEMENTS_BRAIN_URL", defaultBrainURL),
		Key:   strings.TrimSpace(string(key)),
		Model: envOr("ELEMENTS_BRAIN_MODEL", model),
		HTTP:  http.DefaultClient,
	}
}

func expandBrainHome(path string) string {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = os.Getenv("HOME")
	}
	if home == "" {
		return path
	}
	if path == "~" {
		return home
	}
	return filepath.Join(home, path[2:])
}

// AskJSON is the stage-facing alias for Ask.
func (b *Brain) AskJSON(ctx context.Context, system, user string, out any) error {
	return b.Ask(ctx, system, user, out)
}

// stripFence removes Markdown fences and an optional leading json language word.
func stripFence(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "```") {
		s = strings.TrimSpace(strings.TrimPrefix(s, "```"))
	}
	if len(s) >= 4 && strings.EqualFold(s[:4], "json") {
		if len(s) == 4 || isBrainSpace(s[4]) || s[4] == '{' || s[4] == '[' {
			s = strings.TrimSpace(s[4:])
		}
	}
	if strings.HasSuffix(s, "```") {
		s = strings.TrimSpace(strings.TrimSuffix(s, "```"))
	}
	return strings.TrimSpace(s)
}

func isBrainSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r'
}

type brainMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type brainRequest struct {
	Model       string         `json:"model"`
	Messages    []brainMessage `json:"messages"`
	Stream      bool           `json:"stream"`
	Temperature float64        `json:"temperature"`
}

type brainCompletion struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
}

func brainWaitDuration() time.Duration {
	value := envOr("ELEMENTS_BRAIN_WAIT_S", "15")
	seconds, err := strconv.ParseFloat(value, 64)
	if err != nil || seconds < 0 {
		log.Printf("elements brain: invalid ELEMENTS_BRAIN_WAIT_S %q; using 15s", value)
		return defaultBrainWait
	}
	return time.Duration(seconds * float64(time.Second))
}

func waitForBrain(ctx context.Context) error {
	timer := time.NewTimer(brainWaitDuration())
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		if err := ctx.Err(); err != nil {
			return err
		}
		return nil
	}
}

// completion performs one HTTP request. A non-200 status is returned to Ask,
// which distinguishes swap-window responses from other HTTP failures.
func (b *Brain) completion(ctx context.Context, system, user string) ([]byte, int, error) {
	payload, err := json.Marshal(brainRequest{
		Model: b.Model,
		Messages: []brainMessage{
			{Role: "system", Content: system},
			{Role: "user", Content: user},
		},
		Stream:      false,
		Temperature: 0.2,
	})
	if err != nil {
		return nil, 0, err
	}
	endpoint := strings.TrimRight(b.URL, "/") + "/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if b.Key != "" {
		req.Header.Set("Authorization", "Bearer "+b.Key)
	}
	client := b.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, nil
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, 0, err
	}
	return body, resp.StatusCode, nil
}

// Ask makes at most three JSON attempts. Transport errors and 502/503 responses
// wait for the brain's swap window without consuming an attempt.
func (b *Brain) Ask(ctx context.Context, system, user string, out any) error {
	retryUser := user
	var lastErr error
	for attempt := 1; attempt <= maxBrainAttempts; attempt++ {
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			body, status, err := b.completion(ctx, system, retryUser)
			if err != nil {
				if ctxErr := ctx.Err(); ctxErr != nil {
					return ctxErr
				}
				log.Printf("elements brain: brain out, waiting for the window")
				if waitErr := waitForBrain(ctx); waitErr != nil {
					return waitErr
				}
				continue
			}
			if status == http.StatusBadGateway || status == http.StatusServiceUnavailable {
				log.Printf("elements brain: brain out, waiting for the window")
				if waitErr := waitForBrain(ctx); waitErr != nil {
					return waitErr
				}
				continue
			}
			if status != http.StatusOK {
				return fmt.Errorf("brain returned HTTP %d", status)
			}

			var completion brainCompletion
			if err := json.Unmarshal(body, &completion); err != nil {
				lastErr = fmt.Errorf("decode brain response: %w", err)
			} else if len(completion.Choices) == 0 {
				lastErr = fmt.Errorf("brain response has no choices")
			} else if completion.Choices[0].Message.Content == "" {
				lastErr = fmt.Errorf("brain response has empty content")
			} else if err := json.Unmarshal([]byte(stripFence(completion.Choices[0].Message.Content)), out); err != nil {
				lastErr = err
			} else {
				return nil
			}

			if attempt == maxBrainAttempts {
				return fmt.Errorf("brain reply was not valid JSON after %d attempts: %w", attempt, lastErr)
			}
			retryUser = fmt.Sprintf("%s\nYour previous reply was not valid JSON: %v. Reply with the JSON only.", user, lastErr)
			break
		}
	}
	return fmt.Errorf("brain reply was not valid JSON after %d attempts: %w", maxBrainAttempts, lastErr)
}
