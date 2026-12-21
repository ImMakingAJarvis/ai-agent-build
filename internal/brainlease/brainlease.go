// Package brainlease is the local dispatcher's side of resourced's
// brain-slot pool (card lw-4, docs/agent-lanes.md step 3).
//
// A local round needs one of the engine's build slots. resourced owns the
// count (config/runtime.yaml `slots` minus `chat_slot`); the dispatcher
// asks it for a lease before it hands a job out (POST /lease, device
// brain-slot), records the lease on the job's state, and releases it when
// the round ends — done, failed, killed, or on owner-process death (the
// next dispatch reclaims a lease whose owner PID is gone, the same rule
// claims follow).
//
// The lease is a count, not a byte reservation: the brain's VRAM is its
// standing GPU lease, and this pool only says how many rounds the engine
// runs at once. It never queues — a denied request is the answer the
// dispatcher acts on, and the next poll is the retry.
package brainlease

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/resources"
)

// DefaultURL is resourced's listen address (systemd/resourced.service).
const DefaultURL = "http://172.17.0.1:9104"

// URL is the resourced base URL: $RESOURCED_URL, else DefaultURL.
func URL() string {
	if u := os.Getenv("RESOURCED_URL"); u != "" {
		return strings.TrimRight(u, "/")
	}
	return DefaultURL
}

// Client talks to one resourced. A zero Client is usable.
type Client struct {
	// URL overrides URL() (tests, or a box that listens elsewhere).
	URL string
	// Client is the HTTP client (default: DefaultTimeout).
	Client *http.Client
}

// DefaultTimeout is how long the dispatcher waits for resourced. The
// queue poll runs every few seconds; a slow broker must not stall it.
const DefaultTimeout = 3 * time.Second

func (c *Client) http() *http.Client {
	if c.Client != nil {
		return c.Client
	}
	return &http.Client{Timeout: DefaultTimeout}
}

func (c *Client) base() string {
	if c.URL != "" {
		return strings.TrimRight(c.URL, "/")
	}
	return URL()
}

// Result is one lease request's answer.
type Result struct {
	Granted bool
	Lease   resources.Lease
	// Reason is why resourced denied it (no build slots configured, all
	// slots leased, bad request).
	Reason string
	// Err is a transport failure — resourced down or slow. Callers decide
	// what that means: the dispatcher lets the round start (the worker
	// count still caps concurrency) and says so on stderr.
	Err error
}

// JobLink is the URL a lease request points resourced back at: the job's
// log page on the queue dashboard (card holder-job-client). An empty job
// id gives an empty link, which `omitempty` drops from the body.
func JobLink(jobID string) string {
	if jobID == "" {
		return ""
	}
	return "/jobs/" + jobID + "/log"
}

// Acquire asks resourced for one build slot for holder. The request is
// always kind "job" — this client only ever asks on behalf of a queued
// job — and carries link JobLink(jobID) when the dispatcher knows the
// job's id, so resourced's ledger and the dashboard can point back at
// the round's log. An empty jobID omits link (resourced accepts holders
// that send neither); neither field changes queueing or grant behaviour.
func (c *Client) Acquire(ctx context.Context, holder, capability, jobID string) Result {
	body, err := json.Marshal(resources.Request{
		Holder:     holder,
		Capability: capability,
		Device:     resources.DeviceBrainSlot,
		Slots:      1,
		Kind:       "job",
		Link:       JobLink(jobID),
	})
	if err != nil {
		return Result{Err: err}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base()+"/lease", bytes.NewReader(body))
	if err != nil {
		return Result{Err: err}
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http().Do(req)
	if err != nil {
		return Result{Err: err}
	}
	defer resp.Body.Close()
	var out struct {
		Status string          `json:"status"`
		Lease  resources.Lease `json:"lease"`
		Reason string          `json:"reason"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return Result{Err: fmt.Errorf("brainlease: decode: %w", err)}
	}
	if out.Status != string(resources.Granted) {
		reason := out.Reason
		if reason == "" {
			reason = "resourced did not grant a build slot"
		}
		return Result{Reason: reason}
	}
	return Result{Granted: true, Lease: out.Lease}
}

// Release gives a lease back. An unknown id (already gone, or resourced
// restarted) is not an error: the round is over either way.
func (c *Client) Release(ctx context.Context, leaseID string) error {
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
		return fmt.Errorf("brainlease: release %s: %s", leaseID, resp.Status)
	}
	return nil
}

// PoolState is the brain-slot pool as resourced sees it (card lw-4).
type PoolState struct {
	// Total is the number of build slots the engine runs (0 when resourced
	// has no pool configured).
	Total int
	// Leased is how many of them a round holds right now.
	Leased int
	// OK is false when resourced did not answer, or answered without a
	// brain-slot device: the caller then falls back to counting running
	// rounds alone (and to the runtime config for the clamp).
	OK bool
}

// Pool asks resourced for the brain-slot pool. A slow or dead broker is
// not an error — the caller decides what "unknown" means.
func (c *Client) Pool(ctx context.Context) PoolState {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base()+"/state", nil)
	if err != nil {
		return PoolState{}
	}
	resp, err := c.http().Do(req)
	if err != nil {
		return PoolState{}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return PoolState{}
	}
	var st resources.State
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		return PoolState{}
	}
	out := PoolState{}
	for _, d := range st.Devices {
		if d.Name == resources.DeviceBrainSlot && d.Present {
			out.Total = d.Slots
		}
	}
	for _, l := range st.Leases {
		if l.Device == resources.DeviceBrainSlot {
			out.Leased++
		}
	}
	out.OK = out.Total > 0
	return out
}

// Free is how many build slots no round holds.
func (p PoolState) Free() int {
	n := p.Total - p.Leased
	if n < 0 {
		n = 0
	}
	return n
}
