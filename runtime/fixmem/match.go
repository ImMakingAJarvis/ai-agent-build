package fixmem

import (
	"sort"
	"strings"
	"unicode"
)

// maxSymptomRunes is how many runes Normalize keeps: a symptom longer than
// this is clipped, so a very long reviewer quote cannot swamp the matching
// (card l2-3-match).
const maxSymptomRunes = 200

// minOverlap is the lowest Jaccard overlap a record may have against the
// query for Match to keep it as a hint.
const minOverlap = 0.2

// stopwords is the fixed set of words tokens drops: they carry no signal
// about what was wrong (card l2-3-match).
var stopwords = map[string]bool{
	"the": true, "a": true, "an": true, "is": true, "are": true,
	"was": true, "were": true, "in": true, "on": true, "at": true,
	"to": true, "of": true, "for": true, "and": true, "or": true,
	"not": true, "no": true, "do": true, "does": true, "did": true,
	"it": true, "its": true, "this": true, "that": true, "with": true,
	"by": true, "from": true, "as": true, "be": true, "has": true,
	"have": true, "had": true, "will": true, "would": true,
	"should": true, "could": true, "can": true, "may": true,
	"might": true, "must": true, "than": true, "then": true,
	"so": true, "such": true, "per": true, "via": true,
	"about": true, "into": true, "over": true, "under": true,
}

// Normalize prepares a symptom for matching and for storage: lowercased,
// every whitespace run collapsed to a single space (and leading/trailing
// space dropped), and clipped to maxSymptomRunes runes.
func Normalize(symptom string) string {
	s := strings.Join(strings.Fields(strings.ToLower(symptom)), " ")
	r := []rune(s)
	if len(r) > maxSymptomRunes {
		r = r[:maxSymptomRunes]
	}
	return string(r)
}

// tokens splits s into the words Match compares: lowercased, split on every
// non-letter, with tokens shorter than 2 runes and the fixed stopword set
// dropped. Duplicates are kept as they occur; Match builds the sets.
func tokens(s string) []string {
	var out []string
	for _, f := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r)
	}) {
		if len(f) < 2 || stopwords[f] {
			continue
		}
		out = append(out, f)
	}
	return out
}

// tokenSet turns tokens into the set Match scores with.
func tokenSet(ts []string) map[string]bool {
	m := make(map[string]bool, len(ts))
	for _, t := range ts {
		m[t] = true
	}
	return m
}

// Match returns the records whose symptom overlaps the query best, as hints
// for a fix child — never truth, and the child verifies each before relying
// on it. The score of a record is the Jaccard overlap of its normalized
// symptom's token set against the query's: shared tokens divided by the
// union of both sets. Records scoring at least minOverlap are kept, sorted
// by score descending, then Confidence descending, then UpdatedAt
// descending, and the first n are returned. n at or below 0 returns nil; a
// query with no tokens returns nil.
func Match(records []Record, symptom string, n int) []Record {
	if n <= 0 {
		return nil
	}
	q := tokenSet(tokens(Normalize(symptom)))
	if len(q) == 0 {
		return nil
	}
	type scored struct {
		rec   Record
		score float64
	}
	var matches []scored
	for _, rec := range records {
		rs := tokenSet(tokens(Normalize(rec.Symptom)))
		if len(rs) == 0 {
			continue
		}
		shared, union := 0, len(q)
		for t := range rs {
			if q[t] {
				shared++
			} else {
				union++
			}
		}
		score := float64(shared) / float64(union)
		if score >= minOverlap {
			matches = append(matches, scored{rec: rec, score: score})
		}
	}
	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].score != matches[j].score {
			return matches[i].score > matches[j].score
		}
		if matches[i].rec.Confidence != matches[j].rec.Confidence {
			return matches[i].rec.Confidence > matches[j].rec.Confidence
		}
		return matches[i].rec.UpdatedAt.After(matches[j].rec.UpdatedAt)
	})
	out := make([]Record, 0, len(matches))
	for _, m := range matches {
		out = append(out, m.rec)
	}
	if len(out) > n {
		out = out[:n]
	}
	return out
}