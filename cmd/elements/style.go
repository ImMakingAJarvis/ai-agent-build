package elements

import (
	"fmt"
	"regexp"
	"strings"
)

const artStyle = "Cute storybook illustration, soft rounded shapes, thick clean outlines, gentle pastel colours, warm light, simple uncluttered background. All people are small rounded figures with smooth lavender skin, a round head, two black dot eyes and a small smile, with no nose and no other facial features. No text, no letters, no watermark."

// StylePrefix returns the fixed style shared by every image prompt.
func StylePrefix() string { return artStyle }

// StylePrompt prefixes a scene prompt without changing its text.
func StylePrompt(prompt string) string { return artStyle + "\n" + strings.TrimSpace(prompt) }

// ImageReport is the image stage's structured style check result.
type ImageReport struct {
	SkinLavender   bool     `json:"skin_lavender"`
	FacesSimple    bool     `json:"faces_simple"`
	TextPresent    bool     `json:"text_present"`
	MissingObjects []string `json:"missing_objects"`
	Notes          string   `json:"notes"`
}

var promptBanPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(race|races|racial|racism|racist|racists)\b`),
	regexp.MustCompile(`(?i)\b(ethnic|ethnicity|ethnicities|ethnics)\b`),
	regexp.MustCompile(`(?i)\b(asian|asians|african|africans|caucasian|caucasians|european|europeans|hispanic|hispanics|latino|latinos|latina|latinas)\b`),
	regexp.MustCompile(`(?i)\bblacks?\b`),
	// A colour is banned only when it describes skin. Hair colours such as
	// white, grey, and plum remain valid, and lavender skin is the fixed style.
	regexp.MustCompile(`(?i)\b(white|brown|dark|pale|fair|light|grey|gray|plum|pink|red|blue|green|yellow|orange|purple)[\s-]+skin(ned)?\b`),
	regexp.MustCompile(`(?i)\bskin[\s-]+tones?\b`),
	regexp.MustCompile(`(?i)\bskin[\s-]+colou?rs?\b`),
	regexp.MustCompile(`(?i)\bcomplexions?\b`),
	regexp.MustCompile(`(?i)\bbeard(ed|s)?\b`),
	regexp.MustCompile(`(?i)\b(moustache|mustache)(s|d)?\b`),
	regexp.MustCompile(`(?i)\bnos(e|es|ed|y|ey)\b`),
	regexp.MustCompile(`(?i)\beye ?brows?\b`),
	regexp.MustCompile(`(?i)\beye ?lashes?\b`),
	regexp.MustCompile(`(?i)\blips?\b`),
	regexp.MustCompile(`(?i)\bcheek ?bones?\b`),
	regexp.MustCompile(`(?i)\bwrinkl(e|es|ed)\b`),
	regexp.MustCompile(`(?i)\bfreckl(e|es|ed)\b`),
	regexp.MustCompile(`(?i)\btattoo(s|ed|ing)?\b`),
}

// CheckPrompt rejects prompts that mention prohibited people or features.
func CheckPrompt(prompt string) error {
	for _, pattern := range promptBanPatterns {
		if match := pattern.FindStringIndex(prompt); match != nil {
			return fmt.Errorf("prompt mentions race, ethnicity, skin tone or facial features (%q): rewrite it", prompt[match[0]:match[1]])
		}
	}
	return nil
}

// CheckImageReport validates the structured result of the image style check.
func CheckImageReport(rep ImageReport) error {
	var problems []string
	if !rep.SkinLavender {
		problems = append(problems, "figure skin is not lavender")
	}
	if !rep.FacesSimple {
		problems = append(problems, "face has features other than dot eyes and a smile")
	}
	if rep.TextPresent {
		problems = append(problems, "text or letters appear")
	}
	if len(rep.MissingObjects) > 0 {
		problems = append(problems, "missing objects: "+strings.Join(rep.MissingObjects, ", "))
	}
	if len(problems) > 0 {
		return fmt.Errorf("image report: %s", strings.Join(problems, "; "))
	}
	return nil
}
