package dashboard

import "testing"

func TestSplitPlanDoc(t *testing.T) {
	tests := []struct {
		name       string
		src        string
		wantDesign string
		wantNotes  map[string]string
	}{
		{
			name:       "design only",
			src:        "## Goal\n\nBuild the thing.\n",
			wantDesign: "## Goal\n\nBuild the thing.",
			wantNotes:  map[string]string{},
		},
		{
			name:       "two pages",
			src:        "## Goal\n\nBuild it.\n\n# Page: home\n\nMock-up: /home/u/.local/share/jarvis/plans/plan-a-1/mockup-home.html\n\nBig button on top.\n\n# Page: settings\n\nMock-up: /x/mockup-settings.html\n\nTwo columns.\n",
			wantDesign: "## Goal\n\nBuild it.",
			wantNotes: map[string]string{
				"home":     "Big button on top.",
				"settings": "Two columns.",
			},
		},
		{
			name:       "empty page notes",
			src:        "Design.\n\n# Page: empty\n\nMock-up: /x/mockup-empty.html\n",
			wantDesign: "Design.",
			wantNotes:  map[string]string{"empty": ""},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			design, notes := splitPlanDoc(tt.src)
			if design != tt.wantDesign {
				t.Errorf("design = %q, want %q", design, tt.wantDesign)
			}
			if notes == nil {
				t.Fatal("splitPlanDoc returned a nil notes map")
			}
			if len(notes) != len(tt.wantNotes) {
				t.Errorf("len(notes) = %d, want %d", len(notes), len(tt.wantNotes))
			}
			for name, want := range tt.wantNotes {
				got, ok := notes[name]
				if !ok {
					t.Errorf("notes[%q] is missing", name)
					continue
				}
				if got != want {
					t.Errorf("notes[%q] = %q, want %q", name, got, want)
				}
			}
		})
	}
}
