// lease.go — the chat service's presence lease on resourced (plan
// machines-view, card mv-6 / holder-jarvis-chat).
//
// The Machines page names every lease holder by the kind it reports. The
// bot holds no work lease — chat replies run on the engine's reserved chat
// slot (CHAT_SLOT_ID, sent to the engine as id_slot), which resourced's
// brain-slot pool deliberately excludes (config/runtime.yaml `slots` minus
// `chat_slot`) — so what the bot holds is a long-lived presence lease on
// the gpu device: kind "chat", no VRAM (the brain's standing lease covers
// the GPU bytes; a 0 MB lease never contends with a round), no build slot.
// It names the bot's row on /machines and links wherever the operator
// points JARVIS_CHAT_LINK.
//
// Fail-open, the same rule the job dispatcher follows
// (internal/agentjob/slotlease.go): resourced down, slow or denying means
// the bot runs without a lease and says so on stderr. The loop re-checks
// every minute, so a resourced restart — its ledger is memory-only —
// re-registers the bot without a chat restart, and a lease left behind by
// a killed container is adopted (or replaced) on the next start.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/brainlease"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/resources"
)

// chatLeaseHolder is the holder string on the bot's lease — the Machines
// page's lease row keys on it.
const chatLeaseHolder = "jarvis-chat"

// Timing: one resourced call is bounded like brainlease's (a slow broker
// must not stall the caller); the loop re-checks once a minute, which is
// also the retry pace while resourced is down.
const (
	chatLeaseInterval       = 60 * time.Second
	chatLeaseOpTimeout      = 3 * time.Second
	chatLeaseReleaseTimeout = 5 * time.Second
)

// chatLeaseLink is the link the lease carries, "" when no URL is genuinely
// known — the field is omitempty, so the key stays out of the request and
// the Machines page falls back to its holder-prefix rule. Conversations
// live in Discord channels the bot joins at runtime, so at service scope
// the only honest link is the operator's: JARVIS_CHAT_LINK, if set (a
// dashboard page, a Plane browse URL, anything).
func chatLeaseLink() string {
	return strings.TrimSpace(os.Getenv("JARVIS_CHAT_LINK"))
}

// chatLeaseRequest is the POST /lease body: a 0 MB gpu presence lease,
// kind "chat" always, link only when known.
func chatLeaseRequest() resources.Request {
	return resources.Request{
		Holder: chatLeaseHolder,
		Device: resources.DeviceGPU,
		Kind:   "chat",
		Link:   chatLeaseLink(),
	}
}

// chatLeaseClient talks to one resourced. The zero Client is usable
// except for URL, which the keeper sets from brainlease.URL().
type chatLeaseClient struct {
	url string
	hc  *http.Client
}

func (c *chatLeaseClient) http() *http.Client {
	if c.hc != nil {
		return c.hc
	}
	return &http.Client{Timeout: chatLeaseOpTimeout}
}

func (c *chatLeaseClient) base() string {
	return strings.TrimRight(c.url, "/")
}

// state is resourced's /state: the granted leases and, separately, the
// wait queue. The bot's lease can be in either.
func (c *chatLeaseClient) state(ctx context.Context) (resources.State, error) {
	var st resources.State
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base()+"/state", nil)
	if err != nil {
		return st, err
	}
	resp, err := c.http().Do(req)
	if err != nil {
		return st, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return st, fmt.Errorf("GET /state: %s", resp.Status)
	}
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		return st, fmt.Errorf("decode /state: %w", err)
	}
	return st, nil
}

// acquire POSTs the request and returns the lease id and whether it was
// granted or queued. A queued lease keeps
// its id too (release withdraws queued requests); a denial is an error the
// keeper logs and retries on the next tick.
func (c *chatLeaseClient) acquire(ctx context.Context, req resources.Request) (string, resources.Status, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return "", "", err
	}
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base()+"/lease", bytes.NewReader(body))
	if err != nil {
		return "", "", err
	}
	hreq.Header.Set("Content-Type", "application/json")
	resp, err := c.http().Do(hreq)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	var out struct {
		Status string          `json:"status"`
		Lease  resources.Lease `json:"lease"`
		Reason string          `json:"reason"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", "", fmt.Errorf("decode lease answer: %w", err)
	}
	switch status := resources.Status(out.Status); status {
	case resources.Granted, resources.Queued:
		return out.Lease.ID, status, nil
	default:
		reason := out.Reason
		if reason == "" {
			reason = resp.Status
		}
		return "", "", fmt.Errorf("resourced did not grant the chat lease: %s", reason)
	}
}

// release gives the lease back. An unknown id (already gone, or resourced
// restarted and forgot it) is not an error — the bot is down either way.
func (c *chatLeaseClient) release(ctx context.Context, leaseID string) error {
	if leaseID == "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.base()+"/lease/"+leaseID, nil)
	if err != nil {
		return err
	}
	resp, err := c.http().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("release %s: %s", leaseID, resp.Status)
	}
	return nil
}

// findChatLease is the bot's own lease in /state, if any: a granted one
// first, else its request still waiting in the queue — missing that one
// would queue another request on every tick.
func findChatLease(st resources.State) (resources.Lease, resources.Status, bool) {
	if l, ok := chatLeaseIn(st.Leases); ok {
		return l, resources.Granted, true
	}
	if l, ok := chatLeaseIn(st.Queued); ok {
		return l, resources.Queued, true
	}
	return resources.Lease{}, "", false
}

// chatLeaseIn matches holder and kind together, so an unrelated lease
// that happens to share the holder name is not adopted.
func chatLeaseIn(leases []resources.Lease) (resources.Lease, bool) {
	for _, l := range leases {
		if l.Holder == chatLeaseHolder && l.Kind == "chat" {
			return l, true
		}
	}
	return resources.Lease{}, false
}

// chatLeaseKeeper owns the bot's presence lease: a background loop that
// adopts or acquires it (and re-acquires after a resourced restart), and a
// stop() that releases it at shutdown.
type chatLeaseKeeper struct {
	client *chatLeaseClient
	cancel context.CancelFunc
	done   chan struct{}

	mu         sync.Mutex
	id         string           // lease id held or adopted ("" = none)
	status     resources.Status // granted or queued, for the log line on a change
	failLogged bool             // the current failure stretch is already on stderr
}

func newChatLeaseKeeper() *chatLeaseKeeper {
	return &chatLeaseKeeper{
		client: &chatLeaseClient{url: brainlease.URL()},
		done:   make(chan struct{}),
	}
}

// start runs the keep-loop in the background; it never blocks the caller.
func (k *chatLeaseKeeper) start() {
	var ctx context.Context
	ctx, k.cancel = context.WithCancel(context.Background())
	go k.run(ctx)
}

func (k *chatLeaseKeeper) run(ctx context.Context) {
	defer close(k.done)
	t := time.NewTicker(chatLeaseInterval)
	defer t.Stop()
	for {
		k.ensure(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// ensure adopts the bot's existing lease or asks resourced for a new one.
// One bounded call pair per tick; every failure path returns quietly and
// the next tick retries.
func (k *chatLeaseKeeper) ensure(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	ictx, cancel := context.WithTimeout(ctx, chatLeaseOpTimeout)
	defer cancel()
	st, err := k.client.state(ictx)
	if err != nil {
		k.fail(fmt.Sprintf("resourced %s: %v", k.client.base(), err))
		return
	}
	if l, status, ok := findChatLease(st); ok {
		k.mu.Lock()
		changed := k.id != l.ID || k.status != status
		k.id, k.status = l.ID, status
		k.failLogged = false
		k.mu.Unlock()
		if changed {
			log.Printf("jarvis-chat: resourced lease %s %s (holder %s, kind chat)", l.ID, status, chatLeaseHolder)
		}
		return
	}
	id, status, err := k.client.acquire(ictx, chatLeaseRequest())
	if err != nil {
		k.fail(err.Error())
		return
	}
	k.mu.Lock()
	k.id, k.status = id, status
	k.failLogged = false
	k.mu.Unlock()
	log.Printf("jarvis-chat: resourced lease %s %s (holder %s, kind chat)", id, status, chatLeaseHolder)
}

// fail logs a failure once per stretch: the loop ticks every minute, and a
// resourced that stays down must not spam stderr. The next success resets
// the stretch.
func (k *chatLeaseKeeper) fail(msg string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if !k.failLogged {
		k.failLogged = true
		log.Printf("jarvis-chat: chat lease: %s — running without a lease", msg)
	}
}

// stop ends the loop and releases the held lease. Bounded both ways: a
// hung resourced must not hold up the shutdown that includes it.
func (k *chatLeaseKeeper) stop() {
	if k.cancel == nil {
		return // never started
	}
	k.cancel()
	select {
	case <-k.done:
	case <-time.After(chatLeaseOpTimeout + time.Second):
	}
	k.mu.Lock()
	id := k.id
	k.id = ""
	k.mu.Unlock()
	if id == "" {
		return
	}
	rctx, cancel := context.WithTimeout(context.Background(), chatLeaseReleaseTimeout)
	defer cancel()
	if err := k.client.release(rctx, id); err != nil {
		log.Printf("jarvis-chat: release lease %s: %v", id, err)
		return
	}
	log.Printf("jarvis-chat: resourced lease %s released", id)
}
