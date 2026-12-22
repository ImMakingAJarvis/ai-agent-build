// usermsg_test.go covers HandleUserMessage (chat-first card C1): the
// loop half of "wait for Nathan" — a user message takes a job waiting on
// its user back to ready, and leaves every other wait alone.
package loop

import (
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/perm"
)

// setUserWait puts the tick job into waiting on its user.
func setUserWait(t *testing.T, store *agentjob.Store, status, reason string) {
	t.Helper()
	if err := store.SetStatus(tickJobID, agentjob.State{Status: status, WaitReason: reason}); err != nil {
		t.Fatalf("set status %s/%s: %v", status, reason, err)
	}
}

func userWaitEnv(t *testing.T) (*Loop, *agentjob.Store) {
	t.Helper()
	l, store := newApprovalEnv(t, fake.New(1), perm.Rules{})
	setUserWait(t, store, agentjob.Waiting, agentjob.WaitUser)
	return l, store
}

// TestHandleUserMessageWakesAUserWait: the wait ends, the job is ready
// and it is back in the ready list — the tick can pick it up again.
func TestHandleUserMessageWakesAUserWait(t *testing.T) {
	l, store := userWaitEnv(t)
	if err := l.HandleUserMessage(tickJobID); err != nil {
		t.Fatalf("HandleUserMessage: %v", err)
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if j.Status != agentjob.Ready || j.State.WaitReason != "" {
		t.Errorf("status = %s/%q, want ready with no wait", j.Status, j.State.WaitReason)
	}
	if ids := readyIDs(l); len(ids) != 1 || ids[0] != tickJobID {
		t.Errorf("ready list = %v, want [%s] submitted back", ids, tickJobID)
	}
}

// TestHandleUserMessageIsIdempotent: a second message on an already
// ready job changes nothing (the same comment can reach the loop from
// the API and from the plane consumer).
func TestHandleUserMessageIsIdempotent(t *testing.T) {
	l, _ := userWaitEnv(t)
	if err := l.HandleUserMessage(tickJobID); err != nil {
		t.Fatalf("first: %v", err)
	}
	if err := l.HandleUserMessage(tickJobID); err != nil {
		t.Fatalf("second: %v", err)
	}
	if ids := readyIDs(l); len(ids) != 1 || ids[0] != tickJobID {
		t.Errorf("ready list = %v, want [%s] exactly once", ids, tickJobID)
	}
}

// TestHandleUserMessageLeavesOtherWaits: a job waiting on an operation,
// on a child or on the model keeps waiting — only the user wait ends.
func TestHandleUserMessageLeavesOtherWaits(t *testing.T) {
	for _, reason := range []string{agentjob.WaitOperation, agentjob.WaitChild, agentjob.WaitModel} {
		t.Run(reason, func(t *testing.T) {
			l, store := newApprovalEnv(t, fake.New(1), perm.Rules{})
			setUserWait(t, store, agentjob.Waiting, reason)
			if err := l.HandleUserMessage(tickJobID); err != nil {
				t.Fatalf("HandleUserMessage: %v", err)
			}
			j, err := store.Get(tickJobID)
			if err != nil {
				t.Fatalf("get: %v", err)
			}
			if j.Status != agentjob.Waiting || j.State.WaitReason != reason {
				t.Errorf("status = %s/%q, want it untouched", j.Status, j.State.WaitReason)
			}
		})
	}
}

// TestHandleUserMessageLeavesFinished: a done, failed or parked job is
// not revived by a message that lands after it finished.
func TestHandleUserMessageLeavesFinished(t *testing.T) {
	for _, status := range []string{agentjob.Done, agentjob.Failed, agentjob.Parked} {
		t.Run(status, func(t *testing.T) {
			l, store := newApprovalEnv(t, fake.New(1), perm.Rules{})
			setUserWait(t, store, status, "")
			if err := l.HandleUserMessage(tickJobID); err != nil {
				t.Fatalf("HandleUserMessage: %v", err)
			}
			j, err := store.Get(tickJobID)
			if err != nil {
				t.Fatalf("get: %v", err)
			}
			if j.Status != status {
				t.Errorf("status = %s, want %s untouched", j.Status, status)
			}
		})
	}
}
