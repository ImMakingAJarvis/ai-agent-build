// plan_test.go — the PlanReady view (card pq-3, parallel queue plan).
package agentjob

import (
	"testing"
	"time"
)

func openPlanStore(t *testing.T) *Store {
	t.Helper()
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	st, err := Open(DataDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	return st
}

func ingestPlan(t *testing.T, st *Store, sp Spec) {
	t.Helper()
	if _, err := st.Ingest(sp); err != nil {
		t.Fatal(err)
	}
}

// PlanReady answers with the runnable set — deps done, not_before passed,
// not task-runner owned — in the picker's group order (higher priority
// first inside a group), and never mutates the queue.
func TestPlanReadyFiltersAndOrders(t *testing.T) {
	st := openPlanStore(t)
	ingestPlan(t, st, Spec{ID: "pq-3a", Title: "a", Class: "feat", Priority: 5})
	ingestPlan(t, st, Spec{ID: "pq-3d", Title: "d", Class: "feat", Priority: 9, Tags: []string{TagNeedsBrain}})
	ingestPlan(t, st, Spec{ID: "pq-3b", Title: "b", Class: "feat", Priority: 5, DependsOn: []string{"pq-3a"}})
	ingestPlan(t, st, Spec{ID: "pq-3c", Title: "c", Class: "feat", Priority: 5})
	if err := st.MarkBackoff("pq-3c", "gpu busy", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	ingestPlan(t, st, Spec{ID: "plane-run_task-owned", Title: "owned", Class: "feat", Priority: 5})

	got, err := st.PlanReady()
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(got))
	for _, j := range got {
		ids = append(ids, j.ID)
	}
	want := map[string]bool{"pq-3a": true, "pq-3d": true} // needs-brain stays in: PlanReady is the raw picker view
	for _, id := range ids {
		if !want[id] {
			t.Errorf("%s must not be runnable (deps, back-off or owned)", id)
		}
		delete(want, id)
	}
	if len(want) > 0 {
		t.Errorf("runnable missing %v (got %v)", want, ids)
	}
	// Same group "pq": pq-3d (prio 9) before pq-3a (prio 5), List order.
	if len(ids) == 2 && ids[0] != "pq-3d" {
		t.Errorf("group order wrong: %v", ids)
	}
}

// A read-only view: planning must not claim, sweep or reorder the store.
func TestPlanReadyDoesNotMutate(t *testing.T) {
	st := openPlanStore(t)
	ingestPlan(t, st, Spec{ID: "pq-3e", Title: "e", Class: "feat", Priority: 5})
	ingestPlan(t, st, Spec{ID: "pq-3f", Title: "f", Class: "feat", Priority: 5, DependsOn: []string{"pq-3e"}})

	before, err := st.List()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.PlanReady(); err != nil {
		t.Fatal(err)
	}
	after, err := st.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(before) != len(after) {
		t.Fatalf("job count changed: %d → %d", len(before), len(after))
	}
	for i := range before {
		if before[i].Status != after[i].Status {
			t.Errorf("%s status changed: %s → %s", before[i].ID, before[i].Status, after[i].Status)
		}
	}
}