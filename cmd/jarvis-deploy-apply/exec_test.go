package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fake struct {
	cmds   []string
	failOn string // substring of a command line that fails
	active string // systemctl is-active answer
	notes  []string
	noCtr  bool // ps -q answers nothing until an up -d has run
}

func (f *fake) run(dir, name string, args ...string) (string, error) {
	line := name + " " + strings.Join(args, " ")
	f.cmds = append(f.cmds, line)
	if f.failOn != "" && strings.Contains(line, f.failOn) {
		return "boom", fmt.Errorf("exit 1")
	}
	switch {
	case strings.Contains(line, "is-active"):
		return f.active + "\n", nil
	case strings.Contains(line, "image inspect"):
		return "sha256:old\n", nil
	case strings.Contains(line, " up -d"):
		f.noCtr = false
	case strings.Contains(line, " ps ") && strings.Contains(line, " -q "):
		if f.noCtr {
			return "", nil
		}
		return "cid\n", nil
	case strings.Contains(line, "docker inspect"):
		return "running||0\n", nil
	case strings.Contains(line, "docker logs"):
		return "connect: connection refused\n", nil
	}
	return "", nil
}

func (f *fake) ran(sub string) bool {
	for _, c := range f.cmds {
		if strings.Contains(c, sub) {
			return true
		}
	}
	return false
}

func newExec(t *testing.T, f *fake) *Exec {
	tree := t.TempDir()
	bin := t.TempDir()
	os.WriteFile(filepath.Join(bin, "svc"), []byte("old"), 0o755)
	now := time.Unix(1_000_000, 0)
	return &Exec{Tree: tree, Project: "p", BinDir: bin, UnitDir: t.TempDir(), TmpDir: t.TempDir(),
		Run: f.run, Compose: map[string]Svc{"web": {Image: "jarvis/web:local"}},
		Notify: func(m string) { f.notes = append(f.notes, m) }, Log: func(string, ...any) {},
		Now: func() time.Time { return now }, Sleep: func(d time.Duration) { now = now.Add(d) },
		GateWait: time.Minute, Settle: time.Second, Timeout: 10 * time.Second}
}

func hostPlan() Plan {
	return Plan{New: "bbbbbbb2", Bins: []string{"svc"},
		Targets: []Target{{Kind: "host", Name: "svc.service", Bins: []string{"svc"}}}}
}

func TestApplyHostOK(t *testing.T) {
	f := &fake{active: "active"}
	e := newExec(t, f)
	res, err := e.Apply(hostPlan())
	if err != nil || len(res.Restarted) != 1 {
		t.Fatalf("%v %+v", err, res)
	}
	if !f.ran("cp -p") || !f.ran("install -m 755") || !f.ran("systemctl restart svc.service") {
		t.Fatalf("missing steps: %v", f.cmds)
	}
	if !strings.Contains(f.notes[len(f.notes)-1], "deployed bbbbbbb: rebuilt svc; restarted svc.service") {
		t.Fatalf("summary: %v", f.notes)
	}
}

func TestBuildFailureRestartsNothing(t *testing.T) {
	f := &fake{active: "active", failOn: "go build"}
	e := newExec(t, f)
	p := hostPlan()
	p.Targets = append(p.Targets, Target{Kind: "container", Name: "web", Build: true})
	_, err := e.Apply(p)
	if err == nil {
		t.Fatal("want error")
	}
	for _, bad := range []string{"systemctl restart", "install -m", "up -d", " restart web"} {
		if f.ran(bad) {
			t.Errorf("ran %q after a failed build: %v", bad, f.cmds)
		}
	}
}

func TestImageBuildFailureRestartsNothing(t *testing.T) {
	f := &fake{active: "active", failOn: "compose -p p -f "}
	_ = f
	f = &fake{active: "active", failOn: " build web"}
	e := newExec(t, f)
	p := hostPlan()
	p.Targets = append(p.Targets, Target{Kind: "container", Name: "web", Build: true})
	if _, err := e.Apply(p); err == nil {
		t.Fatal("want error")
	}
	if f.ran("systemctl restart") || f.ran("install -m 755") {
		t.Fatalf("restarted after failed image build: %v", f.cmds)
	}
}

func TestRollbackOnFailedVerify(t *testing.T) {
	f := &fake{active: "failed"}
	e := newExec(t, f)
	res, err := e.Apply(hostPlan())
	if err == nil || len(res.Failed) == 0 {
		t.Fatalf("want failure: %v %+v", err, res)
	}
	// installed the new binary, then restored the .bak copy.
	var installs []string
	for _, c := range f.cmds {
		if strings.Contains(c, "install -m 755") {
			installs = append(installs, c)
		}
	}
	if len(installs) != 2 || !strings.Contains(installs[1], ".bak-") {
		t.Fatalf("no restore from backup: %v", installs)
	}
	restarts := 0
	for _, c := range f.cmds {
		if strings.Contains(c, "systemctl restart svc.service") {
			restarts++
		}
	}
	if restarts != 2 {
		t.Fatalf("restart count %d: %v", restarts, f.cmds)
	}
	var alert bool
	for _, n := range f.notes {
		alert = alert || strings.Contains(n, "FAILED")
	}
	if !alert {
		t.Fatalf("no alert: %v", f.notes)
	}
}

// A container in docker's restart backoff is not a failed deploy: verify
// keeps polling through it. ha sat in backoff for over 90 s on
// 2026-12-16 and the old 90 s budget rolled the whole deploy back.
func TestVerifyWaitsOutRestartBackoff(t *testing.T) {
	f := &fake{active: "active"}
	e := newExec(t, f)
	e.Timeout = 3 * time.Minute
	tgt := Target{Kind: "container", Name: "web"}
	// restarting for the first two minutes, then running.
	deadline := e.Now().Add(2 * time.Minute)
	e.Run = func(dir, name string, args ...string) (string, error) {
		line := name + " " + strings.Join(args, " ")
		if strings.Contains(line, "docker inspect") && e.Now().Before(deadline) {
			return "restarting||7\n", nil
		}
		return f.run(dir, name, args...)
	}
	if err := e.verify(tgt); err != nil {
		t.Fatalf("verify gave up on a backoff: %v", err)
	}
}

// The failure names the state, the restart count and the last logs, with
// any broker password in a URL redacted.
func TestVerifyFailureExplains(t *testing.T) {
	f := &fake{active: "active"}
	e := newExec(t, f)
	e.Timeout = 4 * time.Second
	e.Run = func(dir, name string, args ...string) (string, error) {
		line := name + " " + strings.Join(args, " ")
		switch {
		case strings.Contains(line, "docker inspect"):
			return "restarting||15\n", nil
		case strings.Contains(line, "docker logs"):
			return "mqtt connect mqtt://rabbitmq:supersecret@rabbitmq:1883: refused\n", nil
		}
		return f.run(dir, name, args...)
	}
	err := e.verify(Target{Kind: "container", Name: "ha"})
	if err == nil {
		t.Fatal("want failure")
	}
	msg := err.Error()
	for _, want := range []string{"ha is restarting", "restarts: 15", "last logs:", "refused"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message %q lacks %q", msg, want)
		}
	}
	if strings.Contains(msg, "supersecret") {
		t.Fatalf("password in the failure message: %q", msg)
	}
}

func TestContainerRollbackRetagsPreviousImage(t *testing.T) {
	f := &fake{active: "active", failOn: "docker inspect -f {{.State"}
	e := newExec(t, f)
	_, err := e.Apply(Plan{New: "bbbbbbb2", Targets: []Target{{Kind: "container", Name: "web", Build: true}}})
	if err == nil {
		t.Fatal("want failure")
	}
	if !f.ran("docker tag sha256:old jarvis/web:local") || !f.ran("--force-recreate web") {
		t.Fatalf("no image rollback: %v", f.cmds)
	}
}

// A new image-only service (no build:, no container yet) is created
// with up -d, not a no-op compose restart (livekit, deploy ec755e6).
func TestNewImageOnlyServiceIsCreated(t *testing.T) {
	f := &fake{active: "active", noCtr: true}
	e := newExec(t, f)
	if _, err := e.Apply(Plan{New: "bbbbbbb2", Targets: []Target{{Kind: "container", Name: "web"}}}); err != nil {
		t.Fatalf("apply: %v %v", err, f.cmds)
	}
	if !f.ran("up -d --no-deps web") || f.ran("restart web") {
		t.Fatalf("want up -d, not restart: %v", f.cmds)
	}
}

func TestExistingImageOnlyServiceIsRestarted(t *testing.T) {
	f := &fake{active: "active"}
	e := newExec(t, f)
	if _, err := e.Apply(Plan{New: "bbbbbbb2", Targets: []Target{{Kind: "container", Name: "web"}}}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if !f.ran("restart web") || f.ran("up -d") {
		t.Fatalf("want restart: %v", f.cmds)
	}
}

func TestGateWaitsThenProceeds(t *testing.T) {
	f := &fake{active: "active"}
	e := newExec(t, f)
	polls := 0
	e.Idle = func() bool { polls++; return false }
	_, err := e.Apply(Plan{New: "bbbbbbb2", Targets: []Target{{Kind: "container", Name: "web", Gate: true}}})
	if err != nil || polls < 5 || !f.ran(" restart web") {
		t.Fatalf("err %v polls %d cmds %v", err, polls, f.cmds)
	}
}

func TestManualPostsNote(t *testing.T) {
	f := &fake{}
	e := newExec(t, f)
	res, err := e.Apply(Plan{New: "bbbbbbb2", Manual: []Manual{{"engine", "x"}}})
	if err != nil || len(f.cmds) != 0 || len(f.notes) != 1 || !strings.Contains(f.notes[0], "needs a hand: engine") {
		t.Fatalf("%v %+v %v %v", err, res, f.cmds, f.notes)
	}
}

// Deploy ab81767..c9274f5 (2026-12-22): jarvis-benchrun.service was new in
// the merge, the unit was not on the host, and `systemctl restart` answered
// "Unit not found" — the deploy failed and rolled back everything the rest of
// the merge had done. A host target whose unit is missing is skipped, not
// failed: the merge still applies and the notify says who finishes it.
func TestHostTargetWithoutUnitIsSkipped(t *testing.T) {
	f := &fake{active: "active"}
	e := newExec(t, f)
	e.UnitOnHost = func(n string) bool { return false }
	res, err := e.Apply(hostPlan())
	if err != nil || len(res.Restarted) != 0 || len(res.Failed) != 0 || len(res.Skipped) != 1 {
		t.Fatalf("want a skipped, non-failed target: err %v %+v", err, res)
	}
	if res.Skipped[0] != "svc.service" || f.ran("restart svc.service") {
		t.Fatalf("skipped %v cmds %v", res.Skipped, f.cmds)
	}
	said := false
	for _, n := range f.notes {
		said = said || strings.Contains(n, "svc.service is not installed on the host")
	}
	if !said {
		t.Fatalf("no note about the missing unit: %v", f.notes)
	}
}

// Incident 2026-12-14 16:44: a restart of resourced mid-swap killed
// `jarvis-swap out --voice` and stranded the box. The swap gate waits.
func TestSwapGateWaitsForSwapToFinish(t *testing.T) {
	f := &fake{active: "active"}
	e := newExec(t, f)
	e.SwapWait = 10 * time.Minute
	polls := 0
	e.SwapIdle = func() bool { polls++; return polls > 3 }
	_, err := e.Apply(Plan{New: "bbbbbbb2", Targets: []Target{{Kind: "host", Name: "resourced.service", SwapGate: true}}})
	if err != nil || polls != 4 || !f.ran("restart resourced.service") {
		t.Fatalf("err %v polls %d cmds %v", err, polls, f.cmds)
	}
}

func TestSwapGateSkipsRestartWhenStillBusy(t *testing.T) {
	f := &fake{active: "active"}
	e := newExec(t, f)
	e.SwapWait = time.Minute
	e.SwapIdle = func() bool { return false }
	res, err := e.Apply(Plan{New: "bbbbbbb2", Targets: []Target{{Kind: "host", Name: "resourced.service", SwapGate: true}}})
	if err == nil || f.ran("restart resourced.service") || len(res.Failed) != 1 || len(res.RolledBack) != 0 {
		t.Fatalf("want a failed, un-restarted target: err %v res %+v cmds %v", err, res, f.cmds)
	}
}

func TestSwapGateIgnoredForOtherTargets(t *testing.T) {
	f := &fake{active: "active"}
	e := newExec(t, f)
	e.SwapWait = time.Minute
	e.SwapIdle = func() bool { t.Fatal("polled resourced for an ungated target"); return true }
	if _, err := e.Apply(hostPlan()); err != nil {
		t.Fatal(err)
	}
}

// The tree moves to the next merge while Apply runs (repo-refresh checks out
// every 5 min; a build phase takes minutes). Compose must execute against the
// gather-time snapshot the plan was built from, pinned with
// --project-directory so contexts and .env still resolve against the tree.
// Deploy 357c56d..d9884d5 (2026-12-15) planned kshadow, the Kafka retire
// landed mid-Apply, and `compose restart kshadow` against the moved tree's
// file died with "no such service: kshadow".
func TestComposeRunsTheSnapshotFile(t *testing.T) {
	f := &fake{active: "active"}
	e := newExec(t, f)
	snap := filepath.Join(e.TmpDir, "docker-compose.yml")
	if err := os.WriteFile(snap, []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.ComposeFile = snap
	if _, err := e.Apply(Plan{New: "bbbbbbb2", Targets: []Target{{Kind: "container", Name: "web"}}}); err != nil {
		t.Fatal(err)
	}
	composeCmds := 0
	for _, c := range f.cmds {
		if !strings.Contains(c, "docker compose") {
			continue
		}
		composeCmds++
		if !strings.Contains(c, "-f "+snap) || !strings.Contains(c, "--project-directory "+e.Tree) {
			t.Fatalf("compose not pinned to the snapshot: %q", c)
		}
		if strings.Contains(c, filepath.Join(e.Tree, "docker-compose.yml")) {
			t.Fatalf("compose used the live tree file: %q", c)
		}
	}
	if composeCmds == 0 {
		t.Fatalf("no compose commands ran: %v", f.cmds)
	}
}

// No snapshot set (tests, and any caller that did not go through gather):
// the tree's own docker-compose.yml, as before.
func TestComposeDefaultIsTheTreeFile(t *testing.T) {
	f := &fake{active: "active"}
	e := newExec(t, f)
	if _, err := e.Apply(Plan{New: "bbbbbbb2", Targets: []Target{{Kind: "container", Name: "web"}}}); err != nil {
		t.Fatal(err)
	}
	if !f.ran("-f " + filepath.Join(e.Tree, "docker-compose.yml")) {
		t.Fatalf("want the tree's compose file: %v", f.cmds)
	}
}

func TestPinnedInstallDoesNotRestart(t *testing.T) {
	f := &fake{active: "active"}
	e := newExec(t, f)
	p := Plan{New: "bbbbbbb2", Pinned: []Pinned{{Spec: "art", Script: "scripts/install_art.sh"}}}
	res, err := e.Apply(p)
	if err != nil || len(res.Installed) != 1 || res.Installed[0] != "art" {
		t.Fatalf("%v %+v", err, res)
	}
	if !f.ran("bash scripts/install_art.sh") {
		t.Fatalf("pinned installer did not run: %v", f.cmds)
	}
	if f.ran("restart") || f.ran("up -d") {
		t.Fatalf("pinned install restarted a service: %v", f.cmds)
	}
	if !strings.Contains(f.notes[len(f.notes)-1], "installed pinned art") {
		t.Fatalf("summary: %v", f.notes)
	}
}

func TestPinnedFailureStopsBeforeRestarts(t *testing.T) {
	f := &fake{active: "active", failOn: "bash scripts/install_art.sh"}
	e := newExec(t, f)
	p := Plan{New: "bbbbbbb2", Pinned: []Pinned{{Spec: "art", Script: "scripts/install_art.sh"}},
		Targets: []Target{{Kind: "host", Name: "svc.service"}}}
	_, err := e.Apply(p)
	if err == nil {
		t.Fatal("want pinned install failure")
	}
	if f.ran("systemctl restart") || f.ran("install -m 755") {
		t.Fatalf("touched restarts after pinned failure: %v", f.cmds)
	}
}

func TestSwapIdleFrom(t *testing.T) {
	for _, c := range []struct {
		body string
		want bool
	}{
		{`{"swap":{"busy":true,"op":"out --voice"}}`, false},
		{`{"swap":{"busy":false}}`, true},
		{`{"devices":[]}`, true}, // a resourced from before the field
		{`not json`, true},
	} {
		if got := swapIdleFrom([]byte(c.body)); got != c.want {
			t.Errorf("%s: got %v want %v", c.body, got, c.want)
		}
	}
}
