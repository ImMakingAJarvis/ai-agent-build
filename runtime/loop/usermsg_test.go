// usermsg_test.go covers HandleUserMessage (card C1, epic Chat-first and
// async waits): a job waiting on the user wakes back to ready and is
// submitted, every other state — a job waiting on an operation, a ready
// job, a finished job — is unchanged, and the wake is a one-shot (a
// repeated call is the same no-op nil).
package loop

import (
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
)

// setUserWait writes j's state onto the store (the park the API's
// message endpoint would arrive at).
func setUserWait(t *testing.T, store *agentjob.Store, st agentjob.State) {
	t.Helper()
	if err := store.SetStatus(tickJobID, st); err != nil {
		t.Fatal(err)
	}
}

// TestHandleUserMessageWakesWaitingJob is the card's named acceptance
// test: a job in waiting with WaitReason user wakes to ready and is
// submitted onto the ready list; a job waiting on an operation is
// unchanged.
func TestHandleUserMessageWakesWaitingJob(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newTickEnv(t, eng)

	// A job waiting on the user: the wake makes it ready and submits it.
	setUserWait(t, store, agentjob.State{
		Status:     agentjob.Waiting,
		WaitReason: agentjob.WaitUser,
	})
	if err := l.HandleUserMessage(tickJobID); err != nil {
		t.Fatalf("HandleUserMessage: %v", err)
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Ready {
		t.Errorf("status = %q, want %s", j.Status, agentjob.Ready)
	}
	if j.WaitReason != "" {
		t.Errorf("wait_reason = %q, want empty (the wait is over)", j.WaitReason)
	}
	l.mu.Lock()
	ready := make([]string, len(l.ready))
	copy(ready, l.ready)
	l.mu.Unlock()
	if len(ready) != 1 || ready[0] != tickJobID {
		t.Errorf("ready list = %v, want [%s] (the job was submitted)", ready, tickJobID)
	}

	// A repeated call is the same no-op: the wake already cleared the
	// wait, and the job stays where it is.
	if err := l.HandleUserMessage(tickJobID); err != nil {
		t.Fatalf("second HandleUserMessage: %v, want the no-op nil", err)
	}
	j, err = store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Ready {
		t.Errorf("status after the second call = %q, want %s", j.Status, agentjob.Ready)
	}

	// A job waiting on an operation is unchanged.
	setUserWait(t, store, agentjob.State{
		Status:     agentjob.Waiting,
		WaitReason: agentjob.WaitOperation,
	})
	if err := l.HandleUserMessage(tickJobID); err != nil {
		t.Fatalf("HandleUserMessage on an op wait: %v", err)
	}
	j, err = store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Waiting || j.WaitReason != agentjob.WaitOperation {
		t.Errorf("state = (%q, %q), want unchanged (%s, %s)",
			j.Status, j.WaitReason, agentjob.Waiting, agentjob.WaitOperation)
	}

	// A finished job never changes (lifecycle rule 1).
	setUserWait(t, store, agentjob.State{Status: agentjob.Done})
	if err := l.HandleUserMessage(tickJobID); err != nil {
		t.Fatalf("HandleUserMessage on a done job: %v", err)
	}
	j, err = store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Done {
		t.Errorf("status = %q, want %s (finished is finished)", j.Status, agentjob.Done)
	}
}
