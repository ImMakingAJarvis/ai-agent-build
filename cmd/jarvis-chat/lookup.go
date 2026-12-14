package main

import (
	"regexp"
	"strings"
)

// Inline web lookup for the Discord chat.
//
// The owner asked for the chatbot's "looking something up" experience to be
// better (job chat-1796889014-fec6): a question about the news used to come
// back either as nothing or as the brain's SCHEDULE scaffolding pasted at
// him, and the work went to the queue instead of being answered. The chat
// now searches the web itself before the brain answers, so a lookup is one
// round — results in, answer out — and the owner sees a typing indicator
// plus a short "looking up …" note while it runs.

// lookupIntentRe matches a message asking for information the chatbot does
// not hold locally: an explicit "look it up / search for / google", or a
// recency cue (news, today, latest, weather, who won …).
var lookupIntentRe = regexp.MustCompile(
	`(?i)\b(` +
		`look\s+(?:it|that|this|something|anything)\s+up|look\s+up|` +
		`search\s+(?:the\s+)?(?:web|online|internet)?|google|brave|find\s+out|` +
		`check\s+online|on\s+the\s+(?:web|internet)|` +
		`news|headline|weather|forecast|today|tonight|this\s+week|` +
		`latest|recent|currently|right\s+now|what\s+happened|` +
		`who\s+won|stock\s+price|price\s+of` +
		`)`)

// internalOnlyRe keeps questions about our own machine out of the web:
// "what happened in the queue today" is about this repo, not the internet,
// and web results for it are noise the brain would then cite.
var internalOnlyRe = regexp.MustCompile(
	`(?i)\b(?:our|we|repo|repository|pull\s+request|queue|commit|branch|` +
		`dashboard|kanban|plane|service|stack|job)\b`)

// lookupLeadRe strips the imperative lead-in off a message so the search
// query is the thing being asked about, not the request to look it up.
var lookupLeadRe = regexp.MustCompile(
	`(?i)^(?:(?:hey\s+)?jarvis[,:]\s*|` +
		`(?:please|can\s+you|could\s+you|would\s+you|do\s+you\s+know)\s+|` +
		`look\s+(?:it|that|this|something|anything)\s+up|look\s+up|` +
		`search\s+(?:the\s+)?(?:web|online|internet)?\s*for|` +
		`brave\s+search(?:\s+for)?|google\s+|find\s+out\s+|` +
		`check\s+online(?:\s+for)?|on\s+the\s+(?:web|internet)\s+for?\s*)`)

// looksLikeLookup reports whether a message needs a web search. An explicit
// "look it up / search for / google" always does — even when the message
// also names our own machinery — while a recency cue does not, if the
// message is plainly about this machine.
func looksLikeLookup(content string) bool {
	lower := strings.ToLower(content)
	if explicitSearchRe.MatchString(lower) {
		return true
	}
	if internalOnlyRe.MatchString(lower) {
		return false
	}
	return lookupIntentRe.MatchString(lower)
}

// explicitSearchRe is the "I want you to search" phrasing, checked before
// the internal-only guard so a named search engine always searches.
var explicitSearchRe = regexp.MustCompile(
	`(?i)\b(?:look\s+(?:it|that|this|something|anything)\s+up|look\s+up|` +
		`search\s+for|search\s+the\s+(?:web|internet|online)|google|brave)\b`)

// lookupQueryFor returns the query to search for, or "" when the message
// does not need a web lookup.
func lookupQueryFor(content string) string {
	if !looksLikeLookup(content) {
		return ""
	}
	q := strings.TrimSpace(content)
	for i := 0; i < 6; i++ {
		before := q
		q = strings.TrimSpace(lookupLeadRe.ReplaceAllString(q, ""))
		if q == before {
			break
		}
	}
	q = strings.Trim(q, " \t\r\n?!,.")
	if q == "" {
		// The whole message was the request ("look something up"): search
		// for the message itself rather than sending nothing.
		q = strings.TrimSpace(content)
	}
	if len(q) > 160 {
		q = strings.TrimSpace(q[:160])
	}
	return q
}
