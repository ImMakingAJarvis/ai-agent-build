package main

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

func TestHistoryMessageLimit(t *testing.T) {
	t.Setenv("JARVIS_CHAT_HISTORY_MESSAGES", "4")
	hs := newHistoryStore()
	for i := 0; i < 4; i++ {
		hs.Append(users.DefaultOwner, fmt.Sprintf("user %d", i), fmt.Sprintf("answer %d", i))
	}

	got := hs.Recent(users.DefaultOwner)
	want := []string{"user 2", "answer 2", "user 3", "answer 3"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("history = %v, want the last four messages %v", got, want)
	}
}

func TestHistoryMessageLimitKeepsCompletePairs(t *testing.T) {
	t.Setenv("JARVIS_CHAT_HISTORY_MESSAGES", "3")
	hs := newHistoryStore()
	for i := 0; i < 3; i++ {
		hs.Append(users.DefaultOwner, fmt.Sprintf("user %d", i), fmt.Sprintf("answer %d", i))
	}

	got := hs.Recent(users.DefaultOwner)
	if len(got) != 2 {
		t.Fatalf("history has %d messages, want one complete pair within the limit of three", len(got))
	}
	if got[0] != "user 2" || got[1] != "answer 2" {
		t.Fatalf("history = %v, want the newest complete exchange", got)
	}
}

func TestHistoryMessageLimitInvalidValueUsesDefault(t *testing.T) {
	t.Setenv("JARVIS_CHAT_HISTORY_MESSAGES", "1")
	if got := historyMessageLimit(); got != maxHistoryMessages {
		t.Fatalf("limit = %d, want default %d", got, maxHistoryMessages)
	}
}
