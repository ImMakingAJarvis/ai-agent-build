package ghapp

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestTokenMint verifies the full flow: generate RSA key, write env/key
// files, run an httptest server that checks JWT signature and iss, returns
// installation id 7 and a token valid for 1 hour, then verify Token()
// returns it and writes the cache.
func TestTokenMint(t *testing.T) {
	// Generate RSA key pair.
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pub := &priv.PublicKey

	keyPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(priv),
	})

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "key.pem"), keyPEM, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "env"), []byte("GHAPP_ID=12345\nGHAPP_ORG=testorg\n"), 0600); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}

	// Start mock server.
	var serverHit bool
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serverHit = true
		authHeader := r.Header.Get("Authorization")
		if authHeader == "" {
			t.Error("missing Authorization header")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		jwt := authHeader[7:] // strip "Bearer "

		// Verify JWT signature and iss.
		if err := verifyJWT(jwt, pub, "12345"); err != nil {
			t.Errorf("JWT verification failed: %v", err)
			w.WriteHeader(http.StatusForbidden)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/orgs/testorg/installation":
			json.NewEncoder(w).Encode(map[string]any{"id": 7})
		case "/app/installations/7/access_tokens":
			exp := time.Now().UTC().Add(1 * time.Hour)
			json.NewEncoder(w).Encode(map[string]any{
				"token":      "ghs_mock_token_abc123",
				"expires_at": exp.Format(time.RFC3339),
			})
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()

	cfg.APIBase = ts.URL

	ctx := context.Background()
	tok, err := cfg.Token(ctx, ts.Client())
	if err != nil {
		t.Fatal(err)
	}
	if tok != "ghs_mock_token_abc123" {
		t.Errorf("got token %q, want %q", tok, "ghs_mock_token_abc123")
	}
	if !serverHit {
		t.Error("server was not hit")
	}

	// Verify cache file was written.
	data, err := os.ReadFile(filepath.Join(dir, "token.cache"))
	if err != nil {
		t.Fatal(err)
	}
	if len(data) == 0 {
		t.Error("cache file is empty")
	}
}

// TestTokenCacheHit verifies that a second call within the expiry window
// does not hit the server.
func TestTokenCacheHit(t *testing.T) {
	dir := t.TempDir()
	cacheFile := filepath.Join(dir, "token.cache")

	// Write a cache entry valid for 30 minutes.
	exp := time.Now().UTC().Add(30 * time.Minute).Unix()
	cacheLine := fmt.Sprintf("%d cached_token_xyz\n", exp)
	if err := os.WriteFile(cacheFile, []byte(cacheLine), 0600); err != nil {
		t.Fatal(err)
	}

	cfg := Config{
		AppID:   "12345",
		Org:     "testorg",
		KeyPath: filepath.Join(dir, "key.pem"),
		Cache:   cacheFile,
		APIBase: "http://should-not-be-called",
	}

	ctx := context.Background()
	tok, err := cfg.Token(ctx, http.DefaultClient)
	if err != nil {
		t.Fatal(err)
	}
	if tok != "cached_token_xyz" {
		t.Errorf("got token %q, want %q", tok, "cached_token_xyz")
	}
}

// TestTokenStaleCache verifies that a cache entry with only 2 minutes left
// causes a new mint.
func TestTokenStaleCache(t *testing.T) {
	// Generate RSA key pair.
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pub := &priv.PublicKey

	keyPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(priv),
	})

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "key.pem"), keyPEM, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "env"), []byte("GHAPP_ID=12345\nGHAPP_ORG=testorg\n"), 0600); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}

	// Write a stale cache entry (2 minutes left).
	cacheFile := filepath.Join(dir, "token.cache")
	exp := time.Now().UTC().Add(2 * time.Minute).Unix()
	cacheLine := fmt.Sprintf("%d stale_token\n", exp)
	if err := os.WriteFile(cacheFile, []byte(cacheLine), 0600); err != nil {
		t.Fatal(err)
	}

	// Start mock server.
	var serverHit bool
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serverHit = true
		authHeader := r.Header.Get("Authorization")
		jwt := authHeader[7:]
		if err := verifyJWT(jwt, pub, "12345"); err != nil {
			t.Errorf("JWT verification failed: %v", err)
			w.WriteHeader(http.StatusForbidden)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/orgs/testorg/installation":
			json.NewEncoder(w).Encode(map[string]any{"id": 7})
		case "/app/installations/7/access_tokens":
			exp := time.Now().UTC().Add(1 * time.Hour)
			json.NewEncoder(w).Encode(map[string]any{
				"token":      "fresh_token_after_stale_cache",
				"expires_at": exp.Format(time.RFC3339),
			})
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()

	cfg.APIBase = ts.URL

	ctx := context.Background()
	tok, err := cfg.Token(ctx, ts.Client())
	if err != nil {
		t.Fatal(err)
	}
	if tok != "fresh_token_after_stale_cache" {
		t.Errorf("got token %q, want %q", tok, "fresh_token_after_stale_cache")
	}
	if !serverHit {
		t.Error("server was not hit when cache was stale")
	}
}

// verifyJWT checks the JWT signature and the iss claim.
func verifyJWT(jwt string, pub *rsa.PublicKey, wantISS string) error {
	parts := splitJWT(jwt)
	if len(parts) != 3 {
		return fmt.Errorf("JWT has %d parts, want 3", len(parts))
	}

	headerB64, payloadB64, sigB64 := parts[0], parts[1], parts[2]

	header, err := base64.RawURLEncoding.DecodeString(headerB64)
	if err != nil {
		return err
	}
	var h map[string]any
	if err := json.Unmarshal(header, &h); err != nil {
		return err
	}
	if h["alg"] != "RS256" {
		return fmt.Errorf("alg is %v, want RS256", h["alg"])
	}

	payload, err := base64.RawURLEncoding.DecodeString(payloadB64)
	if err != nil {
		return err
	}
	var p map[string]any
	if err := json.Unmarshal(payload, &p); err != nil {
		return err
	}
	if p["iss"] != wantISS {
		return fmt.Errorf("iss is %v, want %s", p["iss"], wantISS)
	}

	// Verify signature.
	signingInput := []byte(headerB64 + "." + payloadB64)
	sig, err := base64.RawURLEncoding.DecodeString(sigB64)
	if err != nil {
		return err
	}
	hash := sha256.Sum256(signingInput)
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, hash[:], sig); err != nil {
		return fmt.Errorf("signature verification failed: %w", err)
	}

	return nil
}

func splitJWT(jwt string) []string {
	var parts []string
	start := 0
	for i := 0; i < len(jwt); i++ {
		if jwt[i] == '.' {
			parts = append(parts, jwt[start:i])
			start = i + 1
		}
	}
	parts = append(parts, jwt[start:])
	return parts
}

// TestTokenReadOnlyConfDir covers the review containers, which mount the App's
// conf dir read-only (rvb-4): the cache write must fail without failing the
// call, so the token still comes back and every call mints again.
func TestTokenReadOnlyConfDir(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(priv),
	})

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "key.pem"), keyPEM, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "env"), []byte("GHAPP_ID=12345\nGHAPP_ORG=testorg\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}

	var hits int
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/orgs/testorg/installation":
			json.NewEncoder(w).Encode(map[string]any{"id": 7})
		case "/app/installations/7/access_tokens":
			exp := time.Now().UTC().Add(1 * time.Hour)
			json.NewEncoder(w).Encode(map[string]any{
				"token":      "ghs_mock_token_abc123",
				"expires_at": exp.Format(time.RFC3339),
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()
	cfg.APIBase = ts.URL

	// Make the conf dir read-only, the way the container mounts it.
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	tok, err := cfg.Token(context.Background(), ts.Client())
	if err != nil {
		t.Fatalf("Token with a read-only conf dir: %v", err)
	}
	if tok != "ghs_mock_token_abc123" {
		t.Errorf("got token %q, want %q", tok, "ghs_mock_token_abc123")
	}
	if hits == 0 {
		t.Error("the API was not hit; the token should have been minted")
	}
	// A second call mints again: there is no cache to read.
	if _, err := cfg.Token(context.Background(), ts.Client()); err != nil {
		t.Fatalf("second Token: %v", err)
	}
	if hits != 4 {
		t.Errorf("API hits = %d, want 4 (two mints of installation + access token)", hits)
	}
}

// TestTokenMintNilClient is the regression test for the github-poller
// crash loop of 2026-12-21: main.newSource calls Token with a nil
// *http.Client, and on the mint path (no cached token) getInstallationID
// called hc.Do on the nil receiver, panicking the whole service before
// it ever reached "ready". Token must treat nil as http.DefaultClient.
func TestTokenMintNilClient(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	keyPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(priv),
	})
	if err := os.WriteFile(filepath.Join(dir, "key.pem"), keyPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "env"), []byte("GHAPP_ID=12345\nGHAPP_ORG=testorg\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/orgs/testorg/installation":
			json.NewEncoder(w).Encode(map[string]any{"id": 7})
		case "/app/installations/7/access_tokens":
			exp := time.Now().UTC().Add(1 * time.Hour)
			json.NewEncoder(w).Encode(map[string]any{
				"token":      "ghs_nil_client_token",
				"expires_at": exp.Format(time.RFC3339),
			})
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()
	cfg.APIBase = ts.URL

	tok, err := cfg.Token(context.Background(), nil) // nil client: must not panic
	if err != nil {
		t.Fatalf("Token with a nil client: %v", err)
	}
	if tok != "ghs_nil_client_token" {
		t.Errorf("got token %q, want %q", tok, "ghs_nil_client_token")
	}
}
