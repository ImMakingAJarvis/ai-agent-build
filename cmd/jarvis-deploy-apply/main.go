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
	sourceRabbitPassEnv()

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

// sourceRabbitPassEnv makes RABBITMQ_PASS visible to every child process
// (docker compose interpolates it with `:?` in docker-compose.yml — unset,
// the interpolation of the whole project fails, so every image build dies
// with "required variable RABBITMQ_PASS is missing a value") from the 0600
// env file scripts/jarvis-rabbit-env writes from the rabbitmq-jarvis secret.
// jarvis-stack.service reads the same file via EnvironmentFile; here it is
// needed because jarvis-repo-refresh launches deploy-apply through a bare
// systemd-run unit with no shell environment at all (2026-12-15: deploy
// 357c56d..615402d failed that way on all 21 image targets). A variable
// already in the environment wins; a missing file is fine — an unprovisioned
// box should still fail loudly, at compose itself.
func sourceRabbitPassEnv() {
	loadEnvFile(filepath.Join(os.Getenv("HOME"), ".config", "jarvis", "rabbitmq-pass.env"))
}

// loadEnvFile sets the KEY=VALUE entries of path that are not already in
// the environment. Blank lines, comments and malformed lines are skipped.
// A missing file is a no-op.
func loadEnvFile(path string) {
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok || k == "" {
			continue
		}
		if _, exists := os.LookupEnv(k); !exists {
			os.Setenv(k, v)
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

	in, err := gather(tree, oldC, newC, files, git)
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
	tmp, err := os.MkdirTemp("", "deploy-apply-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	e := &Exec{
		Tree: tree, Project: "ai-agent-build", BinDir: "/usr/local/bin", UnitDir: "/etc/systemd/system",
		TmpDir: tmp, Sudo: os.Geteuid() != 0, Run: run, Compose: in.Compose, Notify: notify,
		Log: log.Printf, Now: time.Now, Sleep: time.Sleep, Idle: chatIdle,
		GateWait: 2 * time.Minute, SwapIdle: resourcedSwapIdle, SwapWait: 15 * time.Minute, Settle: 3 * time.Second, Timeout: 90 * time.Second, Probe: httpProbe,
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

func gather(tree, oldC, newC string, files []string, git func(...string) (string, error)) (Input, error) {
	all, err := specs.Load(os.DirFS(filepath.Join(tree, "specs")))
	if err != nil {
		return Input{}, fmt.Errorf("specs: %w", err)
	}
	cb, err := os.ReadFile(filepath.Join(tree, "docker-compose.yml"))
	if err != nil {
		return Input{}, err
	}
	compose, err := ParseCompose(cb)
	if err != nil {
		return Input{}, fmt.Errorf("docker-compose.yml: %w", err)
	}
	var oldCompose map[string]Svc
	if ob, err := git("show", oldC+":docker-compose.yml"); err == nil {
		oldCompose, _ = ParseCompose([]byte(ob))
	} else {
		log.Printf("no docker-compose.yml at %s; compose diff skipped", short(oldC))
	}
	deps, err := goDeps(tree)
	if err != nil {
		return Input{}, err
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
		OldCompose: oldCompose, Deps: deps, Dockerfiles: dfs}, nil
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
