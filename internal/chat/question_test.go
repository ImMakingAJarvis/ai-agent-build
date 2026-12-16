package chat

import "testing"

func TestQuestionID(t *testing.T) {
	for in, want := range map[string]string{
		"🔴 **NEEDS-REPLY q-0a1b2c3d** — waiting": "q-0a1b2c3d",
		"✅ **ANSWERED q-0a1b2c3d**":              "q-0a1b2c3d",
		"job done: see NEEDS-REPLY q-0a1b2c3d":   "",
		"hello":                                  "",
	} {
		if got := QuestionID(in); got != want {
			t.Errorf("QuestionID(%q) = %q, want %q", in, got, want)
		}
	}
}
