package router

import "testing"

func TestFastClassify(t *testing.T) {
	cases := []struct {
		name         string
		title        string
		instructions string
		want         Decision
		wantOK       bool
	}{
		{
			name:         "image generate",
			title:        "Art request",
			instructions: "Please generate a poster image of the house",
			want:         Decision{Capability: "image.generate", Class: "background"},
			wantOK:       true,
		},
		{
			name:         "audio transcribe",
			title:        "Meeting notes",
			instructions: "Transcribe the recording from yesterday",
			want:         Decision{Capability: "audio.transcribe", Class: "background"},
			wantOK:       true,
		},
		{
			name:         "fix title prefix",
			title:        "Fix the login",
			instructions: "The login button rejects valid passwords",
			want:         Decision{Class: "fix"},
			wantOK:       true,
		},
		{
			name:         "fix keyword",
			title:        "Weekly report",
			instructions: "Investigate the crash in the scanner",
			want:         Decision{Class: "fix"},
			wantOK:       true,
		},
		{
			name:         "negated image request",
			title:        "Cleanup",
			instructions: "Do not generate a photo",
			want:         Decision{},
			wantOK:       false,
		},
		{
			name:         "plain task",
			title:        "Config",
			instructions: "Add a config key",
			want:         Decision{},
			wantOK:       false,
		},
		{
			name:         "lowercase keyword in instructions",
			title:        "Housekeeping",
			instructions: "please transcribe the voice memo",
			want:         Decision{Capability: "audio.transcribe", Class: "background"},
			wantOK:       true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := FastClassify(c.title, c.instructions)
			if ok != c.wantOK {
				t.Fatalf("FastClassify(%q, %q) ok = %v, want %v", c.title, c.instructions, ok, c.wantOK)
			}
			if ok && got != c.want {
				t.Fatalf("FastClassify(%q, %q) = %+v, want %+v", c.title, c.instructions, got, c.want)
			}
		})
	}
}