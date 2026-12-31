// jarvis-jobs is how the agent-run loop works with queued agent jobs.
//
//	jarvis-jobs init                   create the job store (the first
//	                               install); every other subcommand opens
//	                               an existing one and fails with the fix
//	                               when there is none (exit 2) — the flags
//	                               and message commands work for any user
//	jarvis-jobs list [-state STATUS] [-owner ID] [status]
//	                                       all jobs, or only one status
//	                                       (ready, parked, claimed, running,
//	                                       waiting, paused, done, failed,
//	                                       skipped, dep-blocked). The status
//	                                       may be given as -state or as the
//	                                       trailing positional (e.g.
//	                                       `list failed`); an unknown one is
//	                                       an error, not an empty list.
//	                                       -owner filters to one user's jobs
//	jarvis-jobs tag <id> <tag>             add a tag to a job (e.g. needs-brain)
//	jarvis-jobs next [-lane local|cloud]   print "<id>\t<title>" of the next
//	                                       ready job whose engine is up; a
//	                                       job whose driver's engine is down
//	                                       is skipped (left ready), so the
//	                                       worker idles through a brain-swap
//	                                       window (docs/brain-swap.md). Photo
//	                                       jobs are exempt — they run as code
//	                                       (the jarvis-photo executor), not on
//	                                       a model engine
//	jarvis-jobs photo-ready                comma-separated ids of the ready
//	                                       photo-tagged batch — the set the
//	                                       agent-run watcher brackets with one
//	                                       brain-swap window (empty when none)
//	jarvis-jobs run <id> [-driver local|igpu|sonnet|opus|superagent] [-round N] [-note TEXT]
//	                   [-auto]             run under the NoBrakes guard:
//	                                       take the auto-run marker (at most
//	                                       one concurrent auto job) and exit 3
//	                                       while another auto job holds it
//	jarvis-jobs autopause <id>             an auto job failed: pause auto_mode
//	                                       only, leave full_auto unchanged,
//	                                       and DM the owner the job and error
//	jarvis-jobs running [clear]            show (or clear) the id of the auto
//	                                       job that holds the running marker
//	jarvis-jobs finish <id> <exit-code>    record a round that ran elsewhere (after a reboot)
//	jarvis-jobs stop <id>            stop a running job: kill the round
//	                               and park the job out of the queue — the
//	                               loop skips to the next work
//	jarvis-jobs skip <id> [reason...] | requeue [-driver local|igpu|sonnet|opus|superagent]
//	                   [-class fix|build|background] [-priority N] <id> | show <id>
//	jarvis-jobs mark-running <id>    stand-in round: put a ready job straight
//	                                  into running without launching a round
//	                                  (so a script can yield it — the Phase 2
//	                                  wait/wake gate); refuses any other state
//	jarvis-jobs ask <id> "question" [--done TEXT] [--pr N]...
//	jarvis-jobs yield <id> --wait-on corr[,corr...] --note TEXT
//	                   [--in-flight TEXT] [--next TEXT] [--results TEXT]
//	                   [--gotchas TEXT] [--wait-until 2h|RFC3339]
//	                   park a running job waiting on its results: writes the
//	                   job's continuation (jobs/<id>/continuation.md + .json,
//	                   the durable per-job record a woken round reads first)
//	                   and flips it to waiting — refuses an empty "In flight"
//	                   or "Next steps" section (invariant 8)
//	jarvis-jobs waiting            list the waiting jobs: id, title, what it
//	                               waits on, how long, and its deadline
//	jarvis-jobs wake <id>          manual wake: wake a waiting job back to
//	                               ready (priority bumped) when its results
//	                               are all in or its deadline has passed;
//	                               otherwise it stays waiting and says what
//	                               is still missing
//	jarvis-jobs add -id ID -title T [-driver local|igpu|sonnet|opus|superagent] [-source S] [-owner ID]
//	                   [-class fix|build|background] [-priority N] [-depends a,b]
//	                   [-tags a,b] [-kanban-task TASKID] [-prompt P] [-followup F]
//	                   (photo jobs: -prompt is the image prompt stored in the
//	                   sidecar, implies -tags photo; -followup is the trailing
//	                   instruction queued as a new job with the image path)
//	jarvis-jobs nightly            NoBrakes: read the Redis auto_mode flag;
//	                               if on and today's nightly window is
//	                               unprocessed, enqueue parked nightly jobs
//	jarvis-jobs fullauto [on|off]  NoBrakes: read (prints "on"/"off", or
//	                               "unknown" when the flag store cannot be
//	                               read — the loop reads that as keep
//	                               running) or set the full-auto flag —
//	                               on = the loop runs every ready job
//	                               without asking
//	jarvis-jobs automode [on|off]  NoBrakes: read or set the auto_mode flag
//	                               (the nightly-batch switch)
//	jarvis-jobs keepgoing [on|off] NoBrakes: read or set the keep-going
//	                               flag — on = a failed auto job notifies
//	                               but does not pause the loop
//	jarvis-jobs failnote <id>      NoBrakes: an auto job failed under full
//	                               auto or keep-going: DM the owner the job
//	                               and error WITHOUT pausing (no flag writes)
//	jarvis-jobs audit [n]          NoBrakes: show the last n entries of the
//	                               auto-execution audit log (default: all);
//	                               -json prints the raw JSON lines
//	jarvis-jobs enqueue <id>       move one parked job to ready (manual)
//	jarvis-jobs order [a,b,c]    show or set the runtime band priority order
//	                              (a permutation of fix, build, background)
//	jarvis-jobs message [TEXT]   send the agent a message (stdin when TEXT
//	                              is "-" or absent); injected at its next step
//	jarvis-jobs restart [--now]  restart the agent-run service (deferred
//	                              until the current round ends unless --now)
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/brainlease"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/errq"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/inbox"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobops"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/kanban"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/nobrakes"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/photo"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/power"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
)

// version is this binary's build version. The install script stamps it
// with -ldflags "-X main.version=<what>"; the default says the binary
// came from a working tree, not a stamped release.
var version = "dev"

func die(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "jarvis-jobs: "+format+"\n", a...)
	os.Exit(2)
}

// failErr reports a store failure that is not a usage error. An
// unreachable Postgres is the stable one-line contract (card
// jobs-show-list-json): "jobdb: cannot reach postgres at <host:port>"
// on stderr, exit 1 — never an empty list a script reads as "no jobs".
// Every other error exits 2 as before.
func failErr(err error) {
	var unreach *jobdb.UnreachableError
	if errors.As(err, &unreach) {
		fmt.Fprintln(os.Stderr, unreach.Error())
		os.Exit(1)
	}
	die("%v", err)
}

func main() {
	if len(os.Args) < 2 {
		die("usage: jarvis-jobs init|list [status]|next [-wait]|nodes|version|purge|photo-ready|run|finish|restart|stop|skip|requeue|show|pause|hold|add|fixnow|order|message|nightly|audit|fullauto|automode|keepgoing|autopause|failnote|running|enqueue|mark-running|drain-node|plan-deliver|yield|waiting|wake|db migrate|db status|db replay|db default-affinity|db claim-as|mcp-token")
	}
	cmd, args := os.Args[1], os.Args[2:]
	// The store is opened lazily and never created by a subcommand: only
	// the ones that read or write jobs call openStore. A user without a
	// store still gets fullauto, automode, keepgoing, message, running and
	// audit, and a store-using command fails with the fix (exit 2) instead
	// of silently opening an empty second store (2026-12-13: six plan jobs
	// written into a stray ~/.local/share/jarvis/jobs never ran).
	openStore := func() *agentjob.Store {
		s, err := agentjob.OpenExisting(agentjob.DataDir())
		if err != nil {
			die("%v", err)
		}
		return s
	}
	if cmd == "db" {
		// The db subcommands talk to PostgreSQL only. They are dispatched
		// before the file store is opened: a store that will not open must
		// not hide the command that looks after the database.
		os.Exit(dbCmd(args))
	}
	switch cmd {
	case "init":
		// The one command that creates the store: the first install.
		if _, err := agentjob.Open(agentjob.DataDir()); err != nil {
			die("%v", err)
		}
		fmt.Printf("job store ready at %s\n", agentjob.DataDir())
	case "fixnow":
		if err := cmdFixNow(openStore(), args); err != nil {
			failErr(err)
		}
	case "hold":
		if len(args) != 2 {
			die("hold <id> <reason>")
		}
		if err := openStore().Hold(args[0], args[1]); err != nil {
			failErr(err)
		}
		fmt.Printf("held %s\n", args[0])
	case "add":
		store := openStore()
		if err := cmdAdd(store, args, os.Stdin); err != nil {
			failErr(err)
		}
	case "list":
		store := openStore()
		if err := cmdList(store, args, os.Stdout); err != nil {
			failErr(err)
		}
	case "version":
		// The build version and the backend mode this binary will run
		// in: the two facts a script (or a support question) needs
		// before it can interpret any other output.
		fmt.Printf("jarvis-jobs %s\n", version)
		fmt.Printf("backend mode: %s\n", jobsBackend())
	case "plan-deliver":
		if err := cmdPlanDeliver(openStore(), args, os.Stdin); err != nil {
			failErr(err)
		}
	case "next":
		store := openStore()
		fs := flag.NewFlagSet("next", flag.ExitOnError)
		lane := fs.String("lane", "", "only jobs for this lane: local (local, igpu, superagent, photo) or cloud (sonnet, opus); empty = all")
		wait := fs.Bool("wait", false, "block until a job is offerable: drain the store first, then wait on the lane's dispatch doorbells (polling every 30s when the broker is down)")
		fs.Parse(args)
		if !validLane(*lane) {
			die("bad -lane %q (local or cloud)", *lane)
		}
		// Spooled writes from a database outage are applied before the
		// queue serves (card jobs-spool-cmd), so a round that finished
		// while Postgres was down lands in the database first.
		replaySpool(store)
		if *wait {
			// Card jobs-lanes-and-next-wait: the drain runs before the
			// first subscribe, so a doorbell published and lost while
			// this worker was busy can never strand its job.
			found, err := cmdNextWait(store, *lane, os.Stdout)
			if err != nil {
				failErr(err)
			}
			if !found {
				os.Exit(1)
			}
			return
		}
		j, err := nextRunnableLane(store, *lane)
		if err != nil {
			failErr(err)
		}
		if j == nil {
			os.Exit(1)
		}
		fmt.Printf("%s\t%s\n", j.ID, j.Title)
	case "photo-ready":
		store := openStore()
		jobs, err := store.PhotoReady()
		if err != nil {
			failErr(err)
		}
		ids := make([]string, 0, len(jobs))
		for _, j := range jobs {
			ids = append(ids, j.ID)
		}
		// The agent-run watcher reads this: one line, comma-separated ids,
		// empty line when the photo batch is empty.
		fmt.Println(strings.Join(ids, ","))
	case "driver":
		if err := cmdDriver(openStore(), os.Stdout, args); err != nil {
			die("%v", err)
		}
	case "show":
		store := openStore()
		fs := flag.NewFlagSet("show", flag.ContinueOnError)
		asJSON := fs.Bool("json", false, "print one JSON object — the stable machine contract (card jobs-show-list-json)")
		if err := fs.Parse(args); err != nil {
			failErr(err)
		}
		if fs.NArg() != 1 {
			die("show [-json] <id>")
		}
		j, err := store.Get(fs.Arg(0))
		if err != nil {
			if *asJSON && errors.Is(err, os.ErrNotExist) {
				// The contract for an unknown id: one line on
				// stderr, exit 1 (die would exit 2, which means
				// "usage", and a missing job is not one).
				fmt.Fprintf(os.Stderr, "jarvis-jobs: job %s: not found\n", fs.Arg(0))
				os.Exit(1)
			}
			failErr(err)
		}
		if *asJSON {
			if err := writeJobJSON(os.Stdout, store, j, false); err != nil {
				failErr(err)
			}
			break
		}
		tags := ""
		if len(j.Tags) > 0 {
			tags = fmt.Sprintf("\ntags: %s", strings.Join(j.Tags, ", "))
		}
		// The driver the loop should run this job on: the job's own spec
		// driver when it names a valid one (e.g. a sonnet-gated job), the
		// default "local" otherwise. The agent-run full-auto branch reads
		// this line (see `fullauto` above).
		// Print the job's own driver. Only a genuinely empty spec falls back
		// to local; an unrecognised value is shown as-is, because quietly
		// rewriting it to local is what hid the spec/driver divergences
		// (imp-20261214-adb1d2). Routing itself goes through
		// `jarvis-jobs driver <id>`, which refuses such a job.
		driver := j.Driver
		if driver == "" {
			driver = "local"
		}
		fmt.Printf("%s — %s\nstatus: %s\nclass: %s\ndriver: %s\neffort: %s%s\n\n%s\n", j.ID, j.Title, j.Status,
			agentjob.EffectiveClass(j.Class, j.Source), driver, queue.CanonicalEffort(j.ReasoningEffort, "coding"), tags, j.Instructions)
	case "pause":
		store := openStore()
		if len(args) != 1 {
			die("pause <id>")
		}
		if err := pauseJob(store, args[0]); err != nil {
			failErr(err)
		}
	case "stop":
		store := openStore()
		if len(args) != 1 {
			die("stop <id>")
		}
		if err := stopJob(store, args[0]); err != nil {
			failErr(err)
		}
	case "skip":
		store := openStore()
		if err := cmdSkip(store, args); err != nil {
			die("%v", err)
		}
	case "requeue":
		store := openStore()
		if err := cmdRequeue(store, args); err != nil {
			failErr(err)
		}
	case "mark-running":
		store := openStore()
		if err := cmdMarkRunning(store, args); err != nil {
			failErr(err)
		}
	case "drain-node":
		store := openStore()
		if err := cmdDrainNode(store, args); err != nil {
			die("%v", err)
		}
	case "ask":
		if err := cmdAsk(openStore(), args); err != nil {
			die("%v", err)
		}
	case "yield":
		store := openStore()
		if err := cmdYield(store, args); err != nil {
			failErr(err)
		}
	case "waiting":
		store := openStore()
		if err := cmdWaiting(store, os.Stdout); err != nil {
			failErr(err)
		}
	case "wake":
		store := openStore()
		if err := cmdWake(store, args); err != nil {
			failErr(err)
		}
	case "run":
		store := openStore()
		fs := flag.NewFlagSet("run", flag.ExitOnError)
		driver := fs.String("driver", "local", "local, igpu, sonnet, opus or superagent")
		round := fs.String("round", "", "round label")
		note := fs.String("note", "", "typed instructions for this round")
		effort := fs.String("effort", "",
			"reasoning effort for this round: off, low, medium, high, xhigh, max (default: job spec, else high)")
		auto := fs.Bool("auto", false,
			"NoBrakes: run under the auto-execution guard (take the running marker; exit 3 while another auto job holds it)")
		lane := fs.String("lane", "", "dispatch lane running this round: \"\" (agent-run) or cloud (agent-cloud); a lane has its own running marker and signal files")
		worker := fs.Int("worker", 0, "worker index (1..N) within a multi-worker lane; recorded in job state for the dashboard Stop button")
		driverSpec := fs.String("driver-spec", "",
			"the job's own spec driver, as resolved by `jarvis-jobs driver <id>`; recorded in state so a divergence from -driver is visible")
		driverReason := fs.String("driver-reason", "",
			"why -driver is what it is (one of the agentjob.Reason* set); required to be non-empty when it differs from -driver-spec")
		if len(args) < 1 {
			die("run <id> [flags]")
		}
		fs.Parse(args[1:])
		// Only overwrite the stored job effort when the flag is passed.
		if *effort != "" {
			j, err := store.Get(args[0])
			if err == nil {
				j.ReasoningEffort = queue.CanonicalEffort(*effort, "coding")
				store.Ingest(j.Spec)
			}
		}
		if *lane != "" && *lane != laneCloud && *lane != laneLocal {
			die("bad -lane %q (only cloud or local, or empty for agent-run)", *lane)
		}
		if *worker != 0 && *lane != laneCloud && *lane != laneLocal {
			die("bad -worker %d: only the cloud or local lane has multiple workers", *worker)
		}
		if *worker < 0 || *worker > 6 {
			die("bad -worker %d (1..6, or 0 for a single-worker lane)", *worker)
		}
		// Routing bookkeeping (imp-20261214-adb1d2): a round that runs on a
		// driver other than its spec must say why, from the closed set. The
		// check is on the values, not on the job — an old agent-run passing
		// neither flag is still fine, but a divergence with no reason is the
		// exact hole this job closes.
		if *driverSpec != "" && !agentjob.ValidDriver(*driverSpec) {
			die("bad -driver-spec %q (not a driver the queue dispatches on)", *driverSpec)
		}
		if *driverReason != "" && !agentjob.ValidReason(*driverReason) {
			die("bad -driver-reason %q (known: %s)", *driverReason,
				strings.Join(agentjob.AllReasons(), ", "))
		}
		if *driverSpec != "" && *driverSpec != *driver && *driverReason == "" {
			die("round runs on %q but the spec says %q: pass -driver-reason with one of {%s}",
				*driver, *driverSpec, strings.Join(agentjob.DivergenceReasons, ", "))
		}
		if *auto {
			if err := runAuto(store, args[0], *driver, *round, *note, *lane, *worker, *driverSpec, *driverReason); err != nil {
				if errors.Is(err, errAutoHeld) {
					fmt.Fprintf(os.Stderr, "jarvis-jobs: run -auto %s: %v\n", args[0], err)
					os.Exit(3)
				}
				failErr(err)
			}
			return
		}
		// No Tee: the raw round stream stays out of this process's stdout
		// (and so out of agent.log). The durable copies are the job's
		// transcript.txt and the live Redis stream, both written by the
		// runner; the ==> status lines below are still printed here.
		r := runnerFor(store, *lane, *worker, *driverSpec, *driverReason)
		release, held, herr := takeBrainHold(store, args[0], *lane)
		if herr != nil {
			failErr(herr)
		}
		if held != "" {
			fmt.Fprintf(os.Stderr, "jarvis-jobs: run %s: needs the brain, waiting for %s to finish (reserved; it stays ready)\n", args[0], held)
			os.Exit(3)
		}
		j, err := r.Run(context.Background(), args[0], *round, *driver, *note)
		release()
		fmt.Printf("\n==> job %s %s %s\n", j.ID, j.Status, j.PRURL)
		if err != nil {
			os.Exit(1)
		}
	case "tag":
		store := openStore()
		if len(args) != 2 {
			die("tag <id> <tag>")
		}
		if err := store.AddTag(args[0], args[1]); err != nil {
			failErr(err)
		}
		fmt.Printf("tagged %s: %s\n", args[0], args[1])
	case "finish":
		if err := cmdFinish(openStore(), args); err != nil {
			die("%v", err)
		}
	case "nightly":
		store := openStore()
		if err := cmdNightly(store); err != nil {
			failErr(err)
		}
	case "fullauto":
		if err := cmdFullAuto(os.Stdout, args); err != nil {
			failErr(err)
		}
	case "automode":
		if err := cmdAutoMode(os.Stdout, args); err != nil {
			failErr(err)
		}
	case "keepgoing":
		if err := cmdKeepGoing(os.Stdout, args); err != nil {
			failErr(err)
		}
	case "autopause":
		store := openStore()
		if err := cmdAutoPause(store, args, discordNotify); err != nil {
			failErr(err)
		}
	case "failnote":
		store := openStore()
		if err := cmdFailNote(store, args, discordNotify); err != nil {
			failErr(err)
		}
	case "running":
		if err := cmdRunning(os.Stdout, args); err != nil {
			failErr(err)
		}
	case "audit":
		if err := cmdAudit(args); err != nil {
			failErr(err)
		}
	case "enqueue":
		store := openStore()
		if len(args) != 1 {
			die("enqueue <id>")
		}
		if err := store.Enqueue(args[0]); err != nil {
			failErr(err)
		}
		fmt.Println(args[0])
	case "order":
		store := openStore()
		if err := cmdOrder(store, args); err != nil {
			failErr(err)
		}
	case "workers":
		store := openStore()
		if err := cmdWorkers(store, args); err != nil {
			failErr(err)
		}
	case "purge":
		store := openStore()
		if err := cmdPurge(store, args, os.Stdout); err != nil {
			var refused *purgeRefused
			if errors.As(err, &refused) {
				fmt.Fprintf(os.Stderr, "jarvis-jobs: %v\n", err)
				os.Exit(purgeRefusedCode)
			}
			failErr(err)
		}
	case "nodes":
		store := openStore()
		if err := cmdNodes(store, args, os.Stdout); err != nil {
			failErr(err)
		}
	case "message":
		if err := cmdMessage(args, os.Stdin); err != nil {
			failErr(err)
		}
	case "restart":
		store := openStore()
		if err := cmdRestart(store, args); err != nil {
			failErr(err)
		}
	case "mcp-token":
		if err := cmdMCPToken(args); err != nil {
			die("%v", err)
		}
	default:
		die("unknown command %q", cmd)
	}
}

// cmdMessage sends a message to the agent's inbox (the queue site does the
// same via POST /api/owner-message). Text is one or more arguments, or
// stdin when the argument is "-" or absent.
func cmdMessage(args []string, stdin io.Reader) error {
	var text string
	switch {
	case len(args) == 0:
		b, err := io.ReadAll(stdin)
		if err != nil {
			return err
		}
		text = string(b)
	case args[0] == "-":
		b, err := io.ReadAll(stdin)
		if err != nil {
			return err
		}
		text = string(b)
	default:
		text = strings.Join(args, " ")
	}
	name, err := inbox.Send(text)
	if err != nil {
		return err
	}
	fmt.Printf("queued %s (%d waiting)\n", name, inbox.Count())
	return nil
}

// cmdNightly runs the NoBrakes nightly gate once (NoBrakes 2/6); the
// agent-run loop calls it at the top of every iteration. When the Redis
// auto_mode flag is "on" and today's UTC nightly window has not been
// processed yet, it enqueues every parked nightly-tagged job (no manual
// trigger) and stamps the window so the batch runs once per day.
//
// It never kills the loop: with Redis disabled ($JARVIS_REDIS=off) there
// is nothing to read and it exits 0 quietly; with Redis unreachable (or
// the gate failing mid-run) it logs a warning and exits 0 too — the
// feature fails safe to off. Only a store it cannot open is a hard error.
func cmdNightly(store *agentjob.Store) error {
	addr := agentjob.StreamAddr()
	if addr == "off" || addr == "none" {
		return nil // no Redis configured: nothing to read, off
	}
	flags, err := nobrakes.New(addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "jarvis-jobs: nobrakes nightly: redis %s unreachable (%v) — treating auto_mode as off\n", addr, err)
		return nil
	}
	defer flags.Close()
	// NoBrakes 4/6: the kanban board is the canonical source of the nightly
	// designation for jobs linked to a task. If the board cannot be read we
	// pass nil and the gate falls back to the job-level nightly tag.
	board, err := kanban.Open(agentjob.DataDir())
	if err != nil {
		fmt.Fprintf(os.Stderr, "jarvis-jobs: nobrakes nightly: kanban store: %v — falling back to job tags\n", err)
		board = nil
	}
	// NoBrakes 5/6: every auto-enqueued job lands in the durable audit log.
	// The log is a record, not the gate: if it cannot be opened the pass
	// runs without it (the enqueue line below is still in the loop log).
	var audit nobrakes.AuditRecorder
	auditLog, err := nobrakes.NewAuditLog(nobrakes.DefaultAuditPath(agentjob.DataDir()))
	if err != nil {
		fmt.Fprintf(os.Stderr, "jarvis-jobs: nobrakes nightly: audit log: %v — pass runs unaudited\n", err)
	} else {
		audit = auditLog
		defer auditLog.Close()
	}
	enqueued, _, err := nobrakes.AutoEnqueue(context.Background(), flags, store, board, time.Now(), audit)
	if err != nil {
		if len(enqueued) > 0 {
			// The gate acted (jobs enqueued, window stamped): the error is
			// about the record, not the switch.
			fmt.Fprintf(os.Stderr, "jarvis-jobs: nobrakes nightly: %v\n", err)
		} else {
			fmt.Fprintf(os.Stderr, "jarvis-jobs: nobrakes nightly: %v — treating auto_mode as off\n", err)
		}
		return nil
	}
	if len(enqueued) > 0 {
		fmt.Printf("jarvis-jobs: nobrakes nightly: auto-enqueued %d nightly job(s): %s\n",
			len(enqueued), strings.Join(enqueued, " "))
	}
	// Steady state (off, or window already stamped) prints nothing: the
	// loop log is for action and failure, not for every iteration.
	return nil
}

// cmdFlag is the shared get/set handler for the NoBrakes flag switches
// (fullauto, automode, keepgoing): `jarvis-jobs <switch>` prints "on" or
// "off"; `jarvis-jobs <switch> on|off` sets the flag and prints the stored
// state. name is the human name of the switch for the messages.
//
// A get never fails the caller: with Redis disabled ($JARVIS_REDIS=off) it
// prints "off" (NoBrakes is deliberately off on this box); when the store is
// unreachable or holds a corrupt value it prints unreadable (and a warning on
// stderr) and returns nil. unreadable is what that last case prints: "off"
// for the switches whose conservative answer is off (automode, keepgoing),
// "unknown" for fullauto, whose conservative answer is keep running —
// agent-run treats anything but an explicit "off" as full auto, because
// falling back to the supervised Discord question parked the local queue for
// 6+ hours on 2026-12-16 (specs/agent-run.md). A set that cannot reach Redis
// returns an error instead: an operator must never believe a switch they
// flipped is on.
func cmdFlag(w io.Writer, args []string, name, unreadable string,
	get func(ctx context.Context, st *nobrakes.Store) (string, error),
	set func(ctx context.Context, st *nobrakes.Store, on bool) error) error {
	setFlag := false
	switch len(args) {
	case 0:
		// get
	case 1:
		switch strings.ToLower(args[0]) {
		case "on", "off":
			setFlag = true
		default:
			return fmt.Errorf("bad value %q (want on or off)", args[0])
		}
	default:
		return fmt.Errorf("usage: jarvis-jobs %s [on|off]", name)
	}
	addr := agentjob.StreamAddr()
	if addr == "off" || addr == "none" {
		if !setFlag {
			fmt.Fprintln(w, "off")
			return nil
		}
		return fmt.Errorf("NoBrakes is disabled here (JARVIS_REDIS is off), so there is no %s flag to set", name)
	}
	st, err := nobrakes.New(addr)
	if err != nil {
		if !setFlag {
			fmt.Fprintf(os.Stderr, "jarvis-jobs: nobrakes %s: redis %s unreachable (%v) — answer %s\n", name, addr, err, unreadable)
			fmt.Fprintln(w, unreadable)
			return nil
		}
		return fmt.Errorf("nobrakes %s: redis %s unreachable: %w", name, addr, err)
	}
	defer st.Close()
	ctx := context.Background()
	if setFlag {
		if err := set(ctx, st, strings.ToLower(args[0]) == "on"); err != nil {
			return fmt.Errorf("set %s: %w", name, err)
		}
	}
	v, err := get(ctx, st)
	if err != nil {
		fmt.Fprintf(os.Stderr, "jarvis-jobs: nobrakes %s: read: %v — answer %s\n", name, err, unreadable)
		fmt.Fprintln(w, unreadable)
		return nil
	}
	fmt.Fprintln(w, v)
	return nil
}

// cmdFullAuto reads or sets the NoBrakes full-auto flag
// (nobrakes:full_auto): `jarvis-jobs fullauto [on|off]`. An unreadable store
// answers "unknown", not "off": agent-run reads that as keep running, so a
// dead Redis never drops the lane into the supervised question.
func cmdFullAuto(w io.Writer, args []string) error {
	return cmdFlag(w, args, "full auto", "unknown",
		func(ctx context.Context, st *nobrakes.Store) (string, error) { return st.GetFullAutoStrict(ctx) },
		func(ctx context.Context, st *nobrakes.Store, on bool) error { return st.SetFullAuto(ctx, on) })
}

// cmdAutoMode reads or sets the NoBrakes auto_mode flag
// (nobrakes:auto_mode): `jarvis-jobs automode [on|off]`. The nightly gate
// (`jarvis-jobs nightly`) is the only reader of this flag in the loop.
func cmdAutoMode(w io.Writer, args []string) error {
	return cmdFlag(w, args, "auto mode", "off",
		func(ctx context.Context, st *nobrakes.Store) (string, error) { return st.GetAutoMode(ctx) },
		func(ctx context.Context, st *nobrakes.Store, on bool) error { return st.SetAutoMode(ctx, on) })
}

// cmdKeepGoing reads or sets the NoBrakes keep-going flag
// (nobrakes:keep_going): `jarvis-jobs keepgoing [on|off]`. When on, a
// failed auto job notifies the owner without pausing autonomous execution.
func cmdKeepGoing(w io.Writer, args []string) error {
	return cmdFlag(w, args, "keep going", "off",
		func(ctx context.Context, st *nobrakes.Store) (string, error) { return st.GetKeepGoing(ctx) },
		func(ctx context.Context, st *nobrakes.Store, on bool) error { return st.SetKeepGoing(ctx, on) })
}

// errAutoHeld marks the "another auto job is running" outcome of
// run -auto. The caller maps it to exit 3 — distinct from die()'s 2 and
// from a failed job's exit 1 — so the agent-run loop can tell a busy
// marker (idle-poll and retry) apart from a run failure.
var errAutoHeld = errors.New("another auto job is running")

// runAuto runs a job under the NoBrakes auto-execution guard (6/6): it
// takes the nobrakes:running marker — at most one auto job at a time —
// and releases it when the round ends, whatever the outcome. A marker
// held by a job that is no longer running is stale and is taken over
// (crash, reboot, a round that never released); a marker held by a live
// job is not. The round itself runs exactly like a manual `run`.
//
// Without a reachable Redis there is no marker to take, so -auto
// refuses to run: an unguarded auto run is exactly what the guard
// exists to prevent.
func runAuto(store *agentjob.Store, id, driver, round, note, lane string, worker int, spec, reason string) error {
	addr := agentjob.StreamAddr()
	if addr == "off" || addr == "none" {
		return fmt.Errorf("NoBrakes is disabled here (JARVIS_REDIS is off), so there is no auto-run marker — run the job manually")
	}
	flags, err := nobrakes.New(addr)
	if err != nil {
		return fmt.Errorf("nobrakes: redis %s unreachable: %w", addr, err)
	}
	defer flags.Close()
	ctx := context.Background()
	// A holder whose job is gone from the store or no longer "running"
	// left a stale marker: take it over rather than idle-polling forever.
	alive := func(holder string) bool {
		j, err := store.Get(holder)
		return err == nil && j.Status == agentjob.Running
	}
	key := nobrakes.LaneRunningKey(lane)
	if worker > 0 {
		key = fmt.Sprintf("%s:%d", key, worker)
	}
	holder, ok, err := flags.AcquireRunningKey(ctx, key, id, alive)
	if err != nil {
		return fmt.Errorf("acquire %s: %w", key, err)
	}
	if !ok {
		return fmt.Errorf("%w: %s", errAutoHeld, holder)
	}
	defer func() {
		if err := flags.ReleaseRunningKey(ctx, key, id); err != nil {
			fmt.Fprintf(os.Stderr, "jarvis-jobs: release %s: %v (a stale marker is taken over by the next auto round)\n", key, err)
		}
	}()
	release, held, err := takeBrainHold(store, id, lane)
	if err != nil {
		return err
	}
	if held != "" {
		return fmt.Errorf("%w: needs the brain, waiting for %s (reserved)", errAutoHeld, held)
	}
	defer release()
	// No Tee here either (same reason as `run` above): the raw round
	// stream does not go to stdout/agent.log.
	r := runnerFor(store, lane, worker, spec, reason)
	j, err := r.Run(ctx, id, round, driver, note)
	fmt.Printf("\n==> job %s %s %s\n", j.ID, j.Status, j.PRURL)
	return err
}

// failureReason pulls the human reason out of a finished job: the stored
// error, or a fallback when the store has none.
func failureReason(j agentjob.Job) string {
	reason := strings.TrimSpace(j.Error)
	if reason == "" {
		reason = "the round exited non-zero"
	}
	return reason
}

// autoFailureMessage is the shared first half of the owner-facing
// notification for a failed auto job: which job, and why.
func autoFailureMessage(j agentjob.Job) string {
	return fmt.Sprintf("NoBrakes: auto job %q (%s) failed: %s", j.Title, j.ID, failureReason(j))
}

// cmdAutoPause is the NoBrakes failure path for an auto-executed job.
// It pauses only auto_mode (the nightly batch) and deliberately leaves
// full_auto unchanged, so full auto keeps running after a failure. The
// owner is told on Discord which job failed and why. The pause write is
// best-effort; the notification still goes out when Redis is unavailable.
// Keep-going callers use cmdFailNote instead, which leaves both switches
// untouched. Re-enabling auto_mode is a deliberate operator act.
func cmdAutoPause(store *agentjob.Store, args []string, notify func(string) error) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: jarvis-jobs autopause <id>")
	}
	j, err := store.Get(args[0])
	if err != nil {
		return err
	}
	reason := failureReason(j)
	if addr := agentjob.StreamAddr(); addr == "off" || addr == "none" {
		fmt.Fprintln(os.Stderr, "jarvis-jobs: autopause: NoBrakes disabled (JARVIS_REDIS off) — nothing to pause")
	} else if flags, err := nobrakes.New(addr); err != nil {
		fmt.Fprintf(os.Stderr, "jarvis-jobs: autopause: redis %s unreachable (%v) — full_auto left as-is\n", addr, err)
	} else {
		defer flags.Close()
		if err := flags.SetAutoMode(context.Background(), false); err != nil {
			fmt.Fprintf(os.Stderr, "jarvis-jobs: autopause: auto_mode pause: %v — full_auto left as-is\n", err)
		}
	}
	msg := autoFailureMessage(j) +
		" full_auto was left unchanged; auto_mode pause was requested."
	if err := notify(msg); err != nil {
		return fmt.Errorf("discord notify: %w", err)
	}
	fmt.Printf("auto failure handled: %s (%s): %s — full_auto unchanged\n", j.ID, j.Title, reason)
	return nil
}

// cmdFailNote is the no-pause failure path for full auto (and for
// keep-going): an auto-executed job failed, so autonomous execution
// continues — the owner is still told on Discord which job failed and why.
// It never touches a flag. The failed job stays "failed" in the store (it is
// not re-picked); the loop moves on to the next ready job. The notification
// goes out even with a dead Redis — the owner must hear about the failure.
func cmdFailNote(store *agentjob.Store, args []string, notify func(string) error) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: jarvis-jobs failnote <id>")
	}
	j, err := store.Get(args[0])
	if err != nil {
		return err
	}
	msg := autoFailureMessage(j) +
		"; no mode flags were changed."
	if err := notify(msg); err != nil {
		return fmt.Errorf("discord notify: %w", err)
	}
	fmt.Printf("keep going: %s (%s) failed: %s — not pausing\n", j.ID, j.Title, failureReason(j))
	return nil
}

// discordNotify DMs the owner through the jarvis-discord helper — the
// same transport the agent-run loop's notify() uses.
func discordNotify(msg string) error {
	cmd := exec.Command("jarvis-discord", "notify", msg)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// cmdRunning shows or clears the NoBrakes auto-run marker (6/6).
// `jarvis-jobs running` prints the id of the auto job that holds
// nobrakes:running, or "(none)". `jarvis-jobs running clear` removes it —
// the operator's manual override for a marker left behind by a crash
// (a stale marker is also taken over automatically once the holder's
// job is no longer running).
func cmdRunning(w io.Writer, args []string) error {
	if len(args) > 1 || (len(args) == 1 && args[0] != "clear") {
		return fmt.Errorf("usage: jarvis-jobs running [clear]")
	}
	addr := agentjob.StreamAddr()
	if addr == "off" || addr == "none" {
		fmt.Fprintln(w, "(none) — NoBrakes disabled (JARVIS_REDIS off)")
		return nil
	}
	flags, err := nobrakes.New(addr)
	if err != nil {
		return fmt.Errorf("nobrakes: redis %s unreachable: %w", addr, err)
	}
	defer flags.Close()
	ctx := context.Background()
	if len(args) == 1 {
		if err := flags.ClearRunning(ctx); err != nil {
			return err
		}
		fmt.Fprintln(w, "cleared")
		return nil
	}
	holder, err := flags.RunningHolder(ctx)
	if err != nil {
		return err
	}
	if holder == "" {
		fmt.Fprintln(w, "(none)")
		return nil
	}
	fmt.Fprintln(w, holder)
	return nil
}

// cmdAudit shows the NoBrakes audit log (5/6): every job the nightly gate
// auto-enqueued — timestamp, nightly window, job id/title, trigger — most
// recent last. `audit [n]` shows the last n entries (default: all);
// -json prints the raw JSON lines for scripting.
func cmdAudit(args []string) error {
	fs := flag.NewFlagSet("audit", flag.ExitOnError)
	jsonOut := fs.Bool("json", false, "print the raw JSON lines")
	fs.Parse(args)
	args = fs.Args()
	n := 0
	if len(args) == 1 {
		if _, err := fmt.Sscanf(args[0], "%d", &n); err != nil {
			die("audit [n]")
		}
	}
	entries, err := nobrakes.RecentAudit(nobrakes.DefaultAuditPath(agentjob.DataDir()), n)
	if err != nil {
		return err
	}
	if *jsonOut {
		enc := json.NewEncoder(os.Stdout)
		for _, e := range entries {
			if err := enc.Encode(e); err != nil {
				return err
			}
		}
		return nil
	}
	for _, e := range entries {
		fmt.Printf("%s  %s  %s  (window %s, %s)\n", e.Timestamp, e.JobID, e.Title, e.Window, e.Trigger)
	}
	return nil
}

// cmdRestart restarts the agent-run service through the agent-run-restart
// helper (scripts/agent-run-restart, installed to /usr/local/bin by
// install_agent_run.sh). The helper defers the restart until the current
// round ends unless --now is passed, and starts the service when it is
// down, so this works from any shell even while no round process is alive.
// cmdRestart restarts the agent-run service (card ELR-114: with a job
// id, a claimed or running loop job first goes to loopd's cancel
// endpoint with {"then":"restart"} — the loop re-queues it ready — and
// the old service-level restart remains for the flags and every other
// job).
func cmdRestart(store *agentjob.Store, args []string) error {
	if len(args) == 1 && !strings.HasPrefix(args[0], "-") {
		if done, err := loopSignal(store, args[0], "restart"); done {
			fmt.Printf("restarted: %s — re-queued ready\n", args[0])
			return nil
		} else if err != nil {
			return err
		}
	}
	const helper = "/usr/local/bin/agent-run-restart"
	if _, err := os.Stat(helper); err != nil {
		return fmt.Errorf("helper not installed at %s — run scripts/install_agent_run.sh", helper)
	}
	cmd := exec.Command(helper, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// cmdOrder shows or sets the runtime band priority order (highest first).
// `jarvis-jobs order` prints the current order; `jarvis-jobs order
// build,fix,background` sets it. The dashboard's queue settings do the same
// through POST /api/queue/band-order; both persist to the job store.
func cmdOrder(store *agentjob.Store, args []string) error {
	switch len(args) {
	case 0:
		order, err := store.BandOrder()
		if err != nil {
			return err
		}
		fmt.Printf("band order: %s\n", strings.Join(order, " -> "))
		return nil
	case 1:
		order := strings.Split(args[0], ",")
		for i := range order {
			order[i] = strings.TrimSpace(order[i])
		}
		if err := store.SetBandOrder(order); err != nil {
			return err
		}
		fmt.Printf("band order set: %s\n", strings.Join(order, " -> "))
		return nil
	default:
		return fmt.Errorf("usage: jarvis-jobs order [fix,build,background]")
	}
}

// cmdWorkers gets or sets the cloud-lane worker count.
// Usage:
//
//	jarvis-jobs workers                    # show current count
//	jarvis-jobs workers 4                  # set to 4 (1..6)
//	jarvis-jobs workers --lane cloud [N]  # same, explicit lane
func cmdWorkers(store *agentjob.Store, args []string) error {
	// Parse optional --lane flag (for future multi-lane support; cloud is
	// the only multi-worker lane today).
	lane := ""
	var nStr string
	for i := 0; i < len(args); i++ {
		if args[i] == "--lane" && i+1 < len(args) {
			lane = args[i+1]
			i++
			continue
		}
		if nStr == "" {
			nStr = args[i]
		}
	}
	if lane != "" && lane != laneCloud && lane != laneLocal {
		return fmt.Errorf("workers: lane must be local or cloud (got %q)", lane)
	}

	// The local lane's cap is the engine's build slots (card lw-4).
	maxSlots := 0
	if lane == "" || lane == laneLocal {
		if p := brainSlotPool(); p.OK {
			maxSlots = p.Total
		}
	}

	// No argument: show current count.
	if nStr == "" {
		if lane == laneLocal {
			n, err := store.LocalWorkers(maxSlots)
			if err != nil {
				return err
			}
			rounds, _ := store.LocalRounds()
			fmt.Printf("local_workers: %d (cap %d, build slots %d, %d local round(s) running)\n", n, maxSlots, maxSlots, len(rounds))
			return nil
		}
		n, err := store.CloudWorkers()
		if err != nil {
			return err
		}
		fmt.Printf("cloud_workers: %d\n", n)
		return nil
	}

	// Argument: set the count.
	n, err := strconv.Atoi(nStr)
	if err != nil {
		return fmt.Errorf("workers: invalid count %q", nStr)
	}
	if lane == laneLocal {
		if err := store.SetLocalWorkers(n, maxSlots); err != nil {
			return err
		}
		fmt.Printf("local_workers set: %d (lowers never stop a running round)\n", n)
		return nil
	}
	if err := store.SetCloudWorkers(n); err != nil {
		return err
	}
	fmt.Printf("cloud_workers set: %d\n", n)
	return nil
}

// brainSlotPool is the brain-slot pool as resourced sees it right now
// (card lw-4): the count of engine build slots and how many a round
// holds. OK is false when resourced has no pool — then the cap is the
// hard max and no lease is taken.
func brainSlotPool() brainlease.PoolState {
	c := &brainlease.Client{}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return c.Pool(ctx)
}

// cmdFinish settles a round that ran OUTSIDE Runner.Run — the resume path
// after a reboot, where no runner process is left to record the outcome.
//
//	jarvis-jobs finish <id> <exit-code>     # 0 = done, non-zero = failed
//
// A round that is still live holds the job's round lock, and finishing it
// from inside is refused. Finish would settle the job early, fire the error
// queue on a round that has not ended, and release the job's worktree out
// from under the live round — every command the round runs afterwards lands
// in a deleted directory. The runner settles a live round itself when the
// round ends, so the refusal costs the caller nothing.
//
// 2026-12-15, job plan-jobs-db-plan-part1-1797287312-t61: the round found
// its dependencies unmerged, its `yield` failed (no --wait-on), and it ran
// `jarvis-jobs finish <id> 1` on itself. The job went failed, the error
// queue spawned a fix job for it, and the worktree was deleted while the
// round was still in it.
func cmdFinish(store *agentjob.Store, args []string) error {
	if len(args) != 2 {
		return fmt.Errorf("usage: finish <id> <exit-code>")
	}
	var code int
	fmt.Sscan(args[1], &code)
	if store.RoundLocked(args[0]) {
		return fmt.Errorf("finish %s: a round is live on this job — the runner settles it when the round ends, so do not finish your own job from inside it", args[0])
	}
	j, _ := runner(store).Finish(args[0], code, "")
	fmt.Printf("==> job %s %s %s\n", j.ID, j.Status, j.PRURL)
	return nil
}

func runner(store *agentjob.Store) *agentjob.Runner { return runnerFor(store, "", 0, "", "") }

// runnerFor is runner for one dispatch lane: the cloud lane polls its own
// signal files under $JARVIS_CONF/lanes/<lane>/, so a !restart, a pause
// or a Stop meant for the agent-run round never kills a cloud round
// running next to it (laneSignalDir). worker is the worker index (1..N)
// within a multi-worker lane; 0 for single-worker lanes.
func runnerFor(store *agentjob.Store, lane string, worker int, spec, reason string) *agentjob.Runner {
	h, err := queue.NewHistory()
	if err != nil {
		die("history: %v", err)
	}
	// Runs ledger (pgq-11): dual/db modes mirror every round's lifecycle
	// into job_runs; files mode keeps the sink nil (jsonl only).
	if sink := agentjob.RunSinkFor(store); sink != nil {
		h.SetRunSink(sink)
	}
	r := &agentjob.Runner{Store: store, History: h, Lane: lane, Worker: worker,
		DriverSpec: spec, DriverReason: reason, Leases: &brainlease.Client{}}
	// Error queue (eq-3): a failed round files a report and waits for its
	// fix; a finished error-fix job wakes its waiters.
	errqReporter := errq.NewReporter(store).JobEnded
	// Agent lifecycle events (plg-8): publish agent.<job>.<state> on round end.
	r.OnEnd = withAgentEventPublisher(errqReporter, r)
	// Per-job worktrees (shared mainline J5, docs/shared-mainline-workers.md):
	// rounds run in /var/lib/jarvis/trees/<slug>/<job-id> instead of the live
	// checkout. JARVIS_NO_TREES=1 in an agent-run drop-in is the kill switch.
	r.TreeSlug = agentjob.DefaultTreeSlug
	if conf := laneSignalDir(lane, worker); conf != "" {
		_ = os.MkdirAll(conf, 0o755)
		r.SignalFile = conf + "/pause-signal"
		// !restart DM (jarvis-chat) writes this; the signal watcher kills
		// the round and re-queues the job for a fresh run.
		r.RestartSignalFile = conf + "/restart-signal"
		// Stop button (dashboard) or `jarvis-jobs stop` writes this; the
		// signal watcher kills the round and parks the job so the loop
		// skips to the next work.
		r.StopSignalFile = conf + "/stop-signal"
	}
	// Sample GPU power for the whole round; the total lands in the job
	// state and history as kWh + $ at the configured JARVIS_POWER_RATE.
	r.Power = func(jobDir string) func() float64 {
		s := power.NewSampler(jobDir)
		s.Start()
		return s.Stop
	}
	// jobs.transcript_ref via jobdb (runner-transcript-ref): nil unless the
	// pg backend is on; the sidecar write/compress failures are logged in
	// internal/runner and never fail a round (transcript.go).
	r.SetTranscriptRef = transcriptRefSetter()
	return r
}

// withAgentEventPublisher wraps an OnEnd handler to also publish agent.<job>.<state>
// events (plg-8). The event is published with broker confirmation (5s timeout);
// on any error, it logs one line and carries on — a round never fails because of
// an event.
func withAgentEventPublisher(onEnd func(agentjob.Job, string), r *agentjob.Runner) func(agentjob.Job, string) {
	return func(j agentjob.Job, out string) {
		// Publish the event (best-effort, never fails the job).
		publishAgentEvent(j, r)
		// Call the original handler (error queue reporter).
		if onEnd != nil {
			onEnd(j, out)
		}
	}
}

// publishAgentEvent publishes an agent.<job>.<state> event for a finished job.
// The subject is the job id with '.' replaced by '_' (routing-key segment).
// JobID and Data carry the real id, plus driver, model, epic, branch and worktree.
func publishAgentEvent(j agentjob.Job, r *agentjob.Runner) {
	// Determine the state from the job status.
	state := "done"
	if j.Status == agentjob.Failed {
		state = "failed"
	}
	// Subject is the job id with dots replaced by underscores (routing-key segment).
	subject := strings.ReplaceAll(j.ID, ".", "_")
	// Build the event data with driver, model, epic, branch and worktree.
	data := map[string]any{
		"job_id": j.ID,
		"driver": j.Spec.Driver,
		"model":  j.State.Model,
		"epic":   j.Spec.Epic,
		"branch": j.Spec.Branch,
	}
	// Add the worktree path if trees are enabled.
	if r.TreeSlug != "" && os.Getenv("JARVIS_NO_TREES") == "" {
		worktreePath := filepath.Join("/var/lib/jarvis/trees", r.TreeSlug, j.ID)
		if fi, err := os.Stat(worktreePath); err == nil && fi.IsDir() {
			data["worktree"] = worktreePath
		}
	}
	// Build the event with the real job id (for JobID), then override Subject
	// with the sanitized version (dots -> underscores) for the routing key.
	event := queue.AgentEvent(j.ID, state, data)
	event.Subject = subject
	// Conn.PublishEventConfirmed does not stamp a source (only
	// EventPublisher.Publish does); name the emitter explicitly.
	event.Source = "jarvis-jobs"
	conn, err := queue.NewConn()
	if err != nil {
		fmt.Fprintf(os.Stderr, "jarvis-jobs: event publish: connect: %v (job %s, state %s)\n", err, j.ID, state)
		return
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := conn.PublishEventConfirmed(ctx, event); err != nil {
		fmt.Fprintf(os.Stderr, "jarvis-jobs: event publish: %v (job %s, state %s)\n", err, j.ID, state)
	}
}

// confDir returns JARVIS_CONF, defaulting to ~/.config/jarvis — the same
// directory jarvis-chat and the dashboard use for signal files. The runner
// only polled signal files when JARVIS_CONF was set, which it is not in
// production, so !pause / !restart / stop were silently dead before.
func confDir() string {
	if d := os.Getenv("JARVIS_CONF"); d != "" {
		return d
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "jarvis")
}

// nextRunnable returns the next ready job whose driver can actually run
// right now: the engine the driver runs on must answer /health, otherwise
// the job is skipped (left ready) and the next one is tried. This is what
// lets the worker idle-poll through a brain-swap photo window
// (docs/brain-swap.md) instead of burning local rounds on a brain that is
// deliberately off, and what stops it from doing the same while the
// watchdog is restarting a crashed brain. While the game-hold marker
// (cmd/resourced/stream.go) exists, driver-local jobs are skipped too:
// a game wants the 4090 (brain-out pending, brain out, or brain coming
// back) and a new local round would race the swap — the engine-down
// skip covers the game itself, the marker covers the gap around it. The
// same skip applies while the loop runtime holds — loopd's marker plus
// its loop.lock mean it has unfinished tasks, and a new local round
// would start on slot 0 under the event loop (cards ELR-116/ELR-117).
func nextRunnable(store *agentjob.Store) (*agentjob.Job, error) {
	return nextRunnableLane(store, "")
}

// nextRunnableLane is nextRunnable for one dispatch lane (docs/agent-lanes.md).
// lane "" takes every job, as one agent-run always did. "local" takes
// only jobs whose effective driver is not a cloud driver, and holds
// driver-local jobs while the brain-hold marker names a running cloud
// job (a needs-brain bench or gate has the 4090 to itself). "cloud"
// takes only sonnet/opus jobs, and holds a needs-brain one while a local
// round is running — it stays ready and runs once the brain is free.
//
// The local lane also gates on parallelism (card lw-4): a job is only
// handed out when fewer than local_workers local rounds are running AND
// resourced has a build slot free for it. The count and the free slot are
// checked once per poll (fail-open when resourced has no pool); the lease
// itself is taken by the runner when the round starts, not here.
func nextRunnableLane(store *agentjob.Store, lane string) (*agentjob.Job, error) {
	exclude := map[string]bool{}
	// driverUp is memoized per driver for this one poll: the engine state
	// cannot change mid-call, and the back-off loop below calls it once per
	// candidate job. Without the cache a hung engine would cost attempts×timeout
	// per job instead of per driver.
	driverUpCache := map[string]bool{}
	driverUpMemo := func(d string) bool {
		if v, ok := driverUpCache[d]; ok {
			return v
		}
		v := driverUp(d)
		driverUpCache[d] = v
		return v
	}
	// Back-off clears (plan pq-2): a resource that is available again
	// releases the jobs waiting on it (not_before cleared) instead of
	// making them run out their timer, up to 30m. Engine-down reasons
	// carry the driver, so only that engine's jobs are cleared.
	if lane != laneCloud {
		var reasons []string
		if driverUpMemo("local") {
			reasons = append(reasons, agentjob.BackoffEngineDown+":local")
		}
		if driverUpMemo("igpu") {
			reasons = append(reasons, agentjob.BackoffEngineDown+":igpu")
		}
		if !gameHoldActive() {
			reasons = append(reasons, agentjob.BackoffGameHold)
		}
		if !agentjob.RuntimeHold(store.Dir()) {
			reasons = append(reasons, agentjob.BackoffRuntimeHold)
		}
		if n, err := store.ClearBackoffs(reasons...); err == nil && n > 0 {
			fmt.Fprintf(os.Stderr, "jarvis-jobs: resource back — cleared %d backed-off job(s)\n", n)
		}
	}
	// Local-lane caps (card lw-4), checked once per poll: recover any lease
	// a crashed round left out, then ask whether another round may start.
	// (Photo-tagged jobs run as code in the swap window — they take no build
	// slot and are not a "local round" for the cap, so the cap does not
	// gate them.)
	capChecked := false
	for {
		j, err := store.NextExcluding(exclude)
		if err != nil || j == nil {
			return j, err
		}
		// Photo jobs run as code (the jarvis-photo executor), not on a model
		// engine — they need the art service, not a brain or iGPU /health.
		// The swap window that pulled them guarantees the 4090 is free, and
		// the executor stands the art service up itself, so the engine gate
		// would only block them (it used to gate on the iGPU helper, which
		// photo work no longer touches).
		if j.HasTag(agentjob.TagPhoto) {
			if lane == laneCloud {
				exclude[j.ID] = true
				continue
			}
			return j, nil
		}
		// Think jobs are idle filler (docs/idle-work.md). While any job is
		// stalled in waiting past its wake deadline — real work the machine
		// should be doing — hold them: idle and surface the stall instead of
		// thinking through it (chat-1795918219-4739: "you had ELR work, but
		// you chose to think instead"). The switchboard's timeout pass
		// unstalls the job (Store.Wake → ready, and its class outranks
		// think); this gate covers the gap before it fires, and the case
		// where the switchboard is down.
		if j.HasTag(agentjob.TagThink) {
			if stalled, err := store.StalledWaiting(time.Now().UTC()); err == nil && len(stalled) > 0 {
				ids := make([]string, 0, len(stalled))
				for _, w := range stalled {
					ids = append(ids, w.ID)
				}
				fmt.Fprintf(os.Stderr, "jarvis-jobs: holding think job %s — work stalled in waiting past wake deadline: %s\n", j.ID, strings.Join(ids, ", "))
				exclude[j.ID] = true
				continue
			}
		}
		d := effectiveDriver(j)
		if fixNowOnIGPU(store, j, driverUpMemo) {
			d = agentjob.DriverIGPU
		}
		if lane != "" && laneOf(d) != lane {
			exclude[j.ID] = true
			continue
		}
		if lane == laneLocal && d == "local" {
			if holder := brainHolder(store); holder != "" {
				fmt.Fprintf(os.Stderr, "jarvis-jobs: skipping %s — %s needs the brain to itself (it stays ready)\n", j.ID, holder)
				exclude[j.ID] = true
				continue
			}
			// Build-slot cap (card lw-4): only when the candidate is an
			// actual brain round (driver local, not photo code — photos
			// already returned above). The check runs once per poll.
			if !capChecked {
				capChecked = true
				recoverStaleLeases(store)
				if ok, msg := localLaneFree(store); !ok {
					fmt.Fprintf(os.Stderr, "jarvis-jobs: %s\n", msg)
					return nil, nil
				}
			}
		}
		if lane == laneCloud && j.HasTag(agentjob.TagNeedsBrain) {
			if busy := otherBrainUse(store, j.ID); busy != "" {
				fmt.Fprintf(os.Stderr, "jarvis-jobs: skipping %s — needs the brain, %s holds it (it stays ready)\n", j.ID, busy)
				exclude[j.ID] = true
				continue
			}
		}
		if d == "local" && gameHoldActive() {
			fmt.Fprintf(os.Stderr, "jarvis-jobs: skipping %s — a game holds the 4090 (it stays ready)\n", j.ID)
			backoff(store, j.ID, agentjob.BackoffGameHold)
			exclude[j.ID] = true
			continue
		}
		// A benchmark is waiting for, or holding, the 4090
		// (specs/jarvis-benchrun.md): a new brain round would keep
		// `jarvis-swap out --wait` from ever finding the queue quiet. The
		// planner (specs/planner.md) holds rounds the same way.
		if d == "local" && (benchHoldActive() || planningHoldActive()) {
			fmt.Fprintf(os.Stderr, "jarvis-jobs: skipping %s — a benchmark or the planner wants the 4090 (it stays ready)\n", j.ID)
			exclude[j.ID] = true
			continue
		}
		// While the loop runtime has unfinished tasks — its marker present
		// and its loop.lock still held (card ELR-116) — a new local round
		// would start on slot 0 under the event loop. Skip driver-local
		// jobs the way the game hold does; the other drivers never touch
		// slot 0, so they are unaffected.
		if d == "local" && agentjob.RuntimeHold(store.Dir()) {
			fmt.Fprintf(os.Stderr, "jarvis-jobs: skipping %s — the loop runtime has unfinished tasks (it stays ready)\n", j.ID)
			backoff(store, j.ID, agentjob.BackoffRuntimeHold)
			exclude[j.ID] = true
			continue
		}
		if driverUpMemo(d) {
			return j, nil
		}
		fmt.Fprintf(os.Stderr, "jarvis-jobs: skipping %s — driver %s engine is down (it stays ready)\n", j.ID, d)
		backoff(store, j.ID, agentjob.BackoffEngineDown+":"+d)
		exclude[j.ID] = true
	}
}

// recoverStaleLeases releases the build-slot leases of rounds whose owner
// process died (card lw-4): the same dead-owner rule a claim follows. A
// crashed round must not keep a build slot for the rest of the boot.
func recoverStaleLeases(store *agentjob.Store) {
	stale, err := store.StaleLeases()
	if err != nil || len(stale) == 0 {
		return
	}
	c := &brainlease.Client{}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, j := range stale {
		leaseID := j.BrainLease
		if err := c.Release(ctx, leaseID); err != nil {
			fmt.Fprintf(os.Stderr, "jarvis-jobs: cannot release stale lease %s of %s: %v (it stays out until resourced restarts)\n", leaseID, j.ID, err)
			continue
		}
		if err := store.ClearBrainLease(j.ID); err != nil {
			fmt.Fprintf(os.Stderr, "jarvis-jobs: clear stale lease record of %s: %v\n", j.ID, err)
			continue
		}
		fmt.Fprintf(os.Stderr, "jarvis-jobs: released stale build-slot lease of %s (owner gone)\n", j.ID)
	}
}

// localLaneFree reports whether the local lane may hand out another job
// (card lw-4): fewer than local_workers local rounds running, AND a build
// slot free at resourced. It fails open — when resourced has no pool
// (broker down, no runtime config) the worker count is the only cap and
// the runner takes no lease.
func localLaneFree(store *agentjob.Store) (bool, string) {
	rounds, err := store.LocalRounds()
	if err != nil {
		return true, ""
	}
	c := &brainlease.Client{}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	pool := c.Pool(ctx)
	maxSlots := 0
	if pool.OK {
		maxSlots = pool.Total
	}
	cap, err := store.LocalWorkers(maxSlots)
	if err != nil {
		return true, ""
	}
	if len(rounds) >= cap {
		return false, fmt.Sprintf("local lane full: %d local round(s) running (local_workers=%d) — nothing new until one finishes", len(rounds), cap)
	}
	if pool.OK && pool.Free() <= 0 {
		return false, fmt.Sprintf("local lane full: all %d build slots are leased — waiting for a round to finish", pool.Total)
	}
	return true, ""
}

// backoff marks a resource skip on the job (plan pq-2): not_before = now +
// 5m doubling to a 30m cap, the reason on the state — the picker skips the
// job until then instead of re-probing the resource on every poll. A write
// failure is logged, not fatal: the job stays ready and is skipped again.
func backoff(store *agentjob.Store, id, reason string) {
	if err := store.MarkBackoff(id, reason, time.Now().UTC()); err != nil {
		fmt.Fprintf(os.Stderr, "jarvis-jobs: backing off %s: %v\n", id, err)
	}
}

// gameHoldActive reports whether resourced's game watchdog is holding the
// 4090 for a game: it writes the marker when a game starts and clears it
// when the brain is back (cmd/resourced/stream.go). A zero-cost stat —
// this gate must not add network to the queue poll.
func gameHoldActive() bool {
	if p := os.Getenv("JARVIS_GAME_HOLD_FILE"); p != "" {
		_, err := os.Stat(p)
		return err == nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	_, err = os.Stat(filepath.Join(home, ".local", "state", "jarvis", "game-hold"))
	return err == nil
}

// benchHoldFresh is how old jarvis-benchrun's marker may be and still
// count: it refreshes it every 20 s, so a dead runner stops holding the
// queue on its own.
const benchHoldFresh = 2 * time.Minute

func benchHoldActive() bool { return holdFresh("JARVIS_BENCH_HOLD_FILE", "bench-hold") }

// planningHoldActive is the same marker for the planner: fresh while a
// planning window is wanted or open.
func planningHoldActive() bool { return holdFresh("JARVIS_PLANNING_HOLD_FILE", "planning-hold") }

func holdFresh(env, name string) bool {
	p := os.Getenv(env)
	if p == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return false
		}
		p = filepath.Join(home, ".local", "state", "jarvis", name)
	}
	st, err := os.Stat(p)
	return err == nil && time.Since(st.ModTime()) < benchHoldFresh
}

// effectiveDriver is the driver scripts/agent-run would run this job on:
// the job's own spec driver when it names one, else the last round's driver
// ($JARVIS_CONF/driver), else local.
func effectiveDriver(j *agentjob.Job) string {
	if j.Driver != "" {
		return j.Driver
	}
	if b, err := os.ReadFile(filepath.Join(confDir(), "driver")); err == nil {
		if d := strings.TrimSpace(string(b)); d != "" {
			return d
		}
	}
	return "local"
}

// driverUp probes the local engine a driver runs on. Drivers with no local
// engine (sonnet, opus, superagent) always count as up.
// cmdDriver resolves the driver a round should run on and prints
// "<driver>\t<reason>\t<spec-driver>". It is the single routing entry point
// the loop (scripts/agent-run, scripts/agent-cloud) calls instead of scraping
// `jarvis-jobs show` — see internal/agentjob/driver.go.
//
// A job whose spec cannot be read, or that names a driver the queue does not
// dispatch on, exits non-zero WITHOUT printing a driver. That is deliberate:
// the old path fell back to $JARVIS_CONF/driver (the last round's driver) on
// any failure, which is how cloud jobs ended up running on the local brain
// with no notification (imp-20261214-adb1d2). The caller must stop, not
// guess.
func cmdDriver(store *agentjob.Store, w io.Writer, args []string) error {
	fs := flag.NewFlagSet("driver", flag.ContinueOnError)
	fs.Parse(args)
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: jarvis-jobs driver <id>")
	}
	id := fs.Arg(0)
	j, err := store.Get(id)
	if err != nil {
		return fmt.Errorf("cannot read the spec of %s: %w (refusing to guess a driver — the job stays ready)", id, err)
	}
	// The registry decides which cloud models are drivers. Loading it is
	// best-effort: an unreadable registry falls back to the built-in alias
	// set rather than blocking the queue, and says so on stderr.
	var reg *registry.File
	if path := registryPath(); path != "" {
		if f, err := registry.Load(path); err == nil {
			reg = f
		} else {
			fmt.Fprintf(os.Stderr, "jarvis-jobs: registry %s unreadable (%v); using the built-in cloud drivers\n", path, err)
		}
	}
	if !knownDriver(j.Driver, reg) {
		return fmt.Errorf("job %s names driver %q, which neither the queue vocabulary nor the registry's cloud models cover (known: %s)",
			id, j.Driver, driverVocabulary(reg))
	}
	d, reason, err := agentjob.ResolveDriver(j.Driver, noCloudFlag(), j.HasTag(photo.Tag))
	if err != nil {
		return fmt.Errorf("job %s: %w", id, err)
	}
	if err == nil && d == agentjob.DriverLocal && fixNowOnIGPU(store, &j, driverUp) {
		d, reason = agentjob.DriverIGPU, agentjob.ReasonEngineDown
	}
	// Third field is the job's own spec driver, so a caller that overrides
	// the decision (the owner's answer at the "Who runs it?" prompt) can
	// still record what the spec asked for next to what it ran.
	fmt.Fprintf(w, "%s\t%s\t%s\n", d, reason, strings.TrimSpace(j.Driver))
	return nil
}

// knownDriver reports whether a spec driver is one the queue can dispatch:
// the built-in vocabulary, plus any alias the registry derives from a
// location:cloud model.
func knownDriver(driver string, reg *registry.File) bool {
	driver = strings.TrimSpace(driver)
	// No spec driver at all is known: ResolveDriver answers it with the
	// local default and the reason no-spec-driver (imp-20261214-adb1d2).
	if driver == "" {
		return true
	}
	if agentjob.ValidDriver(driver) {
		return true
	}
	for _, d := range agentjob.CloudDrivers(reg) {
		if d == driver {
			return true
		}
	}
	return false
}

// driverVocabulary is the known-driver list for the error message: the
// built-in aliases plus the registry's, without repeats.
func driverVocabulary(reg *registry.File) string {
	seen := map[string]bool{}
	var out []string
	for _, d := range append(append([]string{}, agentjob.KnownDrivers()...), agentjob.CloudDrivers(reg)...) {
		if !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	return strings.Join(out, ", ")
}

// noCloudFlag reports the owner's kill switch: $JARVIS_CONF/no-cloud exists
// while the paid drivers are off (owner 2026-11-30).
func noCloudFlag() bool {
	_, err := os.Stat(filepath.Join(confDir(), "no-cloud"))
	return err == nil
}

// registryPath finds config/models.yaml: JARVIS_MODELS_YAML, then the repo
// checkout next to the binary, then the deploy tree. "" when none is found.
func registryPath() string {
	if p := os.Getenv("JARVIS_MODELS_YAML"); p != "" {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	home, _ := os.UserHomeDir()
	for _, p := range []string{
		"/home/agent/deploy/ai-agent-build/config/models.yaml",
		filepath.Join(home, "ai-agent-build/config/models.yaml"),
	} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

func driverUp(driver string) bool {
	var url string
	switch driver {
	case "local":
		url = envOr("JARVIS_BRAIN_URL", "http://127.0.0.1:11434")
	case "igpu":
		url = envOr("JARVIS_IGPU_URL", "http://127.0.0.1:11435")
	default:
		return true
	}
	return healthUp(url + "/health")
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// Engine-probe grace (2026-12-13/14 swap-failure postmortem): a single 2 s
// probe read a healthy-but-loaded /health as down, so local jobs backed off
// engine-down:local and the queue plan showed "waits for the brain" while the
// brain was in fact up. Two changes: a longer per-probe bound, and a second
// attempt — two consecutive failures are required before the engine counts as
// down, so one slow probe no longer trips the back-off.
const (
	engineProbeTimeout    = 5 * time.Second
	engineProbeAttempts   = 2
	engineProbeRetryDelay = 750 * time.Millisecond
)

// healthUp is true when the endpoint answers 200. A 503 (server up but the
// model still loading) counts as down: a round started now would fail. It
// makes up to engineProbeAttempts attempts; the engine is only "down" when
// every attempt fails (see the grace note above).
func healthUp(url string) bool {
	client := &http.Client{Timeout: engineProbeTimeout}
	for attempt := 0; attempt < engineProbeAttempts; attempt++ {
		if attempt > 0 {
			time.Sleep(engineProbeRetryDelay)
		}
		resp, err := client.Get(url)
		if err != nil {
			continue // connection error / timeout — try again
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			return true
		}
		// Non-200 (e.g. 503 model loading): the server answered but is not
		// ready. Retry once in case it was a transient blip; otherwise it
		// stays down.
	}
	return false
}

// cmdRequeue puts a job back in the queue (status ready), optionally
// re-setting its driver, class and priority. The brain-swap window uses it
// to flip queued photo jobs to the iGPU driver and push them to the front
// of their band (docs/brain-swap.md).
func cmdRequeue(store *agentjob.Store, args []string) error {
	fs := flag.NewFlagSet("requeue", flag.ContinueOnError)
	driver := fs.String("driver", "", "re-set the job's driver: local, igpu, sonnet, opus, superagent or loop")
	class := fs.String("class", "", "re-set the job's class: fix, build or background")
	priority := fs.Int("priority", -1, "re-set the job's priority (higher runs first within the class)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("requeue [-driver local|igpu|sonnet|opus|superagent|loop] [-class fix|build|background] [-priority N] <id>")
	}
	id := fs.Arg(0)
	// A job whose round is still live (its round.lock is held) is not put
	// back in the queue by anyone else: the round would finish and a second
	// one would start on it (2026-12-13). Stop or !restart it instead. The
	// round itself may hand its job off (JARVIS_JOB_ID is its own id — the
	// model, or a hook it ran): that is marked so the finish keeps it ready.
	if store.RoundLocked(id) {
		if os.Getenv("JARVIS_JOB_ID") != id {
			return fmt.Errorf("job %s is in flight in a live round — stop it first (jarvis-jobs stop %s) or send !restart", id, id)
		}
		if err := store.MarkSelfRequeue(id); err != nil {
			return err
		}
	}
	if *driver != "" {
		if err := store.SetDriver(id, *driver); err != nil {
			return err
		}
	}
	if *class != "" || *priority >= 0 {
		switch *class {
		case "", agentjob.ClassFix, agentjob.ClassBuild, agentjob.ClassBackground:
		default:
			return fmt.Errorf("bad class %q (fix, build or background)", *class)
		}
		j, err := store.Get(id)
		if err != nil {
			return err
		}
		c, p := *class, *priority
		if c == "" {
			c = j.Class
		}
		if p < 0 {
			p = j.Priority
		}
		if err := store.SetOrder(id, c, p); err != nil {
			return err
		}
	}
	return store.SetStatus(id, agentjob.State{Status: agentjob.Ready})
}

// stopJob stops a running job: it writes the stop-signal file the runner's
// signal watcher polls, then waits for the job to be parked. If the watcher
// never acts (an old runner binary, or the round already ending), it parks
// the job directly so the loop skips it either way.
// cmdDrainNode is "jarvis-jobs drain-node <node>" (card pgq-14): every job
// a worker on <node> still holds is requeued to ready (agentjob.Store.DrainNode,
// event node_drained) and listed. Run it before handing a node back so its
// half-claimed work is not stranded behind a dead lease.
func cmdDrainNode(store *agentjob.Store, args []string) error {
	if len(args) != 1 || args[0] == "" {
		return fmt.Errorf("usage: jarvis-jobs drain-node <node>")
	}
	ids, err := store.DrainNode(args[0])
	if err != nil {
		return err
	}
	for _, id := range ids {
		fmt.Printf("drained: %s\n", id)
	}
	fmt.Printf("drained node %s: %d job(s) requeued\n", args[0], len(ids))
	return nil
}

// loopdURL is loopd's API address (card ELR-114): $LOOPD_URL, or the
// default http://127.0.0.1:9110 (the docker-compose publish).
func loopdURL() string {
	if u := os.Getenv("LOOPD_URL"); u != "" {
		return u
	}
	return "http://127.0.0.1:9110"
}

// loopSignal sends a stop, pause or restart to a job that the runtime
// loop claims (card ELR-114): it POSTs loopd's cancel endpoint with
// {"then": <then>}, so the loop cancels the job's running round and the
// runtime takes the job to the then-state. The bearer token comes from
// $LOOPD_TOKEN_FILE, when set. It reports (true, nil) when loopd
// answered 2xx, (false, nil) when the job is not a claimed or running
// loop job — the old store path applies — and (false, err) when loopd
// cannot be reached or refuses: a signal that cannot reach the runtime
// is an error (exit 1), not a silent store write the loop would
// overwrite.
func loopSignal(store *agentjob.Store, id, then string) (bool, error) {
	j, err := store.Get(id)
	if err != nil {
		return false, nil // the old path reports the unknown id
	}
	if j.Driver != agentjob.DriverLoop || (j.Status != agentjob.Claimed && j.Status != agentjob.Running) {
		return false, nil
	}
	body, err := json.Marshal(map[string]string{"then": then})
	if err != nil {
		return false, err
	}
	req, err := http.NewRequest(http.MethodPost, loopdURL()+"/v1/tasks/"+id+"/cancel", strings.NewReader(string(body)))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")
	if f := os.Getenv("LOOPD_TOKEN_FILE"); f != "" {
		tok, err := os.ReadFile(f)
		if err != nil {
			return false, fmt.Errorf("loopd token: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(tok)))
	}
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return false, fmt.Errorf("loopd unreachable at %s: %w", loopdURL(), err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return false, fmt.Errorf("loopd cancel: %s: %s", resp.Status, b)
	}
	return true, nil
}

// pauseJob pauses a job (card ELR-114): a claimed or running loop job
// is paused through loopd's cancel endpoint ({"then":"pause"}); every
// other job takes the store's Pause.
func pauseJob(store *agentjob.Store, id string) error {
	if done, err := loopSignal(store, id, "pause"); done {
		fmt.Printf("paused: %s (resume with: jarvis-jobs requeue %s)\n", id, id)
		return nil
	} else if err != nil {
		return err
	}
	return store.Pause(id)
}

func stopJob(store *agentjob.Store, id string) error {
	if done, err := loopSignal(store, id, "stop"); done {
		fmt.Printf("stopped: %s — parked (re-queue with: jarvis-jobs requeue %s)\n", id, id)
		return nil
	} else if err != nil {
		return err
	}
	j, err := store.Get(id)
	if err != nil {
		return err
	}
	switch j.Status {
	case agentjob.Parked:
		fmt.Printf("already parked: %s (re-queue with: jarvis-jobs requeue %s)\n", j.ID, j.ID)
		return nil
	case agentjob.Running, agentjob.Claimed:
		// fall through — write the signal
	default:
		return fmt.Errorf("job %s is %s, not running", j.ID, j.Status)
	}
	conf := laneSignalDir(j.Lane, j.State.Worker)
	if conf == "" {
		return errors.New("cannot determine the JARVIS_CONF directory")
	}
	if err := os.WriteFile(conf+"/stop-signal", nil, 0o644); err != nil {
		return err
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		if j, err := store.Get(id); err == nil && j.Status == agentjob.Parked {
			fmt.Printf("stopped: %s — parked (re-queue with: jarvis-jobs requeue %s)\n", j.ID, j.ID)
			return nil
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	// The watcher did not act: park the store entry directly. If the job
	// has finished meanwhile, Stop refuses and the stale signal is cleared.
	if err := store.Stop(id); err != nil {
		os.Remove(conf + "/stop-signal")
		return err
	}
	fmt.Printf("stopped: %s — parked (re-queue with: jarvis-jobs requeue %s)\n", j.ID, j.ID)
	return nil
}

// FilterDepBlocked is a *virtual* list status: dep-blocked is not a Job
// status but a parked job the dependency sweep left out of the queue with
// DepBlock set. It is already counted in the trailing "# ... N dep-blocked"
// total, so `list dep-blocked` has to match it or that count is a dead end.
const FilterDepBlocked = "dep-blocked"

// depBlocked reports whether j is a parked job waiting on a dependency.
func depBlocked(j agentjob.Job) bool {
	return j.Status == agentjob.Parked && j.DepBlock != ""
}

// matchListFilter reports whether j passes the `list` filter, which is a
// real status (ready, parked, failed, …) or the virtual FilterDepBlocked.
func matchListFilter(j agentjob.Job, filter string) bool {
	if filter == "" {
		return true
	}
	if filter == FilterDepBlocked {
		return depBlocked(j)
	}
	return j.Status == filter
}

// depBlockedState is a virtual status: no job is ever *stored* as
// "dep-blocked", it names the parked rows the dependency sweep left out of
// the queue with DepBlock set. It is accepted by `list -state` because the
// tool already prints that name in its own tally and in the row suffix —
// rejecting it would have the CLI contradict itself.
const depBlockedState = FilterDepBlocked

// listStates are the statuses `list -state` accepts, in the order the `# N
// jobs:` tally prints them. The first nine are the store's Job statuses;
// the last is virtual (see depBlockedState). One list feeds both the tally
// and the validation, so a status added to the tally cannot be rejected by
// the filter.
func listStates() []string {
	return []string{agentjob.Ready, agentjob.Parked, agentjob.Claimed,
		agentjob.Running, agentjob.Waiting, agentjob.Paused, agentjob.Done,
		agentjob.Failed, agentjob.Skipped, depBlockedState}
}

// knownListState reports whether s is one of listStates.
func knownListState(s string) bool {
	for _, st := range listStates() {
		if st == s {
			return true
		}
	}
	return false
}

// cmdList prints all jobs in queue order, optionally filtered to one status
// (e.g. `jarvis-jobs list failed`) and/or one owner (`-owner nathan`, mu-3).
// `list dep-blocked` is the virtual status named by the summary's
// dep-blocked total: every parked job with a dependency holding it.
// Rows are "<status> <id> <owner> <title> <pr-url>" — scripts that read the
// first two fields (jarvis-stack-status, agent-run, jarvis-swap) are
// unaffected by the owner column. The trailing "# ..." line reports the
// per-status totals for the *unfiltered* set, so a view truncated by head or
// a pager still reveals how many jobs exist beyond what was shown.
func cmdList(store *agentjob.Store, args []string, w io.Writer) error {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	ownerFilter := fs.String("owner", "", "only jobs owned by this user")
	stateFilter := fs.String("state", "", "only jobs in this status (ready, parked, waiting, …)")
	// The title rides inside .spec.title, not at the top level: the row's
	// shape is the jobs table's and may not change without a version bump
	// (see "The JSON contract" below). Saying so here is the whole fix —
	// an improve round read the top-level keys, found no title, and filed
	// the job as "the list carries no title" (jobs-list-title-field,
	// 2026-12-22) when 2558 of 2627 jobs had one all along.
	asJSON := fs.Bool("json", false, "print a JSON array (lite fields, no instructions; the job's title is at .spec.title) — the stable machine contract")
	if err := fs.Parse(args); err != nil {
		return err
	}
	// Recover first (as before: list also reaped dead owners), then sweep.
	if err := store.Recover(); err != nil {
		return err
	}
	if _, err := store.SweepDeps(); err != nil {
		return err
	}
	jobs, err := store.List()
	if err != nil {
		return err
	}
	// The status can be given either way: `-state failed` — what the HTTP
	// API's `state=` query and ordinary flag habit suggest — or the
	// original positional `list failed`. Both are accepted so neither
	// form breaks; a pair that disagrees is an error rather than a silent
	// pick.
	filter := *stateFilter
	if rest := fs.Args(); len(rest) > 0 {
		if filter != "" && filter != rest[0] {
			return fmt.Errorf("-state %s and positional %s disagree; give the status once", filter, rest[0])
		}
		filter = rest[0]
	}
	// An unknown status used to print no rows and exit 0 — identical to
	// "nothing is in that state", which is precisely the wrong answer when
	// triaging a failed or parked pile. Name the accepted ones instead.
	if filter != "" && !knownListState(filter) {
		return fmt.Errorf("unknown state %q; want one of: %s", filter, strings.Join(listStates(), ", "))
	}
	if *asJSON {
		return writeJobsJSON(w, store, jobs, filter, *ownerFilter)
	}
	counts := map[string]int{}
	depBlockedCount := 0
	for _, j := range jobs {
		counts[j.Status]++
		if depBlocked(j) {
			depBlockedCount++
		}
	}
	for _, j := range jobs {
		if !matchListFilter(j, filter) {
			continue
		}
		if *ownerFilter != "" && j.Owner != *ownerFilter {
			continue
		}
		line := fmt.Sprintf("%-10s %-40s %-10s %s %s", j.Status, j.ID, j.Owner, j.Title, j.PRURL)
		if depBlocked(j) {
			line += "  [dep-blocked: " + j.DepBlock + "]"
		}
		// A local round's engine slot (card lw-4): which of the build
		// slots it drew, and how many rounds were running beside it.
		if j.Slot != nil {
			line += fmt.Sprintf("  [slot %d", *j.Slot)
			if j.RoundsAtStart > 0 {
				line += fmt.Sprintf(", %d round(s) at start", j.RoundsAtStart)
			}
			line += "]"
		}
		fmt.Fprintln(w, line)
	}
	var parts []string
	for _, st := range listStates() {
		if st == depBlockedState {
			continue // virtual: reported on its own line below
		}
		if n := counts[st]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, st))
		}
	}
	if depBlockedCount > 0 {
		// Trailing, so scripts that split the line on the status fields
		// (jarvis-stack-status reads the first field of each row) are
		// unaffected.
		parts = append(parts, fmt.Sprintf("%d dep-blocked", depBlockedCount))
	}
	fmt.Fprintf(w, "# %d jobs: %s\n", len(jobs), strings.Join(parts, ", "))
	return nil
}

// ---------------------------------------------------------------------------
// The JSON contract (card jobs-show-list-json)
//
// `show -json` and `list -json` are the machine-readable face of the
// queue: scripts and the Python reader (scripts/jobsdb.py) depend on
// this key set, so it mirrors the jobs table's row shape — id, the two
// documents, and the generated columns a router reads — and every row
// carries the same keys. The human faces of show/list may change freely;
// this shape may not, without a version bump.
// ---------------------------------------------------------------------------

// jobJSON is one contract row. Spec and State travel as the stored
// documents themselves (json.RawMessage), so a field added to the store
// shows up here without a change to this struct; the scalar keys are the
// row's generated columns, computed with the same rules the write path
// uses (pool "default", affinity from the job's tags).
type jobJSON struct {
	ID        string          `json:"id"`
	Spec      json.RawMessage `json:"spec"`
	State     json.RawMessage `json:"state"`
	Status    string          `json:"status"`
	Priority  int             `json:"priority"`
	Pool      string          `json:"pool"`
	Affinity  string          `json:"affinity"`
	NotBefore string          `json:"not_before"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
}

// jobJSONRow rebuilds the contract row for one job. lite strips the
// instructions from the spec document — the list view's rule (listLite
// in the read path): the largest field in the row, never needed by a
// reader of the queue.
func jobJSONRow(store *agentjob.Store, j agentjob.Job, lite bool) (jobJSON, error) {
	specB, err := json.Marshal(j.Spec)
	if err != nil {
		return jobJSON{}, fmt.Errorf("marshal spec: %w", err)
	}
	if lite {
		specB, err = stripInstructions(specB)
		if err != nil {
			return jobJSON{}, err
		}
	}
	stateB, err := json.Marshal(j.State)
	if err != nil {
		return jobJSON{}, fmt.Errorf("marshal state: %w", err)
	}
	return jobJSON{
		ID:        j.ID,
		Spec:      specB,
		State:     stateB,
		Status:    j.Status,
		Priority:  j.Priority,
		Pool:      "default", // the jobs row's pool column: one pool today
		Affinity:  agentjob.AffinityForJob(j),
		NotBefore: j.NotBefore,
		CreatedAt: j.CreatedAt,
		UpdatedAt: jobMtime(store, j.ID),
	}, nil
}

// stripInstructions removes the "instructions" key from a marshalled
// Spec, leaving every other field untouched.
func stripInstructions(specB []byte) ([]byte, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(specB, &m); err != nil {
		return nil, fmt.Errorf("marshal spec: %w", err)
	}
	delete(m, "instructions")
	return json.Marshal(m)
}

// jobMtime is the job's updated_at: the newer of job.json's and
// state.json's modification time. The files store keeps no updated_at
// field, but every backend mode still writes the files (dual mirrors
// them, db keeps them for compatibility), so the filesystem answer is
// the row's answer in both backends. Zero when neither file exists.
func jobMtime(store *agentjob.Store, id string) time.Time {
	dir := store.JobDir(id)
	var latest time.Time
	for _, f := range []string{"job.json", "state.json"} {
		if fi, err := os.Stat(filepath.Join(dir, f)); err == nil && fi.ModTime().After(latest) {
			latest = fi.ModTime()
		}
	}
	return latest
}

// writeJobJSON prints one contract row: show -json.
func writeJobJSON(w io.Writer, store *agentjob.Store, j agentjob.Job, lite bool) error {
	row, err := jobJSONRow(store, j, lite)
	if err != nil {
		return err
	}
	return json.NewEncoder(w).Encode(row)
}

// writeJobsJSON prints the contract array: list -json. The status
// filter and the -owner filter apply exactly as they do to the human
// face, so a script and an owner see the same set.
func writeJobsJSON(w io.Writer, store *agentjob.Store, jobs []agentjob.Job, statusFilter, ownerFilter string) error {
	rows := make([]jobJSON, 0, len(jobs))
	for _, j := range jobs {
		if statusFilter != "" && j.Status != statusFilter {
			continue
		}
		if ownerFilter != "" && j.Owner != ownerFilter {
			continue
		}
		row, err := jobJSONRow(store, j, true)
		if err != nil {
			return err
		}
		rows = append(rows, row)
	}
	return json.NewEncoder(w).Encode(rows)
}

func cmdAdd(store *agentjob.Store, args []string, stdin io.Reader) error {
	fs := flag.NewFlagSet("add", flag.ContinueOnError)
	id := fs.String("id", "", "job id")
	title := fs.String("title", "", "job title")
	driver := fs.String("driver", "local", "local, igpu, sonnet, opus or superagent")
	source := fs.String("source", "", "origin (discord, migrate, …)")
	owner := fs.String("owner", defaultOwner(), "job owner (default $JARVIS_USER, else nathan)")
	class := fs.String("class", agentjob.ClassBuild, "fix, build or background (fix runs before build, build before background)")
	priority := fs.Int("priority", 0, "higher runs first within the class")
	instructions := fs.String("instructions", "", "job body (default: stdin)")
	effort := fs.String("effort", "", "reasoning effort: off, low, medium, high, xhigh, max (default high)")
	depends := fs.String("depends", "", "comma-separated job ids this job waits on (they must be done first)")
	tags := fs.String("tags", "", "comma-separated tags (nightly: stored parked until the NoBrakes nightly gate enqueues it)")
	kanbanTask := fs.String("kanban-task", "", "kanban task id this job was created from (NoBrakes: the task's nightly tag then decides auto-eligibility)")
	prompt := fs.String("prompt", "", "photo prompt: stored in the job's prompt sidecar, implies -tags photo (the job then runs as the jarvis-photo code executor, no model round)")
	followup := fs.String("followup", "", "photo follow-up: trailing instruction stored in the job's follow-up sidecar, queued as a new job with the image path once the photo is delivered (implies -tags photo)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *id == "" || *title == "" {
		return fmt.Errorf("add -id ID -title T")
	}
	var deps []string
	for _, d := range strings.Split(*depends, ",") {
		if d = strings.TrimSpace(d); d != "" {
			deps = append(deps, d)
		}
	}
	var tagList []string
	for _, tg := range strings.Split(*tags, ",") {
		if tg = strings.TrimSpace(tg); tg != "" {
			tagList = append(tagList, tg)
		}
	}
	// Photo jobs: -prompt / -followup imply the photo tag (the job then runs
	// as the jarvis-photo code executor — no model round), and a photo job
	// is useless without its prompt sidecar.
	if *prompt != "" || *followup != "" {
		if !hasTag(tagList, photo.Tag) {
			tagList = append(tagList, photo.Tag)
		}
	}
	if hasTag(tagList, photo.Tag) && *prompt == "" {
		return fmt.Errorf("a photo-tagged job needs -prompt (the executor reads it from the prompt sidecar)")
	}
	switch *class {
	case "", agentjob.ClassFix, agentjob.ClassBuild, agentjob.ClassBackground:
	default:
		return fmt.Errorf("-class must be fix, build or background (got %q)", *class)
	}
	body := *instructions
	if body == "" {
		b, err := io.ReadAll(stdin)
		if err != nil {
			return err
		}
		body = string(b)
	}
	// Photo jobs have canonical text: the executor is code and never reads
	// the body, so document what it does instead of requiring stdin.
	if hasTag(tagList, photo.Tag) && body == "" {
		body = photo.StandardInstructions(*id)
	}
	// NoBrakes 4/6: a job linked to a kanban task whose nightly tag is set is
	// a nightly job — tag it so Ingest stores it parked (the nightly gate
	// then re-resolves eligibility from the board, which stays canonical).
	if *kanbanTask != "" && !hasTag(tagList, agentjob.TagNightly) {
		if board, err := kanban.Open(agentjob.DataDir()); err == nil {
			if t, err := board.GetTask(*kanbanTask); err == nil && t.Nightly {
				tagList = append(tagList, agentjob.TagNightly)
			}
		} else {
			fmt.Fprintf(os.Stderr, "jarvis-jobs: add: kanban store: %v — link set, board tag not checked\n", err)
		}
	}
	// Store the photo sidecars BEFORE the job: the job lands ready the
	// moment Ingest returns, so a run started immediately must already be
	// able to read them (same order as the chat enqueue path).
	if *prompt != "" {
		if err := photo.WritePrompt(agentjob.DataDir(), *id, *prompt); err != nil {
			return err
		}
	}
	if *followup != "" {
		if err := photo.WriteFollowup(agentjob.DataDir(), *id, *followup); err != nil {
			return err
		}
	}
	sp := agentjob.Spec{
		ID:              *id,
		Title:           *title,
		Instructions:    strings.TrimSpace(body),
		DependsOn:       deps,
		Driver:          *driver,
		Source:          *source,
		Owner:           *owner,
		Class:           *class,
		Priority:        *priority,
		ReasoningEffort: queue.CanonicalEffort(*effort, "coding"),
		KanbanTaskID:    *kanbanTask,
		Tags:            tagList,
	}
	added, err := store.Ingest(sp)
	if err != nil {
		return err
	}
	if !added {
		fmt.Println("exists")
		return nil
	}
	fmt.Println(*id)
	if sp.HasTag(agentjob.TagNightly) {
		fmt.Println("parked: nightly-tagged jobs wait for the NoBrakes auto-enqueue (auto_mode on)")
	}
	return nil
}

// hasTag reports whether the tag list carries tag.
func hasTag(tags []string, tag string) bool {
	for _, t := range tags {
		if t == tag {
			return true
		}
	}
	return false
}

// defaultOwner is the owner a job gets when `add -owner` is not passed:
// the identity this CLI runs as ($JARVIS_USER, mu-3 docs/multi-user.md),
// else Nathan. Owner validation against the users store lands with the
// users card; until then the owner is a free-form string.
func defaultOwner() string {
	if u := os.Getenv("JARVIS_USER"); u != "" {
		return u
	}
	return agentjob.DefaultOwner
}

// cmdMCPToken manages MCP tokens: add, list, revoke.
func cmdMCPToken(args []string) error {
	if len(args) < 1 {
		die("usage: jarvis-jobs mcp-token add <caller> <owner|agent|reader>|list|revoke <caller>")
	}
	subcmd := args[0]
	args = args[1:]

	tokenPath := jobops.DefaultTokenPath()

	switch subcmd {
	case "add":
		if len(args) != 2 {
			die("usage: jarvis-jobs mcp-token add <caller> <owner|agent|reader>")
		}
		caller := args[0]
		roleStr := args[1]
		var role jobops.Role
		switch roleStr {
		case "owner":
			role = jobops.RoleOwner
		case "agent":
			role = jobops.RoleAgent
		case "reader":
			role = jobops.RoleReader
		default:
			die("bad role %q: must be owner, agent, or reader", roleStr)
		}
		token, err := jobops.AddToken(tokenPath, caller, role)
		if err != nil {
			return err
		}
		fmt.Println(token)
		fmt.Println("store it now; it is not shown again")
	case "list":
		tokens, err := jobops.LoadTokens(tokenPath)
		if err != nil {
			return err
		}
		if len(tokens.Tokens) == 0 {
			fmt.Println("no tokens")
			return nil
		}
		fmt.Printf("%-20s %-10s %s\n", "CALLER", "ROLE", "CREATED")
		for _, tok := range tokens.Tokens {
			fmt.Printf("%-20s %-10s %s\n", tok.Caller, tok.Role, tok.Created)
		}
	case "revoke":
		if len(args) != 1 {
			die("usage: jarvis-jobs mcp-token revoke <caller>")
		}
		caller := args[0]
		removed, err := jobops.RevokeToken(tokenPath, caller)
		if err != nil {
			return err
		}
		if removed == 0 {
			fmt.Printf("no tokens for caller %q\n", caller)
		} else {
			fmt.Printf("revoked %d token(s) for %q\n", removed, caller)
		}
	default:
		die("unknown mcp-token subcommand %q: must be add, list, or revoke", subcmd)
	}
	return nil
}
