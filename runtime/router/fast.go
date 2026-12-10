package router

import (
	"regexp"
	"strings"
)

// FastClassify is the keyword pass the router takes before it asks the brain: it ports the pattern style of internal/hermes/fast_classify.go to work items and answers strong signals only; anything ambiguous is (Decision{}, false) so the caller falls through to the brain.
func FastClassify(title, instructions string) (Decision, bool) {
	text := strings.ToLower(title + "\n" + instructions)

	if imageGenRe.MatchString(text) && !negatedBefore(text, imageGenRe) {
		return Decision{Capability: "image.generate", Class: "background"}, true
	}
	if transcribeRe.MatchString(text) && !negatedBefore(text, transcribeRe) {
		return Decision{Capability: "audio.transcribe", Class: "background"}, true
	}
	if strings.HasPrefix(strings.TrimSpace(strings.ToLower(title)), "fix") || fixRe.MatchString(text) {
		return Decision{Class: "fix"}, true
	}
	return Decision{}, false
}

// imageGenRe: a create-verb and an image noun in the same sentence —
// "generate a poster", "make a photo of the render".
var imageGenRe = regexp.MustCompile(`\b(generate|create|make)\b[^.\n]*\b(image|photo|picture|poster|wallpaper|render)\b`)

// transcribeRe: a transcription verb and an audio noun in the same sentence.
var transcribeRe = regexp.MustCompile(`\b(transcribe|whisper)\b[^.\n]*\b(audio|recording|meeting|voice|mp3|m4a|wav)\b`)

// fixRe: words that describe something wrong with the work item.
var fixRe = regexp.MustCompile(`\b(broken|fails|failing|error|crash|regression)\b`)

// negationRe: hermes's guard, ported — "don't" or "do not" before the verb
// means the message is not a strong signal; the caller falls through.
var negationRe = regexp.MustCompile(`\b(don'?t|do\s+not|never|no|without)\b`)

// negatedBefore reports whether a negation occurs in the text before the
// pattern's first match, so "do not generate a photo" is left unknown.
func negatedBefore(text string, re *regexp.Regexp) bool {
	loc := re.FindStringIndex(text)
	if loc == nil {
		return false
	}
	return negationRe.MatchString(text[:loc[0]])
}