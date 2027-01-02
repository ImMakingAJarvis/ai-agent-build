package elements

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"
)

const scriptSystemPrompt = `You write short spoken scripts for animated videos about the history of chemistry. Write for curious people aged 10 and up, in friendly spoken English, short sentences, no jargon. Return JSON only: an array of exactly 8 objects {"id","narration","fact_ids"}. Rules: 1 or 2 sentences per scene; 140 to 150 words in total; the first scene is a hook, the last is a closing line; every statement must be supported by the facts listed in that scene's fact_ids; use only fact ids that appear in the supplied facts.`

const scriptCheckSystemPrompt = `You check one narration line against the facts that support it. If every statement in the narration is supported by the facts, reply {"supported":true,"narration":""}. Otherwise rewrite the narration so it is fully supported, keeping 1 or 2 sentences and about the same length, and reply {"supported":false,"narration":"<the rewrite>"}. Return JSON only.`

// Scene is one narrated scene in an episode script.
type Scene struct {
	ID        string   `json:"id"`
	Narration string   `json:"narration"`
	FactIDs   []string `json:"fact_ids"`
}

// Fact is the script stage's view of a verified research fact.
type Fact struct {
	ID    string `json:"id"`
	Claim string `json:"claim"`
	Year  int    `json:"year"`
}

type scriptCheck struct {
	Supported bool   `json:"supported"`
	Narration string `json:"narration"`
}

type scriptBrain interface {
	AskJSON(ctx context.Context, system, user string, out any) error
}

// newScriptBrain is replaceable in tests so the stage does not need a live brain.
var newScriptBrain = func() scriptBrain { return NewBrain() }

func scriptSpaceAt(text string, index int) bool {
	if index >= len(text) {
		return true
	}
	r, _ := utf8.DecodeRuneInString(text[index:])
	return unicode.IsSpace(r)
}

func scriptASCIILetter(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func scriptDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

// scriptProtectedDot reports whether a dot belongs to an abbreviation or a
// decimal rather than ending a sentence.
func scriptProtectedDot(text string, dot int) bool {
	if dot > 0 && dot+1 < len(text) && scriptDigit(text[dot-1]) && scriptDigit(text[dot+1]) {
		return true
	}
	start := dot
	for start > 0 && scriptASCIILetter(text[start-1]) {
		start--
	}
	word := strings.ToLower(text[start:dot])
	switch word {
	case "dr", "mr", "mrs", "st", "ca":
		return true
	}
	return false
}

// sentenceCount counts punctuation followed by whitespace or the end of the
// string, while leaving abbreviations and decimal points intact.
func sentenceCount(text string) int {
	count := 0
	for i, r := range text {
		if r != '.' && r != '!' && r != '?' {
			continue
		}
		next := i + utf8.RuneLen(r)
		if next < len(text) && !scriptSpaceAt(text, next) {
			continue
		}
		if r == '.' && scriptProtectedDot(text, i) {
			continue
		}
		count++
	}
	return count
}

// validateScript checks the scene shape, narration, word budget, and fact
// references before a script is allowed into the episode.
func validateScript(scenes []Scene, facts []Fact) error {
	if len(scenes) != 8 {
		return fmt.Errorf("script: %d scenes, need 8", len(scenes))
	}
	knownFacts := make(map[string]struct{}, len(facts))
	for _, fact := range facts {
		knownFacts[fact.ID] = struct{}{}
	}

	total := 0
	for i, scene := range scenes {
		wantID := fmt.Sprintf("%02d", i+1)
		if scene.ID != wantID {
			return fmt.Errorf("script: scene %d id = %q, want %q", i+1, scene.ID, wantID)
		}
		if strings.TrimSpace(scene.Narration) == "" {
			return fmt.Errorf("script: scene %s has empty narration", scene.ID)
		}
		sentences := sentenceCount(scene.Narration)
		if sentences < 1 || sentences > 2 {
			return fmt.Errorf("script: scene %s has %d sentences, need 1 or 2", scene.ID, sentences)
		}
		total += len(strings.Fields(scene.Narration))
		for _, id := range scene.FactIDs {
			if _, ok := knownFacts[id]; !ok {
				return fmt.Errorf("script: scene %s uses unknown fact %q", scene.ID, id)
			}
		}
	}
	if total < 130 || total > 160 {
		return fmt.Errorf("script: %d words in total, need 130-160", total)
	}
	return nil
}

func scriptInitialUser(e *Episode, facts []Fact) string {
	data, _ := json.Marshal(facts)
	element := e.Slug
	if e.State != nil && e.State.Title != "" {
		element = fmt.Sprintf("%s (%s)", e.State.Title, e.Slug)
	}
	return fmt.Sprintf("Element: %s\nFacts (id, claim, year):\n%s", element, data)
}

func scriptCheckUser(scene Scene, facts []Fact) string {
	supporting := make([]Fact, 0, len(scene.FactIDs))
	for _, id := range scene.FactIDs {
		for _, fact := range facts {
			if fact.ID == id {
				supporting = append(supporting, fact)
				break
			}
		}
	}
	data, _ := json.Marshal(supporting)
	return fmt.Sprintf("Scene %s narration:\n%s\nSupporting facts (id, claim, year):\n%s", scene.ID, scene.Narration, data)
}

func loadScriptFacts(e *Episode) ([]Fact, error) {
	data, err := os.ReadFile(e.Path("facts.json"))
	if err != nil {
		return nil, fmt.Errorf("script: read facts.json: %w", err)
	}
	var facts []Fact
	if err := json.Unmarshal(data, &facts); err != nil {
		return nil, fmt.Errorf("script: decode facts.json: %w", err)
	}
	return facts, nil
}

func writeScript(e *Episode, scenes []Scene) error {
	data, err := json.MarshalIndent(scenes, "", "  ")
	if err != nil {
		return fmt.Errorf("script: encode script.json: %w", err)
	}
	tmp := e.Path("script.json.tmp")
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("script: write script.json: %w", err)
	}
	if err := os.Rename(tmp, e.Path("script.json")); err != nil {
		return fmt.Errorf("script: replace script.json: %w", err)
	}
	return nil
}

func runScript(ctx context.Context, e *Episode) error {
	if e == nil {
		return fmt.Errorf("script: episode is nil")
	}
	facts, err := loadScriptFacts(e)
	if err != nil {
		return err
	}
	brain := newScriptBrain()
	var scenes []Scene
	if err := brain.AskJSON(ctx, scriptSystemPrompt, scriptInitialUser(e, facts), &scenes); err != nil {
		return fmt.Errorf("script: initial brain call: %w", err)
	}
	if err := validateScript(scenes, facts); err != nil {
		return err
	}

	for i := range scenes {
		var check scriptCheck
		if err := brain.AskJSON(ctx, scriptCheckSystemPrompt, scriptCheckUser(scenes[i], facts), &check); err != nil {
			return fmt.Errorf("script: check scene %s: %w", scenes[i].ID, err)
		}
		if !check.Supported && check.Narration != "" {
			old := scenes[i].Narration
			scenes[i].Narration = check.Narration
			log.Printf("script: scene %s rewritten: %q -> %q", scenes[i].ID, old, check.Narration)
		}
	}
	if err := validateScript(scenes, facts); err != nil {
		return err
	}
	return writeScript(e, scenes)
}

func hasScript(e *Episode) bool {
	data, err := os.ReadFile(e.Path("script.json"))
	if err != nil {
		return false
	}
	var scenes []Scene
	if err := json.Unmarshal(data, &scenes); err != nil {
		return false
	}
	return len(scenes) == 8
}

func cleanScript(e *Episode) {
	_ = os.Remove(e.Path("script.json"))
}

func init() {
	registerStage("script", runScript, hasScript, cleanScript)
}
