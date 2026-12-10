package fixmem

import (
	"fmt"
	"strings"
)

// hintsHeader is the first line of the hint section Hints builds: matches
// are hints for the fix child, never truth, and the child verifies each
// before relying on it (card l2-4-hint).
const hintsHeader = "Hints from past fixes (they are hints, not truth - verify each before relying on it):"

// symptomClipRunes is how many runes of a record's symptom Hints shows.
const symptomClipRunes = 200

// fixClipRunes is how many runes of a record's fix Hints shows.
const fixClipRunes = 500

// attemptClipRunes is how many runes of one failed attempt Hints shows.
const attemptClipRunes = 200

// maxHintAttempts is how many of a record's failed attempts Hints lists:
// the last three, oldest first.
const maxHintAttempts = 3

// reviewLine is the marker SymptomOf looks for in a fix child's
// instructions; the symptom is the lines that follow it, up to the line
// starting with makeChangesLine.
const reviewLine = "The reviewer requested changes:"

// makeChangesLine is the prefix of the line that ends the reviewer-reason
// section SymptomOf extracts.
const makeChangesLine = "Make these changes"

// clip runs keeps s to at most max runes, so a very long reviewer quote or
// fix cannot swamp the fix child's instructions (card l2-4-hint).
func clip(s string, max int) string {
	r := []rune(s)
	if len(r) > max {
		return string(r[:max])
	}
	return s
}

// Hints returns the exact text appended to a fix child's instructions for
// the matched records: nil or empty matches return the empty string.
// Otherwise the section starts with hintsHeader and carries one block per
// record, in the given order: a line '- <Symptom>' (clipped), the worked
// fix ('  worked: <Fix>', clipped, or '  worked: (none yet)' when Fix is
// empty), then — only when there are attempts — '  did not work:' followed
// by the last maxHintAttempts attempts, one per line as '  - <Fix>', and
// finally '  confidence: <Confidence>' with two decimals (card l2-4-hint).
func Hints(matches []Record) string {
	if len(matches) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(hintsHeader)
	b.WriteByte('\n')
	for _, rec := range matches {
		b.WriteString("- ")
		b.WriteString(clip(rec.Symptom, symptomClipRunes))
		b.WriteByte('\n')
		if rec.Fix == "" {
			b.WriteString("  worked: (none yet)\n")
		} else {
			b.WriteString("  worked: ")
			b.WriteString(clip(rec.Fix, fixClipRunes))
			b.WriteByte('\n')
		}
		if n := len(rec.Attempts); n > 0 {
			b.WriteString("  did not work:\n")
			if n > maxHintAttempts {
				rec.Attempts = rec.Attempts[n-maxHintAttempts:]
			}
			for _, a := range rec.Attempts {
				b.WriteString("  - ")
				b.WriteString(clip(a.Fix, attemptClipRunes))
				b.WriteByte('\n')
			}
		}
		fmt.Fprintf(&b, "  confidence: %.2f\n", rec.Confidence)
	}
	return b.String()
}

// SymptomOf reads the symptom back out of a fix child's instructions: it
// finds the line 'The reviewer requested changes:' and returns the lines
// between it and the line starting with 'Make these changes', joined with
// newlines and trimmed. Instructions without that section return the empty
// string (card l2-4-hint).
func SymptomOf(instructions string) string {
	lines := strings.Split(instructions, "\n")
	start := -1
	for i, line := range lines {
		if line == reviewLine {
			start = i
			break
		}
	}
	if start < 0 {
		return ""
	}
	var out []string
	for i := start + 1; i < len(lines); i++ {
		if strings.HasPrefix(lines[i], makeChangesLine) {
			break
		}
		out = append(out, lines[i])
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}