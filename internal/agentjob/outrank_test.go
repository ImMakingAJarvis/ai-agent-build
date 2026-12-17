package agentjob

import (
	"testing"
	"time"
)

func outrankStore(t *testing.T, specs ...Spec) *Store {
	t.Helper()
	s, err := Open(t.TempDir())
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

// A local fix goes before loop builds; a local job of the same class and
// priority does not.
func TestLocalOutranksLoop(t *testing.T) {
	s := outrankStore(t,
		Spec{ID: "r1", Title: "r1", Driver: DriverLoop, Class: ClassBuild, Workspace: "/ws/r1"},
		Spec{ID: "f1", Title: "f1", Driver: DriverLocal, Class: ClassFix, Priority: 1000},
	)
	if !s.LocalOutranksLoop() {
		t.Fatal("local fix should outrank a loop build")
	}
	s = outrankStore(t,
		Spec{ID: "r1", Title: "r1", Driver: DriverLoop, Class: ClassBuild, Workspace: "/ws/r1"},
		Spec{ID: "b1", Title: "b1", Driver: DriverLocal, Class: ClassBuild},
	)
	if s.LocalOutranksLoop() {
		t.Fatal("equal band and priority: the loop keeps going")
	}
	s = outrankStore(t,
		Spec{ID: "f1", Title: "f1", Driver: DriverLocal, Class: ClassFix, Priority: 1000},
	)
	if s.LocalOutranksLoop() {
		t.Fatal("no loop work: nothing to yield")
	}
}

// A back-off for the runtime hold still counts; any other one does not.
func TestLocalOutranksLoopBackoff(t *testing.T) {
	s := outrankStore(t,
		Spec{ID: "r1", Title: "r1", Driver: DriverLoop, Class: ClassBuild, Workspace: "/ws/r1"},
		Spec{ID: "f1", Title: "f1", Driver: DriverLocal, Class: ClassFix},
	)
	set := func(reason string) {
		t.Helper()
		if err := s.MarkBackoff("f1", reason, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	set(BackoffRuntimeHold)
	if !s.LocalOutranksLoop() {
		t.Fatal("a runtime-hold back-off must not hide the fix")
	}
	set(BackoffEngineDown + ":local")
	if s.LocalOutranksLoop() {
		t.Fatal("an engine-down back-off hides the fix")
	}
}
