package elements

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
)

const storyboardSystemPrompt = `You storyboard a short animated video. For each scene return {"image_prompt","motion_prompt","people","objects"}. image_prompt describes one still picture: the setting, the apparatus and the figures, in plain visual words, and never any text, letters, numbers or labels. motion_prompt is exactly one small action plus one slow camera move (for example "the bubbles rise slowly; the camera pushes in gently"). people lists every person in the picture by the name the scene uses (empty list when there are none); objects lists every named apparatus or object that must be visible. Do not describe race, ethnicity, skin tone, hair colour of real people, or facial features. Return JSON only, keyed by scene id.`

// StoryboardScene is one scene's image, motion, and named contents.
type StoryboardScene struct {
	ImagePrompt  string   `json:"image_prompt"`
	MotionPrompt string   `json:"motion_prompt"`
	People       []string `json:"people"`
	Objects      []string `json:"objects"`
}

type storyboardScriptScene struct {
	ID        string   `json:"id"`
	Narration string   `json:"narration"`
	FactIDs   []string `json:"fact_ids"`
}

type storyboardFact struct {
	ID    string `json:"id"`
	Claim string `json:"claim"`
	Year  int    `json:"year"`
}

type storyboardBrain interface {
	AskJSON(ctx context.Context, system, user string, out any) error
}

var newStoryboardBrain = func() storyboardBrain { return NewBrain() }

var storyboardForbiddenWords = regexp.MustCompile(`(?i)\b(letters|letter|text|label|caption|title|sign[[:space:]]+reading)\b`)
var storyboardThen = regexp.MustCompile(`(?i)\bthen\b`)

// storyboardPromptBody removes an optional fixed style prefix before validation.
// The prefix itself contains style words such as "no text" and "no nose".
func storyboardPromptBody(prompt string) (string, error) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return "", errors.New("prompt is empty")
	}
	prefix := StylePrefix()
	if strings.HasPrefix(prompt, prefix) {
		body := strings.TrimSpace(prompt[len(prefix):])
		if body == "" {
			return "", errors.New("scene prompt is empty")
		}
		return body, nil
	}
	return prompt, nil
}

func storyboardASCIILetter(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// storyboardHasQuotedString rejects double/backtick quotes and paired single
// quotes, while leaving an apostrophe inside an ordinary word alone.
func storyboardHasQuotedString(prompt string) bool {
	if strings.ContainsAny(prompt, "\"`") {
		return true
	}
	for i := 0; i < len(prompt); i++ {
		if prompt[i] != '\'' {
			continue
		}
		if i > 0 && i+1 < len(prompt) && storyboardASCIILetter(prompt[i-1]) && storyboardASCIILetter(prompt[i+1]) {
			continue
		}
		if strings.IndexByte(prompt[i+1:], '\'') >= 0 {
			return true
		}
	}
	return false
}

func validateStoryboardPromptBody(body, kind string) error {
	if match := storyboardForbiddenWords.FindString(body); match != "" {
		return fmt.Errorf("%s prompt contains forbidden word %q", kind, match)
	}
	if storyboardHasQuotedString(body) {
		return fmt.Errorf("%s prompt contains a quoted string", kind)
	}
	return CheckPrompt(body)
}

func validateStoryboardPrompt(prompt, kind string) error {
	body, err := storyboardPromptBody(prompt)
	if err != nil {
		return err
	}
	return validateStoryboardPromptBody(body, kind)
}

func validateStoryboardMotion(prompt string) error {
	body, err := storyboardPromptBody(prompt)
	if err != nil {
		return err
	}
	if err := validateStoryboardPromptBody(body, "motion"); err != nil {
		return err
	}
	if storyboardThen.MatchString(body) {
		return errors.New("motion prompt contains then")
	}
	if strings.Count(body, ";") > 1 {
		return errors.New("motion prompt contains more than one semicolon")
	}
	return nil
}

func validateStoryboardScene(scene StoryboardScene) error {
	if scene.People == nil {
		return errors.New("people must be present as an array")
	}
	if scene.Objects == nil {
		return errors.New("objects must be present as an array")
	}
	if err := validateStoryboardPrompt(scene.ImagePrompt, "image"); err != nil {
		return err
	}
	return validateStoryboardMotion(scene.MotionPrompt)
}

// validateStoryboard requires exactly the eight scene ids used by the script.
func validateStoryboard(scenes map[string]StoryboardScene) error {
	if len(scenes) != 8 {
		return fmt.Errorf("storyboard: got %d scenes, need 8", len(scenes))
	}
	for i := 1; i <= 8; i++ {
		id := fmt.Sprintf("%02d", i)
		scene, ok := scenes[id]
		if !ok {
			return fmt.Errorf("storyboard: scene %s: %w", id, errors.New("missing scene"))
		}
		if err := validateStoryboardScene(scene); err != nil {
			return fmt.Errorf("storyboard: scene %s: %w", id, err)
		}
	}
	return nil
}

func loadStoryboardInputs(e *Episode) ([]storyboardScriptScene, []storyboardFact, error) {
	scriptData, err := os.ReadFile(e.Path("script.json"))
	if err != nil {
		return nil, nil, fmt.Errorf("storyboard: read script.json: %w", err)
	}
	var script []storyboardScriptScene
	if err := json.Unmarshal(scriptData, &script); err != nil {
		return nil, nil, fmt.Errorf("storyboard: decode script.json: %w", err)
	}

	factsData, err := os.ReadFile(e.Path("facts.json"))
	if err != nil {
		return nil, nil, fmt.Errorf("storyboard: read facts.json: %w", err)
	}
	var facts []storyboardFact
	if err := json.Unmarshal(factsData, &facts); err != nil {
		return nil, nil, fmt.Errorf("storyboard: decode facts.json: %w", err)
	}
	return script, facts, nil
}

func storyboardUser(e *Episode, script []storyboardScriptScene, facts []storyboardFact) string {
	element := e.Slug
	if e.State != nil && e.State.Title != "" {
		element = fmt.Sprintf("%s (%s)", e.State.Title, e.Slug)
	}
	scriptJSON, _ := json.Marshal(script)
	factsJSON, _ := json.Marshal(facts)
	return fmt.Sprintf("Element: %s\nScript (id, narration, fact_ids):\n%s\nFacts (id, claim, year):\n%s", element, scriptJSON, factsJSON)
}

func writeStoryboard(e *Episode, scenes map[string]StoryboardScene) error {
	data, err := json.MarshalIndent(scenes, "", "  ")
	if err != nil {
		return fmt.Errorf("storyboard: encode storyboard.json: %w", err)
	}
	tmp := e.Path("storyboard.json.tmp")
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("storyboard: write storyboard.json: %w", err)
	}
	if err := os.Rename(tmp, e.Path("storyboard.json")); err != nil {
		return fmt.Errorf("storyboard: replace storyboard.json: %w", err)
	}
	return nil
}

func runStoryboard(ctx context.Context, e *Episode) error {
	if e == nil {
		return fmt.Errorf("storyboard: episode is nil")
	}
	script, facts, err := loadStoryboardInputs(e)
	if err != nil {
		return err
	}
	brain := newStoryboardBrain()
	var scenes map[string]StoryboardScene
	if err := brain.AskJSON(ctx, storyboardSystemPrompt, storyboardUser(e, script, facts), &scenes); err != nil {
		return fmt.Errorf("storyboard: brain call: %w", err)
	}
	if err := validateStoryboard(scenes); err != nil {
		return err
	}
	return writeStoryboard(e, scenes)
}

func hasStoryboard(e *Episode) bool {
	if e == nil {
		return false
	}
	data, err := os.ReadFile(e.Path("storyboard.json"))
	if err != nil {
		return false
	}
	var scenes map[string]StoryboardScene
	if err := json.Unmarshal(data, &scenes); err != nil || len(scenes) != 8 {
		return false
	}
	for i := 1; i <= 8; i++ {
		if _, ok := scenes[fmt.Sprintf("%02d", i)]; !ok {
			return false
		}
	}
	return true
}

func cleanStoryboard(e *Episode) {
	if e != nil {
		_ = os.Remove(e.Path("storyboard.json"))
	}
}

func init() {
	registerStage("storyboard", runStoryboard, hasStoryboard, cleanStoryboard)
}
