package dashboard

import "regexp"

// loopbackEngineAddress matches the engine endpoint recorded by older rounds.
// Keep the match narrow: other loopback services and other ports remain useful
// diagnostic text and are not rewritten here.
var loopbackEngineAddress = regexp.MustCompile(`(?i)(?:https?://)?\b(?:localhost|127\.0\.0\.1):11434\b`)

const historicalLoopbackEngine = "historical loopback engine endpoint (port 11434)"

// errorTextForDisplay labels an old loopback engine endpoint without making it
// look like a reachable LAN URL. The brain listens on loopback only, so
// replacing the host with 111.1.2.27 would advertise an endpoint the owner
// cannot dial. Stored errors and summaries are left untouched; callers apply
// this only to the text they render.
func errorTextForDisplay(s string) string {
	return loopbackEngineAddress.ReplaceAllString(s, historicalLoopbackEngine)
}
