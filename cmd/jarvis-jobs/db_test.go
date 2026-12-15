// db_test.go — the operator lease commands (card jobs-lease-cmds).
//
// The lease itself lives in the database, so the claim/list/release
// behaviour is tested in internal/agentjob (lease_ops_test.go, which
// skips without JARVIS_TEST_PG_DSN). What runs here without a database
// is the part an operator hits first: the argument contract, and the
// refusal that says leases need the database backend instead of passing
// PoolFor's raw error through.
package main

import (
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// openFilesStore is a store on a throwaway data dir in files mode — the
// live shape on this box until the backend is switched.
func openFilesStore(t *testing.T) *agentjob.Store {
	t.Helper()
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if s.Mode() != agentjob.ModeFiles {
		t.Fatalf("mode = %q, want files", s.Mode())
	}
	return s
}

// TestLeaseCommandsNeedDBMode is the mode gate: in files mode every lease
// command refuses, and the message names the switch rather than leaking
// "JARVIS_PG_DSN is not set" at someone who never asked about DSNs.
func TestLeaseCommandsNeedDBMode(t *testing.T) {
	s := openFilesStore(t)
	seedJobs(t, s, "lease1", agentjob.Ready)

	cases := []struct {
		name string
		fn   func() error
	}{
		{"db claim-as", func() error {
			return cmdDB(s, []string{"claim-as", "lease1", "--worker", "host/1/abc"})
		}},
		{"drain-node", func() error {
			return cmdDrainNode(s, nil)
		}},
		{"mark-running --worker", func() error {
			return cmdMarkRunning(s, []string{"lease1", "--worker", "host/1/abc"})
		}},
	}
	for _, c := range cases {
		err := c.fn()
		if err == nil {
			t.Errorf("%s in files mode: want a refusal", c.name)
			continue
		}
		msg := err.Error()
		if !strings.Contains(msg, "files mode") {
			t.Errorf("%s: error does not say the store is in files mode: %q", c.name, msg)
		}
		if strings.Contains(msg, "JARVIS_PG_DSN") {
			t.Errorf("%s: leaked the raw pool error: %q", c.name, msg)
		}
	}

	// The gate must not have mutated the job: a refused claim writes
	// nothing, so the stand-in path still works afterwards.
	j, err := s.Get("lease1")
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Ready {
		t.Errorf("status = %q after a refused claim, want ready", j.Status)
	}
}

// TestDBSubcommandContract covers the dispatch and argument handling that
// needs no database: unknown subcommands, a missing id, and --worker being
// required (a lease with no named worker beats nobody).
func TestDBSubcommandContract(t *testing.T) {
	s := openFilesStore(t)

	if err := cmdDB(s, nil); err == nil {
		t.Error("db with no subcommand: want a usage error")
	} else if !strings.Contains(err.Error(), "claim-as") {
		t.Errorf("db usage does not name the subcommand: %q", err)
	}

	err := cmdDB(s, []string{"bogus"})
	if err == nil {
		t.Error("db bogus: want an unknown-subcommand error")
	} else if !strings.Contains(err.Error(), "bogus") {
		t.Errorf("unknown subcommand not quoted back: %q", err)
	}

	// claim-as without --worker is refused before the mode gate, so this
	// holds in files mode too.
	err = cmdDB(s, []string{"claim-as", "lease1"})
	if err == nil {
		t.Error("claim-as without --worker: want a refusal")
	} else if !strings.Contains(err.Error(), "--worker") {
		t.Errorf("refusal does not name --worker: %q", err)
	}

	// claim-as without an id.
	if err := cmdDB(s, []string{"claim-as", "--worker", "host/1/abc"}); err == nil {
		t.Error("claim-as without an id: want a usage error")
	}

	// drain-node takes no positional arguments.
	if err := cmdDrainNode(s, []string{"stray"}); err == nil {
		t.Error("drain-node with a positional argument: want a usage error")
	}
}

// TestMarkRunningWorkerRequiresDBMode pins the --worker contract: the flag
// changes what the command does (a lease, not a bare status flip), so it
// must be honoured rather than silently ignored — a mode-switch operator
// who typos the flag would otherwise get a job marked running with no
// owner and no lease.
func TestMarkRunningWorkerRequiresDBMode(t *testing.T) {
	s := openFilesStore(t)
	seedJobs(t, s, "lease2", agentjob.Ready)

	err := cmdMarkRunning(s, []string{"lease2", "--worker", ""})
	if err != nil {
		t.Fatalf("empty --worker should fall back to the plain path, got %v", err)
	}
	j, _ := s.Get("lease2")
	if j.Status != agentjob.Running {
		t.Errorf("status = %q, want running", j.Status)
	}

	// A running job with no lease: the plain stand-in path refuses it
	// (it is for fresh jobs), which is the behaviour this keeps.
	if err := cmdMarkRunning(s, []string{"lease2"}); err == nil {
		t.Error("mark-running a running job: want a refusal")
	}
}