package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	crand "crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/api"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/llamacpp"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/moe"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/vllm"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/loop"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/redact"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/sched"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/slot"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/tools"
)

// fakeLoop is a loop the tests drive: Step counts itself and, when
// blockCh is set, blocks until the test closes it — a tick that keeps
// running through the drain, like a real one.
type fakeLoop struct {
	mu      sync.Mutex
	steps   int
	blockCh chan struct{}
}

func (f *fakeLoop) Step(context.Context) (bool, error) {
	f.mu.Lock()
	f.steps++
	block := f.blockCh
	f.mu.Unlock()
	if block != nil {
		<-block // a running tick does not stop for the drain.
	}
	return false, nil
}

func (f *fakeLoop) stepCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.steps
}

func (f *fakeLoop) IdleWhileReady() time.Duration { return 0 }
func (f *fakeLoop) Submit(string) error           { return nil }
func (f *fakeLoop) HandleOpDone(string, string, ops.Result) error {
	return nil
}
func (f *fakeLoop) HandleApprovalDecided(string, string) error { return nil }
func (f *fakeLoop) HandleUserMessage(string) error             { return nil }

// blockTool blocks until its context ends: an op that is still running
// when the shutdown deadline comes.
type blockTool struct{}

func (blockTool) Spec() ops.Spec {
	return ops.Spec{
		Name:        "block",
		Description: "blocks until the context ends",
		Schema:      json.RawMessage(`{"type":"object"}`),
		Class:       ops.Long,
	}
}

func (blockTool) Run(ctx context.Context, _ ops.Call, _ func()) ops.Result {
	<-ctx.Done()
	return ops.Result{Status: "cancelled", Error: "context done"}
}

// testDaemon builds a deps run can drive: a real store in a temp dir, an
// empty registry, a 0600 token file ("test-token"), and a listen address
// on a free 127.0.0.1 port. It returns the fake loop so a test can make
// its ticks block.
func testDaemon(t *testing.T, graceSeconds int) (deps, config.Config, string, *fakeLoop) {
	t.Helper()
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte("test-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()

	cfg := config.Default()
	cfg.Loopd.TokenFile = token
	cfg.Loopd.Listen = addr
	cfg.Loopd.ShutdownGraceSeconds = graceSeconds
	_, reg := loop.NewMetrics()
	fl := &fakeLoop{}
	return deps{
		store:    store,
		runner:   &ops.Runner{Registry: ops.NewRegistry(), Timeouts: map[ops.Class]time.Duration{}},
		broker:   api.NewBroker(16),
		drainer:  api.NewDrainer(),
		redactor: redact.New(nil),
		loop:     fl,
		metrics:  reg,
	}, cfg, addr, fl
}

// waitServing polls /healthz until the daemon answers 200.
func waitServing(t *testing.T, base string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get(base + "/healthz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the daemon did not come up")
}

// waitForSteps waits until the fake loop has started n ticks.
func waitForSteps(t *testing.T, fl *fakeLoop, n int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for fl.stepCount() < n && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if fl.stepCount() < n {
		t.Fatalf("the scheduler started only %d tick(s), wanted %d", fl.stepCount(), n)
	}
}

// doGet performs a GET and returns the status code and body.
func doGet(t *testing.T, url, auth string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// TestStartFailsWithBadTokenFile: an unusable token file (missing,
// empty, or group/other readable) fails the start — run returns an error
// before anything is served.
func TestStartFailsWithBadTokenFile(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, data []byte, mode os.FileMode) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, data, mode); err != nil {
			t.Fatal(err)
		}
		return p
	}
	cases := map[string]string{
		"missing": filepath.Join(dir, "no-such-file"),
		"empty":   write("empty", nil, 0o600),
		"loose":   write("loose", []byte("s3cret\n"), 0o644),
	}
	for name, path := range cases {
		t.Run(name, func(t *testing.T) {
			d, cfg, _, _ := testDaemon(t, 1)
			cfg.Loopd.TokenFile = path
			if err := run(context.Background(), cfg, d); err == nil {
				t.Fatalf("run started with the unusable token file %s", path)
			}
		})
	}
}

// TestSchedulerStopsAfterDrain: once the drain has begun the scheduler
// starts no new tick.
func TestSchedulerStopsAfterDrain(t *testing.T) {
	d, cfg, addr, fl := testDaemon(t, 10)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	errs := make(chan error, 1)
	go func() { errs <- run(ctx, cfg, d) }()
	waitServing(t, "http://"+addr)
	waitForSteps(t, fl, 1)

	d.drainer.Begin()
	time.Sleep(500 * time.Millisecond) // more than two poll floors: no new tick may have started
	c1 := fl.stepCount()
	time.Sleep(400 * time.Millisecond)
	if c2 := fl.stepCount(); c2 != c1 {
		t.Fatalf("the scheduler started ticks after the drain: steps %d -> %d", c1, c2)
	}

	cancel()
	if err := <-errs; err != nil {
		t.Fatalf("run: %v", err)
	}
}

// TestSigtermWaitsForRunningTickThenExits: on SIGTERM (ctx cancel) run
// waits for the running tick to finish before it shuts down, and then
// returns nil (exit 0).
func TestSigtermWaitsForRunningTickThenExits(t *testing.T) {
	d, cfg, addr, fl := testDaemon(t, 60) // ample grace
	fl.blockCh = make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	errs := make(chan error, 1)
	go func() { errs <- run(ctx, cfg, d) }()
	waitServing(t, "http://"+addr)
	waitForSteps(t, fl, 1) // the tick is running, blocked in Step

	cancel() // SIGTERM
	select {
	case err := <-errs:
		t.Fatalf("run exited before the running tick finished: %v", err)
	case <-time.After(300 * time.Millisecond):
	}

	close(fl.blockCh) // the tick finishes
	select {
	case err := <-errs:
		if err != nil {
			t.Fatalf("run: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("run did not exit after the tick finished")
	}
}

// TestSigtermDeadlineExitsWithOpsStillRunning: when the running tick and
// its op are not done by the grace deadline, run exits 0 anyway and
// names the ops still running in the log line.
func TestSigtermDeadlineExitsWithOpsStillRunning(t *testing.T) {
	var buf bytes.Buffer
	logSetOutput(t, &buf)

	d, cfg, addr, fl := testDaemon(t, 1) // one second of grace
	fl.blockCh = make(chan struct{})
	d.runner = &ops.Runner{
		Registry: ops.NewRegistry(blockTool{}),
		Timeouts: map[ops.Class]time.Duration{}, // Long has no deadline.
		OnDone:   func(string, string, ops.Result) {},
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	errs := make(chan error, 1)
	go func() { errs <- run(ctx, cfg, d) }()
	waitServing(t, "http://"+addr)
	if err := d.runner.Start(ops.Call{Name: "block", JobID: "job1", OpID: "op1"}); err != nil {
		t.Fatal(err)
	}

	cancel() // SIGTERM: the tick and the op keep running past the deadline
	start := time.Now()
	if err := <-errs; err != nil {
		t.Fatalf("run: %v", err)
	}
	if elapsed := time.Since(start); elapsed < 900*time.Millisecond {
		t.Fatalf("run exited after %v, before the one-second shutdown deadline", elapsed)
	}
	out := buf.String()
	if !strings.Contains(out, "still running") {
		t.Fatalf("no log line naming the ops still running: %q", out)
	}
	if !strings.Contains(out, "op1") {
		t.Fatalf("the still-running op is not named in the log line: %q", out)
	}
}

// TestAPIServedWithToken: the API is served behind the bearer-token
// guard — /healthz and /metrics pass without a token, every /v1 route
// needs the one the daemon loaded from its token file.
func TestAPIServedWithToken(t *testing.T) {
	d, cfg, addr, _ := testDaemon(t, 10)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	errs := make(chan error, 1)
	go func() { errs <- run(ctx, cfg, d) }()
	base := "http://" + addr
	waitServing(t, base)

	if code, _ := doGet(t, base+"/healthz", ""); code != http.StatusOK {
		t.Fatalf("GET /healthz: got %d, want 200", code)
	}
	if code, _ := doGet(t, base+"/metrics", ""); code != http.StatusOK {
		t.Fatalf("GET /metrics: got %d, want 200", code)
	}
	if code, _ := doGet(t, base+"/v1/state", ""); code != http.StatusUnauthorized {
		t.Fatalf("GET /v1/state without a token: got %d, want 401", code)
	}
	code, body := doGet(t, base+"/v1/state", "Bearer test-token")
	if code != http.StatusOK {
		t.Fatalf("GET /v1/state with the token: got %d, want 200: %s", code, body)
	}
	if !strings.Contains(body, `"draining"`) {
		t.Fatalf("GET /v1/state with the token: unexpected body %q", body)
	}

	cancel()
	if err := <-errs; err != nil {
		t.Fatalf("run: %v", err)
	}
}

// writeSelfSignedPair mints a throwaway self-signed certificate and key
// valid for the IP in addr (card m9-6n), writes them as PEM files in a
// temp dir and returns their paths.
func writeSelfSignedPair(t *testing.T, addr string) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), crand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, err := crand.Int(crand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		t.Fatal(err)
	}
	tmpl := x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "loopd-test"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	if host, _, err := net.SplitHostPort(addr); err == nil {
		if ip := net.ParseIP(host); ip != nil {
			tmpl.IPAddresses = []net.IP{ip}
		}
	}
	der, err := x509.CreateCertificate(crand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	certPath := filepath.Join(dir, "cert.pem")
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, "key.pem")
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	return certPath, keyPath
}

// TestValidateNonLoopbackRequiresTLS (card m9-6n): a listen address that
// is not loopback — anything other than 127.0.0.1 or ::1, including an
// empty host (= all interfaces) — requires both tls_cert and tls_key; a
// loopback listen validates without them.
func TestValidateNonLoopbackRequiresTLS(t *testing.T) {
	c := config.Default()
	if err := c.Validate(); err != nil {
		t.Fatalf("Default().Validate() = %v, want nil", err)
	}
	for _, listen := range []string{"0.0.0.0:9110", ":9110", "10.0.0.5:9110", "192.168.1.10:9110", "localhost:9110"} {
		c.Loopd.Listen = listen
		err := c.Validate()
		if err == nil || !strings.Contains(err.Error(), "non-loopback listen requires TLS") {
			t.Errorf("Validate() with listen %q and no TLS = %v, want non-loopback listen requires TLS", listen, err)
		}
	}
	c.Loopd.Listen = "0.0.0.0:9110"
	c.Loopd.TLSCert = filepath.Join(t.TempDir(), "cert.pem")
	if err := c.Validate(); err == nil {
		t.Error("Validate() = nil with a cert but no key, want an error")
	}
	c.Loopd.TLSKey = filepath.Join(t.TempDir(), "key.pem")
	if err := c.Validate(); err != nil {
		t.Errorf("Validate() with cert and key = %v, want nil", err)
	}
	for _, listen := range []string{"127.0.0.1:9110", "[::1]:9110"} {
		c.Loopd.Listen = listen
		c.Loopd.TLSCert, c.Loopd.TLSKey = "", ""
		if err := c.Validate(); err != nil {
			t.Errorf("Validate() with loopback listen %q and no TLS = %v, want nil", listen, err)
		}
	}
}

// TestTLSServesHealthz (card m9-6n): with a self-signed pair configured,
// the daemon answers /healthz over HTTPS. The client skips verification —
// the pair is minted for the test.
func TestTLSServesHealthz(t *testing.T) {
	d, cfg, addr, _ := testDaemon(t, 10)
	certPath, keyPath := writeSelfSignedPair(t, addr)
	cfg.Loopd.TLSCert = certPath
	cfg.Loopd.TLSKey = keyPath
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	errs := make(chan error, 1)
	go func() { errs <- run(ctx, cfg, d) }()

	client := &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	}}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := client.Get("https://" + addr + "/healthz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				cancel()
				if err := <-errs; err != nil {
					t.Fatalf("run: %v", err)
				}
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	<-errs
	t.Fatal("the daemon did not answer /healthz over TLS")
}

// TestTLSBadPairFailsStartup (card m9-6n): an unusable pair fails startup
// with the pair's own error, before anything is served.
func TestTLSBadPairFailsStartup(t *testing.T) {
	d, cfg, _, _ := testDaemon(t, 1)
	garbage := filepath.Join(t.TempDir(), "garbage.pem")
	if err := os.WriteFile(garbage, []byte("not a certificate\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.Loopd.TLSCert = garbage
	cfg.Loopd.TLSKey = garbage
	err := run(context.Background(), cfg, d)
	if err == nil {
		t.Fatal("run started with an unusable TLS pair")
	}
	if !strings.Contains(err.Error(), "tls key pair") {
		t.Errorf("run() error = %v, want it wrapped as a tls key pair error", err)
	}
}

// logSetOutput points the process logger at buf for the duration of the
// test (the tests of this package run serially, so the shared logger is
// safe to redirect).
func logSetOutput(t *testing.T, buf *bytes.Buffer) {
	t.Helper()
	log.SetOutput(buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
}

// chatKey is the user message the chat tests send; the fake engine keys a
// conversation on the first user message's content.
const chatKey = "chat me"

// buildKey is the user message of the build tick's conversation (the job's
// instructions): the fake engine keys it there, and blockingEngine holds
// that conversation mid-round so the tick sits in its model round.
const buildKey = "build the thing"

// chatDaemon builds a deps run can drive over a REAL loop on the given
// engine, with the loop's Deps.Params set to the given value. cfg.Slots
// sizes the slot manager. It returns the deps, the listen address, and the
// loop so a test can drive a build tick (Submit/Step), hold a slot
// (d.slots.Acquire), or call Chat directly. The chat wiring is the same
// closure newDeps installs: it calls the loop's Chat and maps
// loop.ErrChatBusy to api.ErrChatBusy (wrapped with %w).
func chatDaemon(t *testing.T, cfg config.Config, eng engine.Engine, params sched.Params) (deps, config.Config, string, *loop.Loop) {
	t.Helper()
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte("test-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	cfg.Loopd.TokenFile = token
	cfg.Loopd.Listen = addr
	cfg.Loopd.ShutdownGraceSeconds = 10

	mgr := slot.New(
		slot.Config{Slots: cfg.Slots, SnapshotMinTokens: cfg.SnapshotMinTokens},
		eng,
		storeJobs{store: store},
	)
	reg := ops.NewRegistry()
	runner := &ops.Runner{Registry: reg, Timeouts: map[ops.Class]time.Duration{}}
	red := redact.New(nil)
	m, metrics := loop.NewMetrics()
	l := loop.New(loop.Deps{
		Engine:   eng,
		Slots:    mgr,
		Runner:   runner,
		Registry: reg,
		Store:    store,
		Config:   cfg,
		Params:   params,
		// Sched mirrors newDeps (card m5-6k): the queue view the
		// handler serves runs sched.Explain over the same Params.
		Sched:   params,
		Now:     time.Now,
		Metrics: m,
		Redact:  red.Apply,
		// Model mirrors newDeps (card m6-2k): the loop drives the
		// config's engine.model ("brain" by default).
		Model: cfg.Engine.Model,
	})
	chat := func(ctx context.Context, class string, req engine.ChatRequest, emit func(engine.Chunk) error) error {
		if _, err := l.Chat(ctx, class, req, emit); err != nil {
			if errors.Is(err, loop.ErrChatBusy) {
				return fmt.Errorf("loopd: chat busy: %w", api.ErrChatBusy)
			}
			return err
		}
		return nil
	}
	d := deps{
		store:        store,
		runner:       runner,
		broker:       api.NewBroker(16),
		drainer:      api.NewDrainer(),
		redactor:     red,
		loop:         l,
		chat:         chat,
		chatMaxBytes: int64(cfg.ChatMaxPromptBytes),
		metrics:      metrics,
		slots:        mgr,
	}
	return d, cfg, addr, l
}

// doPost performs a POST and returns the status code, the Retry-After
// header, and the body.
func doPost(t *testing.T, url, auth, body string) (int, string, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header.Get("Retry-After"), string(b)
}

// TestChatWired: the daemon built over the fake engine answers
// POST /v1/chat with the fake's reply text, through the real loop and the
// real API (the card's goal: the running daemon answers /v1/chat through
// the loop).
func TestChatWired(t *testing.T) {
	cfg := config.Default()
	cfg.Slots = []int{0, 1}
	eng := fake.New(2)
	eng.Script(chatKey, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "hi there"},
		PromptTokens: 4, OutputTokens: 3,
	})
	d, cfg, addr, _ := chatDaemon(t, cfg, eng, sched.FromConfig(cfg))
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	errs := make(chan error, 1)
	go func() { errs <- run(ctx, cfg, d) }()
	base := "http://" + addr
	waitServing(t, base)

	body := `{"messages":[{"role":"user","content":"` + chatKey + `"}` + `]}`
	code, _, resp := doPost(t, base+"/v1/chat", "Bearer test-token", body)
	if code != http.StatusOK {
		t.Fatalf("POST /v1/chat: got %d, want 200: %s", code, resp)
	}
	if !strings.Contains(resp, `"content":"hi there"`) {
		t.Fatalf("POST /v1/chat: the reply is not the fake's text: %s", resp)
	}

	cancel()
	if err := <-errs; err != nil {
		t.Fatalf("run: %v", err)
	}
}

// TestChatBusyMapsTo503: with both slots held and no running tick to
// preempt, the chat waits out Config.ChatWaitMs and the API answers 503
// with Retry-After — the loop's ErrChatBusy mapped to the API's.
func TestChatBusyMapsTo503(t *testing.T) {
	cfg := config.Default()
	cfg.Slots = []int{0, 1}
	cfg.ChatWaitMs = 20 // a short wait so the test is fast
	eng := fake.New(2)
	d, cfg, addr, _ := chatDaemon(t, cfg, eng, sched.FromConfig(cfg))
	// Hold both slots with raw acquires over real jobs: no holder is a
	// running tick, so there is nothing for the chat to preempt.
	for _, id := range []string{"h0", "h1"} {
		if _, err := d.store.Ingest(agentjob.Spec{ID: id, Title: id, Driver: "loop", Workspace: "/ws/" + id}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.slots.Acquire(context.Background(), "h0"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.slots.Acquire(context.Background(), "h1"); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	errs := make(chan error, 1)
	go func() { errs <- run(ctx, cfg, d) }()
	base := "http://" + addr
	waitServing(t, base)

	body := `{"messages":[{"role":"user","content":"` + chatKey + `"}` + `]}`
	code, retry, resp := doPost(t, base+"/v1/chat", "Bearer test-token", body)
	if code != http.StatusServiceUnavailable {
		t.Fatalf("POST /v1/chat: got %d, want 503 (chat busy): %s", code, resp)
	}
	if retry != "2" {
		t.Errorf("Retry-After = %q, want \"2\" on a busy chat", retry)
	}

	cancel()
	if err := <-errs; err != nil {
		t.Fatalf("run: %v", err)
	}
}

// blockingEngine wraps a fake engine and holds every conversation EXCEPT
// the chat's (keyed on chatKey) mid-round: the build tick's conversation
// is scripted (popped through the fake, so the timeline is the fake's)
// but its stream is replaced by a blockingStream, so the tick sits in its
// model round while a chat that preempts it still streams its own reply
// through to the fake.
type blockingEngine struct {
	*fake.Engine
}

func (b *blockingEngine) Chat(ctx context.Context, req engine.ChatRequest) (engine.Stream, error) {
	s, err := b.Engine.Chat(ctx, req)
	if err != nil {
		return nil, err
	}
	for _, m := range req.Messages {
		if m.Role != "user" {
			continue
		}
		if m.Content != chatKey {
			return &blockingStream{ctx: ctx}, nil
		}
		break
	}
	return s, nil
}

// blockingStream yields two partial text chunks and then blocks until its
// context is done, reporting the context's error: the tick's ask reads it,
// and a preemption cancels the context (with cause ErrPreempted) to free
// the slot.
type blockingStream struct {
	ctx context.Context
	n   int
}

func (s *blockingStream) Recv() (engine.Chunk, error) {
	if s.n < 2 {
		s.n++
		return engine.Chunk{Text: "partial"}, nil
	}
	<-s.ctx.Done()
	return engine.Chunk{}, s.ctx.Err()
}

func (s *blockingStream) Close() error { return nil }

// TestChatParamsPassed: the loop's Deps got non-zero Params (sched.FromConfig,
// not a zero value), and the observable consequence is that a chat with a
// preemptable build tick running takes its slot back — the tick is
// preempted (ChatResult.Preempted names it) and the build rolls back to
// ready. A zero Params would never preempt, so the chat would time out busy.
func TestChatParamsPassed(t *testing.T) {
	cfg := config.Default()
	cfg.Slots = []int{0, 1}
	cfg.Sched.MinRunMs = 0 // the tick is preemptable the moment it is in its model round
	cfg.ChatWaitMs = 3000  // plenty of polls to pick up the slot the preemption frees
	eng := fake.New(2)
	eng.Script(buildKey, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "building"},
		PromptTokens: 100, OutputTokens: 20,
	})
	eng.Script(chatKey, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "hi"},
		PromptTokens: 5, OutputTokens: 3,
	})
	d, _, _, l := chatDaemon(t, cfg, &blockingEngine{Engine: eng}, sched.FromConfig(cfg))

	// A build job, ready to tick.
	if _, err := d.store.Ingest(agentjob.Spec{
		ID: "build", Title: "build", Instructions: buildKey,
		Driver: "loop", Workspace: "/ws/build",
	}); err != nil {
		t.Fatal(err)
	}
	// Slot 1 is held by a raw acquire over a real job: every slot is busy,
	// so the chat can only get a slot by preempting the build tick on slot 0.
	if _, err := d.store.Ingest(agentjob.Spec{ID: "hold1", Title: "hold1", Driver: "loop", Workspace: "/ws/hold1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.slots.Acquire(context.Background(), "hold1"); err != nil {
		t.Fatal(err)
	}
	// Start the build tick: it takes slot 0 and blocks in its model round.
	if err := l.Submit("build"); err != nil {
		t.Fatal(err)
	}
	go func() { _, _ = l.Step(context.Background()) }()
	// Wait until the tick has entered its model round (the fake recorded
	// the build conversation's Use on slot 0).
	deadline := time.Now().Add(5 * time.Second)
	for {
		in := false
		for _, u := range eng.Timeline() {
			if u.Key == buildKey {
				in = true
			}
		}
		if in {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the build tick never entered its model round")
		}
		time.Sleep(time.Millisecond)
	}

	// The chat must preempt the build tick to get a slot.
	res, err := l.Chat(context.Background(), "chat",
		engine.ChatRequest{Messages: []engine.Message{{Role: "user", Content: chatKey}}},
		func(ch engine.Chunk) error { return nil })
	if err != nil {
		t.Fatalf("Chat = %v, want the reply (the chat preempts the build tick)", err)
	}
	if res.Preempted != "build" {
		t.Errorf("Preempted = %q, want %q (non-zero Params let the chat take the slot back)", res.Preempted, "build")
	}
	// The preempted tick rolled back: the build job is ready again.
	j, err := d.store.Get("build")
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Ready {
		t.Errorf("the build job is %q, want ready (a preemption rolls the tick back)", j.Status)
	}
}

// gitRepo makes the git repo the task worktrees are cut from (a POST
// /v1/tasks creates one per job): init, an identity and one committed
// file — the same shape the API's submit tests use.
func gitRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git("init")
	git("config", "user.email", "loopd-test@example.com")
	git("config", "user.name", "loopd test")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "a.txt")
	git("commit", "-m", "initial")
	return repo
}

// postTaskID POSTs a task body to /v1/tasks and returns the created id,
// failing the test on anything but a 201.
func postTaskID(t *testing.T, base, body string) string {
	t.Helper()
	code, _, resp := doPost(t, base+"/v1/tasks", "Bearer test-token", body)
	if code != http.StatusCreated {
		t.Fatalf("POST /v1/tasks: got %d, want 201: %s", code, resp)
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(resp), &out); err != nil {
		t.Fatalf("POST /v1/tasks: bad 201 body: %v: %s", err, resp)
	}
	if out.ID == "" {
		t.Fatalf("POST /v1/tasks: the 201 body has no id: %s", resp)
	}
	return out.ID
}

// TestLoopdServesQueue (card m5-6k): the daemon over the fake engine
// answers GET /v1/queue with the ready order the loop decides by. Two
// jobs are submitted through POST /v1/tasks — the build one first, the
// fix one second, the fix class set through the /priority endpoint the
// milestone added (the submit body carries no class) — and the fix job
// must lead even though it became ready last: only the loop's Sched
// (sched.FromConfig) puts it ahead; ready age would not. Both are in
// the queue array and every reason is non-empty.
func TestLoopdServesQueue(t *testing.T) {
	t.Setenv("LOOPD_REPO", gitRepo(t))
	t.Setenv("JARVIS_DATA_DIR", t.TempDir()) // the task worktrees land in a temp dir
	cfg := config.Default()
	cfg.Slots = []int{0, 1}
	d, cfg, addr, _ := chatDaemon(t, cfg, fake.New(2), sched.FromConfig(cfg))

	// The handler is served alone: run's scheduler would claim the
	// ready jobs and start ticks on them, emptying the queue the test
	// reads.
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: d.handler("test-token", addr)}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	waitServing(t, "http://"+addr)
	base := "http://" + addr

	idBuild := postTaskID(t, base, `{"title":"build job","instructions":"build the thing"}`)
	idFix := postTaskID(t, base, `{"title":"fix job","instructions":"fix the thing"}`)
	code, _, resp := doPost(t, base+"/v1/tasks/"+idFix+"/priority", "Bearer test-token", `{"class":"fix"}`)
	if code != http.StatusNoContent {
		t.Fatalf("POST /v1/tasks/%s/priority: got %d, want 204: %s", idFix, code, resp)
	}

	code, body := doGet(t, base+"/v1/queue", "Bearer test-token")
	if code != http.StatusOK {
		t.Fatalf("GET /v1/queue: got %d, want 200: %s", code, body)
	}
	var ans struct {
		Queue []struct {
			ID     string `json:"id"`
			Class  string `json:"class"`
			Reason string `json:"reason"`
		} `json:"queue"`
	}
	if err := json.Unmarshal([]byte(body), &ans); err != nil {
		t.Fatalf("GET /v1/queue: bad JSON: %v: %s", err, body)
	}
	if len(ans.Queue) != 2 {
		t.Fatalf("the queue array has %d task(s), want both submitted tasks: %s", len(ans.Queue), body)
	}
	want := []string{idFix, idBuild} // the fix leads, though it became ready second
	for i, q := range ans.Queue {
		if q.ID != want[i] {
			t.Errorf("queue position %d is %s, want %s: %s", i+1, q.ID, want[i], body)
		}
		if q.Reason == "" {
			t.Errorf("queue position %d (%s) has an empty reason: %s", i+1, q.ID, body)
		}
	}
	if ans.Queue[0].Class != agentjob.ClassFix {
		t.Errorf("queue position 1's class is %q, want %q", ans.Queue[0].Class, agentjob.ClassFix)
	}
	if ans.Queue[1].Class != agentjob.ClassBuild {
		t.Errorf("queue position 2's class is %q, want %q", ans.Queue[1].Class, agentjob.ClassBuild)
	}
}

// TestLoopSuspenderConvertsResult (card m6-2k): the adapter turns the
// loop's results into the API's types — Suspend's parked ids, Resume's
// released ids — and Suspended tracks the marker in the store.
func TestLoopSuspenderConvertsResult(t *testing.T) {
	cfg := config.Default()
	d, cfg, _, l := chatDaemon(t, cfg, fake.New(1), sched.FromConfig(cfg))
	for _, id := range []string{"j1", "j2"} {
		if _, err := d.store.Ingest(agentjob.Spec{
			ID: id, Title: id, Instructions: "work " + id,
			Driver: "loop", Workspace: "/ws/" + id,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.Submit("j1"); err != nil {
		t.Fatal(err)
	}
	if err := l.Submit("j2"); err != nil {
		t.Fatal(err)
	}

	s := &loopSuspender{l: l, id: cfg.Engine.Model, grace: time.Duration(cfg.SuspendGraceMs) * time.Millisecond}
	if got, want := s.ModelID(), "brain"; got != want {
		t.Fatalf("ModelID = %q, want %q", got, want)
	}
	if s.Suspended() {
		t.Fatal("the adapter reports suspended before Suspend")
	}

	out, err := s.Suspend(context.Background(), 10*time.Millisecond)
	if err != nil {
		t.Fatalf("Suspend: %v", err)
	}
	if len(out.Parked) != 2 || out.Parked[0] != "j1" || out.Parked[1] != "j2" {
		t.Errorf("Parked = %v, want [j1 j2]", out.Parked)
	}
	if out.Preempted != "" {
		t.Errorf("Preempted = %q, want \"\" (no tick was running)", out.Preempted)
	}
	if !s.Suspended() {
		t.Error("the adapter does not report the marker after Suspend")
	}

	rout, err := s.Resume(context.Background())
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if len(rout.Released) != 2 || rout.Released[0] != "j1" || rout.Released[1] != "j2" {
		t.Errorf("Released = %v, want [j1 j2]", rout.Released)
	}
	if len(rout.StillWaiting) != 0 {
		t.Errorf("StillWaiting = %v, want none", rout.StillWaiting)
	}
	if s.Suspended() {
		t.Error("the adapter still reports suspended after Resume")
	}
}

// TestLoopSuspenderDefaultGrace (card m6-2k): a suspend request without
// a grace_ms reaches the adapter as grace -1, and the config's
// suspend_grace_ms applies — a tick blocked mid-reply is preempted
// after the configured 50 ms, not at once and not after the 30 s
// default.
func TestLoopSuspenderDefaultGrace(t *testing.T) {
	cfg := config.Default()
	cfg.SuspendGraceMs = 50 // the configured grace the adapter must use
	eng := fake.New(1)
	eng.Script(buildKey, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "building"},
		PromptTokens: 100, OutputTokens: 20,
	})
	d, cfg, _, l := chatDaemon(t, cfg, &blockingEngine{Engine: eng}, sched.FromConfig(cfg))

	if _, err := d.store.Ingest(agentjob.Spec{
		ID: "build", Title: "build", Instructions: buildKey,
		Driver: "loop", Workspace: "/ws/build",
	}); err != nil {
		t.Fatal(err)
	}
	// A tick blocked mid-reply: it never finishes on its own.
	if err := l.Submit("build"); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _, _ = l.Step(context.Background()); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		in := false
		for _, u := range eng.Timeline() {
			if u.Key == buildKey {
				in = true
			}
		}
		if in {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the build tick never entered its model round")
		}
		time.Sleep(time.Millisecond)
	}

	s := &loopSuspender{l: l, id: cfg.Engine.Model, grace: time.Duration(cfg.SuspendGraceMs) * time.Millisecond}
	start := time.Now()
	out, err := s.Suspend(context.Background(), -1) // no grace_ms: the config's 50 ms
	if err != nil {
		t.Fatalf("Suspend: %v", err)
	}
	if out.Preempted != "build" {
		t.Errorf("Preempted = %q, want %q (the blocked tick is cut after the configured grace)", out.Preempted, "build")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("Suspend took %v: the configured 50 ms grace was not used", elapsed)
	}
	if len(out.Parked) != 1 || out.Parked[0] != "build" {
		t.Errorf("Parked = %v, want [build] — the preempted job went back to ready and was parked", out.Parked)
	}
	j, err := d.store.Get("build")
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Waiting || j.WaitReason != agentjob.WaitModel {
		t.Errorf("the build job is %q (wait_reason %q), want waiting on the model", j.Status, j.WaitReason)
	}
	<-done
}

// TestLoopdStartsSuspendedWhenMarkerPresent (card m6-2k): the marker
// survives a restart — when newDeps builds the loop over a store that
// already carries the model's marker, the daemon logs that the ticks
// are held and leaves the suspension in place (no resume, no clear).
func TestLoopdStartsSuspendedWhenMarkerPresent(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	cfg := config.Default() // Engine.Model = "brain"
	store, err := agentjob.Open(agentjob.DataDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetModelSuspended(cfg.Engine.Model, true); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	logSetOutput(t, &buf)
	d, err := newDeps(cfg, context.Background())
	if err != nil {
		t.Fatalf("newDeps: %v", err)
	}

	if !strings.Contains(buf.String(), "model brain is suspended; ticks are held") {
		t.Fatalf("no startup log for the survived marker: %q", buf.String())
	}
	if !store.ModelSuspended(cfg.Engine.Model) {
		t.Error("the marker was cleared at start, want it left in place")
	}
	if d.suspender == nil || !d.suspender.Suspended() {
		t.Error("the adapter is not wired or does not report the survived marker")
	}
}

// gpuBlockTool is a NeedsGPU tool that holds its op open until its done
// channel closes: a test can watch the GPU ledger while the op is
// running (card m8-4g).
type gpuBlockTool struct {
	done chan struct{}
}

func (g *gpuBlockTool) Spec() ops.Spec {
	return ops.Spec{
		Name:        "gpu-block",
		Description: "holds until done closes",
		Schema:      json.RawMessage(`{"type":"object"}`),
		Class:       ops.Normal,
		NeedsGPU:    true,
	}
}

func (g *gpuBlockTool) Run(_ context.Context, _ ops.Call, _ func()) ops.Result {
	<-g.done
	return ops.Result{Status: "done"}
}

// TestRunnerGPULeaseWired (card m8-4g): with gpu_lease_capacity 1 the
// runner loopd builds takes its NeedsGPU lease from a one-unit ledger —
// while the op runs the holder "op:<id>" is in the ledger, and it is
// gone when the op ends. The heartbeat knob comes from config.
func TestRunnerGPULeaseWired(t *testing.T) {
	cfg := config.Default()
	cfg.GPULeaseCapacity = 1
	cfg.HeartbeatSilence = 30 * time.Second

	tool := &gpuBlockTool{done: make(chan struct{})}
	runner, led, err := buildRunner(ops.NewRegistry(tool), cfg)
	if err != nil {
		t.Fatalf("buildRunner: %v", err)
	}
	if runner.Heartbeat != cfg.HeartbeatSilence {
		t.Fatalf("Heartbeat = %v, want %v", runner.Heartbeat, cfg.HeartbeatSilence)
	}
	if runner.Lease == nil {
		t.Fatal("Lease is nil, want the one-unit ledger lease")
	}
	if led == nil {
		t.Fatal("ledger is nil, want the one-unit ledger")
	}

	done := make(chan ops.Result, 1)
	runner.OnDone = func(jobID, opID string, res ops.Result) { done <- res }
	if err := runner.Start(ops.Call{Name: "gpu-block", JobID: "job1", OpID: "op1"}); err != nil {
		t.Fatalf("Start: %v", err)
	}

	// The lease is taken in Start, before the tool runs: while the op
	// is running the holder is "op:op1".
	deadline := time.Now().Add(2 * time.Second)
	for {
		h := led.Holders()
		if len(h) == 1 && h[0] == "op:op1" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("holders while the op runs = %v, want [op:op1]", h)
		}
		time.Sleep(5 * time.Millisecond)
	}

	close(tool.done)
	<-done
	if h := led.Holders(); len(h) != 0 {
		t.Fatalf("holders after the op = %v, want none", h)
	}
}

// TestRunnerNoGPULedger (card m8-4g): with gpu_lease_capacity 0 loopd
// builds no ledger — the runner's Lease stays nil and NeedsGPU ops run
// without one.
func TestRunnerNoGPULedger(t *testing.T) {
	cfg := config.Default()
	cfg.GPULeaseCapacity = 0
	runner, led, err := buildRunner(ops.NewRegistry(), cfg)
	if err != nil {
		t.Fatalf("buildRunner: %v", err)
	}
	if runner.Lease != nil {
		t.Error("Lease is set, want nil with capacity 0")
	}
	if led != nil {
		t.Error("ledger is set, want nil with capacity 0")
	}
	if runner.Heartbeat != cfg.HeartbeatSilence {
		t.Errorf("Heartbeat = %v, want %v", runner.Heartbeat, cfg.HeartbeatSilence)
	}
}

// TestRegistryOffersDownload (card m8-5d): the registry loopd builds
// offers the download tool as Class Long and Resumable — the stall rule
// (not a duration deadline) bounds it, and recover restarts it after a
// daemon restart (card m8-5c).
func TestRegistryOffersDownload(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	var buf bytes.Buffer
	logSetOutput(t, &buf)
	d, err := newDeps(config.Default(), context.Background())
	if err != nil {
		t.Fatalf("newDeps: %v", err)
	}
	tool, ok := d.runner.Registry.Get("download")
	if !ok {
		t.Fatal("the built registry has no download tool")
	}
	spec := tool.Spec()
	if spec.Class != ops.Long {
		t.Errorf("download Class = %v, want Long", spec.Class)
	}
	if !spec.Resumable {
		t.Error("download Resumable = false, want true")
	}
}

// TestStallFromConfig (card m8-5d): the runner the daemon drives takes
// its stall window from timeouts.stall_minutes — 7 means 7 minutes, and
// 0 turns the stall rule off.
func TestStallFromConfig(t *testing.T) {
	for _, tc := range []struct {
		name string
		mins int
		want time.Duration
	}{
		{"seven minutes", 7, 7 * time.Minute},
		{"zero is off", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, cfg, addr, _ := testDaemon(t, 10)
			cfg.Timeouts.StallMinutes = tc.mins
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			errs := make(chan error, 1)
			go func() { errs <- run(ctx, cfg, d) }()
			// run sets the knob before it listens, so a served /healthz
			// means it is set.
			waitServing(t, "http://"+addr)
			if d.runner.Stall != tc.want {
				t.Fatalf("runner.Stall = %v, want %v", d.runner.Stall, tc.want)
			}
		})
	}
}

// TestRegistryOffersRepoMap (card m8-6f): the registry loopd builds
// offers repo_map as Normal and ExpectFast — the map is a quick read of
// the workspace, never a long op.
func TestRegistryOffersRepoMap(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	var buf bytes.Buffer
	logSetOutput(t, &buf)
	d, err := newDeps(config.Default(), context.Background())
	if err != nil {
		t.Fatalf("newDeps: %v", err)
	}
	tool, ok := d.runner.Registry.Get("repo_map")
	if !ok {
		t.Fatal("the built registry has no repo_map tool")
	}
	spec := tool.Spec()
	if spec.Class != ops.Normal {
		t.Errorf("repo_map Class = %v, want Normal", spec.Class)
	}
	if !spec.ExpectFast {
		t.Error("repo_map ExpectFast = false, want true")
	}
}

// TestSpawnCarriesRepoMap (card m8-6f): spawn_task's Map is wired when
// repo_map is enabled (the default) — the child briefs carry the parent's
// workspace map — and nil when the section is turned off, when the briefs
// are the packed brief alone.
func TestSpawnCarriesRepoMap(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	var buf bytes.Buffer
	logSetOutput(t, &buf)
	d, err := newDeps(config.Default(), context.Background())
	if err != nil {
		t.Fatalf("newDeps: %v", err)
	}
	tool, ok := d.runner.Registry.Get("spawn_task")
	if !ok {
		t.Fatal("the built registry has no spawn_task tool")
	}
	spawn, ok := tool.(*tools.SpawnTask)
	if !ok {
		t.Fatal("the built registry's spawn_task is not a *tools.SpawnTask")
	}
	if spawn.Map == nil {
		t.Error("spawn_task Map = nil, want non-nil with repo_map enabled (the default)")
	}

	buf.Reset()
	logSetOutput(t, &buf)
	cfg := config.Default()
	cfg.RepoMap.Enabled = false
	d2, err := newDeps(cfg, context.Background())
	if err != nil {
		t.Fatalf("newDeps (repo_map off): %v", err)
	}
	tool2, ok := d2.runner.Registry.Get("spawn_task")
	if !ok {
		t.Fatal("the built registry has no spawn_task tool")
	}
	spawn2, ok := tool2.(*tools.SpawnTask)
	if !ok {
		t.Fatal("the built registry's spawn_task is not a *tools.SpawnTask")
	}
	if spawn2.Map != nil {
		t.Error("spawn_task Map != nil, want nil with repo_map.enabled false")
	}
}

// fakeMCPServer is the config entry for runtime/mcp/testdata/
// fake-mcp-server.sh, run through bash so the test does not depend on
// the executable bit (the same pattern runtime/mcp's own tests use).
func fakeMCPServer(t *testing.T) config.MCPServer {
	t.Helper()
	_, thisFile, _, _ := runtime.Caller(0)
	script := filepath.Join(filepath.Dir(thisFile), "..", "..", "runtime", "mcp", "testdata", "fake-mcp-server.sh")
	return config.MCPServer{Name: "fake", Command: "bash", Args: []string{script}}
}

// TestNewDepsWiresMCPServers (card m9-5e): a config whose one MCP server
// points at the fake server makes the built registry contain the
// prefixed tools the server advertises — fake_echo and fake_failing,
// each with the MCP tool's description and schema, class Normal — and
// keeps the client on the deps so shutdown closes it.
func TestNewDepsWiresMCPServers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake MCP server is a bash script")
	}
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	var buf bytes.Buffer
	logSetOutput(t, &buf)
	cfg := config.Default()
	cfg.MCP.Servers = []config.MCPServer{fakeMCPServer(t)}
	d, err := newDeps(cfg, context.Background())
	if err != nil {
		t.Fatalf("newDeps: %v", err)
	}
	t.Cleanup(func() {
		for _, c := range d.mcpClients {
			c.Close()
		}
	})
	if len(d.mcpClients) != 1 {
		t.Fatalf("mcpClients = %d, want 1", len(d.mcpClients))
	}
	want := map[string]string{
		"fake_echo":    "Echoes the arguments back as text",
		"fake_failing": "Always answers with isError",
	}
	for name, desc := range want {
		tool, ok := d.runner.Registry.Get(name)
		if !ok {
			t.Fatalf("the built registry has no %s tool", name)
		}
		spec := tool.Spec()
		if spec.Description != desc {
			t.Errorf("%s description = %q, want %q", name, spec.Description, desc)
		}
		if spec.Class != ops.Normal {
			t.Errorf("%s Class = %v, want Normal", name, spec.Class)
		}
		if len(spec.Schema) == 0 {
			t.Errorf("%s carries no schema", name)
		}
	}
}

// TestNewDepsSkipsDeadMCPServer (card m9-5e): a config whose server
// command does not exist still builds the registry — with the built-in
// tools and nothing from the dead server — and the skip is logged.
func TestNewDepsSkipsDeadMCPServer(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	var buf bytes.Buffer
	logSetOutput(t, &buf)
	cfg := config.Default()
	cfg.MCP.Servers = []config.MCPServer{
		{Name: "ghost", Command: "definitely-not-a-real-mcp-server"},
	}
	d, err := newDeps(cfg, context.Background())
	if err != nil {
		t.Fatalf("newDeps: %v", err)
	}
	if len(d.mcpClients) != 0 {
		t.Errorf("mcpClients = %d, want 0", len(d.mcpClients))
	}
	if !strings.Contains(buf.String(), "ghost") {
		t.Errorf("the skip was not logged: %q", buf.String())
	}
	if _, ok := d.runner.Registry.Get("download"); !ok {
		t.Error("the built registry lost its built-in tools")
	}
	if _, ok := d.runner.Registry.Get("ghost_echo"); ok {
		t.Error("the dead server left tools in the registry")
	}
}

// mcpCall POSTs one JSON-RPC request to /mcp with the bearer token and
// returns the response body.
func mcpCall(t *testing.T, base, body string) (int, string) {
	t.Helper()
	code, _, resp := doPost(t, base+"/mcp", "Bearer test-token", body)
	return code, resp
}

// TestMCPHandler (card m9-5h): the MCP server role is mounted at POST
// /mcp behind the same bearer-token guard as /v1. Without the token the
// request is rejected exactly like a /v1 route; with it, initialize and
// tools/list answer over HTTP, and tools/call on submit creates a task
// that tools/call on status then reports.
func TestMCPHandler(t *testing.T) {
	t.Setenv("LOOPD_REPO", gitRepo(t))
	t.Setenv("JARVIS_DATA_DIR", t.TempDir()) // the task worktrees land in a temp dir
	d, _, addr, _ := testDaemon(t, 10)

	// The handler is served alone: run's scheduler would claim the job
	// submit creates before status reads it back.
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: d.handler("test-token", addr)}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	waitServing(t, "http://"+addr)
	base := "http://" + addr

	// Without the token the route is guarded like /v1: 401, and the MCP
	// handler never runs.
	code, _, resp := doPost(t, base+"/mcp", "", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if code != http.StatusUnauthorized {
		t.Fatalf("POST /mcp without a token: got %d, want 401: %s", code, resp)
	}

	// initialize answers with the server info: the name and the version
	// the /v1 endpoints report.
	code, body := mcpCall(t, base, `{"jsonrpc":"2.0","id":"init","method":"initialize",`+
		`"params":{"protocolVersion":"2025-06-18","capabilities":{},`+
		`"clientInfo":{"name":"loopd-test","version":"1"}}}`)
	if code != http.StatusOK {
		t.Fatalf("POST /mcp initialize: got %d, want 200: %s", code, body)
	}
	var init struct {
		Result struct {
			ProtocolVersion string `json:"protocolVersion"`
			ServerInfo      struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			} `json:"serverInfo"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(body), &init); err != nil {
		t.Fatalf("initialize: bad JSON: %v: %s", err, body)
	}
	if init.Result.ServerInfo.Name != "loopd" {
		t.Errorf("initialize: server name %q, want loopd", init.Result.ServerInfo.Name)
	}
	if init.Result.ServerInfo.Version != version {
		t.Errorf("initialize: server version %q, want %q", init.Result.ServerInfo.Version, version)
	}

	// tools/list advertises exactly the three tools.
	code, body = mcpCall(t, base, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if code != http.StatusOK {
		t.Fatalf("POST /mcp tools/list: got %d, want 200: %s", code, body)
	}
	var list struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(body), &list); err != nil {
		t.Fatalf("tools/list: bad JSON: %v: %s", err, body)
	}
	var names []string
	for _, tl := range list.Result.Tools {
		names = append(names, tl.Name)
	}
	if strings.Join(names, ",") != "submit,status,approve" {
		t.Fatalf("tools/list: got tools %v, want submit,status,approve", names)
	}

	// tools/call on submit creates a task and answers its id.
	code, body = mcpCall(t, base, `{"jsonrpc":"2.0","id":3,"method":"tools/call",`+
		`"params":{"name":"submit","arguments":{"title":"the mcp job",`+
		`"instructions":"built over mcp"}}}`)
	if code != http.StatusOK {
		t.Fatalf("tools/call submit: got %d, want 200: %s", code, body)
	}
	var call struct {
		Result struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(body), &call); err != nil {
		t.Fatalf("tools/call submit: bad JSON: %v: %s", err, body)
	}
	if call.Result.IsError {
		t.Fatalf("tools/call submit: the tool answered isError: %s", body)
	}
	if len(call.Result.Content) != 1 || call.Result.Content[0].Type != "text" {
		t.Fatalf("tools/call submit: want one text content, got %s", body)
	}
	id := call.Result.Content[0].Text
	if id == "" {
		t.Fatalf("tools/call submit: no task id in %q", body)
	}

	// tools/call on status reports the task submit just created.
	code, body = mcpCall(t, base, `{"jsonrpc":"2.0","id":4,"method":"tools/call",`+
		`"params":{"name":"status","arguments":{"id":`+strconv.Quote(id)+`}}}`)
	if code != http.StatusOK {
		t.Fatalf("tools/call status: got %d, want 200: %s", code, body)
	}
	var st struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(body), &st); err != nil {
		t.Fatalf("tools/call status: bad JSON: %v: %s", err, body)
	}
	if st.Result.IsError {
		t.Fatalf("tools/call status: the tool answered isError: %s", body)
	}
	if len(st.Result.Content) == 0 {
		t.Fatalf("tools/call status: no content: %s", body)
	}
	var job struct {
		ID    string `json:"id"`
		Title string `json:"title"`
		State string `json:"state"`
	}
	if err := json.Unmarshal([]byte(st.Result.Content[0].Text), &job); err != nil {
		t.Fatalf("status answer: bad JSON: %v: %s", err, st.Result.Content[0].Text)
	}
	if job.ID != id || job.Title != "the mcp job" {
		t.Fatalf("status answered %q, want the submitted job %q", st.Result.Content[0].Text, id)
	}
}

// TestDepsBuildReviewEngine (card L1.8): the engines map and the
// review_model wiring — the deps carry the named entry's engine and
// its slot list as the review pair, and an entry that is configured
// but not named is still built (its startup log proves it) without
// becoming the review backend.
func TestDepsBuildReviewEngine(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	cfg := config.Default()
	cfg.Engines = map[string]config.EngineDef{
		"aux":      {URL: "http://127.0.0.1:11436", Slots: []int{0}},
		"reviewer": {URL: "http://127.0.0.1:11440", Slots: []int{0, 1, 2}},
	}
	cfg.ReviewModel = "reviewer"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}

	var buf bytes.Buffer
	logSetOutput(t, &buf)
	d, err := newDeps(cfg, context.Background())
	if err != nil {
		t.Fatalf("newDeps: %v", err)
	}

	c, ok := d.reviewEngine.(*llamacpp.Client)
	if !ok {
		t.Fatalf("review engine is %T, want a *llamacpp.Client", d.reviewEngine)
	}
	if c.BaseURL != "http://127.0.0.1:11440" {
		t.Errorf("review engine URL = %q, want the reviewer entry's", c.BaseURL)
	}
	if d.reviewSlots == nil {
		t.Fatal("review slots are nil, want the reviewer entry's slot manager")
	}
	var got []int
	for _, r := range d.reviewSlots.Resident() {
		got = append(got, r.Slot)
	}
	if len(got) != 3 || got[0] != 0 || got[1] != 1 || got[2] != 2 {
		t.Errorf("review slot list = %v, want [0 1 2]", got)
	}
	if !strings.Contains(buf.String(), "engine aux at http://127.0.0.1:11436") {
		t.Errorf("no startup log for the aux engine: %q", buf.String())
	}
}

// TestDepsNoReviewModelNil (card L1.8): an empty review_model leaves
// both review pieces nil — the review children run on the primary
// engine — even when secondary engines are configured.
func TestDepsNoReviewModelNil(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	cfg := config.Default() // ReviewModel ""
	cfg.Engines = map[string]config.EngineDef{
		"aux": {URL: "http://127.0.0.1:11436", Slots: []int{0}},
	}
	d, err := newDeps(cfg, context.Background())
	if err != nil {
		t.Fatalf("newDeps: %v", err)
	}
	if d.reviewEngine != nil || d.reviewSlots != nil {
		t.Errorf("review pair = (%v, %v), want (nil, nil) with an empty review_model",
			d.reviewEngine, d.reviewSlots)
	}
}

// TestDepsUnknownReviewModelFails (card L1.8): a review_model that
// names no engines entry is rejected by the config validation, so a
// loaded config can never carry it into newDeps.
func TestDepsUnknownReviewModelFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loopd.yaml")
	data := "review_model: ghost\nengines:\n  aux:\n    url: http://127.0.0.1:11436\n    slots: [0]\n"
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	err = cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "review_model") {
		t.Fatalf("validate = %v, want a review_model rejection", err)
	}
}

// TestMemoryWiring (card L2.5): the fix-memory store the loop carries —
// newDeps opens fix-memory.json under the data dir when the config's
// fix_memory_enabled is on (the default) and hands it to the loop as
// Deps.Memory; with the flag off the store is nil and the loop keeps no
// memory.
func TestMemoryWiring(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("JARVIS_DATA_DIR", dataDir)
	var buf bytes.Buffer
	logSetOutput(t, &buf)

	// Enabled (the default): the deps carry the store, and its file is
	// fix-memory.json under the data dir — proven by writing a record
	// through the store and finding the file there.
	cfg := config.Default()
	if !cfg.FixMemoryEnabled {
		t.Fatal("FixMemoryEnabled = false, want the default on")
	}
	d, err := newDeps(cfg, context.Background())
	if err != nil {
		t.Fatalf("newDeps: %v", err)
	}
	if d.fixMemory == nil {
		t.Fatal("deps.fixMemory = nil, want the store handed to the loop's Deps.Memory")
	}
	if err := d.fixMemory.NoteOutcome("reviewer said X", "fix Y", true, time.Now()); err != nil {
		t.Fatalf("NoteOutcome: %v", err)
	}
	recs, err := d.fixMemory.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(recs) != 1 || recs[0].Symptom != "reviewer said X" {
		t.Errorf("records = %+v, want the one NoteOutcome wrote", recs)
	}
	path := filepath.Join(dataDir, "fix-memory.json")
	if _, err := os.Stat(path); err != nil {
		t.Errorf("the store's file is not fix-memory.json under the data dir: %v", err)
	}

	// Disabled: no store at all.
	buf.Reset()
	logSetOutput(t, &buf)
	cfgOff := config.Default()
	cfgOff.FixMemoryEnabled = false
	d2, err := newDeps(cfgOff, context.Background())
	if err != nil {
		t.Fatalf("newDeps (fix memory off): %v", err)
	}
	if d2.fixMemory != nil {
		t.Errorf("deps.fixMemory = %v, want nil with fix_memory_enabled false", d2.fixMemory)
	}
}

// TestMoEWrap (card l3-7-wire-docs): a config declaring the MoE split
// builds the wrapped engine — ExpertOffload true on the adapter's caps
// and both MiB parts converted to bytes exactly — while both parts zero
// leaves the plain llamacpp client.
func TestMoEWrap(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	var buf bytes.Buffer
	logSetOutput(t, &buf)

	// Both parts set: the engine is the moe adapter over the client.
	cfg := config.Default()
	cfg.Engine.MoEVramMB = 12288
	cfg.Engine.MoERamMB = 2048
	d, err := newDeps(cfg, context.Background())
	if err != nil {
		t.Fatalf("newDeps: %v", err)
	}
	a, ok := d.eng.(*moe.Adapter)
	if !ok {
		t.Fatalf("engine is %T, want *moe.Adapter", d.eng)
	}
	if caps := a.Caps(); !caps.ExpertOffload {
		t.Error("Caps().ExpertOffload = false, want true on the wrapped engine")
	}
	if got, want := a.Split().VramBytes, int64(12288)<<20; got != want {
		t.Errorf("Split().VramBytes = %d, want %d (12288 MiB in bytes)", got, want)
	}
	if got, want := a.Split().RamBytes, int64(2048)<<20; got != want {
		t.Errorf("Split().RamBytes = %d, want %d (2048 MiB in bytes)", got, want)
	}
	if !strings.Contains(buf.String(), "moe split vram=12288MB ram=2048MB") {
		t.Errorf("no startup log for the moe split: %q", buf.String())
	}

	// Both zero: the plain client, no adapter.
	buf.Reset()
	cfgOff := config.Default()
	d2, err := newDeps(cfgOff, context.Background())
	if err != nil {
		t.Fatalf("newDeps (no split): %v", err)
	}
	c, ok := d2.eng.(*llamacpp.Client)
	if !ok {
		t.Fatalf("engine is %T, want the plain *llamacpp.Client", d2.eng)
	}
	if c.BaseURL != cfgOff.Engine.URL {
		t.Errorf("client URL = %q, want %q", c.BaseURL, cfgOff.Engine.URL)
	}
}

// TestBuildPrimaryEngineSelectsVLLM (vllm-backend card): with
// engine.vllm_url set, buildPrimaryEngine drives the injected
// constructor — the vllm client over that URL, carrying the API key
// read from engine.vllm_api_key_file.
func TestBuildPrimaryEngineSelectsVLLM(t *testing.T) {
	cfg := config.Default()
	cfg.Engine.VLLMURL = "http://jarvis-engine:11434"
	var gotURL, gotKey string
	eng, err := buildPrimaryEngine(cfg, "test-key", func(url, apiKey string) *vllm.Client {
		gotURL, gotKey = url, apiKey
		return newVLLMClient(url, apiKey)
	})
	if err != nil {
		t.Fatalf("buildPrimaryEngine: %v", err)
	}
	if gotURL != cfg.Engine.VLLMURL || gotKey != "test-key" {
		t.Errorf("constructor got (%q, %q), want (%q, test-key)", gotURL, gotKey, cfg.Engine.VLLMURL)
	}
	c, ok := eng.(*vllm.Client)
	if !ok {
		t.Fatalf("engine is %T, want *vllm.Client", eng)
	}
	if c.BaseURL != cfg.Engine.VLLMURL || c.APIKey != "test-key" {
		t.Errorf("client = (%q, %q), want (%q, test-key)", c.BaseURL, c.APIKey, cfg.Engine.VLLMURL)
	}
}

// TestBuildPrimaryEngineLlamaCpp: without vllm_url the llama.cpp path
// is unchanged — the injected constructor is not called and the client
// is llamacpp.New(cfg.Engine.URL).WithMLock(cfg.Engine.MLock).
func TestBuildPrimaryEngineLlamaCpp(t *testing.T) {
	cfg := config.Default()
	eng, err := buildPrimaryEngine(cfg, "", func(url, apiKey string) *vllm.Client {
		t.Errorf("vllm constructor called (%q, %q) without engine.vllm_url", url, apiKey)
		return nil
	})
	if err != nil {
		t.Fatalf("buildPrimaryEngine: %v", err)
	}
	c, ok := eng.(*llamacpp.Client)
	if !ok {
		t.Fatalf("engine is %T, want *llamacpp.Client", eng)
	}
	if c.BaseURL != cfg.Engine.URL {
		t.Errorf("client URL = %q, want %q", c.BaseURL, cfg.Engine.URL)
	}
}

// TestReadEngineAPIKey: the key file content comes back trimmed; an
// unset path yields "" with no error; an unreadable path fails (a
// missing key file is a config error, not an anonymous request that
// would 401 later).
func TestReadEngineAPIKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "strata-api-key")
	if err := os.WriteFile(path, []byte("test-key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Engine.VLLMAPIKeyFile = path
	got, err := readEngineAPIKey(cfg)
	if err != nil {
		t.Fatalf("readEngineAPIKey: %v", err)
	}
	if got != "test-key" {
		t.Errorf("key = %q, want test-key (trimmed)", got)
	}

	cfg.Engine.VLLMAPIKeyFile = ""
	got, err = readEngineAPIKey(cfg)
	if err != nil || got != "" {
		t.Errorf("unset path: got (%q, %v), want (\"\", nil)", got, err)
	}

	cfg.Engine.VLLMAPIKeyFile = filepath.Join(t.TempDir(), "missing")
	if _, err := readEngineAPIKey(cfg); err == nil {
		t.Error("missing key file: want error, got nil")
	}
}

// TestEngineBaseURL: the overview probes the selected engine —
// engine.vllm_url when the OpenAI-compatible backend is wired,
// engine.url otherwise.
func TestEngineBaseURL(t *testing.T) {
	cfg := config.Default()
	if got := engineBaseURL(cfg); got != cfg.Engine.URL {
		t.Errorf("engineBaseURL = %q, want %q", got, cfg.Engine.URL)
	}
	cfg.Engine.VLLMURL = "http://jarvis-engine:11434"
	if got := engineBaseURL(cfg); got != cfg.Engine.VLLMURL {
		t.Errorf("engineBaseURL = %q, want %q", got, cfg.Engine.VLLMURL)
	}
}

// TestNewDepsVLLMWiring (vllm-backend card): newDeps with
// engine.vllm_url + engine.vllm_api_key_file set drives the vllm
// client over the URL with the file's key, points the overview's
// engineURL at the same URL, and warns instead of wrapping when a MoE
// split is declared beside it (the split describes llama.cpp).
func TestNewDepsVLLMWiring(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	var buf bytes.Buffer
	logSetOutput(t, &buf)

	keyPath := filepath.Join(t.TempDir(), "strata-api-key")
	if err := os.WriteFile(keyPath, []byte("test-key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Engine.VLLMURL = "http://jarvis-engine:11434"
	cfg.Engine.VLLMAPIKeyFile = keyPath
	cfg.Engine.MoEVramMB = 12288 // warned, not wrapped
	d, err := newDeps(cfg, context.Background())
	if err != nil {
		t.Fatalf("newDeps: %v", err)
	}
	c, ok := d.eng.(*vllm.Client)
	if !ok {
		t.Fatalf("engine is %T, want *vllm.Client", d.eng)
	}
	if c.BaseURL != cfg.Engine.VLLMURL {
		t.Errorf("client URL = %q, want %q", c.BaseURL, cfg.Engine.VLLMURL)
	}
	if c.APIKey != "test-key" {
		t.Errorf("client APIKey = %q, want test-key (from the file, trimmed)", c.APIKey)
	}
	if d.engineURL != cfg.Engine.VLLMURL || d.engineAPIKey != "test-key" {
		t.Errorf("deps = (%q, %q), want (%q, test-key)", d.engineURL, d.engineAPIKey, cfg.Engine.VLLMURL)
	}
	if !strings.Contains(buf.String(), "ignoring the MoE split") {
		t.Errorf("no warning for the MoE split beside vllm_url: %q", buf.String())
	}
}
