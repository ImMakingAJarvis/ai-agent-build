package agentjob

import "testing"

// TestRunSinkForFiles pins the mode gate: files mode (the default) never
// touches the database — the sink is nil and no pool is opened — while a
// ledger mode with no reachable pool reports the error with a nil sink
// (the caller logs it; the round is never failed over the mirror).
func TestRunSinkForFiles(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Setenv(EnvJobsBackend, "")
	t.Setenv("JARVIS_PG_DSN", "")

	// files mode (default): nil sink, no error, no pool attempt.
	sink, err := RunSinkFor(s)
	if err != nil || sink != nil {
		t.Fatalf("files mode: sink=%v err=%v, want nil, nil", sink, err)
	}

	// An invalid mode value falls back to the default — still files.
	t.Setenv(EnvJobsBackend, "bogus")
	if sink, err := RunSinkFor(s); err != nil || sink != nil {
		t.Fatalf("invalid mode: sink=%v err=%v, want nil, nil", sink, err)
	}

	// A ledger mode with no DSN: the error names the pool, the sink is nil.
	t.Setenv(EnvJobsBackend, string(ModeDual))
	sink, err = RunSinkFor(s)
	if err == nil || sink != nil {
		t.Fatalf("dual mode without DSN: sink=%v err=%v, want nil sink and an error", sink, err)
	}
	t.Setenv(EnvJobsBackend, string(ModeDB))
	if sink, err := RunSinkFor(s); err == nil || sink != nil {
		t.Fatalf("db mode without DSN: sink=%v err=%v, want nil sink and an error", sink, err)
	}

	// A nil store is files mode: nil, nil (callers that have no store).
	if sink, err := RunSinkFor(nil); err != nil || sink != nil {
		t.Fatalf("nil store: sink=%v err=%v, want nil, nil", sink, err)
	}
}