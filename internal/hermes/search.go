package hermes

import (
	"context"
	"log"
)

// Lookup runs the web search chain for a query and returns the formatted
// results: Brave when a key is configured, then the DuckDuckGo
// instant-answer API, then Wikipedia. An empty string with a nil error
// means "no backend had anything for this query".
//
// It is the single search entry point for the package: the web_search
// action and the Discord chat path (which looks things up inline, so a
// question about the news is answered in the round instead of becoming a
// queued job) both go through it.
func Lookup(ctx context.Context, query string) (string, error) {
	// Brave first when a key is configured (BRAVE_API_KEY env — mirrored
	// from the dashboard secret in agent.env — or the secret store mount).
	// It returns real web results; the DuckDuckGo instant-answer API often
	// comes back empty for open questions. Any Brave failure or empty hit
	// set falls through to the keyless backends below.
	if key := BraveAPIKey(); key != "" {
		braveResult, err := SearchBrave(ctx, query, key)
		if err != nil {
			log.Printf("hermes: brave search failed: %v", err)
		} else if braveResult != "" {
			return braveResult, nil
		}
	}

	// Try DuckDuckGo instant answer API next (fast, no auth needed).
	ddgResult, err := searchDuckDuckGo(query)
	if err != nil {
		return "", err
	}
	if ddgResult != "" {
		return ddgResult, nil
	}

	// Fallback: Wikipedia search.
	wikiResult, err := searchWikipedia(query)
	if err != nil {
		return "", err
	}
	return wikiResult, nil
}