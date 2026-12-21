package taskrunner

import (
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

func fixGateStore(t *testing.T, specs ...agentjob.Spec) *agentjob.Store {
	t.Helper()
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, sp := range specs {
		if sp.Instructions == "" {
			sp.Instructions = "x"
		}
		if _, err := s.Ingest(sp); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

// TestFixOutranksPlaneRunTask is Nathan's rule: a ready fix-class job the
// local driver can run must ALWAYS start before a Plane run_task job, so
// the gate reports every such fix while the Plane entry sits in the store
// (the 2026-12-17 BOX-19 shape: the run_task entry held running for days
// while ~10 fix jobs waited ready). Runs on the file store only — no
// database, no broker, no GPU.
func TestFixOutranksPlaneRunTask(t *testing.T) {
	now := time.Now()
	planeSpec := agentjob.Spec{
		ID: "plane-run_task-00c193f2", Title: "Plane: run task BOX-19",
		Class: agentjob.ClassBackground, Source: "plane",
	}

	// The incident's shape: a Plane entry plus a ready local fix job —
	// the fix outranks it, and the gate reports it (the handler then
	// defers the card instead of starting it).
	s := fixGateStore(t, planeSpec, agentjob.Spec{
		ID: "fix-errq-box19", Title: "Unstick: BOX-19",
		Class: agentjob.ClassFix, Driver: agentjob.DriverLocal, Priority: 100,
	})
	fixes := ReadyLocalFixes(s, now)
	if len(fixes) != 1 || fixes[0].ID != "fix-errq-box19" {
		t.Fatalf("a ready local fix must outrank the Plane job, got %v", fixes)
	}

	// Without a ready fix nothing defers: build and background jobs —
	// the Plane job's own class — do not count.
	s = fixGateStore(t, planeSpec,
		agentjob.Spec{ID: "b1", Title: "b1", Class: agentjob.ClassBuild, Driver: agentjob.DriverLocal},
		agentjob.Spec{ID: "g1", Title: "g1", Class: agentjob.ClassBackground, Driver: agentjob.DriverLocal},
	)
	if fixes := ReadyLocalFixes(s, now); len(fixes) != 0 {
		t.Fatalf("no ready fix: the Plane job may start, got %v", fixes)
	}

	// A fix job the local driver cannot run right now does not defer the
	// Plane job: not ready, cloud driver, deps not done, or backed off.
	s = fixGateStore(t,
		agentjob.Spec{ID: "f-done", Title: "f", Class: agentjob.ClassFix, Driver: agentjob.DriverLocal},
		agentjob.Spec{ID: "f-parked", Title: "f", Class: agentjob.ClassFix, Driver: agentjob.DriverLocal},
		agentjob.Spec{ID: "f-cloud", Title: "f", Class: agentjob.ClassFix, Driver: agentjob.DriverSonnet},
		agentjob.Spec{ID: "f-dep", Title: "f", Class: agentjob.ClassFix, Driver: agentjob.DriverLocal,
			DependsOn: []string{"f-done"}},
		agentjob.Spec{ID: "f-dep2", Title: "f", Class: agentjob.ClassFix, Driver: agentjob.DriverLocal,
			DependsOn: []string{"f-parked"}},
		agentjob.Spec{ID: "f-back", Title: "f", Class: agentjob.ClassFix, Driver: agentjob.DriverLocal},
	)
	if err := s.SetStatus("f-done", agentjob.State{Status: agentjob.Done}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStatus("f-parked", agentjob.State{Status: agentjob.Parked}); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkBackoff("f-back", agentjob.BackoffEngineDown+":local", now); err != nil {
		t.Fatal(err)
	}
	// f-dep's dependency f-done IS done, so it counts; f-dep2 waits on a
	// parked dep and f-back waits out its back-off — neither defers.
	if fixes := ReadyLocalFixes(s, now); len(fixes) != 1 || fixes[0].ID != "f-dep" {
		t.Fatalf("only the runnable fix counts, got %v", fixes)
	}

	// A runtime-hold back-off does not hide the fix: the hold is the
	// queue's own doing and the next poll clears it (mirrors
	// Store.LocalOutranksLoop).
	s = fixGateStore(t, agentjob.Spec{
		ID: "f-hold", Title: "f", Class: agentjob.ClassFix, Driver: agentjob.DriverLocal,
	})
	if err := s.MarkBackoff("f-hold", agentjob.BackoffRuntimeHold, now); err != nil {
		t.Fatal(err)
	}
	if fixes := ReadyLocalFixes(s, now); len(fixes) != 1 {
		t.Fatalf("a runtime-hold back-off must not hide the fix, got %v", fixes)
	}
}