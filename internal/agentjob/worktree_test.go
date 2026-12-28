package agentjob

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func ingestJob(t *testing.T, s *Store, id string) {
	t.Helper()
	ingest(t, s, Spec{ID: id, Title: "t", Instructions: "do the thing", Priority: 5, CreatedAt: time.Now().UTC()})
}

// cwdStub writes a script that records the cwd it ran in and returns its
// path, so a test can assert where the round actually started.
func cwdStub(t *testing.T, proof string) string {
	t.Helper()
	stub := filepath.Join(t.TempDir(), "stub.sh")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\npwd > '"+proof+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return stub
}

// TestRunInTree: with trees on, Run starts the round in the tree (cmd.Dir,
// proven by the stub's pwd), exports JARVIS_WORKTREE, and releases the tree
// when the job finishes done.
func TestRunInTree(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	t.Setenv("JARVIS_REDIS", "off")
	s := newStore(t)
	ingestJob(t, s, "t1")
	tree, live := t.TempDir(), t.TempDir()
	proof := filepath.Join(t.TempDir(), "pwd.txt")
	stub := cwdStub(t, proof)
	var captured *exec.Cmd
	var released string
	r := &Runner{
		Store:       s,
		MainlineDir: live,
		Command: func(driver, prompt, effort string) *exec.Cmd {
			captured = exec.Command("/bin/sh", stub)
			return captured
		},
		TreeGet:     func(jobID string) (string, error) { return tree, nil },
		TreeRelease: func(jobID string) error { released = jobID; return nil },
	}
	j, err := r.Run(context.Background(), "t1", "r1", "local", "")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if j.Status != Done {
		t.Fatalf("status = %q, want Done", j.Status)
	}
	got, err := os.ReadFile(proof)
	if err != nil {
		t.Fatalf("stub did not run in a cwd: %v", err)
	}
	if strings.TrimSpace(string(got)) != tree {
		t.Errorf("round cwd = %q, want tree %q", strings.TrimSpace(string(got)), tree)
	}
	var hasEnv bool
	for _, kv := range captured.Env {
		if kv == "JARVIS_WORKTREE="+tree {
			hasEnv = true
		}
	}
	if !hasEnv {
		t.Errorf("JARVIS_WORKTREE=%s not in cmd env", tree)
	}
	if released != "t1" {
		t.Errorf("released = %q, want t1", released)
	}
}

// TestRunTreeFailureFallsBack: a tree that cannot be created is logged, not
// fatal — the round runs in the inherited cwd (the pre-J5 behaviour).
func TestRunTreeFailureFallsBack(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	t.Setenv("JARVIS_REDIS", "off")
	s := newStore(t)
	ingestJob(t, s, "t2")
	stub := cwdStub(t, filepath.Join(t.TempDir(), "pwd.txt"))
	r := &Runner{
		Store:       s,
		MainlineDir: t.TempDir(),
		Command: func(driver, prompt, effort string) *exec.Cmd {
			return exec.Command("/bin/sh", stub)
		},
		TreeGet: func(string) (string, error) { return "", errors.New("store unreachable") },
	}
	j, err := r.Run(context.Background(), "t2", "r1", "local", "")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if j.Status != Done {
		t.Fatalf("status = %q, want Done", j.Status)
	}
}

// TestFinishReleaseStatuses: finish releases the tree on Done and Failed and
// keeps it on Waiting (a yielded job may wake back into the same tree).
func TestFinishReleaseStatuses(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	s := newStore(t)
	cases := []struct {
		setup   func(t *testing.T, s *Store, id string)
		runErr  error
		release bool
	}{
		{func(t *testing.T, s *Store, id string) { setRunning(t, s, id) }, nil, true},
		{func(t *testing.T, s *Store, id string) { setRunning(t, s, id) }, errors.New("boom"), true},
		{func(t *testing.T, s *Store, id string) { parkJob(t, s, id) }, nil, false},
	}
	for i, tc := range cases {
		id := fmt.Sprintf("fin%d", i)
		ingestJob(t, s, id)
		tc.setup(t, s, id)
		released := ""
		r := &Runner{Store: s, MainlineDir: t.TempDir(), TreeRelease: func(string) error { released = id; return nil }}
		j, err := s.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = r.finish(j, nil, "out", tc.runErr, 0, "tree-"+id)
		if tc.release && released != id {
			t.Errorf("%s: tree not released", id)
		}
		if !tc.release && released != "" {
			t.Errorf("%s: tree released (%q), want kept", id, released)
		}
	}
}

// TestCopyBackNotesUnion: the tree's notes tail is appended into the live
// copy (both sides survive), a replay adds nothing, and a missing live file
// is created from the tree's copy.
func TestCopyBackNotesUnion(t *testing.T) {
	tree, live := t.TempDir(), t.TempDir()
	write := func(dir, rel, content string) {
		t.Helper()
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	read := func(rel string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(live, rel))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	rel := filepath.Join("notes", "conversations", "agent-2026-12-10.md")
	base := "# Day\n\n## 09:00 a\n- x\n"
	write(tree, rel, base+"## 10:00 b\n- y\n")
	write(live, rel, base+"## 10:30 c\n- z\n")
	if err := copyBackNotes(tree, live); err != nil {
		t.Fatalf("copyBackNotes: %v", err)
	}
	got := read(rel)
	if !strings.Contains(got, "## 10:00 b") || !strings.Contains(got, "## 10:30 c") {
		t.Errorf("union lost a side:\n%s", got)
	}
	// Replaying the same tree must not duplicate.
	if err := copyBackNotes(tree, live); err != nil {
		t.Fatalf("replay: %v", err)
	}
	if n := strings.Count(read(rel), "## 10:00 b"); n != 1 {
		t.Errorf("tree tail appears %d times in live, want 1", n)
	}
	// A bucket file the live copy does not have is created from the tree.
	write(tree, filepath.Join("notes", "agent", "done.md"), "- shipped x\n")
	if err := copyBackNotes(tree, live); err != nil {
		t.Fatalf("buckets: %v", err)
	}
	if !strings.Contains(read(filepath.Join("notes", "agent", "done.md")), "shipped x") {
		t.Error("done.md not copied back")
	}
}

// TestResumeSessionIDUsesTreeCwd: a woken round looks its session file up
// under the tree it runs in (claude slugifies the cwd), not the inherited one.
func TestResumeSessionIDUsesTreeCwd(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	t.Chdir(t.TempDir()) // the inherited cwd — must NOT be where the lookup goes
	tree := t.TempDir()
	s := newStore(t)
	parkJob(t, s, "w1")
	if err := s.WriteContinuation(&Continuation{JobID: "w1", WaitOn: []string{"a", "b"}, At: time.Now().UTC().Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
	c, err := s.ReadContinuation("w1")
	if err != nil {
		t.Fatal(err)
	}
	c.SessionID = "sess-tree"
	if err := s.WriteContinuation(c); err != nil {
		t.Fatal(err)
	}
	// The session file exists only under the tree's claude project dir.
	p := claudeSessionFile(tree, "sess-tree")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := &Runner{Store: s}
	if got := r.resumeSessionID("w1", tree, "local"); got != "sess-tree" {
		t.Errorf("tree cwd: got %q, want sess-tree", got)
	}
	// The inherited cwd has no such session file: an ordinary fresh round.
	if got := r.resumeSessionID("w1", "", "local"); got != "" {
		t.Errorf("inherited cwd: got %q, want empty", got)
	}
}

// TestWithTreeNote: the prompt note lands before the job marker and names
// the tree.
func TestWithTreeNote(t *testing.T) {
	p := "PREFIX\n\n=== YOUR JOB THIS ROUND: j1 — title ===\ninstructions\n"
	got := withTreeNote(p, "/var/lib/jarvis/trees/ai-agent-build/j1", "j1")
	if !strings.HasPrefix(got, "PREFIX") {
		t.Errorf("brief lost: %.60q", got)
	}
	if i := strings.Index(got, "=== YOUR JOB"); i < strings.Index(got, "/var/lib/jarvis/trees/ai-agent-build/j1") {
		t.Error("note not before the job marker")
	}
	if !strings.Contains(got, "instructions") {
		t.Error("original prompt lost")
	}
}

// TestReleaseTreeCleansNotes: a round that only wrote notes must leave the
// tree releasable — the copy-back merges into live, tracked note files are
// restored, untracked ones removed — while unrelated uncommitted work stays
// and keeps the release dirty (the pruner's job, not --force's).
func TestReleaseTreeCleansNotes(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	tree, live := t.TempDir(), t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", tree, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	write := func(dir, rel, content string) {
		t.Helper()
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q", "-b", "main")
	write(tree, filepath.Join("notes", "agent", "done.md"), "- base\n")
	write(tree, "README.md", "base\n")
	git("add", "-A")
	git("commit", "-q", "-m", "base")

	// The round's work: a modified tracked note, a new untracked conversation
	// note, and unrelated uncommitted code.
	write(tree, filepath.Join("notes", "agent", "done.md"), "- base\n- shipped x\n")
	write(tree, filepath.Join("notes", "conversations", "agent-2026-12-10.md"), "## 10:00 j5\n- verify\n")
	write(tree, "code.go", "package main\n")

	released, clean := "", true
	r := &Runner{
		MainlineDir: live,
		TreeRelease: func(jobID string) error {
			released = jobID
			out, _ := exec.Command("git", "-C", tree, "status", "--porcelain").Output()
			clean = strings.TrimSpace(string(out)) == ""
			return nil
		},
	}
	r.releaseTree("j9", tree)
	if released != "j9" {
		t.Fatal("release not called")
	}
	b, err := os.ReadFile(filepath.Join(live, "notes", "agent", "done.md"))
	if err != nil || !strings.Contains(string(b), "shipped x") {
		t.Errorf("done.md not copied back: %v %q", err, b)
	}
	if _, err := os.Stat(filepath.Join(live, "notes", "conversations", "agent-2026-12-10.md")); err != nil {
		t.Errorf("conversation note not copied back: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(tree, "notes", "agent", "done.md")); strings.Contains(string(b), "shipped x") {
		t.Error("tree done.md not restored to its committed state")
	}
	if _, err := os.Stat(filepath.Join(tree, "notes", "conversations", "agent-2026-12-10.md")); !os.IsNotExist(err) {
		t.Errorf("untracked note still in tree: %v", err)
	}
	// The unrelated code.go keeps the tree dirty: a real release would refuse
	// and the pruner owns it — cleanup must not have forced anything.
	if clean {
		t.Error("tree reported clean with uncommitted code.go present")
	}
}

// TestCopyBackPreservesLiveMidFileEdit: an uncommitted live-checkout edit in
// the MIDDLE of a note file (the notes-only commit cadence leaves those)
// survives copy-back — the merge only ever appends, and lines the live copy
// already has are not re-appended. The tree's edit at the line the live copy
// changed re-appears at the tail (the union cannot know it replaced the
// live line); nothing is lost either way.
func TestCopyBackPreservesLiveMidFileEdit(t *testing.T) {
	tree, live := t.TempDir(), t.TempDir()
	rel := filepath.Join("notes", "conversations", "agent-2026-12-21.md")
	write := func(dir, content string) {
		t.Helper()
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	base := "# Day\n\n## 09:00 a\n- x\n## 10:00 b\n- y\n"
	// The tree: base + the round's own section. The live copy: base with a
	// mid-file edit ("## 10:00 b" rewritten) and nothing appended — the
	// uncommitted "M notes/…" state of the live checkout.
	write(tree, base+"## 11:00 tree\n- new\n")
	write(live, "# Day\n\n## 09:00 a\n- x\n## 10:00 LIVE-EDIT\n- y\n")
	if err := copyBackNotes(tree, live); err != nil {
		t.Fatalf("copyBackNotes: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(live, rel))
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	if n := strings.Count(got, "LIVE-EDIT"); n != 1 {
		t.Errorf("live mid-file edit appears %d times, want 1:\n%s", n, got)
	}
	if !strings.Contains(got, "## 11:00 tree") || !strings.Contains(got, "- new") {
		t.Errorf("tree tail not appended:\n%s", got)
	}
	if !strings.Contains(got, "- x") || !strings.Contains(got, "- y") {
		t.Errorf("shared base lines lost:\n%s", got)
	}
}

// TestReleaseTreeKeptOnCopyBackFailure: a copy-back failure keeps the tree —
// its notes exist nowhere else — without cleaning or releasing. A MainlineDir
// that is a regular file makes every merge fail (the destination paths are
// uncreatable), the failure the releaseTree comment promises to survive.
func TestReleaseTreeKeptOnCopyBackFailure(t *testing.T) {
	tree := t.TempDir()
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	rel := filepath.Join("notes", "conversations", "agent-2026-12-21.md")
	p := filepath.Join(tree, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("## 12:00 keep me\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	released := false
	r := &Runner{
		MainlineDir: blocker,
		TreeRelease: func(string) error { released = true; return nil },
	}
	r.releaseTree("jfail", tree)
	if released {
		t.Error("tree released despite the copy-back failure")
	}
	if _, err := os.Stat(p); err != nil {
		t.Errorf("tree note removed despite the copy-back failure: %v", err)
	}
}

// TestFinishLandsNotesOnDoneAndFailed: end to end through finish(), a round
// that wrote its conversation note inside the tree lands that note in the
// live checkout on BOTH terminal statuses — Done (clean settle) and Failed
// (runErr) — and the tree is released after the copy. (Verified live for the
// done case 2026-12-21: job improve-refill-20261221-12's section is in
// /home/agent/ai-agent-build/notes/conversations/agent-2026-12-21.md.)
func TestFinishLandsNotesOnDoneAndFailed(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	t.Setenv("JARVIS_REDIS", "off")
	s := newStore(t)
	cases := []struct {
		name   string
		runErr error
	}{
		{"done", nil},
		{"failed", errors.New("boom")},
	}
	for i, tc := range cases {
		id := fmt.Sprintf("land%d", i)
		ingestJob(t, s, id)
		setRunning(t, s, id)
		tree, live := t.TempDir(), t.TempDir()
		rel := filepath.Join("notes", "conversations", "agent-2026-12-21.md")
		p := filepath.Join(tree, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("## 12:00 "+tc.name+"\n- note\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		released := ""
		r := &Runner{
			Store:       s,
			MainlineDir: live,
			TreeRelease: func(jobID string) error { released = jobID; return nil },
		}
		j, err := s.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		jf, err := r.finish(j, nil, "out", tc.runErr, 0, tree)
		// finish() returns the run error on the failed path (the caller
		// decides the outcome from it); the settle itself must have happened.
		if tc.runErr == nil && err != nil {
			t.Fatalf("%s: finish: %v", tc.name, err)
		}
		if tc.runErr != nil && err == nil {
			t.Errorf("%s: finish swallowed the run error", tc.name)
		}
		// The statuses finish() settles on: "done" and "failed" (store.go).
		if got := string(jf.Status); got != tc.name {
			t.Errorf("%s: settled status = %q, want %q", tc.name, jf.Status, tc.name)
		}
		b, err := os.ReadFile(filepath.Join(live, rel))
		if err != nil {
			t.Fatalf("%s: note not in the live checkout: %v", tc.name, err)
		}
		if !strings.Contains(string(b), "## 12:00 "+tc.name) {
			t.Errorf("%s: live copy lacks the round's note:\n%s", tc.name, b)
		}
		if released != id {
			t.Errorf("%s: tree not released after the copy-back", tc.name)
		}
	}
}

func TestFinishPublishesTreeAndStoresPR(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	t.Setenv("JARVIS_REDIS", "off")
	s := newStore(t)
	ingestJob(t, s, "publish1")
	setRunning(t, s, "publish1")
	j, err := s.Get("publish1")
	if err != nil {
		t.Fatal(err)
	}
	finished := ""
	released := ""
	r := &Runner{
		Store: s, MainlineDir: t.TempDir(), TreeSlug: "demo",
		TreeFinish: func(string) (string, error) {
			finished = "publish1"
			return "https://github.com/example/repo/pull/9", nil
		},
		TreeRelease: func(jobID string) error { released = jobID; return nil },
	}
	jf, err := r.finish(j, nil, "out", nil, 0, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if finished != "publish1" || released != "publish1" || jf.PRURL != "https://github.com/example/repo/pull/9" {
		t.Fatalf("finish=%q release=%q PR=%q", finished, released, jf.PRURL)
	}
	stored, err := s.Get("publish1")
	if err != nil {
		t.Fatal(err)
	}
	if stored.PRURL != jf.PRURL {
		t.Fatalf("stored PR URL = %q, want %q", stored.PRURL, jf.PRURL)
	}
}

func TestFinishPublicationFailureFailsAndKeepsTree(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	t.Setenv("JARVIS_REDIS", "off")
	s := newStore(t)
	ingestJob(t, s, "publish2")
	setRunning(t, s, "publish2")
	j, err := s.Get("publish2")
	if err != nil {
		t.Fatal(err)
	}
	released := false
	r := &Runner{
		Store: s, MainlineDir: t.TempDir(), TreeSlug: "demo",
		TreeFinish:  func(string) (string, error) { return "", errors.New("push failed") },
		TreeRelease: func(string) error { released = true; return nil },
	}
	jf, err := r.finish(j, nil, "out", nil, 0, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "push failed") {
		t.Fatalf("publication error = %v", err)
	}
	if jf.Status != Failed || !strings.Contains(jf.Error, "push failed") || released {
		t.Fatalf("status=%s error=%q released=%v", jf.Status, jf.Error, released)
	}
}

func TestTreeGetPassesJobBranch(t *testing.T) {
	dir := t.TempDir()
	tree := t.TempDir()
	logPath := filepath.Join(dir, "args")
	cli := filepath.Join(dir, "fake-worktree")
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$@\" > %q\nprintf '%%s\\n' %q\n", logPath, tree)
	if err := os.WriteFile(cli, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	r := &Runner{TreeSlug: "demo", TreeCLI: cli}
	if _, err := r.treeGet("job1", "phase-1-x"); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	if !strings.Contains(got, "get\ndemo\njob1\n--branch\nphase-1-x\n") {
		t.Fatalf("tree get args = %q", got)
	}
}

func TestReleaseTreePassesJobBranchToFinish(t *testing.T) {
	t.Setenv("JARVIS_NO_TREES", "")
	dir := t.TempDir()
	tree := t.TempDir()
	live := t.TempDir()
	logPath := filepath.Join(dir, "args")
	cli := filepath.Join(dir, "fake-worktree")
	const url = "https://github.com/example/repo/pull/9"
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$@\" > %q\nprintf '%%s\\n' %q\n", logPath, url)
	if err := os.WriteFile(cli, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	r := &Runner{
		TreeSlug: "demo", TreeCLI: cli, MainlineDir: live,
		TreeRelease: func(string) error { return nil },
	}
	pr, err := r.releaseTree("job1", tree, "phase-1-x")
	if err != nil {
		t.Fatal(err)
	}
	if pr != url {
		t.Fatalf("releaseTree PR = %q, want %q", pr, url)
	}
	b, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	if !strings.Contains(got, "finish\n--no-release\ndemo\njob1\n--branch\nphase-1-x\n") {
		t.Fatalf("finish args = %q", got)
	}
}

func TestRunTreeFailureFailsWhenEnabled(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	t.Setenv("JARVIS_REDIS", "off")
	s := newStore(t)
	ingestJob(t, s, "treefail")
	r := &Runner{
		Store: s, MainlineDir: t.TempDir(), TreeSlug: "demo",
		TreeGet: func(string) (string, error) { return "", errors.New("store unreachable") },
		Command: func(string, string, string) *exec.Cmd {
			t.Error("command ran despite tree acquisition failure")
			return exec.Command("/bin/true")
		},
	}
	j, err := r.Run(context.Background(), "treefail", "r1", "local", "")
	if err == nil || !strings.Contains(err.Error(), "store unreachable") {
		t.Fatalf("run error = %v", err)
	}
	if j.Status != Failed {
		t.Fatalf("status = %s, want Failed", j.Status)
	}
}

// Removing the tree would delete an ignored .env for good: publish, keep it.
func TestReleaseTreeKeepsTreeWithLocalFiles(t *testing.T) {
	tree := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", tree).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	for name, body := range map[string]string{".gitignore": ".env\n__pycache__/\n", ".env": "SECRET=x\n"} {
		if err := os.WriteFile(filepath.Join(tree, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	released := false
	r := &Runner{
		MainlineDir: t.TempDir(), TreeSlug: "demo",
		TreeFinish:  func(string) (string, error) { return "https://example/pull/1", nil },
		TreeRelease: func(string) error { released = true; return nil },
	}
	if pr, err := r.releaseTree("job1", tree); err != nil || pr == "" || released {
		t.Fatalf("pr=%q err=%v released=%v; want published and kept", pr, err, released)
	}
	if err := os.Remove(filepath.Join(tree, ".env")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(tree, "__pycache__"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree, "__pycache__", "a.pyc"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := r.releaseTree("job1", tree); err != nil || !released {
		t.Fatalf("err=%v released=%v; a cache must not keep the tree", err, released)
	}
}
