package errq

import "testing"

func TestIsQuotaError(t *testing.T) {
	for _, want := range []struct {
		text  string
		quota bool
	}{
		// The real failure text from jobdb-plan-1 & co, 2026-12-14.
		{"Fix error in jobdb-plan-1 (agent-round): exit status 1: API Error: 400 You have reached your specified API usage limits. API Error: 400 You have reached your specified API usage limits. You will regain access on 2027-01-01 at 00:00 UTC.", true},
		{"API Error: 400 You have reached your specified API usage limits.", true},
		{"Error: quota exceeded for organization", true},
		{"exceeded your usage limit for claude-opus", true},
		{"Out of cloud quota for this billing period", true},
		{"credit balance is too low", true},
		// Ordinary failures must NOT match — the banner would cry quota
		// on every blip.
		{"exit status 1: build failed: cannot find package", false},
		{"HTTP 401 unauthorized", false},
		{"HTTP 429 too many requests", false}, // transient, not quota
		{"connection refused", false},
		{"", false},
	} {
		if got := IsQuotaError(want.text); got != want.quota {
			t.Errorf("IsQuotaError(%q) = %v, want %v", want.text, got, want.quota)
		}
	}
}

func TestQuotaResetDate(t *testing.T) {
	if got := QuotaResetDate("API Error: 400 ... regain access on 2027-01-01 at 00:00 UTC."); got != "2027-01-01" {
		t.Errorf("QuotaResetDate = %q, want 2027-01-01", got)
	}
	if got := QuotaResetDate("disk full"); got != "" {
		t.Errorf("QuotaResetDate = %q, want \"\"", got)
	}
}
