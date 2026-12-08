// waiting_test.go covers the SnapshotWaiting hook (card
// m7-2e-loop-waiting-hook, M7.2e): the loop tells the snapshot budget
// when a job parks on the owner's approval (true) and when the approval
// is decided (false), so the budget can evict a waiting task's snapshot
// before less recently used ones. The loop never imports snaptier — the
// one function field is the whole interface.
package loop

import (
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/perm"
)

// waitingCall is one SnapshotWaiting hook call: who, whether the job
// waits on its approval, and the status the store already showed when
// the hook fired (the status write must have landed first).
type waitingCall struct {
	jobID  string
	wait   bool
	status string
}

// waitingEnv is newApprovalEnv with a recording SnapshotWaiting hook
// installed; the calls accumulate in the returned slice.
func waitingEnv(t *testing.T) (*Loop, *agentjob.Store, *fake.Engine, *[]waitingCall) {
	t.Helper()
	eng := fake.New(1)
	l, store := newApprovalEnv(t, eng, perm.Rules{}, captureTool{name: "read_file"})
	rec := &[]waitingCall{}
	l.deps.SnapshotWaiting = func(jobID string, waiting bool) {
		var status string
		if j, err := store.Get(jobID); err == nil {
			status = j.Status
		}
		*rec = append(*rec, waitingCall{jobID: jobID, wait: waiting, status: status})
	}
	return l, store, eng, rec
}

// TestParkCallsSnapshotWaiting: a park on the owner's approval tells the
// snapshot budget — the hook is called once with true, and only after
// the status write: the store already shows the park when it fires.
func TestParkCallsSnapshotWaiting(t *testing.T) {
	l, store, eng, rec := waitingEnv(t)
	parkJob(t, l, store, eng)
	if len(*rec) != 1 || (*rec)[0] != (waitingCall{tickJobID, true, agentjob.Waiting}) {
		t.Fatalf("SnapshotWaiting calls = %+v, want one (%s, true, status %s)",
			*rec, tickJobID, agentjob.Waiting)
	}
}

// TestApprovalDecidedClearsWaiting: a decided approval tells the budget
// the wait is over — the hook is called once with false, on both the
// approved and the denied path.
func TestApprovalDecidedClearsWaiting(t *testing.T) {
	for _, tc := range []struct {
		name    string
		approve bool
	}{
		{"approved", true},
		{"denied", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l, store, eng, rec := waitingEnv(t)
			parkJob(t, l, store, eng)
			*rec = (*rec)[:0] // the park already told it true
			decideAndAct(t, store, l, tc.approve, "decided")
			if len(*rec) != 1 || (*rec)[0].jobID != tickJobID || (*rec)[0].wait {
				t.Fatalf("SnapshotWaiting calls = %+v, want one (%s, false)",
					*rec, tickJobID)
			}
		})
	}
}

// TestApprovalNoOpNoCall: the decision path tells the budget nothing
// when it changes nothing — a pending approval has no decision to act,
// and a decided approval whose job is done lapses with the job.
func TestApprovalNoOpNoCall(t *testing.T) {
	t.Run("pending", func(t *testing.T) {
		l, store, eng, rec := waitingEnv(t)
		parkJob(t, l, store, eng)
		*rec = (*rec)[:0] // the park already told it true
		aps, err := store.Approvals(tickJobID)
		if err != nil || len(aps) != 1 {
			t.Fatalf("approvals = %d (err %v), want 1", len(aps), err)
		}
		if err := l.HandleApprovalDecided(tickJobID, aps[0].ID); err == nil {
			t.Fatal("HandleApprovalDecided on a pending approval = nil, want an error")
		}
		if len(*rec) != 0 {
			t.Fatalf("SnapshotWaiting calls = %+v, want none", *rec)
		}
	})
	t.Run("job done", func(t *testing.T) {
		l, store, eng, rec := waitingEnv(t)
		parkJob(t, l, store, eng)
		*rec = (*rec)[:0] // the park already told it true
		aps, err := store.Approvals(tickJobID)
		if err != nil || len(aps) != 1 {
			t.Fatalf("approvals = %d (err %v), want 1", len(aps), err)
		}
		if ok, err := store.DecideApproval(tickJobID, aps[0].ID, aps[0].Hash, "owner", "ok", true); err != nil || !ok {
			t.Fatalf("DecideApproval: ok=%v err=%v", ok, err)
		}
		// The job finished after the decision was recorded: the
		// decision lapses with it.
		j, err := store.Get(tickJobID)
		if err != nil {
			t.Fatal(err)
		}
		st := j.State
		st.Status = agentjob.Done
		if err := store.SetStatus(tickJobID, st); err != nil {
			t.Fatal(err)
		}
		if err := l.HandleApprovalDecided(tickJobID, aps[0].ID); err != nil {
			t.Fatalf("HandleApprovalDecided for a done job: %v, want the no-op nil", err)
		}
		if len(*rec) != 0 {
			t.Fatalf("SnapshotWaiting calls = %+v, want none", *rec)
		}
	})
}

// TestNilHookNoPanic: both paths run unchanged when the field is unset
// — the park and a decided approval.
func TestNilHookNoPanic(t *testing.T) {
	eng := fake.New(1)
	l, store := newApprovalEnv(t, eng, perm.Rules{},
		captureTool{name: "read_file", gotCh: make(chan ops.Call, 1)})
	parkJob(t, l, store, eng)
	decideAndAct(t, store, l, true, "ok")
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Waiting || j.WaitReason != agentjob.WaitOperation {
		t.Errorf("job = %q (wait_reason %q), want waiting on the op",
			j.Status, j.WaitReason)
	}
}
