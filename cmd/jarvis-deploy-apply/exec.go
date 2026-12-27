package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Runner runs one command (in dir when non-empty) and returns its combined
// output. Tests replace it; main uses exec.
type Runner func(dir, name string, args ...string) (string, error)

// Exec carries out a Plan: build everything, then install and restart one
// target at a time, verify each, roll a failed one back.
type Exec struct {
	Tree    string // deploy tree
	Project string // compose project
	BinDir  string // /usr/local/bin
	UnitDir string // /etc/systemd/system
	TmpDir  string
	Sudo    bool
	Run     Runner
	Compose map[string]Svc
	// ComposeFile is the docker-compose.yml compose commands execute
	// against; empty means the tree's live file. main sets it to the
	// gather-time snapshot the plan was built from — the tree can move to
	// a newer merge while Apply runs, and the live file then lacks
	// services the plan has ("no such service: kshadow", deploy
	// 357c56d..d9884d5, 2026-12-15).
	ComposeFile string
	Notify      func(msg string)
	Log         func(format string, a ...any)
	Now         func() time.Time
	Sleep       func(time.Duration)
	Idle        func() bool // no chat reply in flight
	GateWait    time.Duration
	// SwapIdle reports that resourced has no brain swap in flight;
	// SwapWait bounds the wait (nil SwapIdle = no wait).
	SwapIdle func() bool
	SwapWait time.Duration
	// UnitOnHost reports that systemd knows the unit. nil assumes every unit
	// is installed. Apply skips a host target whose unit is missing instead
	// of failing the deploy on "Unit <x> not found" (deploy ab81767..c9274f5,
	// 2026-12-22); the planner's Input.HostUnits check is the first line,
	// this is the second for a nil HostUnits or a unit that went away during
	// the build phase.
	UnitOnHost func(name string) bool
	Settle     time.Duration
	Timeout    time.Duration // verify budget per target
	Probe      func(url string) error

	commit string
}

// Result is what happened; Failed non-empty means the deploy is a failure.
// Skipped names a target deliberately left alone (its unit is not installed
// on the host): the rest of the merge still applies, and the notify says who
// has to finish it by hand.
type Result struct {
	Built, Installed, Restarted, RolledBack, Skipped, Failed []string
}

func (e *Exec) sudo(name string, args ...string) (string, error) {
	if e.Sudo {
		return e.Run("", "sudo", append([]string{name}, args...)...)
	}
	return e.Run("", name, args...)
}

// compose runs docker compose against the snapshot the plan was built from
// (e.ComposeFile; the tree's live file when unset). --project-directory keeps
// build contexts, .env and relative paths resolving against the deploy tree
// exactly as they did when -f pointed inside it.
func (e *Exec) compose(args ...string) (string, error) {
	f := e.ComposeFile
	if f == "" {
		f = filepath.Join(e.Tree, "docker-compose.yml")
	}
	return e.Run(e.Tree, "docker", append([]string{"compose", "--project-directory", e.Tree, "-p", e.Project, "-f", f}, args...)...)
}

func (e *Exec) fail(res *Result, name, format string, a ...any) {
	msg := fmt.Sprintf(format, a...)
	e.Log("FAILED %s: %s", name, msg)
	res.Failed = append(res.Failed, name)
	e.Notify(fmt.Sprintf("deploy %s: %s FAILED — %s", short(e.commit), name, msg))
}

// Apply runs the plan. It returns an error when anything failed.
func (e *Exec) Apply(p Plan) (Result, error) {
	var res Result
	e.commit = p.New
	ts := e.Now().UTC().Format("20060102-150405")
	for _, m := range p.Manual {
		e.Notify(fmt.Sprintf("merge %s needs a hand: %s (%s)", short(p.New), m.Name, m.Why))
	}
	if len(p.Bins)+len(p.Units)+len(p.Targets)+len(p.Pinned) == 0 {
		return res, nil
	}

	// 1. build everything first; nothing is touched when a build fails.
	var buildFail []string
	for _, b := range p.Bins {
		out := filepath.Join(e.TmpDir, b)
		if o, err := e.Run(e.Tree, "go", "build", "-o", out, "./cmd/"+b); err != nil {
			e.Log("build %s failed: %v\n%s", b, err, tail(o))
			buildFail = append(buildFail, b)
			continue
		}
		res.Built = append(res.Built, b)
	}
	oldImage := map[string]string{}
	for _, t := range p.Targets {
		if t.Kind != "container" || !t.Build {
			continue
		}
		if img := e.Compose[t.Name].Image; img != "" {
			if id, err := e.Run("", "docker", "image", "inspect", "-f", "{{.Id}}", img); err == nil {
				oldImage[t.Name] = strings.TrimSpace(id)
			}
		}
		if o, err := e.compose("build", t.Name); err != nil {
			e.Log("image %s build failed: %v\n%s", t.Name, err, tail(o))
			buildFail = append(buildFail, t.Name)
			continue
		}
		res.Built = append(res.Built, t.Name)
	}
	if len(buildFail) > 0 {
		res.Failed = buildFail
		e.Notify(fmt.Sprintf("deploy %s aborted, nothing restarted: build failed for %s", short(p.New), strings.Join(buildFail, ", ")))
		return res, fmt.Errorf("build failed: %s", strings.Join(buildFail, ", "))
	}

	// 2. pinned deploy points. These run the spec's installer from the deploy
	// tree; they never start or restart the associated container. A failure
	// stops the range before units, binaries or service restarts are touched.
	for _, x := range p.Pinned {
		out, err := e.Run(e.Tree, "bash", x.Script)
		if err != nil {
			e.fail(&res, x.Spec, "pinned install %s: %v %s", x.Script, err, tail(out))
			return res, fmt.Errorf("pinned install failed: %s", x.Spec)
		}
		res.Installed = append(res.Installed, x.Spec)
		e.Log("installed %s ok", x.Spec)
	}

	// 3. unit files, then binaries.
	unitBak := map[string]string{}
	reload := false
	for _, u := range p.Units {
		installed := filepath.Join(e.UnitDir, u)
		cur, err := os.ReadFile(installed)
		if err != nil {
			// The planner keeps a unit the host does not know out of the
			// restart list; this is the race (installed or removed between
			// gather and Apply) and the nil-HostUnits fallback. Never install
			// half a service here: its binary comes with its install script.
			e.Notify(fmt.Sprintf("merge %s adds unit %s: not installed on the host — run its install script by hand", short(p.New), u))
			continue
		}
		src, err := os.ReadFile(filepath.Join(e.Tree, "systemd", u))
		if err != nil {
			e.fail(&res, u, "read unit: %v", err)
			continue
		}
		want := strings.ReplaceAll(string(src), "/home/agent/ai-agent-build", e.Tree)
		if string(cur) == want {
			continue
		}
		tmp := filepath.Join(e.TmpDir, u)
		if err := os.WriteFile(tmp, []byte(want), 0o644); err != nil {
			e.fail(&res, u, "write unit: %v", err)
			continue
		}
		bak := installed + ".bak-" + ts
		if _, err := e.sudo("cp", "-p", installed, bak); err != nil {
			e.fail(&res, u, "backup unit: %v", err)
			continue
		}
		if o, err := e.sudo("install", "-m", "644", tmp, installed); err != nil {
			e.fail(&res, u, "install unit: %v %s", err, tail(o))
			continue
		}
		unitBak[u] = bak
		reload = true
	}
	binBak := map[string]string{}
	for _, b := range p.Bins {
		dst := filepath.Join(e.BinDir, b)
		if _, err := os.Stat(dst); err == nil {
			bak := dst + ".bak-" + ts
			if _, err := e.sudo("cp", "-p", dst, bak); err != nil {
				e.fail(&res, b, "backup binary: %v", err)
				continue
			}
			binBak[b] = bak
		}
		if o, err := e.sudo("install", "-m", "755", filepath.Join(e.TmpDir, b), dst); err != nil {
			e.fail(&res, b, "install binary: %v %s", err, tail(o))
		}
	}
	if reload {
		e.sudo("systemctl", "daemon-reload")
	}

	// 4. restart one target at a time, verify, roll back on failure.
	for _, t := range p.Targets {
		if t.Gate {
			e.waitIdle(t.Name)
		}
		if t.SwapGate && !e.waitSwapIdle(t.Name) {
			// Never kill a swap mid-way. The new binary is installed but
			// not running; Apply fails so the range stays pending and the
			// next deploy restarts it. No rollback: nothing was restarted.
			e.fail(&res, t.Name, "brain swap still in flight after %s — not restarted, the next deploy retries", e.SwapWait)
			continue
		}
		if t.Kind == "host" && e.UnitOnHost != nil && !e.UnitOnHost(t.Name) {
			// Second line behind the planner's HostUnits check (gather could
			// not ask, or the unit went away during the build phase). The
			// restart would die with "Unit <name> not found" and roll back a
			// deploy that otherwise worked — deploy ab81767..c9274f5,
			// 2026-12-22. Install it by hand; the next deploy restarts it.
			e.Log("SKIPPED %s: not installed on the host — not restarted", t.Name)
			e.Notify(fmt.Sprintf("merge %s: %s is not installed on the host — not restarted; install it by hand and the next deploy takes it", short(p.New), t.Name))
			res.Skipped = append(res.Skipped, t.Name)
			continue
		}
		var err error
		switch t.Kind {
		case "host":
			err = e.restartHost(t)
		default:
			err = e.restartContainer(t)
		}
		if err == nil {
			err = e.verify(t)
		}
		if err == nil {
			res.Restarted = append(res.Restarted, t.Name)
			e.Log("restarted %s ok", t.Name)
			continue
		}
		e.fail(&res, t.Name, "%v; rolling back", err)
		if rerr := e.rollback(t, binBak, unitBak, oldImage[t.Name]); rerr != nil {
			e.Notify(fmt.Sprintf("deploy %s: rollback of %s FAILED (%v) — needs a hand", short(p.New), t.Name, rerr))
		} else {
			res.RolledBack = append(res.RolledBack, t.Name)
			e.Notify(fmt.Sprintf("deploy %s: %s rolled back to the previous version", short(p.New), t.Name))
		}
	}

	e.Notify(summary(p, res))
	if len(res.Failed) > 0 {
		return res, fmt.Errorf("failed: %s", strings.Join(res.Failed, ", "))
	}
	return res, nil
}

func summary(p Plan, r Result) string {
	var parts []string
	if len(r.Built) > 0 {
		parts = append(parts, "rebuilt "+strings.Join(r.Built, ", "))
	}
	if len(r.Installed) > 0 {
		parts = append(parts, "installed pinned "+strings.Join(r.Installed, ", "))
	}
	if len(r.Restarted) > 0 {
		parts = append(parts, "restarted "+strings.Join(r.Restarted, ", "))
	}
	if len(r.Skipped) > 0 {
		parts = append(parts, "needs a hand "+strings.Join(r.Skipped, ", "))
	}
	if len(r.Failed) > 0 {
		parts = append(parts, "FAILED "+strings.Join(r.Failed, ", "))
	}
	if len(parts) == 0 {
		parts = append(parts, "no changes applied")
	}
	return fmt.Sprintf("deployed %s: %s", short(p.New), strings.Join(parts, "; "))
}

func (e *Exec) waitIdle(name string) {
	if e.Idle == nil {
		return
	}
	deadline := e.Now().Add(e.GateWait)
	for !e.Idle() {
		if !e.Now().Before(deadline) {
			e.Log("%s: chat still busy after %s, restarting anyway", name, e.GateWait)
			return
		}
		e.Sleep(5 * time.Second)
	}
}

// waitSwapIdle waits (bounded by SwapWait) until no brain swap is in
// flight. It reports false when one still is at the deadline.
func (e *Exec) waitSwapIdle(name string) bool {
	if e.SwapIdle == nil {
		return true
	}
	deadline := e.Now().Add(e.SwapWait)
	logged := false
	for !e.SwapIdle() {
		if !e.Now().Before(deadline) {
			return false
		}
		if !logged {
			e.Log("%s: brain swap in flight, waiting up to %s", name, e.SwapWait)
			logged = true
		}
		e.Sleep(5 * time.Second)
	}
	return true
}

func (e *Exec) restartHost(t Target) error {
	o, err := e.sudo("systemctl", "restart", t.Name)
	if err != nil {
		return fmt.Errorf("systemctl restart: %v %s", err, tail(o))
	}
	return nil
}

func (e *Exec) restartContainer(t Target) error {
	var o string
	var err error
	// A service with no container yet (new in this merge, image-only)
	// needs up: compose restart on it is a silent no-op.
	if id, _ := e.compose("ps", "-a", "-q", t.Name); t.Build || strings.TrimSpace(id) == "" {
		o, err = e.compose("up", "-d", "--no-deps", t.Name)
	} else {
		o, err = e.compose("restart", t.Name)
	}
	if err != nil {
		return fmt.Errorf("compose: %v %s", err, tail(o))
	}
	return nil
}

// verify polls until the target is up and stays up for Settle, or Timeout.
func (e *Exec) verify(t Target) error {
	deadline := e.Now().Add(e.Timeout)
	var last error
	for {
		last = e.check(t)
		if last == nil {
			e.Sleep(e.Settle)
			if last = e.check(t); last == nil {
				return nil
			}
		}
		if !e.Now().Before(deadline) {
			return fmt.Errorf("verify: %v", last)
		}
		e.Sleep(2 * time.Second)
	}
}

func (e *Exec) check(t Target) error {
	if t.Kind == "host" {
		o, _ := e.Run("", "systemctl", "is-active", t.Name)
		if st := strings.TrimSpace(o); st != "active" {
			return fmt.Errorf("%s is %q", t.Name, st)
		}
		if t.Health != "" && e.Probe != nil {
			return e.Probe(t.Health)
		}
		return nil
	}
	id, err := e.compose("ps", "-q", t.Name)
	id = strings.TrimSpace(id)
	if err != nil || id == "" {
		return fmt.Errorf("no container for %s", t.Name)
	}
	o, err := e.Run("", "docker", "inspect", "-f", "{{.State.Status}}|{{if .State.Health}}{{.State.Health.Status}}{{end}}|{{.RestartCount}}", id)
	if err != nil {
		return err
	}
	st, rest, _ := strings.Cut(strings.TrimSpace(o), "|")
	health, _, _ := strings.Cut(rest, "|")
	if st == "running" && (health == "" || health == "healthy") {
		return nil
	}
	// Say why, not just the state: "ha is restarting/" on its own told the
	// reader nothing about the crash-loop behind it (2026-12-16). The last
	// log lines name the failing dependency; redact, they may carry a URL
	// with the broker password in it.
	msg := fmt.Sprintf("%s is %s/%s", t.Name, st, health)
	if n := strings.TrimSpace(strings.SplitN(rest, "|", 2)[1]); n != "" && n != "0" {
		msg += fmt.Sprintf(" (restarts: %s)", n)
	}
	return fmt.Errorf("%s%s", msg, redact(tail(e.containerLogs(id))))
}

// containerLogs is the last few lines of a container, for a failure message.
func (e *Exec) containerLogs(id string) string {
	o, err := e.Run("", "docker", "logs", "--tail", "3", id)
	if err != nil {
		return ""
	}
	return "\nlast logs: " + strings.TrimSpace(o)
}

// redact blanks the password of an amqp://user:pass@ or https://user:pass@
// URL, so a log line quoted into the error queue or a PR cannot leak it.
var redactURL = regexp.MustCompile(`([a-z][a-z0-9+.-]*://[^:/@\s]+:)[^@\s]+(@)`)

func redact(s string) string { return redactURL.ReplaceAllString(s, "${1}…${2}") }

func (e *Exec) rollback(t Target, binBak, unitBak map[string]string, oldImage string) error {
	if t.Kind == "container" {
		if oldImage == "" || e.Compose[t.Name].Image == "" {
			return fmt.Errorf("no previous image recorded")
		}
		if o, err := e.Run("", "docker", "tag", oldImage, e.Compose[t.Name].Image); err != nil {
			return fmt.Errorf("retag: %v %s", err, tail(o))
		}
		if o, err := e.compose("up", "-d", "--no-deps", "--force-recreate", t.Name); err != nil {
			return fmt.Errorf("up: %v %s", err, tail(o))
		}
		return e.verify(t)
	}
	for _, b := range t.Bins {
		if bak, ok := binBak[b]; ok {
			if o, err := e.sudo("install", "-m", "755", bak, filepath.Join(e.BinDir, b)); err != nil {
				return fmt.Errorf("restore %s: %v %s", b, err, tail(o))
			}
		}
	}
	if bak, ok := unitBak[t.Name]; ok {
		if o, err := e.sudo("install", "-m", "644", bak, filepath.Join(e.UnitDir, t.Name)); err != nil {
			return fmt.Errorf("restore unit: %v %s", err, tail(o))
		}
		e.sudo("systemctl", "daemon-reload")
	}
	if err := e.restartHost(t); err != nil {
		return err
	}
	return e.verify(t)
}

func tail(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 400 {
		return "…" + s[len(s)-400:]
	}
	return s
}

// httpProbe is the real Probe: 2xx/3xx = up.
// resourcedStateURL is resourced's GET /state on the docker bridge
// gateway (it listens only there).
const resourcedStateURL = "http://" + dockerGateway + ":9104/state"

// swapIdleFrom reads resourced's GET /state body: false only when it
// says a swap is busy. A body without the field (a resourced from before
// the field existed) or one that does not parse counts as idle.
func swapIdleFrom(body []byte) bool {
	var st struct {
		Swap *struct {
			Busy bool `json:"busy"`
		} `json:"swap"`
	}
	if json.Unmarshal(body, &st) != nil || st.Swap == nil {
		return true
	}
	return !st.Swap.Busy
}

// resourcedSwapIdle asks the live resourced. Unreachable = idle: a
// resourced that does not answer is not running a swap we could save.
func resourcedSwapIdle() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, resourcedStateURL, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return true
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return true
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return true
	}
	return swapIdleFrom(b)
}

func httpProbe(url string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("%s -> %d", url, resp.StatusCode)
	}
	return nil
}
