// agent_run_restart_test.go drives scripts/agent-run-restart against stub
// systemctl / sudo / systemd-run binaries.
//
// The unit under test is the deferred waiter: the transient
// agent-run-restart-later that agent-run-restart arms when a round is
// running, and which must restart the loop only at a gap. PR #806 (2026-12-21)
// changed it from "a different job in current-job means abort" to "follow the
// loop through further rounds"; the old rule silently lost a broker-URL
// restart (specs/agent-run.md, Failure modes). The abort was invisible — the
// waiter exited 0-looking, nothing re-armed, and the service ran on stale
// environment for 15 h — so the fix needs a test that fails on the old
// behaviour, not just a live check that happened to pass once.
//
// The round timeline is driven by the systemctl stub itself (call N applies
// change-at-N / end-at-N), so the tests are deterministic: no sleeps, no
// timing races, and WAIT_TIMEOUT (1 h) is never approached.
package scripts

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// waiterUnit is the transient unit the script arms (overridable in the
// script; pinned here so the tests can assert on it).
const waiterUnit = "ar-test-waiter"

// restartRig is a sandbox the script runs in: its own PATH of stubs, its own
// JARVIS_CONF holding current-job, and a log of every restart it was asked
// for.
type restartRig struct {
	bin    string // on PATH: stubs + the system tools the script uses
	stub   string // timeline files, restart.log
	conf   string // JARVIS_CONF
	unit   string // AGENT_RUN_UNIT
	script string // absolute path to agent-run-restart
}

// stubSystemctl is the whole of systemctl the waiter uses. Besides answering
// is-active and recording restarts, it advances the round timeline: the Nth
// call copies stub/change-at-N into current-job (another round claimed the
// loop) or removes current-job after stub/end-at-N (the round ended). That is
// what lets a test express "a new round takes the loop while we wait" without
// racing the script's 2 s poll.
const stubSystemctl = `#!/bin/bash
n_file="__STUB__/n"
n=$(cat "$n_file" 2>/dev/null || echo 0)
n=$((n + 1))
echo "$n" > "$n_file"

if [ -f "__STUB__/change-at-$n" ]; then
  cat "__STUB__/change-at-$n" > "__CONF__/current-job"
fi
if [ -f "__STUB__/end-at-$n" ]; then
  rm -f "__CONF__/current-job"
fi

case "${1:-}" in
  is-active)
    # The deferred waiter is its own unit. It reads as "not armed" unless the
    # test says otherwise, so main mode arms a fresh one instead of reporting
    # one already pending.
    wunit="$(cat __STUB__/waiter-unit 2>/dev/null)"
    for a in "$@"; do
      [ "$a" = "$wunit" ] && {
        if [ -f "__STUB__/waiter-armed" ]; then exit 0; fi
        exit 3
      }
    done
    if [ -f "__STUB__/inactive-at-$n" ]; then exit 3; fi
    exit 0
    ;;
  restart)
    if [ -f "__CONF__/current-job" ]; then
      echo "restart-mid-round $(cat __CONF__/current-job)" >> "__STUB__/restart.log"
    else
      echo "restart-at-gap" >> "__STUB__/restart.log"
    fi
    exit 0
    ;;
esac
exit 0
`

// stubSudo drops itself and runs the rest: the script only ever calls
// "sudo systemctl …" / "sudo systemd-run …", and the test must never reach a
// real sudo or a real systemd.
const stubSudo = "#!/bin/bash\nexec \"$@\"\n"

func newRestartRig(t *testing.T, conf string) *restartRig {
	t.Helper()
	// The script's shebang is `#!/usr/bin/env bash`, resolved through the
	// rig's PATH — the bash symlink newRestartRig installs below.
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	script, err := filepath.Abs("agent-run-restart")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(script); err != nil {
		t.Skipf("agent-run-restart not readable: %v", err)
	}

	root := t.TempDir()
	r := &restartRig{
		bin:    filepath.Join(root, "bin"),
		stub:   filepath.Join(root, "stub"),
		conf:   filepath.Join(root, "conf"),
		unit:   "ar-test-unit",
		script: script,
	}
	for _, d := range []string{r.bin, r.stub, r.conf} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// The script's own tools. Everything else on a real PATH — systemctl,
	// sudo, systemd-run — is shadowed by a stub below, so no test can touch
	// the machine's systemd.
	for _, tool := range []string{"bash", "cat", "date", "rm", "readlink"} {
		p, err := exec.LookPath(tool)
		if err != nil {
			t.Skipf("%s not available", tool)
		}
		if err := os.Symlink(p, filepath.Join(r.bin, tool)); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(r.bin, "systemctl"),
		strings.NewReplacer("__STUB__", r.stub, "__CONF__", r.conf).Replace(stubSystemctl))
	write(filepath.Join(r.bin, "sudo"), stubSudo)
	// sleep is instant: the poll loop runs to completion in milliseconds.
	write(filepath.Join(r.bin, "sleep"), "#!/bin/bash\nexit 0\n")
	write(filepath.Join(r.stub, "restart.log"), "")
	// The waiter's own unit name, so the systemctl stub can tell "the loop"
	// from "the deferred waiter" without the test passing env to it.
	if err := os.WriteFile(filepath.Join(r.stub, "waiter-unit"), []byte(waiterUnit), 0o644); err != nil {
		t.Fatal(err)
	}

	if conf != "" {
		if err := os.WriteFile(filepath.Join(r.conf, "current-job"), []byte(conf+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

// marker drops a timeline file: at the systemctl stub's nth call.
func (r *restartRig) marker(t *testing.T, name string, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(r.stub, name), []byte(content+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// run executes the script with args, returning its combined output. The
// script's whole PATH is the rig's stub directory, so no call can reach the
// machine's real systemctl or sudo.
func (r *restartRig) run(t *testing.T, args ...string) string {
	t.Helper()
	// 60 s is far beyond what the (instant) sleep stubs need; it only keeps a
	// future regression from hanging the suite forever.
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, r.script, args...)
	cmd.Env = []string{
		"PATH=" + r.bin,
		"HOME=" + filepath.Dir(r.conf),
		"JARVIS_CONF=" + r.conf,
		"AGENT_RUN_UNIT=" + r.unit,
		"AGENT_RUN_DISABLE_FILE=" + filepath.Join(r.conf, "no-such-disable-file"),
		"AGENT_RUN_RESTART_UNIT="+waiterUnit,
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		// A non-zero exit is data here (the hung-round guard dies on purpose),
		// not a harness failure.
		t.Logf("script exit: %v; output:\n%s", err, out)
	}
	return string(out)
}

// addStub drops an executable into the rig's PATH, substituting __STUB__ and
// __CONF__ so the stub can find the rig's files.
func (r *restartRig) addStub(t *testing.T, name, content string) {
	t.Helper()
	content = strings.NewReplacer("__STUB__", r.stub, "__CONF__", r.conf).Replace(content)
	if err := os.WriteFile(filepath.Join(r.bin, name), []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func (r *restartRig) restarts(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(r.stub, "restart.log"))
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if l != "" {
			lines = append(lines, l)
		}
	}
	return lines
}

// The regression PR #806 fixed: a new round taking the loop while the waiter
// waits must be followed, not aborted on. Under the old rule this test's
// waiter died at the hand-off with "aborting deferred restart" and never
// restarted the service at all.
func TestRestartWaiterFollowsANewRoundInsteadOfAborting(t *testing.T) {
	r := newRestartRig(t, "job-a")
	r.marker(t, "change-at-3", "job-b") // another round claims the loop
	r.marker(t, "end-at-6", "")         // …and eventually ends

	out := r.run(t, "--wait", "job-a")

	if !strings.Contains(out, "a new round (job-b) owns the loop") {
		t.Errorf("the waiter did not follow the new round.\noutput:\n%s", out)
	}
	if strings.Contains(out, "aborting deferred restart") {
		t.Errorf("the waiter aborted on the hand-off — the pre-#806 behaviour.\noutput:\n%s", out)
	}
	restarts := r.restarts(t)
	if len(restarts) != 1 {
		t.Fatalf("want exactly 1 restart, got %d (%v).\noutput:\n%s", len(restarts), restarts, out)
	}
	if restarts[0] != "restart-at-gap" {
		t.Errorf("restarted while a round was running: %q.\noutput:\n%s", restarts[0], out)
	}
	if !strings.Contains(out, "round job-b is over; restarting") {
		t.Errorf("the waiter did not restart on the round it followed.\noutput:\n%s", out)
	}
}

// A round that keeps changing must not outlive the waiter's guard — but the
// guard is per-round, so following must reset it. Expressed here as the
// invariant that matters: however many hand-offs happen, the restart lands at
// a gap and only once.
func TestRestartWaiterRestartsOnceAtAGapAfterSeveralHandOffs(t *testing.T) {
	r := newRestartRig(t, "job-a")
	r.marker(t, "change-at-2", "job-b")
	r.marker(t, "change-at-4", "job-c")
	r.marker(t, "change-at-6", "job-d")
	r.marker(t, "end-at-9", "")

	out := r.run(t, "--wait", "job-a")

	if strings.Contains(out, "aborting deferred restart") {
		t.Errorf("a hand-off aborted the deferred restart.\noutput:\n%s", out)
	}
	for _, job := range []string{"job-b", "job-c", "job-d"} {
		if !strings.Contains(out, "a new round ("+job+") owns the loop") {
			t.Errorf("never followed %s.\noutput:\n%s", job, out)
		}
	}
	restarts := r.restarts(t)
	if len(restarts) != 1 || restarts[0] != "restart-at-gap" {
		t.Errorf("want one restart at a gap, got %v.\noutput:\n%s", restarts, out)
	}
}

// The service dying while the waiter waits: restart it at once rather than
// waiting for a gap that will never come.
func TestRestartWaiterRestartsWhenTheServiceGoesInactive(t *testing.T) {
	r := newRestartRig(t, "job-a")
	r.marker(t, "inactive-at-3", "")

	out := r.run(t, "--wait", "job-a")

	if !strings.Contains(out, "went inactive; restarting it now") {
		t.Errorf("the waiter ignored the service going inactive.\noutput:\n%s", out)
	}
	if got := r.restarts(t); len(got) != 1 {
		t.Errorf("want exactly 1 restart, got %v.\noutput:\n%s", got, out)
	}
}

// The other half of "never kill a running round": in main mode, a live round
// means the caller arms the transient waiter and returns — it must not restart
// on the spot.
func TestRestartMidRoundArmsTheWaiterInsteadOfRestarting(t *testing.T) {
	r := newRestartRig(t, "job-a")
	r.addStub(t, "systemd-run", `#!/bin/bash
echo "systemd-run $*" >> "__STUB__/armed.log"
exit 0
`)

	out := r.run(t) // no --now: defer

	armed, err := os.ReadFile(filepath.Join(r.stub, "armed.log"))
	if err != nil {
		t.Fatalf("no waiter was armed.\noutput:\n%s", out)
	}
	if !strings.Contains(string(armed), "--unit="+waiterUnit) {
		t.Errorf("armed the wrong unit: %s", armed)
	}
	if !strings.Contains(string(armed), "--wait job-a") {
		t.Errorf("the armed waiter was not told which round to wait for: %s", armed)
	}
	if !strings.Contains(string(armed), "--property=Environment=JARVIS_CONF="+r.conf) {
		t.Errorf("the armed waiter lost JARVIS_CONF: %s", armed)
	}
	if got := r.restarts(t); len(got) != 0 {
		t.Errorf("restarted mid-round, killing the running round: %v.\noutput:\n%s", got, out)
	}
	if !strings.Contains(out, waiterUnit+" will restart") {
		t.Errorf("the caller did not report the deferral.\noutput:\n%s", out)
	}
}

