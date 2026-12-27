// Package ghapp mints GitHub App installation tokens using the standard
// library only. It mirrors the behaviour of /usr/local/bin/ghapp-token so
// both can share the same conf dir and cache file.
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
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// cacheWriteWarn makes the "could not write the token cache" warning fire
// once per process: a read-only conf mount (the review containers mount
// the App's key dir ro) must not fail the call, and must not log on every
// review either.
var cacheWriteWarn sync.Once

const (
	defaultAPIBase = "https://api.github.com"
	// Token is considered fresh if it has more than 5 minutes left.
	cacheFreshMargin = 5 * time.Minute
)

// Config holds everything needed to mint and cache a GitHub App
// installation token.
type Config struct {
	AppID   string // GHAPP_ID
	Org     string // GHAPP_ORG
	KeyPath string // path to the PEM-encoded RSA private key
	Cache   string // path to the token cache file
	APIBase string // defaults to https://api.github.com
}

// LoadConfig reads <dir>/env (KEY=VALUE lines, # comments allowed) for
// GHAPP_ID and GHAPP_ORG, then sets KeyPath and Cache inside dir.
func LoadConfig(dir string) (Config, error) {
	env, err := readEnvFile(filepath.Join(dir, "env"))
	if err != nil {
		return Config{}, err
	}
	appID, ok := env["GHAPP_ID"]
	if !ok || appID == "" {
		return Config{}, fmt.Errorf("ghapp: GHAPP_ID not set in %s/env", dir)
	}
	org, ok := env["GHAPP_ORG"]
	if !ok || org == "" {
		return Config{}, fmt.Errorf("ghapp: GHAPP_ORG not set in %s/env", dir)
	}
	return Config{
		AppID:   appID,
		Org:     org,
		KeyPath: filepath.Join(dir, "key.pem"),
		Cache:   filepath.Join(dir, "token.cache"),
		APIBase: defaultAPIBase,
	}, nil
}

// Token returns a cached installation token when it has more than 5
// minutes left, otherwise mints a new one via the GitHub API. The new
// token is written to the cache file with mode 0600.
func (c Config) Token(ctx context.Context, hc *http.Client) (string, error) {
	// Callers may pass nil for "use the default" (github-poller and
	// review-worker do). A nil *http.Client is not the default — its Do
	// method dereferences the receiver and panics — so fall back here
	// instead of at every call site.
	if hc == nil {
		hc = http.DefaultClient
	}
	now := time.Now().UTC()

	// Try cache first.
	tok, exp, err := c.readCache(now)
	if err == nil && now.Add(cacheFreshMargin).Before(exp) {
		return tok, nil
	}

	// Mint a new token.
	jwt, err := c.signJWT(now)
	if err != nil {
		return "", fmt.Errorf("ghapp: sign JWT: %w", err)
	}

	instID, err := c.getInstallationID(ctx, hc, jwt)
	if err != nil {
		return "", fmt.Errorf("ghapp: get installation: %w", err)
	}

	token, expiresAt, err := c.createAccessToken(ctx, hc, jwt, instID)
	if err != nil {
		return "", fmt.Errorf("ghapp: create access token: %w", err)
	}

	// Write cache (best-effort; do not fail the call — a read-only mount
	// just means every call mints again).
	if err := c.writeCache(expiresAt, token); err != nil {
		cacheWriteWarn.Do(func() {
			log.Printf("ghapp: could not write the token cache %s: %v", c.Cache, err)
		})
	}

	return token, nil
}

// readCache reads the cache file and returns (token, expiry, error).
func (c Config) readCache(now time.Time) (tok string, exp time.Time, err error) {
	data, err := os.ReadFile(c.Cache)
	if err != nil {
		return "", time.Time{}, err
	}
	fields := strings.Fields(string(data))
	if len(fields) != 2 {
		return "", time.Time{}, fmt.Errorf("malformed cache file")
	}
	expUnix, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("parse cache expiry: %w", err)
	}
	return fields[1], time.Unix(expUnix, 0).UTC(), nil
}

// writeCache atomically writes "<exp> <token>" to the cache file with
// mode 0600.
func (c Config) writeCache(exp time.Time, token string) error {
	line := fmt.Sprintf("%d %s\n", exp.Unix(), token)
	tmp := c.Cache + ".tmp"
	if err := os.WriteFile(tmp, []byte(line), 0600); err != nil {
		return err
	}
	return os.Rename(tmp, c.Cache)
}

// signJWT creates an RS256 JWT signed with the private key at KeyPath.
func (c Config) signJWT(now time.Time) (string, error) {
	keyData, err := os.ReadFile(c.KeyPath)
	if err != nil {
		return "", err
	}
	return signJWTWithKey(keyData, c.AppID, now)
}

// signJWTWithKey signs a JWT with the given PEM key bytes.
func signJWTWithKey(keyPEM []byte, appID string, now time.Time) (string, error) {
	block, _ := pem.Decode(keyPEM)
	if block == nil {
		return "", fmt.Errorf("no PEM block found")
	}

	var privKey *rsa.PrivateKey
	// Try PKCS#8 first, then PKCS#1.
	if pk, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		rsaKey, ok := pk.(*rsa.PrivateKey)
		if !ok {
			return "", fmt.Errorf("PKCS#8 key is not RSA")
		}
		privKey = rsaKey
	} else if pk, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		privKey = pk
	} else {
		return "", fmt.Errorf("failed to parse key as PKCS#8 or PKCS#1: %w", err)
	}

	// Build header and payload.
	header := []byte(`{"alg":"RS256","typ":"JWT"}`)
	payload := []byte(fmt.Sprintf(`{"iat":%d,"exp":%d,"iss":"%s"}`,
		now.Add(-60*time.Second).Unix(),
		now.Add(540*time.Second).Unix(),
		appID))

	signingInput := b64URL(header) + "." + b64URL(payload)

	h := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(randReader(), privKey, crypto.SHA256, h[:])
	if err != nil {
		return "", fmt.Errorf("sign JWT: %w", err)
	}

	return signingInput + "." + b64URL(sig), nil
}

func b64URL(data []byte) string {
	return strings.TrimRight(base64.RawURLEncoding.EncodeToString(data), "=")
}

// getInstallationID fetches the installation ID for the org.
func (c Config) getInstallationID(ctx context.Context, hc *http.Client, jwt string) (string, error) {
	apiBase := c.APIBase
	if apiBase == "" {
		apiBase = defaultAPIBase
	}
	url := fmt.Sprintf("%s/orgs/%s/installation", apiBase, c.Org)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+jwt)
	req.Header.Set("Accept", "application/vnd.github+json")

	resp, err := hc.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(body))
	}

	var result struct {
		ID int64 `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", err
	}
	return strconv.FormatInt(result.ID, 10), nil
}

// createAccessToken creates a new installation access token.
func (c Config) createAccessToken(ctx context.Context, hc *http.Client, jwt string, instID string) (token string, expiresAt time.Time, err error) {
	apiBase := c.APIBase
	if apiBase == "" {
		apiBase = defaultAPIBase
	}
	url := fmt.Sprintf("%s/app/installations/%s/access_tokens", apiBase, instID)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, nil)
	if err != nil {
		return "", time.Time{}, err
	}
	req.Header.Set("Authorization", "Bearer "+jwt)
	req.Header.Set("Accept", "application/vnd.github+json")

	resp, err := hc.Do(req)
	if err != nil {
		return "", time.Time{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return "", time.Time{}, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(body))
	}

	var result struct {
		Token     string `json:"token"`
		ExpiresAt string `json:"expires_at"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", time.Time{}, err
	}
	if result.Token == "" {
		return "", time.Time{}, fmt.Errorf("empty token in response")
	}

	expiresAt, err = time.Parse(time.RFC3339, result.ExpiresAt)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("parse expires_at: %w", err)
	}

	return result.Token, expiresAt, nil
}

func randReader() io.Reader {
	return rand.Reader
}

// readEnvFile parses a simple KEY=VALUE file (# comments, blank lines).
func readEnvFile(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	env := make(map[string]string)
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if idx := strings.IndexByte(line, '='); idx > 0 {
			env[strings.TrimSpace(line[:idx])] = strings.TrimSpace(line[idx+1:])
		}
	}
	return env, nil
}
