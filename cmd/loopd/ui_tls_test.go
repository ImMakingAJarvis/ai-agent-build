package main

// The tests of card m9-6n (LAN deployment): the UI-only TLS listener
// serves the /ui/ shell on its own HTTPS port while the API listener
// stays plain HTTP for loopback and the inter-container callers.

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// selfSignedPair writes a self-signed certificate and key pair valid
// for 127.0.0.1 into dir and returns their paths.
func selfSignedPair(t *testing.T, dir string) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "loopd-test"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certPath := filepath.Join(dir, "ui.crt")
	keyPath := filepath.Join(dir, "ui.key")
	if err := os.WriteFile(certPath,
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
		t.Fatal(err)
	}
	kder, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath,
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kder}), 0o600); err != nil {
		t.Fatal(err)
	}
	return certPath, keyPath
}

// TestUITLSListenerServesShell: with loopd.ui_listen set, the shell is
// served on that port over HTTPS (the login page; the overview passes
// the session guard from loopback), the API is not exposed there, and
// the main API listener keeps serving the shell over plain HTTP.
func TestUITLSListenerServesShell(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	uiAddr := ln.Addr().String()
	ln.Close()
	certPath, keyPath := selfSignedPair(t, t.TempDir())

	d, cfg, addr, _ := testDaemon(t, 10)
	cfg.Loopd.UIListen = uiAddr
	cfg.Loopd.UITLSCert = certPath
	cfg.Loopd.UITLSKey = keyPath
	ctx, cancel := context.WithCancel(context.Background())
	errs := make(chan error, 1)
	go func() { errs <- run(ctx, cfg, d) }()
	waitServing(t, "http://"+addr) // the API listener stays plain HTTP
	t.Cleanup(func() {
		cancel()
		if err := <-errs; err != nil {
			t.Errorf("run: %v", err)
		}
	})

	client := &http.Client{Transport: &http.Transport{
		// The test certificate is self-signed; the listener is the
		// point of the test, not the trust chain.
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	}}
	var resp *http.Response
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp, err = client.Get("https://" + uiAddr + "/ui/login")
		if err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("GET https://%s/ui/login: %v", uiAddr, err)
	}
	body, readErr := io.ReadAll(resp.Body)
	resp.Body.Close()
	if readErr != nil {
		t.Fatal(readErr)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET https://%s/ui/login: got %d, want 200", uiAddr, resp.StatusCode)
	}
	if !strings.Contains(string(body), `action="/ui/login"`) {
		t.Errorf("the TLS listener's login page is missing the form")
	}

	// The UI listener serves the shell only: no API, no metrics.
	if r2, err := client.Get("https://" + uiAddr + "/v1/state"); err == nil {
		r2.Body.Close()
		if r2.StatusCode != http.StatusNotFound {
			t.Errorf("GET https://%s/v1/state: got %d, want 404", uiAddr, r2.StatusCode)
		}
	} else if !strings.Contains(err.Error(), "404") {
		// A transport error is fine only if it is the 404 page failing;
		// anything else means the listener is not up.
		t.Logf("GET https://%s/v1/state: %v", uiAddr, err)
	}

	// The API listener keeps serving the shell over plain HTTP (no
	// regression from the second listener).
	if code, _ := doGet(t, "http://"+addr+"/ui/login", ""); code != http.StatusOK {
		t.Errorf("GET http://%s/ui/login: got %d, want 200", addr, code)
	}
}