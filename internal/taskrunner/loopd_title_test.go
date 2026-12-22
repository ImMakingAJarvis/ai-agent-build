package taskrunner

import (
	"strings"
	"testing"
)

func TestLoopdTitle(t *testing.T) {
	long := strings.Repeat("é", 120)
	for _, tc := range []struct{ name, prompt, want string }{
		{"card prompt is titled by the card",
			cardPromptOpening + "\n\nEpic: Hermes front end\nTask 4: hrm-2: OpenAI paths on loopd\n\nWhat to build:\nx",
			"hrm-2: OpenAI paths on loopd"},
		{"card prompt without a header keeps its first line",
			cardPromptOpening + "\n\nWhat to build:\nTask 1: not the header", cardPromptOpening},
		{"other prompts keep the first line", "m9-3c: do the thing\nmore", "m9-3c: do the thing"},
		{"clipped by characters", long, strings.Repeat("é", 100)},
	} {
		if got := loopdTitle(tc.prompt); got != tc.want {
			t.Errorf("%s: loopdTitle = %q, want %q", tc.name, got, tc.want)
		}
	}
}
