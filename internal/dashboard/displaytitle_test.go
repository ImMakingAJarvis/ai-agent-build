package dashboard

import "testing"

func TestDisplayTitle(t *testing.T) {
	tests := []struct {
		name  string
		title string
		id    string
		want  string
	}{
		{"a title wins", "fix the loop", "job-1", "fix the loop"},
		{"an empty title shows the id", "", "loopctl-1-c1", "loopctl-1-c1"},
		{"a blank title shows the id", "   ", "loopctl-1-c1", "loopctl-1-c1"},
		{"no title and no id", "", "", untitled},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := displayTitle(tc.title, tc.id); got != tc.want {
				t.Errorf("displayTitle(%q, %q) = %q, want %q", tc.title, tc.id, got, tc.want)
			}
		})
	}
}
