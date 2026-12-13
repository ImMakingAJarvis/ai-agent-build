package main

import "testing"

func TestLooksLikeLookup(t *testing.T) {
	yes := []string{
		"Any SpaceX news?",
		"Look up some info from today",
		"What is one thing that happened in the world today?",
		"search for the latest Rust release",
		"what's the weather in Seattle",
		"who won the game last night",
	}
	no := []string{
		"what did we do today",
		"is the queue empty",
		"restart the dashboard service",
		"hello",
		"explain what MTP is",
	}
	for _, s := range yes {
		if !looksLikeLookup(s) {
			t.Errorf("want lookup for %q", s)
		}
	}
	for _, s := range no {
		if looksLikeLookup(s) {
			t.Errorf("want no lookup for %q", s)
		}
	}
}

func TestLookupQueryStripsTheLeadIn(t *testing.T) {
	cases := map[string]string{
		"Look up some info from today":        "some info from today",
		"please search for SpaceX news":       "SpaceX news",
		"Can you google the MTP head setting": "the MTP head setting",
		"Any SpaceX news?":                    "Any SpaceX news",
	}
	for in, want := range cases {
		if got := lookupQueryFor(in); got != want {
			t.Errorf("lookupQueryFor(%q) = %q, want %q", in, got, want)
		}
	}
	if got := lookupQueryFor("what did we do today"); got != "" {
		t.Errorf("internal question should not search, got %q", got)
	}
}
