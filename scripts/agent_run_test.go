// Package scripts holds no Go code — only tests that drive the shell
// scripts in this directory with stubbed tools.
//
// agent_run_test.go runs the real scripts/agent-run stage-3 loop against
// stub jarvis-jobs / jarvis-discord binaries and checks how it dispatches
// the owner's !igpu jobs (cmd/jarvis-chat/igpu.go, docs/discord.md):
// which driver each round is started on, and when the loop asks "Who runs
// it?". The loop's PATH holds only the stubs and an allowlist of system
// tools, so the test can never reach a real jarvis-* tool on the machine
// that runs it (no Discord message, no job store, no engine).
package scripts

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The stub jarvis-jobs: a queue file ("id<TAB>title" per line, in run
// order), a done file, one show-<id> file per job, and a fullauto flag
// file. Every call that changes or starts something is logged.
const stubJarvisJobs = `#!/bin/bash
cmd="$1"; shift
case "$cmd" in
  nightly) exit 0 ;;
  next)
    # Old-binary mode ($STUB/nowait): the -wait flag does not exist yet
    # (pre-PR #680); Go's flag package exits 2 on the unknown flag.
    if [[ -f "$STUB/nowait" ]]; then
      for a in "$@"; do
        [[ "$a" == "-wait" ]] && { echo "flag provided but not defined: -wait" >&2; exit 2; }
      done
    fi
    while IFS= read -r line; do
      [[ -n "$line" ]] || continue
      id="${line%%$'\t'*}"
      grep -qx "$id" "$STUB/done" 2>/dev/null && continue
      grep -qx "$id" "$STUB/failed" 2>/dev/null && continue
      printf '%s\n' "$line"; exit 0
    done < "$STUB/queue"
    exit 1 ;;
  fullauto)
    # A failed read that prints off must still fail open.
    [[ -f "$STUB/fullauto-fail-off" ]] && { echo off; exit 1; }
    # An unreadable flag store ($STUB/fullauto-fail): the read answers
    # nothing and exits non-zero — Redis down, the CLI crashing.
    [[ -f "$STUB/fullauto-fail" ]] && exit 1
    # An answer that is neither on nor off ($STUB/fullauto-answer, e.g. the
    # "unknown" the CLI prints when the store cannot be read).
    [[ -f "$STUB/fullauto-empty" ]] && exit 0
    if [[ -f "$STUB/fullauto-answer" ]]; then cat "$STUB/fullauto-answer"; exit 0; fi
    if [[ $# -gt 0 ]]; then echo "$1" > "$STUB/fullauto"; echo "jobs fullauto $1" >> "$STUB/log"; fi
    cat "$STUB/fullauto" 2>/dev/null || echo off ;;
  automode) echo off ;;
  keepgoing) if [[ -f "$STUB/keepgoing-on" ]]; then echo on; else echo off; fi ;;
  show) cat "$STUB/show-$1" 2>/dev/null || exit 1 ;;
  hold) echo "jobs hold $*" >> "$STUB/log"; echo "$1" >> "$STUB/done" ;;
  driver) cat "$STUB/driver-$1" 2>/dev/null || exit 1 ;;
  run)
    echo "run $*" >> "$STUB/log"
    # runexit3-<id>: this start exits 3 — another auto job holds the
    # marker; the job stays ready and the loop must idle-poll.
    if [[ -f "$STUB/runexit3-$1" ]]; then
      echo "jarvis-jobs: acquire nobrakes:running: held by another round" >&2
      exit 3
    fi
    # runfail-<id> holds how many more starts of that job fail the way a
    # Redis OOM does: an error on stderr, exit 2, the job left ready.
    if [[ -f "$STUB/runfail-$1" ]] && (( $(cat "$STUB/runfail-$1") > 0 )); then
      echo $(( $(cat "$STUB/runfail-$1") - 1 )) > "$STUB/runfail-$1"
      echo "jarvis-jobs: acquire nobrakes:running: OOM command not allowed when used memory > 'maxmemory'." >&2
      exit 2
    fi
    # A round whose job fails ($STUB/failrun-<id>): the job leaves the
    # queue as failed, never as done — the loop's full-auto failure path.
    if [[ -f "$STUB/failrun-$1" ]]; then echo "$1" >> "$STUB/failed"; exit 0; fi
    echo "$1" >> "$STUB/done"; exit 0 ;;
  list)
    while IFS= read -r id; do echo "failed $id"; done < "$STUB/failed" 2>/dev/null
    while IFS= read -r id; do echo "done $id"; done < "$STUB/done" 2>/dev/null
    while IFS= read -r line; do
      [[ -n "$line" ]] || continue
      id="${line%%$'\t'*}"
      grep -qx "$id" "$STUB/done" 2>/dev/null && continue
      grep -qx "$id" "$STUB/failed" 2>/dev/null && continue
      echo "ready $id"
    done < "$STUB/queue" ;;
  *) echo "jobs $cmd $*" >> "$STUB/log" ;;
esac
`

// The stub jarvis-discord: notify is logged; ask logs the question and
// answers with the next line of the answers file ("stop" when it runs
// out, which ends the loop). queue.after-ask<N>, when present, replaces
// the queue as the Nth question is answered — the chat daemon storing a
// job at the moment the owner's message arrives.
const stubJarvisDiscord = `#!/bin/bash
cmd="$1"; shift
case "$cmd" in
  notify) echo "notify $*" >> "$STUB/log" ;;
  ask)
    n=$(( $(cat "$STUB/asks" 2>/dev/null || echo 0) + 1 )); echo "$n" > "$STUB/asks"
    q="${*: -1}"
    echo "ask $(printf '%s' "$q" | tr '\n' ' ')" >> "$STUB/log"
    [[ -f "$STUB/queue.after-ask$n" ]] && mv "$STUB/queue.after-ask$n" "$STUB/queue"
    answer=$(sed -n "${n}p" "$STUB/answers" 2>/dev/null)
    [[ "$answer" == TIMEOUT ]] && exit 3
    printf '%s\n' "${answer:-stop}" ;;
esac
`

// sleep returns at once. The 60 s full-auto idle poll also turns full auto
// off, so a full-auto scenario ends at a question instead of spinning.
// Knobs for the idle-logging tests (all optional; without them the behaviour
// is the original one): idlekeep=N keeps full auto ON for the first N 60 s
// sleeps (repeated idle polling); fillafter=N moves queue.later into the
// queue at sleep N (the idle episode ends with a job); emptyat=N empties the
// queue AND turns full auto off at sleep N (the loop ends at the
// empty-queue question).
const stubSleep = `#!/bin/bash
echo "sleep $1" >> "$STUB/log"
[[ "$1" != 60 ]] && exit 0
s=$(( $(cat "$STUB/sleeps" 2>/dev/null || echo 0) + 1 )); echo "$s" > "$STUB/sleeps"
if [[ -f "$STUB/fillafter" && "$s" == "$(cat "$STUB/fillafter")" && -f "$STUB/queue.later" ]]; then
  mv "$STUB/queue.later" "$STUB/queue"
fi
if [[ -f "$STUB/emptyat" && "$s" == "$(cat "$STUB/emptyat")" ]]; then
  : > "$STUB/queue"; echo off > "$STUB/fullauto"; exit 0
fi
k=$(cat "$STUB/idlekeep" 2>/dev/null || echo 0)
if (( k > 0 )); then echo $((k-1)) > "$STUB/idlekeep"; exit 0; fi
echo off > "$STUB/fullauto"
exit 0
`

type agentRunJob struct {
	id, title, driver, tags string
}

func (j agentRunJob) queueLine() string { return j.id + "\t" + j.title }

// routing mirrors `jarvis-jobs driver`, i.e. internal/agentjob.ResolveDriver:
// "<driver>\t<reason>\t<spec-driver>". It is the one entry point the loop
// uses to decide the driver, so the stub has to apply the same rules — the
// no-cloud flag and the photo tag — or the loop tests would be testing a
// router the real one does not have.
func (j agentRunJob) routing(noCloud bool) string {
	spec := j.driver
	if strings.Contains(j.tags, "photo") {
		return "photo\tphoto\t" + spec
	}
	switch spec {
	case "":
		return "local\tno-spec-driver\t"
	case "haiku", "sonnet", "opus", "fable":
		if noCloud {
			return "local\tno-cloud-flag\t" + spec
		}
	}
	return spec + "\tspec\t" + spec
}

// show mirrors `jarvis-jobs show`: header, status/class/driver/effort, an
// optional tags line, a blank line, the instructions.
func (j agentRunJob) show() string {
	s := j.id + " — " + j.title + "\nstatus: ready\nclass: fix\ndriver: " + j.driver + "\neffort: medium\n"
	if j.tags != "" {
		s += "tags: " + j.tags + "\n"
	}
	return s + "\ndo the thing\n"
}

type agentRunScenario struct {
	jobs      []agentRunJob         // every job the loop may `show`
	queue     []agentRunJob         // the queue at start, in run order
	afterAsk  map[int][]agentRunJob // the queue once question N is answered
	answers   []string              // checkpoint answers, in order ("stop" after)
	fullAuto  bool
	env       []string       // extra environment for the loop
	keepGoing bool           // writes $STUB/keepgoing-on for the failure path
	noCloud   bool           // writes $CONF/no-cloud (paid drivers remapped to local)
	noWait    bool           // $STUB/nowait: the installed binary predates `next -wait` (exits 2 on it)
	runFail   map[string]int // job id -> how many of its starts fail (exit 2, still ready)

	// The full-auto flag itself, for the "only an explicit off supervises"
	// rule: fullAutoAnswer writes an answer that is neither on nor off
	// (e.g. "unknown", what `jarvis-jobs fullauto` prints when the store
	// cannot be read), fullAutoEmptyAnswer makes the read succeed with no
	// output, fullAutoFail makes it exit non-zero (Redis down, the CLI
	// crashing).
	fullAutoAnswer      string
	fullAutoEmptyAnswer bool
	fullAutoFail        bool
	fullAutoFailOff     bool
	// failedJobs: the round runs, but the job ends up failed in the store
	// (the full-auto failure path).
	failedJobs []string
	// expectTimeout: the loop never reaches a stopping question and the
	// test wants its log anyway — the loop is infinite by design, so it is
	// cut short after runFor (3 s when unset) and what it did is checked.
	expectTimeout bool
	runFor        time.Duration
}

// runAgentRun runs scripts/agent-run in stage 3 against the stubs and
// returns the stub log, one line per call.
func runAgentRun(t *testing.T, sc agentRunScenario) []string {
	t.Helper()
	log, _ := runAgentRunOut(t, sc, nil)
	return log
}

// runAgentRunOut is runAgentRun with a hook to change the stub directory
// after the scenario is written and before the loop starts — for answers the
// scenario struct cannot express, like a malformed resolver reply. It also
// returns the script's own stdout+stderr: the "==> ..." status lines that in
// production go to agent.log (systemd append:), which the idle-logging tests
// count.
func runAgentRunOut(t *testing.T, sc agentRunScenario, mutate func(stub string)) ([]string, string) {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	script, err := filepath.Abs("agent-run")
	if err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	bin, stub, conf := filepath.Join(root, "bin"), filepath.Join(root, "stub"), filepath.Join(root, "conf")
	for _, d := range []string{bin, stub, conf} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, content string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	// The loop's whole PATH: the stubs, plus the system tools the script
	// itself uses. Anything else — every real jarvis-* tool — is not found.
	for _, tool := range []string{"bash", "cat", "sed", "tr", "grep", "awk", "date", "rm", "mv", "head", "tail", "cut", "hostname", "whoami"} {
		p, err := exec.LookPath(tool)
		if err != nil {
			t.Skipf("%s not available", tool)
		}
		if err := os.Symlink(p, filepath.Join(bin, tool)); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(bin, "jarvis-jobs"), stubJarvisJobs, 0o755)
	write(filepath.Join(bin, "jarvis-discord"), stubJarvisDiscord, 0o755)
	write(filepath.Join(bin, "sleep"), stubSleep, 0o755)
	// systemctl exit 0 = "jarvis-chat is active": the loop starts no
	// Discord watcher of its own.
	for _, ok := range []string{"systemctl", "ghapp-token", "gh", "jarvis-homeai"} {
		write(filepath.Join(bin, ok), "#!/bin/bash\nexit 0\n", 0o755)
	}

	lines := func(jobs []agentRunJob) string {
		var b strings.Builder
		for _, j := range jobs {
			b.WriteString(j.queueLine() + "\n")
		}
		return b.String()
	}
	for _, j := range sc.jobs {
		write(filepath.Join(stub, "show-"+j.id), j.show(), 0o644)
		write(filepath.Join(stub, "driver-"+j.id), j.routing(sc.noCloud), 0o644)
	}
	write(filepath.Join(stub, "queue"), lines(sc.queue), 0o644)
	for n, q := range sc.afterAsk {
		write(filepath.Join(stub, "queue.after-ask"+string(rune('0'+n))), lines(q), 0o644)
	}
	write(filepath.Join(stub, "answers"), strings.Join(sc.answers, "\n")+"\n", 0o644)
	write(filepath.Join(stub, "log"), "", 0o644)
	write(filepath.Join(stub, "done"), "", 0o644)
	if sc.fullAuto {
		write(filepath.Join(stub, "fullauto"), "on\n", 0o644)
	}
	if sc.keepGoing {
		write(filepath.Join(stub, "keepgoing-on"), "on\n", 0o644)
	}
	for id, n := range sc.runFail {
		write(filepath.Join(stub, "runfail-"+id), strconv.Itoa(n)+"\n", 0o644)
	}
	if sc.noWait {
		write(filepath.Join(stub, "nowait"), "the installed jarvis-jobs predates the -wait flag\n", 0o644)
	}
	write(filepath.Join(stub, "failed"), "", 0o644)
	for _, id := range sc.failedJobs {
		write(filepath.Join(stub, "failrun-"+id), "the round fails\n", 0o644)
	}
	if sc.fullAutoAnswer != "" {
		write(filepath.Join(stub, "fullauto-answer"), sc.fullAutoAnswer+"\n", 0o644)
	}
	if sc.fullAutoEmptyAnswer {
		write(filepath.Join(stub, "fullauto-empty"), "yes\n", 0o644)
	}
	if sc.fullAutoFail {
		write(filepath.Join(stub, "fullauto-fail"), "the flag store is unreachable\n", 0o644)
	}
	if sc.fullAutoFailOff {
		write(filepath.Join(stub, "fullauto-fail-off"), "off\n", 0o644)
	}
	write(filepath.Join(conf, "stage"), "3\n", 0o644)
	if sc.noCloud {
		write(filepath.Join(conf, "no-cloud"), "paid drivers off\n", 0o644)
	}
	if mutate != nil {
		mutate(stub)
	}

	limit := 30 * time.Second
	if sc.expectTimeout {
		limit = sc.runFor
		if limit == 0 {
			limit = 3 * time.Second
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, bash, script)
	cmd.Dir = root
	cmd.Env = []string{"PATH=" + bin, "HOME=" + root, "JARVIS_CONF=" + conf, "STUB=" + stub}
	cmd.Env = append(cmd.Env, sc.env...)
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil && !sc.expectTimeout {
		t.Fatalf("agent-run did not stop (the loop never reached a question answered with stop):\n%s", out)
	}
	if err != nil && !sc.expectTimeout {
		t.Fatalf("agent-run: %v\n%s", err, out)
	}
	b, err := os.ReadFile(filepath.Join(stub, "log"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n"), string(out)
}

func withPrefix(log []string, prefix string) []string {
	var out []string
	for _, l := range log {
		if strings.HasPrefix(l, prefix) {
			out = append(out, l)
		}
	}
	return out
}

func indexOf(log []string, prefix string) int {
	for i, l := range log {
		if strings.HasPrefix(l, prefix) {
			return i
		}
	}
	return -1
}

var (
	igpuDirectJob = agentRunJob{id: "chat-1", title: "igpu: restart the brain", driver: "igpu", tags: "igpu-direct"}
	localJob      = agentRunJob{id: "j1", title: "a local job", driver: "local"}
	sonnetJob     = agentRunJob{id: "s1", title: "a sonnet job", driver: "sonnet"}
)

// Supervised loop: an !igpu job is dispatched on the iGPU model without the
// "Who runs it?" question, and not as an auto round.
func TestAgentRunDispatchesIGPUDirectJobWithoutAsking(t *testing.T) {
	log := runAgentRun(t, agentRunScenario{
		jobs:  []agentRunJob{igpuDirectJob},
		queue: []agentRunJob{igpuDirectJob},
	})
	runs := withPrefix(log, "run ")
	if len(runs) != 1 || !strings.HasPrefix(runs[0], "run chat-1 -driver igpu ") {
		t.Fatalf("runs = %q, want one round of chat-1 on the igpu driver\nlog:\n%s", runs, strings.Join(log, "\n"))
	}
	if strings.Contains(runs[0], "-auto") {
		t.Errorf("a supervised round must not take the auto marker: %q", runs[0])
	}
	if ask := indexOf(log, "ask "); ask >= 0 && ask < indexOf(log, "run ") {
		t.Errorf("the loop asked before running the !igpu job:\n%s", strings.Join(log, "\n"))
	}
	if indexOf(log, "notify iGPU job igpu: restart the brain (chat-1)") < 0 {
		t.Errorf("no dispatch note for the !igpu job:\n%s", strings.Join(log, "\n"))
	}
	// The only question is the one after the round: nothing left to run.
	asks := withPrefix(log, "ask ")
	if len(asks) != 1 || !strings.Contains(asks[0], "No ready jobs in the queue") {
		t.Errorf("asks = %q, want one empty-queue question after the round", asks)
	}
}

// !igpu typed while "Who runs it?" is open is a chat command, not round
// instructions: the job named in the question is NOT started on the local
// model; the loop re-reads the queue and runs the freshly queued !igpu job.
func TestAgentRunTreatsIGPUAnswerAsCommand(t *testing.T) {
	for _, answer := range []string{"!igpu restart the brain", "!IGPU restart the brain", "!igpu\tjarvis-swap in", "!igpu"} {
		log := runAgentRun(t, agentRunScenario{
			jobs:     []agentRunJob{igpuDirectJob, localJob},
			queue:    []agentRunJob{localJob},
			afterAsk: map[int][]agentRunJob{1: {igpuDirectJob, localJob}},
			answers:  []string{answer},
		})
		runs := withPrefix(log, "run ")
		if len(runs) != 1 || !strings.HasPrefix(runs[0], "run chat-1 -driver igpu ") {
			t.Errorf("answer %q: runs = %q, want only chat-1 on the igpu driver\nlog:\n%s", answer, runs, strings.Join(log, "\n"))
		}
		asks := withPrefix(log, "ask ")
		if len(asks) != 2 || !strings.Contains(asks[0], "Next: a local job (j1)") || !strings.Contains(asks[1], "Next: a local job (j1)") {
			t.Errorf("answer %q: asks = %q, want the local job named before and after the !igpu round", answer, asks)
		}
	}
}

// When the chat daemon queued nothing (it is down, or runs an older
// build), the !igpu answer still starts no round, and the next question
// says so.
func TestAgentRunIGPUAnswerWithNoJobQueued(t *testing.T) {
	log := runAgentRun(t, agentRunScenario{
		jobs:    []agentRunJob{localJob},
		queue:   []agentRunJob{localJob},
		answers: []string{"!igpu restart the brain"},
	})
	if runs := withPrefix(log, "run "); len(runs) != 0 {
		t.Fatalf("runs = %q, want none", runs)
	}
	asks := withPrefix(log, "ask ")
	if len(asks) != 2 || !strings.Contains(asks[1], "send !igpu again") {
		t.Errorf("asks = %q, want the second question to say the !igpu job did not show up", asks)
	}
}

// The checkpoint is unchanged for everything else: an ordinary job is
// asked about, a typed answer is still a note for a local round (also one
// that merely starts with the letters "!igpu"), and the buttons pick the
// driver.
func TestAgentRunOrdinaryJobsStillAsk(t *testing.T) {
	for _, c := range []struct{ answer, want string }{
		{"do it carefully", "run j1 -driver local -round "},
		{"!igpus are slow, use the brain", "run j1 -driver local -round "},
		{"iGPU model", "run j1 -driver igpu -round "},
		{"Sonnet", "run j1 -driver sonnet -round "},
	} {
		log := runAgentRun(t, agentRunScenario{
			jobs:    []agentRunJob{localJob},
			queue:   []agentRunJob{localJob},
			answers: []string{c.answer},
		})
		runs := withPrefix(log, "run ")
		if len(runs) != 1 || !strings.HasPrefix(runs[0], c.want) {
			t.Errorf("answer %q: runs = %q, want prefix %q", c.answer, runs, c.want)
			continue
		}
		if ask := indexOf(log, "ask "); ask < 0 || ask > indexOf(log, "run ") {
			t.Errorf("answer %q: an ordinary job must be asked about before it runs", c.answer)
		}
		if c.want == "run j1 -driver local -round " && !strings.Contains(runs[0], "-note "+c.answer) {
			t.Errorf("answer %q: the typed text must reach the round as its note: %q", c.answer, runs[0])
		}
	}
}

// Photo jobs keep their own no-question dispatch (the branch the !igpu
// case sits next to).
func TestAgentRunPhotoJobStillDispatchesAsCode(t *testing.T) {
	photo := agentRunJob{id: "p1", title: "photo: a red panda", driver: "igpu", tags: "photo"}
	log := runAgentRun(t, agentRunScenario{jobs: []agentRunJob{photo}, queue: []agentRunJob{photo}})
	runs := withPrefix(log, "run ")
	if len(runs) != 1 || !strings.HasPrefix(runs[0], "run p1 -driver igpu ") {
		t.Fatalf("runs = %q", runs)
	}
	if indexOf(log, "notify Photo job photo: a red panda (p1)") < 0 || indexOf(log, "notify iGPU job") >= 0 {
		t.Errorf("a photo job must take the photo dispatch, not the !igpu one:\n%s", strings.Join(log, "\n"))
	}
}

// Full auto honors the job's spec driver, so an !igpu job runs on the
// iGPU model there too — as an auto round, with no question.
func TestAgentRunFullAutoRunsIGPUJobOnItsSpecDriver(t *testing.T) {
	log := runAgentRun(t, agentRunScenario{
		jobs:     []agentRunJob{igpuDirectJob},
		queue:    []agentRunJob{igpuDirectJob},
		fullAuto: true,
	})
	runs := withPrefix(log, "run ")
	if len(runs) != 1 || !strings.HasPrefix(runs[0], "run chat-1 -driver igpu ") || !strings.Contains(runs[0], " -auto ") {
		t.Fatalf("runs = %q, want chat-1 on the igpu driver as an auto round\nlog:\n%s", runs, strings.Join(log, "\n"))
	}
	// The routing record: an igpu job in full auto runs on its spec driver,
	// and says so (imp-20261214-adb1d2).
	if !strings.Contains(runs[0], "-driver-spec igpu -driver-reason spec") {
		t.Errorf("runs = %q, want the round to record driver-spec igpu / driver-reason spec", runs)
	}
	if indexOf(log, "notify Full auto: running igpu: restart the brain (chat-1) on igpu.") < 0 {
		t.Errorf("no full-auto dispatch note:\n%s", strings.Join(log, "\n"))
	}
}

// The installed jarvis-jobs predates the -wait flag (PR #680 unmerged):
// `next -wait` exits 2 on the unknown flag. The loop must fall back to the
// plain drain and still dispatch — not read the flag error as "no job" and
// idle-poll past a full queue (the 2026-12-17 stall: eight jobs ready,
// agent.log full of "queue empty, idle-polling").
func TestAgentRunFullAutoDispatchesOnABinaryWithoutWaitFlag(t *testing.T) {
	log := runAgentRun(t, agentRunScenario{
		jobs:     []agentRunJob{igpuDirectJob},
		queue:    []agentRunJob{igpuDirectJob},
		fullAuto: true,
		noWait:   true,
	})
	runs := withPrefix(log, "run ")
	if len(runs) != 1 || !strings.HasPrefix(runs[0], "run chat-1 -driver igpu ") || !strings.Contains(runs[0], " -auto ") {
		t.Fatalf("runs = %q, want chat-1 dispatched via the plain-drain fallback\nlog:\n%s", runs, strings.Join(log, "\n"))
	}
}

// Full auto, a job that cannot start (Redis OOM refusing the auto-run
// marker, 2026-11-20): the loop must not re-dispatch it at once and post
// "Full auto: running ..." on every iteration. It posts the running note
// once, the failure once with its reason, and backs off between retries.
func TestAgentRunFullAutoBacksOffWhenAJobCannotStart(t *testing.T) {
	log := runAgentRun(t, agentRunScenario{
		jobs:     []agentRunJob{localJob},
		queue:    []agentRunJob{localJob},
		fullAuto: true,
		runFail:  map[string]int{"j1": 5},
	})
	all := strings.Join(log, "\n")
	// Backoff 30 s, then 60 s — the stub's 60 s sleep turns full auto off,
	// so the scenario ends at a question after two failed starts.
	if runs := withPrefix(log, "run j1 "); len(runs) != 2 {
		t.Fatalf("runs = %q, want 2 (one per backoff step)\n%s", runs, all)
	}
	if n := len(withPrefix(log, "notify Full auto: running a local job (j1)")); n != 1 {
		t.Errorf("running note posted %d times, want once:\n%s", n, all)
	}
	fails := withPrefix(log, "notify Full auto: couldn't start a local job (j1)")
	if len(fails) != 1 || !strings.Contains(fails[0], "OOM command not allowed") {
		t.Errorf("failure notes = %q, want one carrying the run's error:\n%s", fails, all)
	}
	if indexOf(log, "sleep 30") < 0 || indexOf(log, "sleep 60") < indexOf(log, "sleep 30") {
		t.Errorf("want a 30 s then a 60 s backoff:\n%s", all)
	}
}

// Once the job starts after failed starts, the owner hears it ran.
func TestAgentRunFullAutoReportsRecoveryAfterFailedStart(t *testing.T) {
	log := runAgentRun(t, agentRunScenario{
		jobs:     []agentRunJob{localJob},
		queue:    []agentRunJob{localJob},
		fullAuto: true,
		runFail:  map[string]int{"j1": 1},
	})
	all := strings.Join(log, "\n")
	if runs := withPrefix(log, "run j1 "); len(runs) != 2 {
		t.Fatalf("runs = %q, want a failed start then the real round\n%s", runs, all)
	}
	if n := len(withPrefix(log, "notify Full auto: running a local job (j1)")); n != 1 {
		t.Errorf("running note posted %d times, want once:\n%s", n, all)
	}
	if indexOf(log, "notify Full auto: a local job (j1) ran after 1 failed start(s) (exit 0).") < 0 {
		t.Errorf("no recovery note:\n%s", all)
	}
}

// Cloud off (owner 2026-11-30, "only local for the time being"): full auto
// remaps a sonnet-specced job to the local brain and says so once.
func TestAgentRunFullAutoRunsSonnetJobOnLocalWhenCloudOff(t *testing.T) {
	log := runAgentRun(t, agentRunScenario{
		jobs:     []agentRunJob{sonnetJob},
		queue:    []agentRunJob{sonnetJob},
		fullAuto: true,
		noCloud:  true,
	})
	runs := withPrefix(log, "run ")
	if len(runs) != 1 || !strings.HasPrefix(runs[0], "run s1 -driver local ") || !strings.Contains(runs[0], " -auto ") {
		t.Fatalf("runs = %q, want s1 on the local driver as an auto round\nlog:\n%s", runs, strings.Join(log, "\n"))
	}
	// The downgrade is recorded, not silent: the spec said sonnet, the round
	// ran on local, and the reason is the no-cloud flag.
	if !strings.Contains(runs[0], "-driver-spec sonnet -driver-reason no-cloud-flag") {
		t.Errorf("runs = %q, want the round to record driver-spec sonnet / driver-reason no-cloud-flag", runs)
	}
	remaps := withPrefix(log, "notify Cloud models are off (no-cloud flag): a sonnet job (s1)")
	if len(remaps) != 1 || !strings.Contains(remaps[0], "running on local instead") {
		t.Errorf("remap notes = %q, want one explaining the sonnet→local swap:\n%s", remaps, strings.Join(log, "\n"))
	}
}

// Without the flag the behavior is unchanged: full auto still honors a
// sonnet spec (the remap is a switch, not a behavior change).
func TestAgentRunFullAutoStillRunsSonnetWhenCloudOn(t *testing.T) {
	log := runAgentRun(t, agentRunScenario{
		jobs:     []agentRunJob{sonnetJob},
		queue:    []agentRunJob{sonnetJob},
		fullAuto: true,
	})
	runs := withPrefix(log, "run ")
	if len(runs) != 1 || !strings.HasPrefix(runs[0], "run s1 -driver sonnet ") {
		t.Fatalf("runs = %q, want s1 on the sonnet driver\nlog:\n%s", runs, strings.Join(log, "\n"))
	}
	if indexOf(log, "notify Cloud models are off") >= 0 {
		t.Errorf("no remap note is expected while cloud is on:\n%s", strings.Join(log, "\n"))
	}
}

// Supervised loop with the flag set: a "Sonnet" answer (the button is
// hidden, but the owner can still type it) runs on local, and the round's
// note says why.
func TestAgentRunSupervisedSonnetAnswerRunsLocalWhenCloudOff(t *testing.T) {
	log := runAgentRun(t, agentRunScenario{
		jobs:    []agentRunJob{sonnetJob},
		queue:   []agentRunJob{sonnetJob},
		answers: []string{"Sonnet"},
		noCloud: true,
	})
	runs := withPrefix(log, "run ")
	if len(runs) != 1 || !strings.HasPrefix(runs[0], "run s1 -driver local ") {
		t.Fatalf("runs = %q, want s1 on the local driver\nlog:\n%s", runs, strings.Join(log, "\n"))
	}
	if !strings.Contains(runs[0], "-note ") || !strings.Contains(runs[0], "no-cloud") {
		t.Errorf("the round note must explain the remap: %q", runs[0])
	}
}

// ---- !opus / !opusfix (cmd/jarvis-chat/opus.go) ----------------------------

var (
	opusDirectJob = agentRunJob{id: "chat-2", title: "opusfix: the dashboard 500s", driver: "opus", tags: "opus-direct"}
	opusJob       = agentRunJob{id: "o1", title: "a plain opus job", driver: "opus"}
)

// Supervised loop: an !opus job is dispatched on the Opus driver without
// the "Who runs it?" question, and not as an auto round.
func TestAgentRunDispatchesOpusDirectJobWithoutAsking(t *testing.T) {
	log := runAgentRun(t, agentRunScenario{
		jobs:  []agentRunJob{opusDirectJob},
		queue: []agentRunJob{opusDirectJob},
	})
	runs := withPrefix(log, "run ")
	if len(runs) != 1 || !strings.HasPrefix(runs[0], "run chat-2 -driver opus ") {
		t.Fatalf("runs = %q, want one round of chat-2 on the opus driver\nlog:\n%s", runs, strings.Join(log, "\n"))
	}
	if strings.Contains(runs[0], "-auto") {
		t.Errorf("a supervised round must not take the auto marker: %q", runs[0])
	}
	if ask := indexOf(log, "ask "); ask >= 0 && ask < indexOf(log, "run ") {
		t.Errorf("the loop asked before running the !opus job:\n%s", strings.Join(log, "\n"))
	}
	if indexOf(log, "notify Opus job opusfix: the dashboard 500s (chat-2)") < 0 {
		t.Errorf("no dispatch note for the !opus job:\n%s", strings.Join(log, "\n"))
	}
}

// Full auto honors the opus spec driver: opus was missing from the driver
// validation, so an opus job silently fell back to the last round's driver
// (or local) before this.
func TestAgentRunFullAutoRunsOpusJobOnItsSpecDriver(t *testing.T) {
	log := runAgentRun(t, agentRunScenario{
		jobs:     []agentRunJob{opusJob},
		queue:    []agentRunJob{opusJob},
		fullAuto: true,
	})
	runs := withPrefix(log, "run ")
	if len(runs) != 1 || !strings.HasPrefix(runs[0], "run o1 -driver opus ") || !strings.Contains(runs[0], " -auto ") {
		t.Fatalf("runs = %q, want o1 on the opus driver as an auto round\nlog:\n%s", runs, strings.Join(log, "\n"))
	}
	if indexOf(log, "notify Cloud models are off") >= 0 {
		t.Errorf("no remap note is expected while cloud is on:\n%s", strings.Join(log, "\n"))
	}
}

// Full auto with the no-cloud flag: an opus job is remapped to local, and
// the loop says so once.
func TestAgentRunFullAutoRunsOpusJobOnLocalWhenCloudOff(t *testing.T) {
	log := runAgentRun(t, agentRunScenario{
		jobs:     []agentRunJob{opusJob},
		queue:    []agentRunJob{opusJob},
		fullAuto: true,
		noCloud:  true,
	})
	runs := withPrefix(log, "run ")
	if len(runs) != 1 || !strings.HasPrefix(runs[0], "run o1 -driver local ") || !strings.Contains(runs[0], " -auto ") {
		t.Fatalf("runs = %q, want o1 on the local driver as an auto round\nlog:\n%s", runs, strings.Join(log, "\n"))
	}
	remaps := withPrefix(log, "notify Cloud models are off (no-cloud flag): a plain opus job (o1)")
	if len(remaps) != 1 || !strings.Contains(remaps[0], "running on local instead") {
		t.Errorf("remap notes = %q, want one explaining the opus→local swap:\n%s", remaps, strings.Join(log, "\n"))
	}
}

// Supervised loop: the "Opus" button answer runs the round on opus.
func TestAgentRunSupervisedOpusAnswerRunsOpus(t *testing.T) {
	log := runAgentRun(t, agentRunScenario{
		jobs:    []agentRunJob{opusJob},
		queue:   []agentRunJob{opusJob},
		answers: []string{"Opus"},
	})
	runs := withPrefix(log, "run ")
	if len(runs) != 1 || !strings.HasPrefix(runs[0], "run o1 -driver opus ") {
		t.Fatalf("runs = %q, want o1 on the opus driver\nlog:\n%s", runs, strings.Join(log, "\n"))
	}
	if indexOf(log, "ask ") < 0 {
		t.Errorf("no checkpoint question was asked:\n%s", strings.Join(log, "\n"))
	}
}

// Supervised loop with the no-cloud flag: an !opus job (button hidden, but
// the owner sent it) runs on local, and the dispatch note says why.
func TestAgentRunOpusDirectRunsLocalWhenCloudOff(t *testing.T) {
	log := runAgentRun(t, agentRunScenario{
		jobs:    []agentRunJob{opusDirectJob},
		queue:   []agentRunJob{opusDirectJob},
		noCloud: true,
	})
	runs := withPrefix(log, "run ")
	if len(runs) != 1 || !strings.HasPrefix(runs[0], "run chat-2 -driver local ") {
		t.Fatalf("runs = %q, want chat-2 on the local driver\nlog:\n%s", runs, strings.Join(log, "\n"))
	}
	if indexOf(log, "notify Cloud models are off (no-cloud flag): opusfix: the dashboard 500s (chat-2) was sent with !opus") < 0 {
		t.Errorf("no remap note for the !opus job:\n%s", strings.Join(log, "\n"))
	}
}

// !opus / !opusfix typed while "Who runs it?" is open is a chat command,
// not round instructions: the job named in the question is NOT started on
// the local model; the loop re-reads the queue and runs the freshly
// queued opus job.
func TestAgentRunTreatsOpusAnswerAsCommand(t *testing.T) {
	for _, answer := range []string{"!opusfix the dashboard 500s", "!OPUS fix the hard thing", "!opus"} {
		log := runAgentRun(t, agentRunScenario{
			jobs:     []agentRunJob{opusDirectJob, localJob},
			queue:    []agentRunJob{localJob},
			afterAsk: map[int][]agentRunJob{1: {opusDirectJob, localJob}},
			answers:  []string{answer},
		})
		runs := withPrefix(log, "run ")
		if strings.HasPrefix(strings.Join(runs, "\n"), "run j1") {
			t.Errorf("answer %q: the job named in the question ran as round instructions:\n%s", answer, strings.Join(log, "\n"))
		}
		if len(runs) != 1 || !strings.HasPrefix(runs[0], "run chat-2 -driver opus ") {
			t.Errorf("answer %q: runs = %q, want only chat-2 on the opus driver\nlog:\n%s", answer, runs, strings.Join(log, "\n"))
		}
	}
}

// When the chat daemon queued nothing (it is down, or runs an older
// build), the !opus answer still starts no round, and the next question
// says so.
func TestAgentRunOpusAnswerWithNoJobQueued(t *testing.T) {
	log := runAgentRun(t, agentRunScenario{
		jobs:    []agentRunJob{localJob},
		queue:   []agentRunJob{localJob},
		answers: []string{"!opusfix the dashboard 500s"},
	})
	if runs := withPrefix(log, "run "); len(runs) != 0 {
		t.Fatalf("runs = %q, want none", runs)
	}
	asks := withPrefix(log, "ask ")
	if len(asks) != 2 || !strings.Contains(asks[1], "send the command again") {
		t.Errorf("asks = %q, want the second question to say the opus job did not show up", asks)
	}
}

// "!opusify" is not one of our commands (word boundary), so it stays a
// note for the round the question named — the old behavior, unchanged.
func TestAgentRunOpusifyAnswerIsRoundInstructions(t *testing.T) {
	log := runAgentRun(t, agentRunScenario{
		jobs:    []agentRunJob{localJob},
		queue:   []agentRunJob{localJob},
		answers: []string{"!opusify this is not a command"},
	})
	runs := withPrefix(log, "run ")
	if len(runs) != 1 || !strings.HasPrefix(runs[0], "run j1 -driver local ") ||
		!strings.Contains(runs[0], "-note !opusify this is not a command") {
		t.Fatalf("runs = %q, want j1 on local with the answer as its note\nlog:\n%s", runs, strings.Join(log, "\n"))
	}
}

// The bug imp-20261214-adb1d2 exists to end: the loop used to read the
// driver off `jarvis-jobs show` and, when that failed for ANY reason (store
// lock, transient error — stderr swallowed), fall back to $CONF/driver, the
// LAST round's driver. An opus job then ran on the local brain with no
// notification at all. An unreadable spec is now a hard stop.
func TestAgentRunFullAutoStopsWhenTheDriverIsUnreadable(t *testing.T) {
	sc := agentRunScenario{
		fullAuto: true,
		jobs:     []agentRunJob{{id: "o1", title: "a plain opus job", driver: "opus"}},
		queue:    []agentRunJob{{id: "o1", title: "a plain opus job", driver: "opus"}},
	}
	// Delete the driver-o1 stub: `jarvis-jobs driver` then exits non-zero,
	// the way it does when the store cannot be read.
	log, _ := runAgentRunOut(t, sc, func(stub string) {
		if err := os.Remove(filepath.Join(stub, "driver-o1")); err != nil {
			t.Fatal(err)
		}
	})
	for _, r := range withPrefix(log, "run ") {
		t.Errorf("a round started with an unresolved driver: %q\nlog:\n%s", r, strings.Join(log, "\n"))
	}
	stops := withPrefix(log, "notify Full auto: cannot resolve the driver for a plain opus job (o1)")
	if len(stops) != 1 {
		t.Errorf("notifies = %q, want exactly one \"cannot resolve the driver\" notification", stops)
	}
}

// A job the resolver answers with something that is not a driver must not be
// run either: `jarvis-jobs run` would supply its own default and the spec
// would be lost without a trace.
func TestAgentRunFullAutoStopsOnAnUnusableResolverAnswer(t *testing.T) {
	sc := agentRunScenario{
		fullAuto: true,
		jobs:     []agentRunJob{{id: "s1", title: "a sonnet job", driver: "sonnet"}},
		queue:    []agentRunJob{{id: "s1", title: "a sonnet job", driver: "sonnet"}},
	}
	// Overwrite the routing stub with a malformed answer (empty driver).
	log, _ := runAgentRunOut(t, sc, func(stub string) {
		if err := os.WriteFile(filepath.Join(stub, "driver-s1"), []byte("\tspec\tsonnet\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	})
	for _, r := range withPrefix(log, "run ") {
		t.Errorf("a round started on an empty driver: %q", r)
	}
	if len(withPrefix(log, "notify Full auto: the driver resolver returned nothing usable")) != 1 {
		t.Errorf("log = %q, want one \"resolver returned nothing usable\" notification", strings.Join(log, "\n"))
	}
}

// The idle-poll state lines (agent.log was 24.9 GB, a major part of the
// 2026-12-16 disk-full outage; job fix-agent-log-idle-spam): a full-auto
// loop with an empty queue re-polls every 60 s and must log the idle state
// ONCE when the episode begins and once when it ends — not on every poll.
// Scenario: 3 empty polls, the queue fills (queue.later at sleep 3), a round
// runs, then 2 more empty polls before full auto goes off and the loop ends
// at the empty-queue question.
func TestAgentRunFullAutoIdleLogsOncePerEpisode(t *testing.T) {
	_, out := runAgentRunOut(t, agentRunScenario{
		jobs:     []agentRunJob{localJob},
		fullAuto: true,
	}, func(stub string) {
		for name, content := range map[string]string{
			"queue.later": localJob.queueLine() + "\n",
			"idlekeep":    "4\n",
			"fillafter":   "3\n",
		} {
			if err := os.WriteFile(filepath.Join(stub, name), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	})
	starts := 0
	ends := 0
	for _, l := range strings.Split(out, "\n") {
		switch {
		case strings.Contains(l, "queue empty, idle-polling"):
			starts++
		case strings.Contains(l, "idle over"):
			ends++
		}
	}
	// Two episodes (3 empty polls, then the round, then 2 more empty polls
	// before full auto goes off): one start line and one end line each. The
	// old per-poll echo would have logged 5 start lines here.
	if starts != 2 {
		t.Errorf("idle start lines = %d, want 2 (one per episode):\n%s", starts, out)
	}
	if ends != 2 {
		t.Errorf("idle end lines = %d, want 2 (one per episode):\n%s", ends, out)
	}
	if runs := strings.Count(out, "job j1 on local"); runs != 1 {
		t.Errorf("round start lines = %d, want 1 — the queue.later job must run:\n%s", runs, out)
	}
}

// Same once-per-episode rule for the other idle path: `jarvis-jobs run -auto`
// exiting 3 (another auto job holds the marker) re-polls every 60 s without
// re-logging while the state holds.
func TestAgentRunFullAutoMarkerBusyLogsOncePerEpisode(t *testing.T) {
	log, out := runAgentRunOut(t, agentRunScenario{
		jobs:     []agentRunJob{localJob},
		queue:    []agentRunJob{localJob},
		fullAuto: true,
	}, func(stub string) {
		for name, content := range map[string]string{
			"runexit3-j1": "1\n",
			"idlekeep":    "3\n",
			"emptyat":     "3\n",
		} {
			if err := os.WriteFile(filepath.Join(stub, name), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	})
	busy := 0
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "another auto job is running") {
			busy++
		}
	}
	// 3 blocked starts (emptyat=3 empties the queue and turns full auto off
	// at sleep 3, so the loop ends at the question): one busy line, not three.
	// The old per-poll echo would have logged 3 here.
	if busy != 1 {
		t.Errorf("busy idle lines = %d, want 1 (one per episode):\n%s", busy, out)
	}
	if runs := withPrefix(log, "run j1 "); len(runs) != 3 {
		t.Errorf("run attempts = %d, want 3 (one per blocked start):\n%s", len(runs), strings.Join(log, "\n"))
	}
}

// An unanswered empty-queue question times out instead of blocking the
// loop: a job queued while it was open is picked up and named in the next
// question (2026-12-14: the lane sat 4h+ on the idle question while an
// audit and improve jobs were ready).
func TestAgentRunEmptyQueueQuestionTimesOut(t *testing.T) {
	log := runAgentRun(t, agentRunScenario{
		jobs:     []agentRunJob{localJob},
		afterAsk: map[int][]agentRunJob{1: {localJob}},
		answers:  []string{"TIMEOUT"},
	})
	asks := withPrefix(log, "ask ")
	if len(asks) != 2 || !strings.Contains(asks[0], "No ready jobs in the queue") || !strings.Contains(asks[1], "Next: a local job (j1)") {
		t.Fatalf("asks = %q, want the empty-queue question, then the new job\nlog:\n%s", asks, strings.Join(log, "\n"))
	}
	if indexOf(log, "sleep 300") >= 0 {
		t.Errorf("a timed-out question was treated as Discord being down:\n%s", strings.Join(log, "\n"))
	}
}

// ---- the full-auto flag is only "off" when it says off -------------------
//
// On 2026-12-16 a full-auto read that failed fell back to "off" and dropped
// the runner into the supervised branch, which blocks on the Discord
// "Who runs it?" question — the whole local queue waited on it for 6+ hours.
// An unreadable flag must mean keep running; only an explicit "off"
// supervises.

// The CLI answers "unknown" when the flag store cannot be read (Redis down,
// a corrupt value): the loop keeps running the queue instead of asking.
func TestAgentRunUnreadableFullAutoFlagKeepsRunning(t *testing.T) {
	log, out := runAgentRunOut(t, agentRunScenario{
		jobs:           []agentRunJob{localJob},
		queue:          []agentRunJob{localJob},
		fullAutoAnswer: "unknown",
		expectTimeout:  true,
	}, nil)
	all := strings.Join(log, "\n")
	if runs := withPrefix(log, "run j1 "); len(runs) != 1 || !strings.Contains(runs[0], " -auto ") {
		t.Fatalf("runs = %q, want j1 dispatched as an auto round\n%s", runs, all)
	}
	if asks := withPrefix(log, "ask "); len(asks) != 0 {
		t.Errorf("an unreadable flag must never ask:\n%s", all)
	}
	if !strings.Contains(out, "full-auto flag unreadable") {
		t.Errorf("the unreadable read must be logged:\n%s", out)
	}
}

// The read itself failing — the CLI missing, crashing, Redis refusing the
// connection: same rule, keep running, never ask.
func TestAgentRunFullAutoFlagReadFailureKeepsRunning(t *testing.T) {
	log, out := runAgentRunOut(t, agentRunScenario{
		jobs:          []agentRunJob{localJob},
		queue:         []agentRunJob{localJob},
		fullAutoFail:  true,
		expectTimeout: true,
	}, nil)
	all := strings.Join(log, "\n")
	if runs := withPrefix(log, "run j1 "); len(runs) != 1 || !strings.Contains(runs[0], " -auto ") {
		t.Fatalf("runs = %q, want j1 dispatched as an auto round\n%s", runs, all)
	}
	if asks := withPrefix(log, "ask "); len(asks) != 0 {
		t.Errorf("a failed flag read must never ask:\n%s", all)
	}
	if !strings.Contains(out, "full-auto flag unreadable") {
		t.Errorf("the failed read must be logged:\n%s", out)
	}
}

func TestAgentRunFullAutoFlagReadFailureWithOffAnswerKeepsRunning(t *testing.T) {
	log, out := runAgentRunOut(t, agentRunScenario{
		jobs:            []agentRunJob{localJob},
		queue:           []agentRunJob{localJob},
		fullAuto:        true,
		fullAutoFailOff: true,
		expectTimeout:   true,
	}, nil)
	all := strings.Join(log, "\n")
	if runs := withPrefix(log, "run j1 "); len(runs) != 1 || !strings.Contains(runs[0], " -auto ") {
		t.Fatalf("runs = %q, want j1 dispatched as an auto round\n%s", runs, all)
	}
	if asks := withPrefix(log, "ask "); len(asks) != 0 {
		t.Errorf("a failed read printing off must not ask:\n%s", all)
	}
	if !strings.Contains(out, "full-auto flag unreadable") {
		t.Errorf("the failed read must be logged:\n%s", out)
	}
}

// An empty answer is not "off" either.
func TestAgentRunEmptyFullAutoAnswerKeepsRunning(t *testing.T) {
	log, _ := runAgentRunOut(t, agentRunScenario{
		jobs:                []agentRunJob{localJob},
		queue:               []agentRunJob{localJob},
		fullAutoEmptyAnswer: true,
		expectTimeout:       true,
	}, nil)
	if runs := withPrefix(log, "run j1 "); len(runs) != 1 {
		t.Fatalf("runs = %q, want j1 dispatched\n%s", runs, strings.Join(log, "\n"))
	}
	if asks := withPrefix(log, "ask "); len(asks) != 0 {
		t.Errorf("an empty flag answer must never ask:\n%s", strings.Join(log, "\n"))
	}
}

// A failed full-auto round leaves full auto on: the default autopause path
// pauses only auto_mode, backs off, and dispatches the next ready job;
// keep-going uses failnote and continues immediately. Neither asks the
// supervised question.
func TestAgentRunFailedAutoRoundKeepsFullAutoRunning(t *testing.T) {
	next := agentRunJob{id: "j2", title: "the next local job", driver: "local"}
	log, out := runAgentRunOut(t, agentRunScenario{
		jobs:           []agentRunJob{localJob, next},
		queue:          []agentRunJob{localJob, next},
		fullAuto:       true,
		fullAutoAnswer: "on", // keep the stub's idle sleep from switching the flag off
		failedJobs:     []string{"j1"},
		expectTimeout:  true,
	}, nil)
	all := strings.Join(log, "\n")
	if len(withPrefix(log, "jobs autopause j1")) != 1 {
		t.Fatalf("the default failure path must call autopause:\n%s", all)
	}
	if len(withPrefix(log, "jobs failnote")) != 0 {
		t.Errorf("keep-going off must not use failnote:\n%s", all)
	}
	if asks := withPrefix(log, "ask "); len(asks) != 0 {
		t.Errorf("a failed round must never become a question:\n%s", all)
	}
	if runs := withPrefix(log, "run "); len(runs) != 2 {
		t.Errorf("runs = %q, want the failed job and the next ready job\n%s", runs, all)
	}
	if len(withPrefix(log, "jobs autopause")) != 1 {
		t.Errorf("autopause must be called exactly once:\n%s", all)
	}
	if !strings.Contains(out, "full auto stays on") {
		t.Errorf("the loop must report that full auto continues:\n%s", out)
	}
}

func TestAgentRunFailedAutoRoundKeepGoingContinuesImmediately(t *testing.T) {
	next := agentRunJob{id: "j2", title: "the next local job", driver: "local"}
	log, _ := runAgentRunOut(t, agentRunScenario{
		jobs:           []agentRunJob{localJob, next},
		queue:          []agentRunJob{localJob, next},
		fullAuto:       true,
		fullAutoAnswer: "on",
		keepGoing:      true,
		failedJobs:     []string{"j1"},
		expectTimeout:  true,
	}, nil)
	all := strings.Join(log, "\n")
	if len(withPrefix(log, "jobs failnote j1")) != 1 {
		t.Errorf("keep-going must use failnote once:\n%s", all)
	}
	if len(withPrefix(log, "jobs autopause")) != 0 {
		t.Errorf("keep-going must not pause auto_mode:\n%s", all)
	}
	if asks := withPrefix(log, "ask "); len(asks) != 0 {
		t.Errorf("a failed round must never become a question:\n%s", all)
	}
	if runs := withPrefix(log, "run "); len(runs) != 2 {
		t.Errorf("runs = %q, want the failed job and the next ready job\n%s", runs, all)
	}
	if indexOf(log, "sleep 300") >= 0 {
		t.Errorf("keep-going must continue without the default-path backoff:\n%s", all)
	}
}

// The resolver answers "photo" for a photo job. Full auto refused that word
// and retried the job forever, with the whole queue behind it (2026-12-27).
func TestAgentRunFullAutoRunsPhotoJob(t *testing.T) {
	photo := agentRunJob{id: "p1", title: "a photo", driver: "local", tags: "photo"}
	log := runAgentRun(t, agentRunScenario{
		jobs: []agentRunJob{photo, localJob}, queue: []agentRunJob{photo, localJob}, fullAuto: true,
	})
	all := strings.Join(log, "\n")
	if indexOf(log, "run p1 ") < 0 || indexOf(log, "run j1 ") < indexOf(log, "run p1 ") {
		t.Fatalf("want the photo job, then the job behind it:\n%s", all)
	}
	if strings.Contains(all, "nothing usable") {
		t.Errorf("the photo driver was refused:\n%s", all)
	}
}

// A job that cannot start must not hold the queue past START_STALL_S.
func TestAgentRunHoldsAJobThatCannotStart(t *testing.T) {
	bad := agentRunJob{id: "b1", title: "a bad job", driver: "local"}
	log := runAgentRun(t, agentRunScenario{
		jobs: []agentRunJob{bad, localJob}, queue: []agentRunJob{bad, localJob}, fullAuto: true,
		runFail: map[string]int{"b1": 99}, env: []string{"START_STALL_S=0"},
	})
	all := strings.Join(log, "\n")
	if indexOf(log, "jobs hold b1 ") < 0 || indexOf(log, "jobs fixnow ") < 0 {
		t.Fatalf("want b1 held and a fixnow queued:\n%s", all)
	}
	if indexOf(log, "run j1 ") < 0 {
		t.Errorf("the job behind it never ran:\n%s", all)
	}
}

// A !fixnow is never held, and only one job per hour is.
func TestAgentRunNeverHoldsAFixNow(t *testing.T) {
	fix := agentRunJob{id: "f1", title: "a fix", driver: "local", tags: "fixnow"}
	log := runAgentRun(t, agentRunScenario{
		jobs: []agentRunJob{fix}, queue: []agentRunJob{fix}, fullAuto: true,
		runFail: map[string]int{"f1": 2}, env: []string{"START_STALL_S=0"},
	})
	if indexOf(log, "jobs hold") >= 0 {
		t.Errorf("a fixnow was held:\n%s", strings.Join(log, "\n"))
	}
}

// A !fixnow sent during a back-off ends it: the wait here is a real sleep far
// longer than the test's limit.
func TestAgentRunFixNowCutsABackoffShort(t *testing.T) {
	realSleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("sleep not available")
	}
	bad := agentRunJob{id: "b1", title: "a bad job", driver: "local"}
	fix := agentRunJob{id: "f1", title: "a fix", driver: "local", tags: "fixnow"}
	log, _ := runAgentRunOut(t, agentRunScenario{
		jobs: []agentRunJob{bad, fix}, queue: []agentRunJob{bad}, fullAuto: true,
		runFail: map[string]int{"b1": 1},
	}, func(stub string) {
		root := filepath.Dir(stub)
		if err := os.WriteFile(filepath.Join(stub, "queue.fix"), []byte(fix.queueLine()+"\n"+bad.queueLine()+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		// The 30 s back-off sleeps for real; one second into it the fix is
		// queued and the signal written, as jarvis-chat does.
		s := "#!/bin/bash\necho \"sleep $1\" >> \"$STUB/log\"\n" +
			"if [[ $1 == 30 ]]; then exec " + realSleep + " 300; fi\n" +
			"if [[ $1 == 1 && -f $STUB/queue.fix ]]; then " + realSleep + " 1; mv $STUB/queue.fix $STUB/queue; printf '!fixnow' > $JARVIS_CONF/restart-signal; fi\n" +
			"if [[ $1 == 60 ]]; then echo off > $STUB/fullauto; fi\nexit 0\n"
		if err := os.WriteFile(filepath.Join(root, "bin", "sleep"), []byte(s), 0o755); err != nil {
			t.Fatal(err)
		}
	})
	runs := withPrefix(log, "run ")
	if len(runs) < 3 || !strings.HasPrefix(runs[1], "run f1 ") || !strings.HasPrefix(runs[2], "run b1 ") {
		t.Fatalf("runs = %q, want b1 (fails), f1, b1\n%s", runs, strings.Join(log, "\n"))
	}
}

// Supervised: a !fixnow runs without a question, on the resolver's driver.
func TestAgentRunSupervisedFixNowDoesNotAsk(t *testing.T) {
	fix := agentRunJob{id: "f1", title: "a fix", driver: "local", tags: "fixnow"}
	log, _ := runAgentRunOut(t, agentRunScenario{
		jobs: []agentRunJob{fix}, queue: []agentRunJob{fix},
	}, func(stub string) {
		if err := os.WriteFile(filepath.Join(stub, "driver-f1"), []byte("igpu\tengine-down\tlocal\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	})
	runs := withPrefix(log, "run f1 ")
	if len(runs) != 1 || !strings.Contains(runs[0], "-driver igpu") || !strings.Contains(runs[0], "-driver-reason engine-down") {
		t.Fatalf("runs = %q\n%s", runs, strings.Join(log, "\n"))
	}
	if a := indexOf(log, "ask "); a >= 0 && a < indexOf(log, "run f1 ") {
		t.Error("asked before running the fixnow")
	}
}
