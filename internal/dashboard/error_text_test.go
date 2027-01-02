package dashboard

import "testing"

func TestErrorTextForDisplay(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{"localhost URL", "GET http://localhost:11434/v1", "GET historical loopback engine endpoint (port 11434)/v1"},
		{"loopback IP URL", "POST https://127.0.0.1:11434/v1/chat", "POST historical loopback engine endpoint (port 11434)/v1/chat"},
		{"case insensitive", "LOCALHOST:11434", "historical loopback engine endpoint (port 11434)"},
		{"other host", "http://example.test:11434/v1", "http://example.test:11434/v1"},
		{"other port", "localhost:8080", "localhost:8080"},
		{"port prefix", "127.0.0.1:114340", "127.0.0.1:114340"},
		{"embedded hostname", "notlocalhost:11434", "notlocalhost:11434"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := errorTextForDisplay(tc.input); got != tc.want {
				t.Fatalf("errorTextForDisplay(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}
