package planner

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/planworker"
)

// Card is a task as the planner writes it. It is stricter than
// planworker.Task: the steps are a list, so a card without steps cannot be
// written at all.
type Card struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	Goal      string   `json:"goal"`
	Files     []string `json:"files"`
	Steps     []string `json:"steps"`
	Check     string   `json:"check"`
	Size      string   `json:"size"`
	DependsOn []string `json:"depends_on"`
	Page      string   `json:"page"` // the mock-up this card builds to
	Tags      []string `json:"tags"`
}

const (
	maxCardFiles = 5
	minCardSteps = 2
	minStepChars = 20
)

var (
	cardIDRe = regexp.MustCompile(`^[a-z][a-z0-9-]{1,48}$`)
	// vagueRe is wording that leaves the decision to the executor, which is a
	// small model that sees only the card.
	vagueRe = regexp.MustCompile(`(?i)\b(as needed|as necessary|if necessary|as appropriate|where appropriate|appropriately|etc\.?|and so on|and similar|tbd|todo|figure out|look into|investigate|explore options|decide (how|what|which|whether)|some kind of|various|clean ?up|make it (better|nice|work)|handle edge cases|properly)(\W|$)`)
	// checkRe is what a check may start with: one command, not prose ("make it
	// work" and "test that ..." are prose).
	checkRe = regexp.MustCompile(`^([A-Z_]+=\S+ )*(go (test|vet|build|run)|python3?|bash|sh|node|npm|npx|make [\w-]+$|grep|rg|test -|jq|curl|gofmt|\./|scripts/)`)
	// broadCheckRe passes whatever the task did, so it proves nothing about it.
	broadCheckRe = regexp.MustCompile(`^go (test|vet|build) \./\.\.\.$`)
	unsafeRe     = regexp.MustCompile(`(?i)\b(sudo|git push|gh pr|docker (restart|stop|rm|compose)|systemctl)\b`)
)

// CheckCard returns what is wrong with a card, or nil. have is the cards
// already accepted and pages the mock-ups made so far.
func CheckCard(repo string, c Card, have []Card, pages []string) []string {
	var bad []string
	add := func(f string, a ...any) { bad = append(bad, fmt.Sprintf(f, a...)) }

	if !cardIDRe.MatchString(c.ID) {
		add("id %q must be short kebab-case", c.ID)
	}
	if len(strings.TrimSpace(c.Title)) < 8 {
		add("title must say what the task delivers")
	}
	if len(strings.TrimSpace(c.Goal)) < 40 {
		add("goal must say, in a sentence or two, what is different when the task is done")
	}
	if c.Size != "S" && c.Size != "M" {
		add("size must be S or M; split anything bigger")
	}
	made := map[string]bool{} // directories earlier cards create
	for _, h := range have {
		for _, f := range h.Files {
			made[filepath.Dir(f)] = true
		}
	}
	switch {
	case len(c.Files) == 0:
		add("files is empty: name every file the task edits or creates")
	case len(c.Files) > maxCardFiles:
		add("%d files is too many for one task (at most %d): split it", len(c.Files), maxCardFiles)
	}
	for _, f := range c.Files {
		if !filepath.IsLocal(f) || strings.ContainsAny(f, "*? ") || strings.HasSuffix(f, "/") {
			add("file %q must be one path relative to the repository root", f)
			continue
		}
		if _, err := os.Stat(filepath.Join(repo, f)); err == nil {
			continue
		}
		dir := filepath.Dir(f)
		if _, err := os.Stat(filepath.Join(repo, dir)); err != nil && !made[dir] {
			// A new package is fine, a guessed path is not: its parent must exist.
			if _, err := os.Stat(filepath.Join(repo, filepath.Dir(dir))); err != nil {
				add("file %q: neither it nor its directory exists; look up the real path", f)
			}
		}
	}
	if len(c.Steps) < minCardSteps {
		add("give at least %d steps", minCardSteps)
	}
	for i, s := range c.Steps {
		if len(strings.TrimSpace(s)) < minStepChars {
			add("step %d is too short to follow: name the function, type or key and what it does", i+1)
		}
		if m := vagueRe.FindString(s); m != "" {
			add("step %d says %q: make that decision and write it down", i+1, strings.TrimSpace(m))
		}
	}
	if m := vagueRe.FindString(c.Title + " " + c.Goal); m != "" {
		add("the goal says %q: say exactly what changes", strings.TrimSpace(m))
	}
	check := strings.TrimSpace(c.Check)
	switch {
	case check == "" || strings.Contains(check, "\n"):
		add("check must be one command on one line")
	case !checkRe.MatchString(check):
		add("check %q is not a command that can be run (go test, python3 -m, bash, grep, ...)", check)
	case broadCheckRe.MatchString(check):
		add("check %q passes without this task: name the package and the test", check)
	case unsafeRe.MatchString(check):
		add("check %q must not deploy, push or restart anything", check)
	}
	for _, h := range have {
		if h.ID == c.ID {
			add("id %q is already used", c.ID)
		}
	}
	for _, d := range c.DependsOn {
		if !slices.ContainsFunc(have, func(h Card) bool { return h.ID == d }) {
			add("depends_on %q is not an earlier card; add cards in build order", d)
		}
	}
	if c.Page != "" && !slices.Contains(pages, c.Page) {
		add("page %q has no mock-up; call design_page first", c.Page)
	}
	if len(bad) == 0 {
		// The board's own rule (length, not a pointer to the plan).
		if err := planworker.CheckDescriptions(planworker.TaskList{Tasks: []planworker.Task{c.Task("", "")}}); err != nil {
			add("%v", err)
		}
	}
	return bad
}

// Task renders the card for delivery. design is appended to a card that
// builds a page, so the worker has the values without opening the plan.
func (c Card) Task(executor, design string) planworker.Task {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(c.Goal) + "\n\nSteps:\n")
	for i, s := range c.Steps {
		fmt.Fprintf(&b, "%d. %s\n", i+1, strings.TrimSpace(s))
	}
	if design != "" {
		b.WriteString("\n" + design)
	}
	return planworker.Task{ID: c.ID, Title: c.Title, Description: strings.TrimSpace(b.String()), Files: c.Files,
		Dependencies: c.DependsOn, AcceptanceCheck: strings.TrimSpace(c.Check), Size: c.Size,
		ExecutorModel: executor, Tags: c.Tags}
}
