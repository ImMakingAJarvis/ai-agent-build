package superagent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func guardFor(workdir string) *Guard { return &Guard{WorkDir: workdir} }

func TestCheckCommandBlocks(t *testing.T) {
	g := guardFor("/work")
	blocked := []string{
		"reboot",
		"sudo reboot now",
		"shutdown -h now",
		"agent-reboot 'test'",
		"rm -rf /etc",
		"rm -fr /home/agent",
		"rm -r /opt/jarvis",
		"sudo rm -rf /var/cache",
		"mkfs.ext4 /dev/sda1",
		"dd if=/dev/zero of=/dev/sda",
		"echo hi > /dev/sda",
		":(){ :|:& };:",
		"git push origin main",
		"git push origin master",
		"git push origin HEAD:main",
	}
	for _, c := range blocked {
		if _, b := g.CheckCommand(c); !b {
			t.Errorf("want blocked: %q", c)
		}
	}
}

func TestCheckCommandAllows(t *testing.T) {
	g := guardFor("/work")
	allowed := []string{
		"go build ./...",
		"rm -rf ./tmp/scratch",
		"rm -rf /work/sub/dir",
		"git push origin feature-xyz",
		"git push -u origin phase-1-superagent",
		"ls -la /work",
		"cat /etc/hostname",              // reading a system file is fine
		"echo 'rm -rf /etc' > notes.txt", // mentioning in text is not running it…
	}
	for _, c := range allowed {
		if reason, b := g.CheckCommand(c); b {
			t.Errorf("want allowed %q, got blocked: %s", c, reason)
		}
	}
}

func TestCheckCommandDisabled(t *testing.T) {
	g := guardFor("/work")
	g.Disabled = true
	if _, b := g.CheckCommand("reboot"); b {
		t.Fatal("disabled guard must not block")
	}
}

func TestCheckPath(t *testing.T) {
	g := guardFor("/work")
	if abs, _, b := g.CheckPath("/work/a/b.txt"); b || abs != "/work/a/b.txt" {
		t.Fatalf("got %q blocked=%v", abs, b)
	}
	if abs, _, b := g.CheckPath("relative/x.txt"); b {
		t.Fatalf("relative path escaped: %q", abs)
	}
	if _, reason, b := g.CheckPath("/etc/passwd"); !b {
		t.Fatalf("want /etc/passwd blocked, got %q", reason)
	}
	if _, _, b := g.CheckPath("/work/../etc/passwd"); !b {
		t.Fatal("want /work/../etc/passwd blocked")
	}
	// Extra dirs are allowed.
	g2 := &Guard{WorkDir: "/work", ExtraDirs: []string{"/scratch"}}
	if _, _, b := g2.CheckPath("/scratch/data.txt"); b {
		t.Fatal("extra dir should be allowed")
	}
}

func TestCheckPathSymlinkAndDotDot(t *testing.T) {
	work := t.TempDir()
	outside := t.TempDir()
	target := filepath.Join(outside, "inner")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(work, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	g := guardFor(work)

	// The lexical clean of link/../secret.txt would stay in work, but the
	// resolved path is outside it.
	if _, _, blocked := g.CheckPath(link + "/../secret.txt"); !blocked {
		t.Fatal("want symlink plus .. escape blocked")
	}
	if _, _, blocked := g.CheckPath(link); !blocked {
		t.Fatal("want symlink itself blocked")
	}

	// Ordinary new files and lexical .. paths that remain in the work dir
	// must continue to work.
	if abs, _, blocked := g.CheckPath(filepath.Join(work, "new.txt")); blocked || abs != filepath.Join(work, "new.txt") {
		t.Fatalf("new file in work dir: got %q blocked=%v", abs, blocked)
	}
	if abs, _, blocked := g.CheckPath(work + "/sub/../new.txt"); blocked || abs != filepath.Join(work, "new.txt") {
		t.Fatalf("in-tree .. path: got %q blocked=%v", abs, blocked)
	}

	inside := filepath.Join(work, "inside")
	if err := os.Mkdir(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	insideLink := filepath.Join(work, "inside-link")
	if err := os.Symlink(inside, insideLink); err != nil {
		t.Fatal(err)
	}
	if abs, _, blocked := g.CheckPath(insideLink + "/../ok.txt"); blocked || abs != filepath.Join(work, "ok.txt") {
		t.Fatalf("in-tree symlink plus .. path: got %q blocked=%v", abs, blocked)
	}
}

func TestStoreScanRootCanonicalization(t *testing.T) {
	root := t.TempDir()
	work := filepath.Join(root, "repo", "j1")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	target := filepath.Join(outside, "inner")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(work, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	legitimate := "echo ok > " + work + "/sub/../out.txt"
	if got := storeScanRoot(legitimate, root); strings.Contains(got, root) {
		t.Fatalf("in-tree path was not exempted: %q", got)
	}
	for _, command := range []string{
		"echo x > " + link + "/state.json",
		"echo x > " + link + "/../jobs/j1/state.json",
	} {
		if got := storeScanRoot(command, root); !strings.Contains(got, link) {
			t.Fatalf("escaping path was hidden by the worktree exception: %q", got)
		}
	}
}

func TestCheckCommandCanonicalizesLiteralPaths(t *testing.T) {
	root := t.TempDir()
	work := filepath.Join(root, "work")
	store := filepath.Join(root, "store")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JARVIS_DATA_DIR", store)
	g := guardFor(work)

	link := filepath.Join(work, "link")
	if err := os.Symlink(store, link); err != nil {
		t.Fatal(err)
	}
	plainLink := filepath.Join(work, "plain")
	if err := os.Symlink(store, plainLink); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(store, filepath.Join(work, "2")); err != nil {
		t.Fatal(err)
	}
	blocked := []string{
		"echo x > " + link + "/state.json",
		"echo x > link/state.json",
		"echo x > plain",
		"echo x > 2",
		"echo x > ../store/jobs/j1/state.json",
	}
	for _, command := range blocked {
		if reason, blocked := g.CheckCommand(command); !blocked || !strings.Contains(reason, "job store") {
			t.Errorf("command %q: got reason %q, blocked=%v", command, reason, blocked)
		}
	}

	allowed := []string{
		"echo ok > new.txt",
		"echo ok > sub/../out.txt",
		"echo ok > ../other/out.txt",
		"cat ../store/jobs/j1/state.json",
	}
	for _, command := range allowed {
		if reason, blocked := g.CheckCommand(command); blocked {
			t.Errorf("want allowed %q, got blocked: %s", command, reason)
		}
	}
}

func TestCheckCommandOwnWorktreeWithParentStore(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", "/var/lib/jarvis")
	g := guardFor("/var/lib/jarvis/trees/repo/j1")
	command := "echo ok > /var/lib/jarvis/trees/repo/j1/guard-regression-out.txt"
	if reason, blocked := g.CheckCommand(command); blocked {
		t.Fatalf("own worktree write must stay allowed, got: %s", reason)
	}
}

func TestRecursiveRmOutside(t *testing.T) {
	root := filepath.Join("/work", "a")
	if _, ok := recursiveRmOutside("rm -rf "+root, "/work"); ok {
		t.Fatal("rm inside the work dir must be allowed")
	}
	if target, ok := recursiveRmOutside("rm -rf /etc/apt", "/work"); !ok || target != "/etc/apt" {
		t.Fatalf("got %q, %v", target, ok)
	}
	// Non-recursive rm of an absolute path is allowed (no r flag).
	if _, ok := recursiveRmOutside("rm /etc/some-file", "/work"); ok {
		t.Fatal("plain rm of an absolute path is allowed")
	}
}

func TestGuardBlocksInfrastructure(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	g := guardFor("/work")
	blocked := []struct {
		command string
		reason  string
	}{
		{"sudo apt install x", "sudo is not allowed from a round"},
		{"docker compose stop engine", "stopping a core service is not allowed from a round"},
		{"docker compose restart loopd", "stopping a core service is not allowed from a round"},
		{"docker stop switchboard", "stopping a core service is not allowed from a round"},
		{"systemctl stop jarvis-jobsd", "stopping a core service is not allowed from a round"},
		{"curl --unix-socket /var/run/docker.sock http://x/containers/json", "the docker socket is not allowed from a round"},
		{"jarvis-jobs finish j1", "a round yields through the rabbitmq tool, not by hand (invariant 8)"},
		{"echo x > $JARVIS_DATA_DIR/jobs/j1/state.json", "writing into the job store is not allowed from a round"},
		{"echo x 2>&1 | tee /var/lib/jarvis/engine/key", "writing into the job store is not allowed from a round"},
		{"cd /var/lib/jarvis/trees/repo/j1 && rm $JARVIS_DATA_DIR/jobs/j1/state.json", "writing into the job store is not allowed from a round"},
		{"echo x > /var/lib/jarvis/trees/../jobs/j1/state.json", "writing into the job store is not allowed from a round"},
	}
	for _, tc := range blocked {
		reason, blocked := g.CheckCommand(tc.command)
		if !blocked || !strings.Contains(reason, tc.reason) {
			t.Errorf("command %q: got reason %q, blocked=%v; want substring %q", tc.command, reason, blocked, tc.reason)
		}
	}

	allowed := []string{
		"ls -la",
		"git status",
		"go test ./...",
		"echo ok > out.txt",
		"docker compose logs engine",
		"jarvis-jobs show j1",
		"cat /run/loopd/token",
		"jarvis-mq inbox brain",
		"cd /var/lib/jarvis/trees/repo/j1 && go test ./... 2>&1",
		"go test ./... > /var/lib/jarvis/trees/repo/j1/out.txt",
		"cp /var/lib/jarvis/trees/repo/j1/a.go b.go",
		"cat $JARVIS_DATA_DIR/jobs/j1/job.json 2>/dev/null",
	}
	for _, command := range allowed {
		if reason, blocked := g.CheckCommand(command); blocked {
			t.Errorf("want allowed %q, got blocked: %s", command, reason)
		}
	}
}
