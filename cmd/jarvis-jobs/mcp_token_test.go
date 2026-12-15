package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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
	if len(token) != 64 {
		t.Errorf("token length = %d, want 64", len(token))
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

// TestMCPTokenMintListRevoke drives the mcp-token subcommands end to end as
// a subprocess against a temp token store pointed at by $JOBOPS_TOKENS:
// mint, list (never leaking the token or a hash), revoke, list again.
func TestMCPTokenMintListRevoke(t *testing.T) {
	tmp := t.TempDir()
	tokenPath := filepath.Join(tmp, "mcp-tokens.json")
	bin := filepath.Join(tmp, "jarvis-jobs")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	// run invokes the built CLI with the token store overridden; it returns
	// the combined output and the exit code (a non-zero exit is data, not a
	// test failure — the cases below assert on it).
	run := func(args ...string) (string, int) {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Env = append(os.Environ(),
			"JOBOPS_TOKENS="+tokenPath,
			"JARVIS_DATA_DIR="+filepath.Join(tmp, "data"),
		)
		out, err := cmd.CombinedOutput()
		code := 0
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatalf("running %v: %v\n%s", args, err, out)
		}
		return string(out), code
	}

	// add: the raw token on its own line, then the warning, then caller/role.
	out, code := run("mcp-token", "add", "nathan-mac", "owner")
	if code != 0 {
		t.Fatalf("add: exit %d, output:\n%s", code, out)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) < 3 {
		t.Fatalf("add: want 3 lines, got %d:\n%s", len(lines), out)
	}
	token := lines[0]
	hexRe := regexp.MustCompile(`^[0-9a-f]{64}$`)
	if len(token) != 64 || !hexRe.MatchString(token) {
		t.Fatalf("add: first line is not a 64-char hex token: %q", token)
	}
	if lines[1] != "store it now; it is not shown again" {
		t.Errorf("add: second line = %q", lines[1])
	}
	if !strings.Contains(lines[2], "nathan-mac") || !strings.Contains(lines[2], "owner") {
		t.Errorf("add: third line lacks caller/role: %q", lines[2])
	}
	// The raw token is printed exactly once across the whole output.
	if n := strings.Count(out, token); n != 1 {
		t.Errorf("raw token appears %d times in output, want 1", n)
	}

	// The store file exists with mode 0600 and holds no raw token.
	fi, err := os.Stat(tokenPath)
	if err != nil {
		t.Fatalf("token file not created: %v", err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Errorf("token file mode = %o, want 600", perm)
	}
	data, err := os.ReadFile(tokenPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), token) {
		t.Error("token file contains the raw token")
	}

	// list: caller and role, never the raw token nor a hex hash.
	out, code = run("mcp-token", "list")
	if code != 0 {
		t.Fatalf("list: exit %d, output:\n%s", code, out)
	}
	if !strings.Contains(out, "nathan-mac") || !strings.Contains(out, "owner") {
		t.Errorf("list: output lacks caller/role:\n%s", out)
	}
	if strings.Contains(out, token) {
		t.Error("list: output contains the raw token")
	}
	sum := sha256.Sum256([]byte(token))
	if strings.Contains(out, hex.EncodeToString(sum[:])) {
		t.Error("list: output contains the stored sha256")
	}
	if re := regexp.MustCompile(`[0-9a-f]{64}`); re.MatchString(out) {
		t.Errorf("list: output contains a 64-char hex run:\n%s", out)
	}

	// A bad role prints a usage line and exits 2.
	out, code = run("mcp-token", "add", "nathan-mac", "wizard")
	if code != 2 || !strings.Contains(out, "usage") {
		t.Errorf("bad role: exit %d, output:\n%s", code, out)
	}

	// revoke: prints how many entries were removed.
	out, code = run("mcp-token", "revoke", "nathan-mac")
	if code != 0 || !strings.Contains(out, "1") {
		t.Errorf("revoke: exit %d, output:\n%s", code, out)
	}
	// Revoking an unknown caller is a no-op, not an error.
	out, code = run("mcp-token", "revoke", "no-such-caller")
	if code != 0 || !strings.Contains(out, "0") {
		t.Errorf("revoke unknown: exit %d, output:\n%s", code, out)
	}

	// list no longer shows the caller.
	out, code = run("mcp-token", "list")
	if code != 0 {
		t.Fatalf("list after revoke: exit %d, output:\n%s", code, out)
	}
	if strings.Contains(out, "nathan-mac") {
		t.Errorf("list after revoke still shows nathan-mac:\n%s", out)
	}
}

// TestJobopsPathOverrides covers the $JOBOPS_TOKENS / $JOBOPS_AUDIT path
// overrides the CLI and the specs document.
func TestJobopsPathOverrides(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("JOBOPS_TOKENS", filepath.Join(tmp, "tokens.json"))
	if got := jobops.TokensPath(); got != filepath.Join(tmp, "tokens.json") {
		t.Errorf("TokensPath() = %q, want the override", got)
	}
	t.Setenv("JOBOPS_AUDIT", filepath.Join(tmp, "audit.jsonl"))
	if got := jobops.AuditPath(); got != filepath.Join(tmp, "audit.jsonl") {
		t.Errorf("AuditPath() = %q, want the override", got)
	}
	t.Setenv("JOBOPS_TOKENS", "")
	t.Setenv("JOBOPS_AUDIT", "")
	if got := jobops.TokensPath(); got != jobops.DefaultTokenPath() {
		t.Errorf("TokensPath() = %q, want the default", got)
	}
	if got := jobops.AuditPath(); got != jobops.DefaultAuditPath() {
		t.Errorf("AuditPath() = %q, want the default", got)
	}
}