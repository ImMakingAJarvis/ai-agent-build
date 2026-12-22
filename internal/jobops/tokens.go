package jobops

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// TokenPrefix marks a token as one this package minted: every token
// AddToken generates starts with it, so a secret scanner (or a human
// skimming a config file) can tell a Jarvis jobs-MCP bearer token from
// any other 64-character string at a glance. Lookup does not check it —
// it hashes whatever the client sends — so tokens minted before this
// prefix existed keep working unchanged.
const TokenPrefix = "jmcp_"

// Token is one entry in the token store: the sha256 of the bearer token, the
// caller identity, the role it carries, and when it was created.
type Token struct {
	SHA256  string `json:"sha256"`
	Caller  string `json:"caller"`
	Role    Role   `json:"role"`
	Created string `json:"created"`
}

// Tokens is the token store file: a list of tokens.
type Tokens struct {
	Tokens []Token `json:"tokens"`
}

// LoadTokens reads the token store from the given path. If the file does not
// exist, it returns an empty Tokens (not an error).
func LoadTokens(path string) (Tokens, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Tokens{}, nil
		}
		return Tokens{}, err
	}

	var t Tokens
	if err := json.Unmarshal(data, &t); err != nil {
		return Tokens{}, fmt.Errorf("parsing token file: %w", err)
	}
	return t, nil
}

// Lookup finds a token by its bearer string. The bearer is hashed with SHA256
// and compared in constant time to every stored hash. Returns the Caller and
// true if found, or an empty Caller and false if not.
//
// It does not check TokenPrefix: whatever the client sends is hashed as-is
// and matched against whatever was stored, prefix or no prefix. That is what
// keeps tokens minted before TokenPrefix existed working — their stored hash
// is of the bare 64-character string, and a client still sending that bare
// string matches it exactly as before.
func (t Tokens) Lookup(bearer string) (Caller, bool) {
	h := sha256.Sum256([]byte(bearer))
	bearerHash := hex.EncodeToString(h[:])

	for _, tok := range t.Tokens {
		// Constant-time comparison of the hashes.
		if subtle.ConstantTimeCompare([]byte(bearerHash), []byte(tok.SHA256)) == 1 {
			return Caller{
				ID:   tok.Caller,
				Role: tok.Role,
			}, true
		}
	}
	return Caller{}, false
}

// AddToken generates a new token for the given caller and role, stores it in
// the file at path, and returns the bearer token. The token is TokenPrefix +
// 32 random bytes hex-encoded (64 characters, 69 total) — see TokenPrefix for
// why. The file is written atomically with mode 0600.
func AddToken(path, caller string, role Role) (token string, err error) {
	// Generate 32 random bytes.
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generating token: %w", err)
	}
	token = TokenPrefix + hex.EncodeToString(buf)

	// Hash it for storage.
	h := sha256.Sum256([]byte(token))
	hash := hex.EncodeToString(h[:])

	// Load existing tokens.
	tokens, err := LoadTokens(path)
	if err != nil {
		return "", err
	}

	// Append the new token.
	tokens.Tokens = append(tokens.Tokens, Token{
		SHA256:  hash,
		Caller:  caller,
		Role:    role,
		Created: time.Now().UTC().Format(time.RFC3339),
	})

	// Ensure the directory exists.
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return "", err
	}

	// Write atomically: write to a temp file, then rename.
	tmp := path + ".tmp"
	data, err := json.MarshalIndent(tokens, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return "", err
	}

	return token, nil
}

// RevokeToken removes all tokens for the given caller. Returns the number of
// tokens removed.
func RevokeToken(path, caller string) (int, error) {
	tokens, err := LoadTokens(path)
	if err != nil {
		return 0, err
	}

	original := len(tokens.Tokens)
	filtered := make([]Token, 0, original)
	for _, tok := range tokens.Tokens {
		if tok.Caller != caller {
			filtered = append(filtered, tok)
		}
	}
	removed := original - len(filtered)

	if removed == 0 {
		return 0, nil
	}

	tokens.Tokens = filtered

	// Write atomically.
	tmp := path + ".tmp"
	data, err := json.MarshalIndent(tokens, "", "  ")
	if err != nil {
		return 0, err
	}
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return 0, err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return 0, err
	}

	return removed, nil
}

// DefaultTokenPath returns the default path for the MCP token store:
// ~/.config/jarvis/mcp-tokens.json.
func DefaultTokenPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "/home/agent"
	}
	return filepath.Join(home, ".config", "jarvis", "mcp-tokens.json")
}