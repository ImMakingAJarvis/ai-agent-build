package planner

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

// Page is the designer's answer for one web page: the decisions in words and
// a mock-up the worker starts from.
type Page struct {
	Name  string `json:"name"`
	Notes string `json:"notes"` // Layout, Colours, Spacing, Type
	HTML  string `json:"html"`
}

var (
	pageNameRe  = regexp.MustCompile(`^[a-z][a-z0-9-]{1,40}$`)
	htmlBlockRe = regexp.MustCompile("(?s)```html\\s*\n(.*?)\n?```")
	// externalRe is a script, style or image the page would fetch: a mock-up
	// has to look the same with no network.
	externalRe = regexp.MustCompile(`(?i)(<script[^>]+src|<link[^>]+href|<img[^>]+src|@import|url\()\s*=?\s*["'(]?\s*(url\()?["']?(https?:)?//`)
)

// designSections are the decisions a page design must state.
var designSections = []string{"Layout", "Colours", "Spacing", "Type"}

const (
	maxDesignTries  = 3
	maxDesignTokens = 20_000
)

// ParsePage splits a designer reply and says what is missing.
func ParsePage(reply string) (Page, error) {
	html, err := ParseMockup(reply)
	if err != nil {
		return Page{}, err
	}
	loc := htmlBlockRe.FindStringIndex(reply)
	notes := strings.TrimSpace(reply)
	if loc != nil {
		notes = strings.TrimSpace(reply[:loc[0]] + reply[loc[1]:])
	}
	for _, s := range designSections {
		if !regexp.MustCompile(`(?mi)^#+\s*` + s + `\b`).MatchString(notes) {
			return Page{}, fmt.Errorf("the section \"## %s\" is missing", s)
		}
	}
	return Page{Notes: notes, HTML: html}, nil
}

// ParseMockup takes the HTML document out of a reply and checks that it
// stands alone.
func ParseMockup(reply string) (string, error) {
	html := ""
	if m := htmlBlockRe.FindStringSubmatch(reply); m != nil {
		html = m[1]
	} else if i := strings.Index(strings.ToLower(reply), "<!doctype html"); i >= 0 {
		html = reply[i:]
	}
	low := strings.ToLower(html)
	switch {
	case html == "":
		return "", fmt.Errorf("there is no ```html block with a full document")
	case !strings.Contains(low, "<html") || !strings.Contains(low, "</html>"):
		return "", fmt.Errorf("the HTML is not a complete document (it must end with </html>)")
	case !strings.Contains(low, "<style"):
		return "", fmt.Errorf("the HTML has no <style> block")
	case externalRe.MatchString(html):
		return "", fmt.Errorf("the HTML loads something from the network; keep everything inline")
	}
	return strings.TrimSpace(html) + "\n", nil
}

// DesignPage asks the designer model for one page.
func DesignPage(ctx context.Context, m LLM, rules, name, brief string) (Page, error) {
	msgs := []Message{{Role: "system", Content: rules}, {Role: "user", Content: "Page: " + name + "\n\n" + brief}}
	var last error
	for range maxDesignTries {
		r, err := m.Chat(ctx, msgs, nil, maxDesignTokens)
		if err != nil {
			return Page{}, err
		}
		p, err := ParsePage(r.Content)
		if err == nil {
			p.Name = name
			return p, nil
		}
		if r.FinishReason == "length" {
			err = fmt.Errorf("the answer was cut off at %d tokens; send a shorter page", maxDesignTokens)
		}
		last = err
		msgs = append(msgs, Message{Role: "assistant", Content: r.Content},
			Message{Role: "user", Content: "Not usable yet: " + err.Error() + ". Send the whole answer again, corrected."})
	}
	return Page{}, fmt.Errorf("the designer gave no usable page after %d tries: %w", maxDesignTries, last)
}

// Mockup asks a model for one stand-alone page: a side of the blind
// comparison (internal/mockups). Both models get the same words and tries.
func Mockup(ctx context.Context, m LLM, rules, brief string) (string, error) {
	msgs := []Message{{Role: "system", Content: rules}, {Role: "user", Content: brief}}
	var last error
	for range maxDesignTries {
		r, err := m.Chat(ctx, msgs, nil, maxDesignTokens)
		if err != nil {
			return "", err
		}
		html, err := ParseMockup(r.Content)
		if err == nil {
			return html, nil
		}
		if r.FinishReason == "length" {
			err = fmt.Errorf("the answer was cut off at %d tokens; send a shorter page", maxDesignTokens)
		}
		last = err
		msgs = append(msgs, Message{Role: "assistant", Content: r.Content},
			Message{Role: "user", Content: "Not usable yet: " + err.Error() + ". Send the whole page again, corrected."})
	}
	return "", fmt.Errorf("no usable page after %d tries: %w", maxDesignTries, last)
}
