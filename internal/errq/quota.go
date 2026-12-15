// Quota detection for the error queue (improve job
// cloud-quota-outage-fallback, 2026-12-14): seven jobs failed in a day
// with the cloud API's "usage limits" error and nothing in the stack
// named it — the Errors page showed the raw text among everything else.
// IsQuotaError tells a cloud-quota refusal apart from an ordinary job
// failure so the dashboard (and a future fallback rule) can flag it.
package errq

import (
	"regexp"
	"strings"
)

// reQuota matches the cloud API's quota refusals as seen in real failure
// text (jobdb-plan-1, fix-*-plan-1-* et al, 2026-12-14):
//
//	API Error: 400 You have reached your specified API usage limits.
//	You will regain access on 2027-01-01 at 00:00 UTC.
//
// and the provider-shaped variants worth catching too. Deliberately
// narrow: a transient 429 or an ordinary HTTP error must NOT match, or
// the banner would cry quota on every blip.
var reQuota = regexp.MustCompile(`(?i)api usage limits|quota exceeded|exceeded your (current )?(usage|spend) limit|out of (cloud )?quota|credit (balance )?(is )?(too low|depleted)`)

// reQuotaReset pulls the "regain access on YYYY-MM-DD" clause out of the
// error text so the operator sees when the cloud driver comes back.
var reQuotaReset = regexp.MustCompile(`(?i)regain access on (\d{4}-\d{2}-\d{2})`)

// IsQuotaError reports whether error text is a cloud API quota refusal
// (the driver is out of quota, not the job's fault).
func IsQuotaError(s string) bool {
	return reQuota.MatchString(strings.TrimSpace(s))
}

// QuotaResetDate returns the "regain access on" date from quota error
// text, or "" when the text carries none.
func QuotaResetDate(s string) string {
	if m := reQuotaReset.FindStringSubmatch(s); m != nil {
		return m[1]
	}
	return ""
}
