package jobops

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAddTokenLookupRoundTrip(t *testing.T) {
	tmpDir := t.TempDir()
	tokenPath := filepath.Join(tmpDir, "tokens.json")

	// Add a token.
	token, err := AddToken(tokenPath, "test-caller", RoleOwner)
	if err != nil {
		t.Fatal(err)
	}

	if token == "" {
		t.Fatal("AddToken returned empty token")
	}
	if !strings.HasPrefix(token, TokenPrefix) {
		t.Errorf("token = %q, want it to start with %q", token, TokenPrefix)
	}
	if len(token) != len(TokenPrefix)+64 {
		t.Errorf("token length = %d, want %d (%q + 32 bytes hex)", len(token), len(TokenPrefix)+64, TokenPrefix)
	}

	// Load and look it up.
	tokens, err := LoadTokens(tokenPath)
	if err != nil {
		t.Fatal(err)
	}

	caller, ok := tokens.Lookup(token)
	if !ok {
		t.Fatal("Lookup failed for token that was just added")
	}
	if caller.ID != "test-caller" {
		t.Errorf("Caller.ID = %s, want test-caller", caller.ID)
	}
	if caller.Role != RoleOwner {
		t.Errorf("Caller.Role = %s, want owner", caller.Role)
	}
}

func TestAddTokenWrongTokenFails(t *testing.T) {
	tmpDir := t.TempDir()
	tokenPath := filepath.Join(tmpDir, "tokens.json")

	_, err := AddToken(tokenPath, "test-caller", RoleAgent)
	if err != nil {
		t.Fatal(err)
	}

	tokens, err := LoadTokens(tokenPath)
	if err != nil {
		t.Fatal(err)
	}

	// Try to look up a wrong token.
	_, ok := tokens.Lookup("this-is-not-a-valid-token")
	if ok {
		t.Error("Lookup succeeded for wrong token")
	}

	// Try with a slightly different valid-length token.
	_, ok = tokens.Lookup(strings.Repeat("a", 64))
	if ok {
		t.Error("Lookup succeeded for wrong 64-char token")
	}
}

func TestAddTokenFileMode(t *testing.T) {
	tmpDir := t.TempDir()
	tokenPath := filepath.Join(tmpDir, "tokens.json")

	_, err := AddToken(tokenPath, "test-caller", RoleOwner)
	if err != nil {
		t.Fatal(err)
	}

	// Check the file mode is 0600.
	info, err := os.Stat(tokenPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Errorf("token file mode = %o, want 0600", info.Mode().Perm())
	}
}

func TestAddTokenNeverStoresToken(t *testing.T) {
	tmpDir := t.TempDir()
	tokenPath := filepath.Join(tmpDir, "tokens.json")

	token, err := AddToken(tokenPath, "secret-caller", RoleOwner)
	if err != nil {
		t.Fatal(err)
	}

	// Read the raw file and check that the token does not appear.
	data, err := os.ReadFile(tokenPath)
	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(string(data), token) {
		t.Error("token file contains the bearer token in plaintext")
	}

	// Verify it contains the hash instead.
	var tokens Tokens
	if err := json.Unmarshal(data, &tokens); err != nil {
		t.Fatal(err)
	}
	if len(tokens.Tokens) != 1 {
		t.Fatalf("expected 1 token, got %d", len(tokens.Tokens))
	}
	if tokens.Tokens[0].SHA256 == "" {
		t.Error("token has no SHA256")
	}
	if len(tokens.Tokens[0].SHA256) != 64 {
		t.Errorf("SHA256 length = %d, want 64", len(tokens.Tokens[0].SHA256))
	}
}

func TestRevokeToken(t *testing.T) {
	tmpDir := t.TempDir()
	tokenPath := filepath.Join(tmpDir, "tokens.json")

	// Add two tokens for the same caller and one for a different caller.
	token1, err := AddToken(tokenPath, "caller-a", RoleOwner)
	if err != nil {
		t.Fatal(err)
	}
	token2, err := AddToken(tokenPath, "caller-a", RoleAgent)
	if err != nil {
		t.Fatal(err)
	}
	token3, err := AddToken(tokenPath, "caller-b", RoleReader)
	if err != nil {
		t.Fatal(err)
	}

	// Revoke caller-a's tokens.
	removed, err := RevokeToken(tokenPath, "caller-a")
	if err != nil {
		t.Fatal(err)
	}
	if removed != 2 {
		t.Errorf("RevokeToken removed %d tokens, want 2", removed)
	}

	// Verify caller-a's tokens no longer work.
	tokens, err := LoadTokens(tokenPath)
	if err != nil {
		t.Fatal(err)
	}

	_, ok := tokens.Lookup(token1)
	if ok {
		t.Error("revoked token1 still works")
	}
	_, ok = tokens.Lookup(token2)
	if ok {
		t.Error("revoked token2 still works")
	}

	// Verify caller-b's token still works.
	caller, ok := tokens.Lookup(token3)
	if !ok {
		t.Error("caller-b's token was revoked when it should not have been")
	}
	if caller.ID != "caller-b" {
		t.Errorf("Caller.ID = %s, want caller-b", caller.ID)
	}
}

func TestRevokeTokenNonexistentCaller(t *testing.T) {
	tmpDir := t.TempDir()
	tokenPath := filepath.Join(tmpDir, "tokens.json")

	_, err := AddToken(tokenPath, "test-caller", RoleOwner)
	if err != nil {
		t.Fatal(err)
	}

	removed, err := RevokeToken(tokenPath, "nonexistent-caller")
	if err != nil {
		t.Fatal(err)
	}
	if removed != 0 {
		t.Errorf("RevokeToken removed %d tokens for nonexistent caller, want 0", removed)
	}
}

func TestLoadTokensNonexistent(t *testing.T) {
	tmpDir := t.TempDir()
	tokenPath := filepath.Join(tmpDir, "nonexistent.json")

	tokens, err := LoadTokens(tokenPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(tokens.Tokens) != 0 {
		t.Errorf("LoadTokens on nonexistent file returned %d tokens, want 0", len(tokens.Tokens))
	}
}

func TestMultipleTokensSameCaller(t *testing.T) {
	tmpDir := t.TempDir()
	tokenPath := filepath.Join(tmpDir, "tokens.json")

	// Add three tokens for the same caller.
	token1, _ := AddToken(tokenPath, "multi-caller", RoleOwner)
	token2, _ := AddToken(tokenPath, "multi-caller", RoleAgent)
	token3, _ := AddToken(tokenPath, "multi-caller", RoleReader)

	tokens, err := LoadTokens(tokenPath)
	if err != nil {
		t.Fatal(err)
	}

	if len(tokens.Tokens) != 3 {
		t.Fatalf("expected 3 tokens, got %d", len(tokens.Tokens))
	}

	// All three should work.
	for i, token := range []string{token1, token2, token3} {
		caller, ok := tokens.Lookup(token)
		if !ok {
			t.Errorf("token %d failed lookup", i)
		}
		if caller.ID != "multi-caller" {
			t.Errorf("token %d has wrong caller: %s", i, caller.ID)
		}
	}
}

// TestLookupAcceptsUnprefixedLegacyToken: a token minted before TokenPrefix
// existed was stored as the sha256 of a bare 64-character hex string. Lookup
// hashes whatever the client sends and never checks the prefix, so that old
// token must still resolve — this is the backwards-compatibility contract
// AddToken's prefix change depends on.
func TestLookupAcceptsUnprefixedLegacyToken(t *testing.T) {
	tmpDir := t.TempDir()
	tokenPath := filepath.Join(tmpDir, "tokens.json")

	const legacyToken = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	legacyHash := sha256.Sum256([]byte(legacyToken))
	store := Tokens{Tokens: []Token{{
		SHA256:  hex.EncodeToString(legacyHash[:]),
		Caller:  "legacy-caller",
		Role:    RoleOwner,
		Created: time.Now().UTC().Format(time.RFC3339),
	}}}
	data, err := json.MarshalIndent(store, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tokenPath, data, 0600); err != nil {
		t.Fatal(err)
	}

	tokens, err := LoadTokens(tokenPath)
	if err != nil {
		t.Fatal(err)
	}
	caller, ok := tokens.Lookup(legacyToken)
	if !ok {
		t.Fatal("Lookup failed for a legacy un-prefixed token")
	}
	if caller.ID != "legacy-caller" {
		t.Errorf("Caller.ID = %s, want legacy-caller", caller.ID)
	}
	if caller.Role != RoleOwner {
		t.Errorf("Caller.Role = %s, want owner", caller.Role)
	}
}