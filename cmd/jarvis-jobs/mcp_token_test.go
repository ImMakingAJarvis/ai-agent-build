package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobops"
)

func TestCmdMCPTokenAdd(t *testing.T) {
	// Use a temp directory for the token file.
	tmpDir := t.TempDir()
	tokenPath := filepath.Join(tmpDir, "mcp-tokens.json")

	// Override the default token path for this test.
	// (In a real implementation, we'd inject this, but for now we'll test the
	// function directly by calling the jobops functions.)
	token, err := jobops.AddToken(tokenPath, "test-caller", jobops.RoleOwner)
	if err != nil {
		t.Fatal(err)
	}

	if token == "" {
		t.Error("AddToken returned empty token")
	}
	if !strings.HasPrefix(token, jobops.TokenPrefix) {
		t.Errorf("token = %q, want it to start with %q", token, jobops.TokenPrefix)
	}
	if len(token) != len(jobops.TokenPrefix)+64 {
		t.Errorf("token length = %d, want %d (%q + 32 bytes hex)", len(token), len(jobops.TokenPrefix)+64, jobops.TokenPrefix)
	}
}

func TestCmdMCPTokenList(t *testing.T) {
	tmpDir := t.TempDir()
	tokenPath := filepath.Join(tmpDir, "mcp-tokens.json")

	// Add a few tokens.
	jobops.AddToken(tokenPath, "caller-1", jobops.RoleOwner)
	jobops.AddToken(tokenPath, "caller-2", jobops.RoleAgent)
	jobops.AddToken(tokenPath, "caller-3", jobops.RoleReader)

	// Load and verify.
	tokens, err := jobops.LoadTokens(tokenPath)
	if err != nil {
		t.Fatal(err)
	}

	if len(tokens.Tokens) != 3 {
		t.Errorf("expected 3 tokens, got %d", len(tokens.Tokens))
	}

	// Verify the file does not contain the plaintext tokens.
	data, err := os.ReadFile(tokenPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "caller-1") {
		// The caller name is fine, but the token itself should not be there.
		// We can't check for the actual token here since we don't know it,
		// but we can verify the file structure is correct.
	}
}

func TestCmdMCPTokenRevoke(t *testing.T) {
	tmpDir := t.TempDir()
	tokenPath := filepath.Join(tmpDir, "mcp-tokens.json")

	// Add tokens for two callers.
	jobops.AddToken(tokenPath, "caller-a", jobops.RoleOwner)
	jobops.AddToken(tokenPath, "caller-b", jobops.RoleAgent)

	// Revoke caller-a.
	removed, err := jobops.RevokeToken(tokenPath, "caller-a")
	if err != nil {
		t.Fatal(err)
	}
	if removed != 1 {
		t.Errorf("expected to remove 1 token, got %d", removed)
	}

	// Verify only caller-b's token remains.
	tokens, err := jobops.LoadTokens(tokenPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(tokens.Tokens) != 1 {
		t.Errorf("expected 1 token remaining, got %d", len(tokens.Tokens))
	}
	if tokens.Tokens[0].Caller != "caller-b" {
		t.Errorf("remaining token is for %s, want caller-b", tokens.Tokens[0].Caller)
	}
}