package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/boardoutbox"
)

func TestFirstNonEmpty(t *testing.T) {
	if got := firstNonEmpty("", "  ", "AAB", "B"); got != "AAB" {
		t.Errorf("firstNonEmpty = %q, want AAB", got)
	}
	if got := firstNonEmpty("", "  "); got != "" {
		t.Errorf("firstNonEmpty(no values) = %q, want empty", got)
	}
}

func TestMessageJoinsArgs(t *testing.T) {
	if got := message([]string{"moved", "AAB-4", "to", "In Progress"}); got != "moved AAB-4 to In Progress" {
		t.Errorf("message = %q", got)
	}
}

func TestBuildWrites(t *testing.T) {
	o := &opts{project: "AAB", model: "m"}
	noStdin := func(a []string) string { return strings.Join(a, " ") }

	ws, err := buildWrites("done", o, []string{"ELR-69", "shipped", "it"}, noStdin)
	if err != nil {
		t.Fatal(err)
	}
	if len(ws) != 2 || ws[0].Op != boardoutbox.OpState || ws[0].State != "Done" ||
		ws[1].Op != boardoutbox.OpComment || ws[1].HTML != "<p>m: shipped it</p>" {
		t.Fatalf("done writes = %+v", ws)
	}
	if ws[0].Item != "ELR-69" || ws[0].Project != "AAB" || ws[0].Source != "jarvis-board" {
		t.Fatalf("done write fields = %+v", ws[0])
	}

	ws, _ = buildWrites("state", o, []string{"ELR-1", "In Progress"}, noStdin)
	if len(ws) != 1 || ws[0].State != "In Progress" {
		t.Fatalf("state writes = %+v", ws)
	}
	// A bare comment is queued by boardout.Comment, not built here.
	if _, err := buildWrites("state", o, []string{"ELR-1"}, noStdin); err == nil {
		t.Fatal("state without a target queued")
	}
}

// The default path never touches Plane: with no Plane config at all the
// command queues the writes and exits 0.
// The comment subcommand queues through internal/boardout: one pending
// write, model-prefixed, and the confirmation line carries the board link.
func TestCommentQueuesViaBoardout(t *testing.T) {
	dir := t.TempDir()
	bin := dir + "/jarvis-board"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	cmd := exec.Command(bin, "comment", "--model", "m", "ELR-69", "hello", "board")
	cmd.Env = []string{
		"HOME=" + dir, "JARVIS_BOARD_OUTBOX=" + dir + "/ob", "PLANE_ENV_FILE=" + dir + "/none",
		"PLANE_URL=http://111.1.2.222:8088", "PATH=" + os.Getenv("PATH"),
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("comment: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "ELR-69 comment queued") || !strings.Contains(string(out), "/browse/ELR-69") {
		t.Errorf("output = %q, want the queued line and the board link", out)
	}
	ob, err := boardoutbox.Open(dir + "/ob")
	if err != nil {
		t.Fatal(err)
	}
	ws, err := ob.Pending()
	if err != nil {
		t.Fatal(err)
	}
	if len(ws) != 1 || ws[0].Op != boardoutbox.OpComment || ws[0].Item != "ELR-69" ||
		ws[0].HTML != "<p>m: hello board</p>" || ws[0].Source != "jarvis-board" {
		t.Fatalf("queued = %+v", ws)
	}
}

func TestQueueWithoutPlane(t *testing.T) {
	dir := t.TempDir()
	bin := dir + "/jarvis-board"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	cmd := exec.Command(bin, "done", "--model", "m", "ELR-69", "shipped")
	cmd.Env = []string{"HOME=" + dir, "JARVIS_BOARD_OUTBOX=" + dir + "/ob", "PLANE_ENV_FILE=" + dir + "/none", "PATH=" + os.Getenv("PATH")}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("done: %v\n%s", err, out)
	}
	ob, err := boardoutbox.Open(dir + "/ob")
	if err != nil {
		t.Fatal(err)
	}
	ws, err := ob.Pending()
	if err != nil || len(ws) != 2 || ws[0].Op != boardoutbox.OpState || ws[1].Op != boardoutbox.OpComment {
		t.Fatalf("queued = %+v, %v\n%s", ws, err, out)
	}
}

func TestIsDisplayID(t *testing.T) {
	for ref, want := range map[string]bool{"ELR-69": true, "t2i-3": true, "43": false, "ELR-": false, "0f8a2c1e-aaaa-bbbb-cccc-0123456789ab": false} {
		if got := isDisplayID(ref); got != want {
			t.Errorf("isDisplayID(%q) = %v", ref, got)
		}
	}
}
