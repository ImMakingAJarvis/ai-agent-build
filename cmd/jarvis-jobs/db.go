// db.go — the `jarvis-jobs db` command group.
//
// `db mode` shows or switches the job store's backend mode (files, dual,
// db, dbonly). The mode lives in <dataDir>/settings/jobs_backend.json and
// is overridden by $JARVIS_JOBS_BACKEND; see internal/agentjob/backend.go.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// dbModeSetting mirrors agentjob's settings key for the backend mode. The
// constant is unexported there, so the reader below names the same file
// the store's writer (Store.SetMode) writes.
const dbModeSetting = "jobs_backend"

// modeRank orders the modes for the "don't move backwards" check. A
// lower rank is the safer mode: dbonly has no file fallback and cannot be
// reached except on purpose.
var modeRank = map[agentjob.Mode]int{
	agentjob.ModeFiles:  0,
	agentjob.ModeDual:   1,
	agentjob.ModeDB:     2,
	agentjob.ModeDBOnly: 3,
}

// validDBMode parses a mode value, case-insensitively.
func validDBMode(s string) (agentjob.Mode, bool) {
	m := agentjob.Mode(strings.TrimSpace(strings.ToLower(s)))
	_, ok := modeRank[m]
	return m, ok
}

// backendModeWithSource returns the effective mode and where it came from:
// the environment override, the settings file, or the built-in default.
// agentjob's resolveMode returns only the mode, so the source is derived
// here with the same resolution order.
func backendModeWithSource(s *agentjob.Store) (agentjob.Mode, string) {
	if env := os.Getenv(agentjob.EnvJobsBackend); env != "" {
		if m, ok := validDBMode(env); ok {
			return m, "env $" + agentjob.EnvJobsBackend
		}
	}
	if v, err := s.GetSetting(dbModeSetting); err == nil && v != "" {
		if m, ok := validDBMode(v); ok {
			return m, "file " + filepath.Join(s.Dir(), "settings", dbModeSetting+".json")
		}
	}
	return agentjob.ModeFiles, "default"
}

// cmdDB dispatches the `db` subcommands.
func cmdDB(store *agentjob.Store, args []string, out io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: jarvis-jobs db mode [files|dual|db|dbonly]")
	}
	switch args[0] {
	case "mode":
		return cmdDBMode(store, args[1:], out)
	default:
		return fmt.Errorf("unknown db subcommand %q (want: mode)", args[0])
	}
}

// cmdDBMode prints the current backend mode, or sets it.
//
//	jarvis-jobs db mode              # print mode and where it came from
//	jarvis-jobs db mode db           # switch to the database
//	jarvis-jobs db mode -force files # override the backwards guard
func cmdDBMode(store *agentjob.Store, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("db mode", flag.ContinueOnError)
	fs.SetOutput(out)
	force := fs.Bool("force", false, "allow moving backwards (e.g. out of dbonly)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	cur, source := backendModeWithSource(store)

	if fs.NArg() == 0 {
		fmt.Fprintf(out, "mode: %s\n", cur)
		fmt.Fprintf(out, "source: %s\n", source)
		return nil
	}
	if fs.NArg() > 1 {
		return fmt.Errorf("usage: jarvis-jobs db mode [files|dual|db|dbonly]")
	}

	want, ok := validDBMode(fs.Arg(0))
	if !ok {
		return fmt.Errorf("unknown backend mode %q (want: files, dual, db, dbonly)", fs.Arg(0))
	}

	// Leaving dbonly is a rollback, not a config tweak: dbonly is the last
	// step of the migration and dropping out of it silently would strand
	// the database with no warning to whoever is watching it. -force is
	// the owner's explicit override. Other mode changes are not guarded —
	// db -> dual, for one, is a deliberate widening of the write path.
	if !*force && cur == agentjob.ModeDBOnly && modeRank[want] < modeRank[agentjob.ModeDBOnly] {
		return fmt.Errorf("refusing to move backwards %s -> %s; the rollback path is `jarvis-jobs db export`, or pass -force", cur, want)
	}

	if err := store.SetMode(want); err != nil {
		return err
	}
	fmt.Fprintf(out, "mode: %s -> %s\n", cur, want)

	// The environment override still wins over the file we just wrote, so
	// say so rather than let the caller think the switch took effect.
	if env := os.Getenv(agentjob.EnvJobsBackend); env != "" {
		if m, ok := validDBMode(env); ok && m != want {
			fmt.Fprintf(out, "note: $%s=%s overrides the file; unset it for %s to take effect\n",
				agentjob.EnvJobsBackend, m, want)
		}
	}
	return nil
}