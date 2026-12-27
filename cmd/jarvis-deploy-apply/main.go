// jarvis-deploy-apply (BOX-16): after a merge lands in the deploy tree,
// rebuild and restart exactly what the change touches. Deterministic — it
// reads the specs, docker-compose.yml and `go list`, no model involved.
// Called by jarvis-repo-refresh after it moves the deploy tree; see
// specs/jarvis-deploy-apply.md.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/specs"
)

func run(dir, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	err := cmd.Run()
	return buf.String(), err
}

func main() {
	log.SetFlags(0)
	log.SetPrefix("jarvis-deploy-apply: ")
	tree := flag.String("tree", "/home/agent/deploy/ai-agent-build", "deploy tree")
	oldC := flag.String("old", "", "commit the deploy tree was at before the refresh")
	newC := flag.String("new", "", "commit the deploy tree is at now (default HEAD)")
	dry := flag.Bool("dry-run", false, "print the plan, change nothing")
	quiet := flag.Bool("no-notify", false, "do not post to Discord")
	lockWait := flag.Duration("lock-wait", 30*time.Minute, "how long to wait for another deploy")
	flag.Parse()
	ensureGoOnPath()
	ensureRabbitmqPass()

	if err := mainErr(*tree, *oldC, *newC, *dry, *quiet, *lockWait); err != nil {
		log.Printf("%v", err)
		os.Exit(1)
	}
}

func stateDir() string {
	d := filepath.Join(os.Getenv("HOME"), ".local", "state", "jarvis")
	os.MkdirAll(d, 0o755)
	return d
}

// goDirs are where the box keeps a Go toolchain. jarvis-repo-refresh
// starts deploy-apply through systemd-run, whose PATH is the bare system
// one, so `go` was not found and every unattended deploy failed
// (2026-12-12: "go list -m: exec: \"go\": executable file not found").
var goDirs = []string{"/usr/local/go/bin", "/usr/lib/go/bin"}

// ensureGoOnPath appends the first goDirs entry holding a go binary to
// PATH when go is not already found there.
func ensureGoOnPath() {
	if _, err := exec.LookPath("go"); err == nil {
		return
	}
	for _, d := range goDirs {
		if fi, err := os.Stat(filepath.Join(d, "go")); err == nil && !fi.IsDir() {
			os.Setenv("PATH", os.Getenv("PATH")+string(os.PathListSeparator)+d)
			return
		}
	}
}

// ensureRabbitmqPass loads RABBITMQ_PASS from ~/.config/jarvis/rabbitmq-pass.env
// when the variable is not already set. docker-compose.yml interpolates it
// with `${RABBITMQ_PASS:?…}` (specs/rabbitmq.md), and this binary is started
// by jarvis-repo-refresh through systemd-run, which inherits no environment —
// so before this every unattended deploy died at compose interpolation with
// all image targets failing (2026-12-15: deploy 357c56d..dc1b45b). The file
// is written 0600 by scripts/jarvis-rabbit-env; a missing file is left to
// fail loudly at compose with its own actionable message.
func ensureRabbitmqPass() {
	if os.Getenv("RABBITMQ_PASS") != "" {
		return
	}
	conf := os.Getenv("JARVIS_CONF")
	if conf == "" {
		conf = filepath.Join(os.Getenv("HOME"), ".config", "jarvis")
	}
	b, err := os.ReadFile(filepath.Join(conf, "rabbitmq-pass.env"))
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "RABBITMQ_PASS="); ok {
			os.Setenv("RABBITMQ_PASS", strings.TrimRight(v, "\r"))
			return
		}
	}
}

func mainErr(tree, oldC, newC string, dry, quiet bool, lockWait time.Duration) error {
	git := func(args ...string) (string, error) {
		o, err := run(tree, "git", append([]string{"-C", tree}, args...)...)
		return strings.TrimSpace(o), err
	}
	if newC == "" {
		var err error
		if newC, err = git("rev-parse", "HEAD"); err != nil {
			return fmt.Errorf("rev-parse HEAD: %v", err)
		}
	}
	// a lock so two merges never deploy at once; the second waits.
	if !dry {
		lf, err := os.OpenFile(filepath.Join(stateDir(), "deploy-apply.lock"), os.O_CREATE|os.O_RDWR, 0o644)
		if err != nil {
			return err
		}
		defer lf.Close()
		deadline := time.Now().Add(lockWait)
		for syscall.Flock(int(lf.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
			if time.Now().After(deadline) {
				return fmt.Errorf("another deploy still holds the lock after %s", lockWait)
			}
			time.Sleep(5 * time.Second)
		}
	}
	// a failed earlier deploy leaves its start commit here, so the next one
	// covers the whole unapplied range.
	statePath := filepath.Join(stateDir(), "deploy-apply.state")
	var st struct {
		PendingOld string `json:"pending_old"`
	}
	if b, err := os.ReadFile(statePath); err == nil {
		json.Unmarshal(b, &st)
	}
	if st.PendingOld != "" {
		log.Printf("earlier deploy failed; planning from %s", short(st.PendingOld))
		oldC = st.PendingOld
	}
	if oldC == "" {
		return fmt.Errorf("-old is required (no pending state)")
	}
	if _, err := git("cat-file", "-e", oldC+"^{commit}"); err != nil {
		return fmt.Errorf("old commit %s is not in the deploy tree", oldC)
	}
	out, err := git("diff", "--name-only", oldC, newC)
	if err != nil {
		return fmt.Errorf("git diff: %v %s", err, out)
	}
	var files []string
	for _, f := range strings.Fields(out) {
		files = append(files, f)
	}

	tmp, err := os.MkdirTemp("", "deploy-apply-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	in, composeFile, err := gather(tree, oldC, newC, files, git, tmp)
	if err != nil {
		return err
	}
	plan := BuildPlan(in)
	log.Print("\n" + plan.String())
	if dry {
		return nil
	}

	notify := func(msg string) {
		log.Print("notify: " + msg)
		if !quiet {
			run("", "jarvis-discord", "notify", msg)
		}
	}
	e := &Exec{
		Tree: tree, Project: "ai-agent-build", BinDir: "/usr/local/bin", UnitDir: "/etc/systemd/system",
		TmpDir: tmp, Sudo: os.Geteuid() != 0, Run: run, Compose: in.Compose, ComposeFile: composeFile, Notify: notify,
		Log: log.Printf, Now: time.Now, Sleep: time.Sleep, Idle: chatIdle,
		UnitOnHost: func(n string) bool { return unitOnHost("/etc/systemd/system", n) },
		GateWait: 2 * time.Minute, SwapIdle: resourcedSwapIdle, SwapWait: 15 * time.Minute, Settle: 3 * time.Second,
			// 5 min: a container whose dependency (rabbitmq) is briefly
			// unavailable crash-loops through docker's restart backoff
			// (10s doubling to 60s). Deploy 357c56d..92aad64 (2026-12-16)
			// and deploy ca4c578..1102dd9 (2026-12-17) both failed with
			// ha/worker crash-looping for the full 3-minute window while
			// rabbitmq was recovering. 5 min gives one full backoff cycle
			// plus a healthy start, even when the dependency takes a while
			// to come back. Verify only runs after a successful restart, so
			// the extra wait costs nothing when the target is fine.
			Timeout: 5 * time.Minute, Probe: httpProbe,
	}
	var tw tailWriter
	e.Log = func(format string, a ...any) {
		log.Printf(format, a...)
		fmt.Fprintf(&tw, format+"\n", a...)
	}
	res, err := e.Apply(plan)
	log.Printf("result: %+v", res)
	if err != nil {
		os.WriteFile(statePath, mustJSON(map[string]string{"pending_old": oldC}), 0o644)
		fileDeployFailure(oldC, newC, err, tw.String())
		return err
	}
	os.Remove(statePath)
	return nil
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }

// chatIdle: jarvis-chat logs one line per message it handles; a quiet log
// for 15 s means no reply is being composed.
func chatIdle() bool {
	o, err := run("", "docker", "logs", "--since", "15s", "jarvis-chat")
	return err != nil || strings.TrimSpace(o) == ""
}

// loadSpecs reads the deploy tree's specs. A tree newer than this binary can
// carry front-matter fields this build has never seen; failing there aborts
// the plan before a single binary is built, so the tool could never update
// itself — on 2026-12-15 every deploy died on "field plugins not found in
// type specs.Spec" until the binary was installed by hand. Plan leniently
// instead, and say so loudly: the plan may miss a target the unknown field
// describes, and the next deploy (with this binary installed) will not.
func loadSpecs(tree string) ([]specs.Spec, error) {
	fsys := os.DirFS(filepath.Join(tree, "specs"))
	all, err := specs.Load(fsys)
	if err == nil {
		return all, nil
	}
	lenient, lerr := specs.LoadLenient(fsys)
	if lerr != nil {
		return nil, err // the strict error names the real problem
	}
	log.Printf("WARNING: specs: %v", err)
	log.Printf("WARNING: planning leniently — this jarvis-deploy-apply does not know every front-matter field in %s/specs; the plan may miss a target", tree)
	return lenient, nil
}

// gather reads everything the plan is built from. tmpDir receives a snapshot
// of the docker-compose.yml whose bytes became in.Compose; main hands that
// path to Exec so compose runs against exactly the file the plan was built
// from. The deploy tree can move to a newer merge while Apply runs (a build
// phase takes minutes; jarvis-repo-refresh checks out every 5 min), and
// executing against the moved file then hit services the plan no longer had:
// deploy 357c56d..d9884d5 (2026-12-15) planned kshadow, the Kafka retire
// (e10e4ed) landed mid-Apply, and `compose restart kshadow` died with "no
// such service".
func gather(tree, oldC, newC string, files []string, git func(...string) (string, error), tmpDir string) (Input, string, error) {
	all, err := loadSpecs(tree)
	if err != nil {
		return Input{}, "", fmt.Errorf("specs: %w", err)
	}
	cb, err := os.ReadFile(filepath.Join(tree, "docker-compose.yml"))
	if err != nil {
		return Input{}, "", err
	}
	compose, err := ParseCompose(cb)
	if err != nil {
		return Input{}, "", fmt.Errorf("docker-compose.yml: %w", err)
	}
	snap := filepath.Join(tmpDir, "docker-compose.yml")
	if err := os.WriteFile(snap, cb, 0o644); err != nil {
		return Input{}, "", fmt.Errorf("compose snapshot: %w", err)
	}
	var oldCompose map[string]Svc
	if ob, err := git("show", oldC+":docker-compose.yml"); err == nil {
		oldCompose, _ = ParseCompose([]byte(ob))
	} else {
		log.Printf("no docker-compose.yml at %s; compose diff skipped", short(oldC))
	}
	deps, err := goDeps(tree)
	if err != nil {
		return Input{}, "", err
	}
	dfs := map[string]string{}
	for _, s := range compose {
		if s.Dockerfile != "" {
			if b, err := os.ReadFile(filepath.Join(tree, s.Dockerfile)); err == nil {
				dfs[s.Dockerfile] = string(b)
			}
		}
	}
	return Input{Old: oldC, New: newC, Files: files, Specs: all, Compose: compose,
		OldCompose: oldCompose, Deps: deps, Dockerfiles: dfs, HostUnits: hostUnits()}, snap, nil
}

// unitOnHost: a unit file systemd would find, in any of the three places it
// looks. /etc/systemd/system is where this repo's units and the deploys' own
// installs land; the other two cover a package-shipped unit.
func unitOnHost(unitDir, name string) bool {
	for _, d := range []string{unitDir, "/lib/systemd/system", "/usr/lib/systemd/system"} {
		if _, err := os.Stat(filepath.Join(d, name)); err == nil {
			return true
		}
	}
	return false
}

// hostUnits lists the unit names systemd knows about, so the planner can
// tell a unit that exists from one this merge introduces for the first time
// (see Input.HostUnits). A failed query returns nil — the planner then
// assumes every unit is installed, as before.
func hostUnits() map[string]bool {
	o, err := run("", "systemctl", "list-unit-files", "--no-legend")
	if err != nil {
		log.Printf("WARNING: systemctl list-unit-files failed (%v); planning as if every unit is installed", err)
		return nil
	}
	out := map[string]bool{}
	for _, line := range strings.Split(o, "\n") {
		if f := strings.Fields(line); len(f) > 0 {
			out[f[0]] = true
		}
	}
	return out
}

// goDeps returns, per cmd/<x>, the module-relative package dirs it builds
// from (itself included): one `go list` call for all commands.
func goDeps(tree string) (map[string][]string, error) {
	mod, err := run(tree, "go", "list", "-m")
	if err != nil {
		return nil, fmt.Errorf("go list -m: %v %s", err, mod)
	}
	mod = strings.TrimSpace(mod)
	o, err := run(tree, "go", "list", "-f", "{{.ImportPath}}|{{join .Deps \" \"}}", "./cmd/...")
	if err != nil {
		return nil, fmt.Errorf("go list: %v %s", err, tail(o))
	}
	out := map[string][]string{}
	for _, line := range strings.Split(strings.TrimSpace(o), "\n") {
		self, deps, _ := strings.Cut(line, "|")
		if !strings.HasPrefix(self, mod+"/cmd/") {
			continue
		}
		name := strings.TrimPrefix(self, mod+"/cmd/")
		dirs := []string{"cmd/" + name}
		for _, d := range strings.Fields(deps) {
			if strings.HasPrefix(d, mod+"/") {
				dirs = append(dirs, strings.TrimPrefix(d, mod+"/"))
			} else if d == mod {
				dirs = append(dirs, ".")
			}
		}
		out[name] = dirs
	}
	return out, nil
}
