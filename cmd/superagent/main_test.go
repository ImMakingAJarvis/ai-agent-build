package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/superagent"
)

func TestGuardCheck(t *testing.T) {
	tests := []struct {
		name       string
		fixtures   string
		wantCode   int
		wantOutput string
	}{
		{
			name:       "blocked command matches",
			fixtures:   "block docker compose stop engine\n",
			wantCode:   0,
			wantOutput: "ok BLOCK",
		},
		{
			name:       "allowed command is blocked",
			fixtures:   "allow sudo ls\n",
			wantCode:   1,
			wantOutput: "expected ALLOW, blocked",
		},
		{
			name:       "blocked expectation is allowed",
			fixtures:   "block ls\n",
			wantCode:   1,
			wantOutput: "expected BLOCK, was allowed",
		},
		{
			name:       "bad fixture verb",
			fixtures:   "maybe ls\n",
			wantCode:   1,
			wantOutput: "bad fixture verb",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := &superagent.Guard{WorkDir: t.TempDir()}
			var out bytes.Buffer
			code := runGuardCheck(g, strings.NewReader(tt.fixtures), &out)
			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d", code, tt.wantCode)
			}
			if !strings.Contains(out.String(), tt.wantOutput) {
				t.Errorf("output %q does not contain %q", out.String(), tt.wantOutput)
			}
		})
	}
}
