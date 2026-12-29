package planner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Brief is what is to be planned.
type Brief struct {
	Title       string
	Description string
	Comments    []string // feedback on an earlier plan
}

// Plan is a planning run, finished or saved half-way.
type Plan struct {
	Design string `json:"design"` // the design document, markdown
	Cards  []Card `json:"cards"`
	Pages  []Page `json:"pages"`
	Turns  int    `json:"turns"`
}

// Agent plans one brief in one conversation: it reads the repository through
// tools, writes the design, then files cards. The conversation only ever
// grows at its end, so the engine re-reads nothing between turns.
type Agent struct {
	Model         LLM
	Designer      LLM // draws web pages; may be the same model
	Rules         string
	DesignRules   string
	Reader        *Reader
	ContextTokens int
	// Draft is what an interrupted run had saved; Save keeps the plan so far
	// after each step that changes it.
	Draft *Plan
	Save  func(*Plan)
	Log   func(format string, args ...any)
}

const (
	maxTurns       = 160
	maxLateReads   = 12 // reads in a row once the design is saved
	maxTurnTokens  = 14_000
	maxIdleReplies = 4 // replies in a row without a tool call
	minDesignChars = 800
)

var planSections = []string{"Goal", "Approach", "Files", "Risks", "Open questions"}

func writeTools() []any {
	return []any{
		tool("write_design", "Save the design document. Do this before any card. Calling it again replaces it.",
			map[string]any{"markdown": str("sections: ## Goal, ## Approach, ## Files, ## Risks, ## Open questions")}, "markdown"),
		tool("design_page", "Have a web page designed: layout, colours, spacing, type and a starter HTML/CSS mock-up. Use it for every page or section a person looks at, before the cards that build it.",
			map[string]any{"name": str("short kebab-case name"),
				"brief": str("what the page is for, who uses it, every piece of content and control on it with example values, its states (empty, loading, error), and the existing style to match with its real colour and font values")},
			"name", "brief"),
		tool("add_card", "File one task card. It is checked at once; a vague card is refused with the reasons.",
			map[string]any{"id": str("short kebab-case id"), "title": str("one line: what the task delivers"),
				"goal":       str("one or two sentences: what is different when it is done"),
				"files":      strs("every file the task edits or creates, at most 5"),
				"steps":      strs("the exact steps in order: names, signatures, values, wording"),
				"check":      str("one shell command that fails before the task and passes after it"),
				"size":       map[string]any{"type": "string", "enum": []string{"S", "M"}},
				"depends_on": strs("ids of earlier cards whose output this one needs"),
				"page":       str("name of the designed page this card builds, if any")},
			"id", "title", "goal", "files", "steps", "check", "size"),
		tool("edit_card", "Change some fields of a card you filed. Give the id and only the fields that change; a list replaces the whole list.",
			map[string]any{"id": str("card id"), "title": str("new title"), "goal": str("new goal"), "files": strs("all files"),
				"steps": strs("all steps"), "check": str("new check"), "size": map[string]any{"type": "string", "enum": []string{"S", "M"}},
				"depends_on": strs("all ids"), "page": str("name of the designed page this card builds")}, "id"),
		tool("remove_card", "Take back a card you filed.", map[string]any{"id": str("card id")}, "id"),
		tool("finish", "End the plan when the design is saved and the cards cover all of it.", map[string]any{}),
	}
}

// Run plans the brief. A cancelled ctx stops it mid-sentence.
func (a *Agent) Run(ctx context.Context, b Brief) (*Plan, error) {
	msgs := []Message{{Role: "system", Content: a.Rules}, {Role: "user", Content: a.opening(b)}}
	tools := append(ReadTools(), writeTools()...)
	p := &Plan{}
	if a.Draft != nil && a.Draft.Design != "" {
		p = a.Draft
		msgs = append(msgs, Message{Role: "user", Content: resume(p)})
	}
	idle, used, late, compacted := 0, 0, 0, false
	for p.Turns = 1; p.Turns <= maxTurns; p.Turns++ {
		// Leave room for one full turn, or the engine cuts the answer off.
		if p.Design != "" && !compacted && a.ContextTokens > 0 && used > a.ContextTokens*2/5 {
			compacted, used = true, 0 // the next reply says what is left
			msgs = compact(msgs)
		}
		if a.ContextTokens > 0 && used+maxTurnTokens/2 > a.ContextTokens {
			return nil, fmt.Errorf("the plan outgrew the planner's context (%d of %d tokens); split the request", used, a.ContextTokens)
		}
		r, err := a.Model.Chat(ctx, msgs, tools, maxTurnTokens)
		if err != nil {
			return nil, err
		}
		used = r.Tokens
		msg := r.Message
		msg.Role = "assistant"
		// A call cut off at the token limit is not JSON, and the engine answers
		// 500 to a conversation that contains one.
		cut := map[int]bool{}
		for i, c := range msg.ToolCalls {
			if !json.Valid([]byte(c.Function.Arguments)) {
				cut[i], msg.ToolCalls[i].Function.Arguments = true, "{}"
			}
		}
		msgs = append(msgs, msg)
		if len(msg.ToolCalls) == 0 {
			if idle++; idle >= maxIdleReplies {
				return nil, errors.New("the planner stopped using its tools without finishing")
			}
			nudge := "Continue with a tool call. " + a.missing(p)
			if r.FinishReason == "length" {
				nudge = "That answer was cut off. Think less and send a shorter tool call. " + a.missing(p)
			}
			msgs = append(msgs, Message{Role: "user", Content: nudge})
			continue
		}
		idle = 0
		done := false
		for i, c := range msg.ToolCalls {
			out := ""
			switch reads := isReadTool(c.Function.Name); {
			case !reads:
				late = 0
			case p.Design != "":
				late++
			}
			if cut[i] {
				out = "error: the call was cut off or was not valid JSON, so nothing was saved. Send it again, shorter; split a card that does not fit."
			} else if late > maxLateReads {
				out = "error: enough reading for now. File the next card from what you know; you can read again after it. " + a.missing(p)
			} else if c.Function.Name == "finish" {
				if out = a.missing(p); out == "" {
					done, out = true, "ok"
				}
			} else if out, err = a.call(ctx, p, c.Function.Name, c.Function.Arguments, used); err != nil {
				return nil, err
			}
			a.logf("turn %d (%d tokens): %s %.160s -> %.160s", p.Turns, used, c.Function.Name,
				oneLine(c.Function.Arguments), oneLine(out))
			msgs = append(msgs, Message{Role: "tool", ToolCallID: c.ID, Content: out})
			// Only a write that changed the plan is progress; a refused or
			// cut-off call must not reset the error tally in makePlan's Save callback.
			if a.Save != nil && slices.Contains([]string{"write_design", "design_page", "add_card", "edit_card", "remove_card"}, c.Function.Name) &&
				!strings.HasPrefix(out, "error:") && !strings.HasPrefix(out, "refused:") {
				a.Save(p)
			}
		}
		if done {
			return p, nil
		}
	}
	return nil, fmt.Errorf("the plan was not finished after %d turns", maxTurns)
}

// compact drops what the design has already taken in: the text of files read
// before it, and the thinking of every turn so far. The engine has to read the
// rest again once, which costs minutes; without it a long plan runs out of
// context while it files its cards.
func compact(msgs []Message) []Message {
	out := make([]Message, len(msgs))
	for i, m := range msgs {
		m.Reasoning = ""
		if m.Role == "tool" && len(m.Content) > 600 {
			first, _, _ := strings.Cut(m.Content, "\n")
			m.Content = first + "\n(removed to save room; read it again if a card needs exact text)"
		}
		out[i] = m
	}
	return out
}

func isReadTool(name string) bool {
	switch name {
	case "list_dir", "read_file", "search", "kanban", "job_failures":
		return true
	}
	return false
}

// call runs one tool. Only a lost engine or a cancelled plan is an error;
// everything the model can put right comes back as text.
func (a *Agent) call(ctx context.Context, p *Plan, name, args string, used int) (string, error) {
	// Past two thirds of the context there is only room left to write.
	if a.ContextTokens > 0 && used > a.ContextTokens*2/3 {
		switch name {
		case "write_design", "design_page", "add_card", "edit_card", "remove_card":
		default:
			return "error: no room left for reading. Write the design and the cards now. " + a.missing(p), nil
		}
	}
	if out, ok := a.Reader.Call(ctx, name, args); ok {
		return out, ctx.Err()
	}
	bad := func(err error) (string, error) {
		return "error: the arguments are not valid JSON: " + err.Error(), nil
	}
	switch name {
	case "write_design":
		var in struct{ Markdown string }
		if err := json.Unmarshal([]byte(args), &in); err != nil {
			return bad(err)
		}
		if why := checkDesign(in.Markdown); why != "" {
			return "refused: " + why, nil
		}
		p.Design = strings.TrimSpace(in.Markdown) + "\n"
		return "saved. Now design any web page with design_page, then add the cards in build order.", nil
	case "design_page":
		var in struct{ Name, Brief string }
		if err := json.Unmarshal([]byte(args), &in); err != nil {
			return bad(err)
		}
		if p.Design == "" {
			return "refused: write the design first", nil
		}
		if !pageNameRe.MatchString(in.Name) || len(in.Brief) < 150 {
			return "refused: name must be kebab-case, and the brief must list the content, controls, states and the style to match", nil
		}
		page, err := DesignPage(ctx, a.Designer, a.DesignRules, in.Name, in.Brief)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if err != nil {
			return "error: " + err.Error(), nil
		}
		p.Pages = append(without(p.Pages, func(q Page) bool { return q.Name == in.Name }), page)
		return "designed. Cards that build it set page: \"" + in.Name + "\"; the notes and the mock-up are attached to them.\n\n" + page.Notes, nil
	case "add_card":
		var c Card
		if err := json.Unmarshal([]byte(args), &c); err != nil {
			return bad(err)
		}
		if p.Design == "" {
			return "refused: write the design first", nil
		}
		if why := CheckCard(a.Reader.Repo, c, p.Cards, pageNames(p)); len(why) > 0 {
			return "refused:\n- " + strings.Join(why, "\n- "), nil
		}
		p.Cards = append(p.Cards, c)
		return fmt.Sprintf("filed (%d so far). %s", len(p.Cards), a.missing(p)), nil
	case "edit_card":
		var in struct{ ID string }
		if err := json.Unmarshal([]byte(args), &in); err != nil {
			return bad(err)
		}
		i := slices.IndexFunc(p.Cards, func(c Card) bool { return c.ID == in.ID })
		if i < 0 {
			return "refused: there is no card " + in.ID, nil
		}
		c := p.Cards[i] // fields that are not given keep their value
		c.Files, c.Steps, c.DependsOn = slices.Clone(c.Files), slices.Clone(c.Steps), slices.Clone(c.DependsOn)
		if err := json.Unmarshal([]byte(args), &c); err != nil {
			return bad(err)
		}
		if why := CheckCard(a.Reader.Repo, c, p.Cards[:i], pageNames(p)); len(why) > 0 {
			return "refused, the card is unchanged:\n- " + strings.Join(why, "\n- "), nil
		}
		p.Cards[i] = c
		return "changed. " + a.missing(p), nil
	case "remove_card":
		var in struct{ ID string }
		if err := json.Unmarshal([]byte(args), &in); err != nil {
			return bad(err)
		}
		if slices.IndexFunc(p.Cards, func(c Card) bool { return c.ID == in.ID }) < 0 {
			return "refused: there is no card " + in.ID, nil
		}
		for _, c := range p.Cards {
			for _, d := range c.DependsOn {
				if d == in.ID {
					return "refused: " + c.ID + " depends on it", nil
				}
			}
		}
		p.Cards = without(p.Cards, func(c Card) bool { return c.ID == in.ID })
		return "removed", nil
	}
	return "error: there is no tool " + name, nil
}

func without[T any](in []T, drop func(T) bool) []T {
	var out []T
	for _, v := range in {
		if !drop(v) {
			out = append(out, v)
		}
	}
	return out
}

func checkDesign(md string) string {
	if len(md) < minDesignChars {
		return fmt.Sprintf("the design is too thin (%d characters, at least %d)", len(md), minDesignChars)
	}
	for _, s := range planSections {
		if !regexp.MustCompile(`(?mi)^##\s*` + s).MatchString(md) {
			return "the section \"## " + s + "\" is missing"
		}
	}
	return ""
}

// missing says what still has to happen before finish; "" when nothing.
func (a *Agent) missing(p *Plan) string {
	switch {
	case p.Design == "":
		return "The design is not written yet (write_design)."
	case len(p.Cards) == 0:
		return "No card is filed yet (add_card)."
	}
	for _, q := range p.Pages {
		built := false
		for _, c := range p.Cards {
			built = built || c.Page == q.Name
		}
		if !built {
			return "No card builds the page " + q.Name + " yet; if a filed card does, set its page with edit_card."
		}
	}
	return ""
}

func pageNames(p *Plan) []string {
	var out []string
	for _, q := range p.Pages {
		out = append(out, q.Name)
	}
	return out
}

// resume tells the model what an interrupted run already saved.
func resume(p *Plan) string {
	var s strings.Builder
	s.WriteString("You started this plan before and were interrupted. What you saved is below and still counts: do not redo it. Read again only what the missing cards need, then continue.\n\n# Your design\n\n" + p.Design)
	for _, q := range p.Pages {
		s.WriteString("\n# Designed page: " + q.Name + "\n\n" + q.Notes + "\n")
	}
	for _, c := range p.Cards {
		raw, _ := json.Marshal(c)
		s.WriteString("\nFiled card: " + string(raw) + "\n")
	}
	return s.String()
}

func (a *Agent) opening(b Brief) string {
	var s strings.Builder
	fmt.Fprintf(&s, "Plan this:\n\n# %s\n\n%s\n", b.Title, strings.TrimSpace(b.Description))
	if len(b.Comments) > 0 {
		s.WriteString("\nThe owner's comments on the previous plan. Address each one; they are newer than the text above:\n")
		for _, c := range b.Comments {
			s.WriteString("- " + c + "\n")
		}
	}
	if top, err := a.Reader.list("."); err == nil {
		s.WriteString("\nThe repository root:\n" + top)
	}
	return s.String()
}

func (a *Agent) logf(f string, args ...any) {
	if a.Log != nil {
		a.Log(f, args...)
	}
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
