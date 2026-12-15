// db.go — the `jarvis-jobs db` command group (card jobs-show-list-json).
//
// `db mode` shows or switches the job store's backend mode (files, dual,
// db, dbonly). The mode lives in <dataDir>/settings/jobs_backend.json and
// is overridden by $JARVIS_JOBS_BACKEND; see internal/agentjob/backend.go.
//
// `db` is allowed here now that the read path exists (card
// agentjob-db-read-path): in dual and db modes Postgres answers the
// reads and takes the writes with the files kept in step, so switching
// to them is a supported operation, not a refused one.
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

// dbModeSetting mirrors agentjob's settings key for the backend mode
// (settingJobsBackend, unexported there): the reader below names the
// same file the store's writer (Store.SetMode) writes.
const dbModeSetting = "jobs_backend"

// validDBMode parses a mode value, case-insensitively. All four modes
// are valid — files, dual, db and dbonly.
func validDBMode(s string) (agentjob.Mode, bool) {
	switch m := agentjob.Mode(strings.TrimSpace(strings.ToLower(s))); m {
	case agentjob.ModeFiles, agentjob.ModeDual, agentjob.ModeDB, agentjob.ModeDBOnly:
		return m, true
	}
	return "", false
}

// backendModeWithSource returns the effective mode and where it came
// from: the environment override, the settings file, or the built-in
// default. agentjob's resolveMode returns only the mode, so the source
// is derived here with the same resolution order.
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
func cmdDBMode(store *agentjob.Store, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("db mode", flag.ContinueOnError)
	fs.SetOutput(out)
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
	if want == cur {
		fmt.Fprintf(out, "mode: %s (unchanged, source: %s)\n", cur, source)
		return nil
	}
	if err := store.SetMode(want); err != nil {
		return err
	}
	fmt.Fprintf(out, "mode: %s -> %s\n", cur, want)

	// The environment override still wins over the file we just wrote,
	// so say so rather than let the caller think the switch took effect.
	if env := os.Getenv(agentjob.EnvJobsBackend); env != "" {
		if m, ok := validDBMode(env); ok && m != want {
			fmt.Fprintf(out, "note: $%s=%s overrides the file; unset it for %s to take effect\n",
				agentjob.EnvJobsBackend, m, want)
		}
	}
	return nil
}