package main

import (
	"errors"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/chat"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

func testTokenFn(toks map[string]string) func(string) (string, error) {
	return func(name string) (string, error) {
		tok, ok := toks[name]
		if !ok {
			return "", errors.New("secret not found: " + name)
		}
		return tok, nil
	}
}

func TestPlanBotsRecordWins(t *testing.T) {
	us := []users.User{
		{ID: users.DefaultOwner, Role: users.RoleOwner, DiscordUserID: "111", Bot: &users.Bot{Name: "owner", Secret: "owner-bot"}},
		{ID: "alice", Role: users.RoleMember, DiscordUserID: "222", Bot: &users.Bot{Name: "alice", Secret: "alice-bot"}},
		{ID: "bob", Role: users.RoleMember, DiscordUserID: "333", Bot: &users.Bot{Name: "bob", Secret: "ghost-bot"}},
	}
	want, errs := planBots(us, "legacy-tok", "999", testTokenFn(map[string]string{
		"owner-bot": "owner-tok",
		"alice-bot": "alice-tok",
	}))
	if len(want) != 2 {
		t.Fatalf("want owner+alice, got %d: %v", len(want), want)
	}
	o := want[users.DefaultOwner]
	if o.token != "owner-tok" || o.ownerID != "111" {
		t.Errorf("owner = %+v", o)
	}
	if want["alice"].token != "alice-tok" || want["alice"].ownerID != "222" {
		t.Errorf("alice = %+v", want["alice"])
	}
	if len(errs) != 1 {
		t.Fatalf("errs = %v, want one (bob's missing secret)", errs)
	}
}

func TestPlanBotsLegacyFallback(t *testing.T) {
	// No record carries a secret: the legacy env bot covers the default owner only.
	us := []users.User{
		{ID: users.DefaultOwner, Role: users.RoleOwner, DiscordUserID: "111"},
		{ID: "alice", Role: users.RoleMember}, // no bot, no discord id
	}
	want, errs := planBots(us, "legacy-tok", "999", testTokenFn(nil))
	o, ok := want[users.DefaultOwner]
	if len(want) != 1 || !ok || o.token != "legacy-tok" || o.ownerID != "999" {
		t.Fatalf("want only the legacy default-owner bot, got %+v", want)
	}
	if len(errs) != 0 {
		t.Errorf("errs = %v, want none", errs)
	}
}

func TestPlanBotsDisabled(t *testing.T) {
	us := []users.User{
		{ID: "alice", Role: users.RoleMember, DiscordUserID: "222", Bot: &users.Bot{Secret: "alice-bot"}, Disabled: true},
	}
	want, _ := planBots(us, "", "", testTokenFn(map[string]string{"alice-bot": "alice-tok"}))
	if len(want) != 0 {
		t.Fatalf("disabled user must not get a bot, got %+v", want)
	}
}

func TestOwnerOnlyCommand(t *testing.T) {
	for _, c := range []string{"!pause", "  !restart-service", "!automode on", "!keepgoing", "!fixnow", "!opus do x", "!igpu task", "!review 3"} {
		if !ownerOnlyCommand(c) {
			t.Errorf("ownerOnlyCommand(%q) = false, want true", c)
		}
	}
	for _, c := range []string{"hello", "!build add a thing", "!fix the tests", "!photo a cat", "!photonow", ""} {
		if ownerOnlyCommand(c) {
			t.Errorf("ownerOnlyCommand(%q) = true, want false", c)
		}
	}
}

func TestHistoryStorePerUser(t *testing.T) {
	hs := newHistoryStore()
	hs.Append(users.DefaultOwner, "q1", "a1")
	hs.Append("alice", "q2", "a2")
	if n := hs.Recent(users.DefaultOwner); len(n) != 2 || n[0].Content != "q1" || n[1].Content != "a1" {
		t.Errorf("owner history = %v", n)
	}
	if a := hs.Recent("alice"); len(a) != 2 || a[0].Content != "q2" {
		t.Errorf("alice history = %v", a)
	}
	if e := hs.Recent("bob"); len(e) != 0 {
		t.Errorf("bob history = %v, want empty", e)
	}
}

func TestRateLimiter(t *testing.T) {
	r := newRateLimiter(brainRatePerMin)
	for i := 0; i < brainRatePerMin; i++ {
		ok, notice := r.allow("alice")
		if !ok || notice {
			t.Fatalf("message %d should pass quietly", i)
		}
	}
	ok, notice := r.allow("alice")
	if ok || !notice {
		t.Errorf("over the limit: ok=%v notice=%v, want false/true", ok, notice)
	}
	ok, notice = r.allow("alice")
	if ok || notice {
		t.Errorf("second over-limit message: ok=%v notice=%v, want false/false (one notice per minute)", ok, notice)
	}
	if ok, _ := r.allow(users.DefaultOwner); !ok {
		t.Error("other users are not rate limited by alice's burst")
	}
}

func TestMemScope(t *testing.T) {
	if got := memScope(users.User{ID: users.DefaultOwner, Role: users.RoleOwner}); got != "" {
		t.Errorf("owner role scope = %q, want empty", got)
	}
	if got := memScope(users.User{ID: "alice", Role: users.RoleMember}); got != "alice" {
		t.Errorf("member scope = %q, want alice", got)
	}
	in := chat.Incoming{Owner: "", OwnerRole: users.RoleMember}
	if got := memScopeOwner(in); got != users.DefaultOwner {
		t.Errorf("empty member scope = %q, want %s", got, users.DefaultOwner)
	}
}
