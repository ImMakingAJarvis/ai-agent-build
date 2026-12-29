package planner

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planworker"
)

// script is an LLM that plays back tool calls and records what it was told.
type script struct {
	turns  []Message
	tokens int
	seen   []Message
	failAt int
	err    error
	calls  int
}

func (s *script) Chat(ctx context.Context, msgs []Message, _ []any, _ int) (Reply, error) {
	if err := ctx.Err(); err != nil {
		return Reply{}, err
	}
	s.seen = msgs
	s.calls++
	if s.failAt > 0 && s.calls == s.failAt {
		return Reply{}, s.err
	}
	m := s.turns[0]
	if len(s.turns) > 1 {
		s.turns = s.turns[1:]
	}
	return Reply{Message: m, FinishReason: "stop", Tokens: s.tokens}, nil
}

func call(name string, args any) Message {
	raw, _ := json.Marshal(args)
	c := ToolCall{ID: "c", Type: "function"}
	c.Function.Name, c.Function.Arguments = name, string(raw)
	return Message{Role: "assistant", ToolCalls: []ToolCall{c}}
}

func testRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{
		"internal/foo/foo.go": "package foo\n\nfunc Bar() int { return 1 }\n",
		"specs/foo.md":        "# foo\n",
		".env":                "TOKEN=hunter2\n",
	} {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func goodCard() Card {
	return Card{ID: "bar-returns-two", Title: "foo.Bar returns 2",
		Goal:  "Bar in internal/foo returns 2 instead of 1, and a test pins the new value.",
		Files: []string{"internal/foo/foo.go", "internal/foo/foo_test.go"},
		Steps: []string{
			"Create internal/foo/foo_test.go with TestBar: it fails unless Bar() == 2.",
			"In internal/foo/foo.go change the body of func Bar() int to `return 2`.",
		},
		Check: "go test ./internal/foo/ -run TestBar", Size: "S"}
}

var goodDesign = "## Goal\n" + strings.Repeat("Bar returns two. ", 60) +
	"\n## Approach\nx\n## Files\nx\n## Risks\nx\n## Open questions\nNone.\n"

const goodPage = "## Layout\none column\n## Colours\n--ink #111\n## Spacing\n8 16 24\n## Type\nsystem\n" +
	"```html\n<!doctype html>\n<html><head><style>body{color:#111}</style></head><body><h1>Hi</h1></body></html>\n```\n"

func TestCheckCard(t *testing.T) {
	repo := testRepo(t)
	if bad := CheckCard(repo, goodCard(), nil, nil); len(bad) > 0 {
		t.Fatalf("a good card was refused: %v", bad)
	}
	for name, tc := range map[string]struct {
		change func(*Card)
		want   string
	}{
		"no files":        {func(c *Card) { c.Files = nil }, "files is empty"},
		"guessed path":    {func(c *Card) { c.Files = []string{"src/app/main.ts"} }, "look up the real path"},
		"outside":         {func(c *Card) { c.Files = []string{"../x.go"} }, "relative to the repository root"},
		"one step":        {func(c *Card) { c.Steps = c.Steps[:1] }, "at least 2 steps"},
		"vague step":      {func(c *Card) { c.Steps[1] = "Update the other callers of Bar as needed." }, "make that decision"},
		"vague goal":      {func(c *Card) { c.Goal = "Investigate why Bar returns the wrong number and fix it." }, "exactly what changes"},
		"no check":        {func(c *Card) { c.Check = "" }, "one command"},
		"prose check":     {func(c *Card) { c.Check = "Verify that Bar returns 2" }, "not a command"},
		"make prose":      {func(c *Card) { c.Check = "make it work" }, "not a command"},
		"test prose":      {func(c *Card) { c.Check = "test that Bar returns 2" }, "not a command"},
		"broad check":     {func(c *Card) { c.Check = "go build ./..." }, "passes without this task"},
		"dangerous check": {func(c *Card) { c.Check = "bash -c 'sudo systemctl restart x'" }, "must not deploy"},
		"too big":         {func(c *Card) { c.Size = "L" }, "S or M"},
		"unknown dep":     {func(c *Card) { c.DependsOn = []string{"nope"} }, "not an earlier card"},
		"undrawn page":    {func(c *Card) { c.Page = "home" }, "no mock-up"},
	} {
		t.Run(name, func(t *testing.T) {
			c := goodCard()
			tc.change(&c)
			if got := strings.Join(CheckCard(repo, c, nil, nil), "\n"); !strings.Contains(got, tc.want) {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
	if bad := CheckCard(repo, goodCard(), []Card{goodCard()}, nil); len(bad) == 0 {
		t.Fatal("a duplicate id was accepted")
	}
}

func TestAgentPlansDesignFirst(t *testing.T) {
	vague := goodCard()
	vague.Steps = []string{"fix it"}
	page := goodCard()
	page.ID, page.Page = "build-home", "home"
	m := &script{turns: []Message{
		call("read_file", map[string]any{"path": "internal/foo/foo.go"}),
		call("add_card", goodCard()), // too early: refused
		call("write_design", map[string]any{"markdown": goodDesign}),
		call("design_page", map[string]any{"name": "home", "brief": strings.Repeat("A page with a title. ", 10)}),
		call("add_card", vague), // refused
		call("add_card", goodCard()),
		call("finish", map[string]any{}), // refused: nothing builds the page
		call("add_card", page),
		call("finish", map[string]any{}),
	}}
	d := &script{turns: []Message{{Content: "no html here"}, {Content: goodPage}}}
	a := &Agent{Model: m, Designer: d, Reader: &Reader{Repo: testRepo(t)}, ContextTokens: 65536}
	p, err := a.Run(context.Background(), Brief{Title: "Bar", Description: "Bar should be 2"})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Cards) != 2 || len(p.Pages) != 1 || p.Turns != 9 {
		t.Fatalf("%d cards, %d pages, %d turns", len(p.Cards), len(p.Pages), p.Turns)
	}
	var told []string
	for _, x := range m.seen {
		if x.Role == "tool" {
			told = append(told, x.Content)
		}
	}
	all := strings.Join(told, "\n")
	for _, want := range []string{"return 1", "write the design first", "at least 2 steps", "No card builds the page home"} {
		if !strings.Contains(all, want) {
			t.Errorf("the model was never told %q", want)
		}
	}
	task := page.Task("brain", "Mock-up to build to: /x.html")
	if !strings.Contains(task.Description, "1. Create internal/foo") || !strings.Contains(task.Description, "/x.html") {
		t.Fatalf("task text: %s", task.Description)
	}
}

func TestAgentStops(t *testing.T) {
	r := &Reader{Repo: testRepo(t)}
	a := &Agent{Model: &script{turns: []Message{{Content: "hello"}}}, Reader: r}
	if _, err := a.Run(context.Background(), Brief{}); err == nil || !strings.Contains(err.Error(), "stopped using its tools") {
		t.Fatalf("chatter: %v", err)
	}
	a.Model, a.ContextTokens = &script{turns: []Message{call("list_dir", map[string]any{"path": "."})}, tokens: 63000}, 65536
	if _, err := a.Run(context.Background(), Brief{}); err == nil || !strings.Contains(err.Error(), "outgrew") {
		t.Fatalf("context: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.Run(ctx, Brief{}); err != context.Canceled {
		t.Fatalf("cancel: %v", err)
	}
}

func TestReaderStaysInTheRepository(t *testing.T) {
	repo := testRepo(t)
	if err := os.Symlink("/etc", filepath.Join(repo, "etc")); err != nil {
		t.Fatal(err)
	}
	r := &Reader{Repo: repo}
	for _, p := range []string{"../../etc/passwd", "etc/passwd", ".env", ".git/config"} {
		out, _ := r.Call(context.Background(), "read_file", `{"path":"`+p+`"}`)
		if !strings.HasPrefix(out, "error:") {
			t.Errorf("read %s: %q", p, out)
		}
	}
	out, _ := r.Call(context.Background(), "search", `{"pattern":"hunter2|func Bar"}`)
	if strings.Contains(out, "hunter2") || !strings.Contains(out, "internal/foo/foo.go:3") {
		t.Errorf("search: %q", out)
	}
	if _, ok := r.Call(context.Background(), "write_file", `{}`); ok {
		t.Error("there is a write tool")
	}
}

func TestParseMockup(t *testing.T) {
	if _, err := ParsePage(goodPage); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]string{
		"cdn script": strings.Replace(goodPage, "<h1>", `<script src="https://cdn.example/x.js"></script><h1>`, 1),
		"web font":   strings.Replace(goodPage, "<style>", `<link rel="stylesheet" href="https://fonts.example/x"><style>`, 1),
		"css import": strings.Replace(goodPage, "body{", `@import url("https://x.example/a.css");body{`, 1),
		"cut off":    strings.Replace(goodPage, "</html>", "", 1),
		"no type":    strings.Replace(goodPage, "## Type", "## Other", 1),
	} {
		if _, err := ParsePage(bad); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	link := strings.Replace(goodPage, "<h1>", `<a href="https://example.com">x</a><h1>`, 1)
	if _, err := ParsePage(link); err != nil {
		t.Errorf("an ordinary link was refused: %v", err)
	}
}

func TestHoldAndWaiting(t *testing.T) {
	st, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	job := func(id, model string) agentjob.Spec {
		raw, _ := json.Marshal(planworker.Job{Trigger: planworker.TriggerPlan, ModelID: model, Item: planworker.Item{Name: id}})
		return agentjob.Spec{ID: id, Title: id, Instructions: string(raw)}
	}
	for _, sp := range []agentjob.Spec{job("plan-a-1", "night"), job("plan-b-2", "other")} {
		if err := HoldForWindow(st, sp); err != nil {
			t.Fatal(err)
		}
		if err := HoldForWindow(st, sp); err != nil { // a redelivery
			t.Fatal(err)
		}
	}
	got, err := Waiting(st, "night", time.Now())
	if err != nil || len(got) != 1 || got[0].ID != "plan-a-1" || !got[0].Held {
		t.Fatalf("%v %+v", err, got)
	}
	if err := st.SetStatus("plan-a-1", agentjob.State{Status: agentjob.Done}); err != nil {
		t.Fatal(err)
	}
	if err := HoldForWindow(st, job("plan-a-1", "night")); err != nil {
		t.Fatal(err)
	}
	if got, _ = Waiting(st, "night", time.Now()); len(got) != 0 {
		t.Fatal("a finished plan would run again")
	}
}

func TestHTTPLLMSendsEffort(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&got)
		w.Write([]byte(`{"choices":[{"message":{"content":"hi"},"finish_reason":"stop"}],"usage":{"total_tokens":7}}`))
	}))
	defer srv.Close()
	r, err := HTTPLLM{URL: srv.URL + "/v1", Model: "m", Effort: "none"}.Chat(context.Background(), []Message{{Role: "user", Content: "x"}}, nil, 5)
	if err != nil || r.Content != "hi" || r.Tokens != 7 || got["reasoning_effort"] != "none" {
		t.Fatalf("%v %+v %v", err, r, got)
	}
}

func TestAgentDropsOldReadsOnceTheDesignIsSaved(t *testing.T) {
	repo := testRepo(t)
	long := strings.Repeat("// a long file\n", 200)
	if err := os.WriteFile(filepath.Join(repo, "long.go"), []byte(long), 0o644); err != nil {
		t.Fatal(err)
	}
	read := call("read_file", map[string]any{"path": "long.go"})
	read.Reasoning = "thinking about it"
	m := &script{tokens: 40000, turns: []Message{read,
		call("write_design", map[string]any{"markdown": goodDesign}), call("add_card", goodCard()), call("finish", map[string]any{})}}
	a := &Agent{Model: m, Reader: &Reader{Repo: repo}, ContextTokens: 65536}
	if _, err := a.Run(context.Background(), Brief{Title: "x"}); err != nil {
		t.Fatal(err)
	}
	all, _ := json.Marshal(m.seen)
	if strings.Contains(string(all), "a long file") || strings.Contains(string(all), "thinking about it") {
		t.Fatal("the old read or its thinking is still in the conversation")
	}
	if !strings.Contains(string(all), "long.go, lines 1-201") || !strings.Contains(string(all), "Bar returns two") {
		t.Fatal("what was read, or the design, is gone")
	}
}

func TestAgentEditsCardsAndResumes(t *testing.T) {
	repo := testRepo(t)
	page := Page{Name: "home", Notes: "## Layout one column"}
	var saved *Plan
	m := &script{turns: []Message{
		call("add_card", goodCard()),
		call("finish", map[string]any{}), // refused: nothing builds the page
		call("edit_card", map[string]any{"id": "bar-returns-two", "check": "make it work"}), // refused
		call("edit_card", map[string]any{"id": "bar-returns-two", "page": "home"}),
		call("finish", map[string]any{}),
	}}
	a := &Agent{Model: m, Reader: &Reader{Repo: repo}, Draft: &Plan{Design: goodDesign, Pages: []Page{page}},
		Save: func(p *Plan) { c := *p; saved = &c }}
	p, err := a.Run(context.Background(), Brief{Title: "x"})
	if err != nil {
		t.Fatal(err)
	}
	want := goodCard()
	want.Page = "home"
	if len(p.Cards) != 1 || !reflect.DeepEqual(p.Cards[0], want) || saved == nil || len(saved.Cards) != 1 {
		t.Fatalf("cards %+v saved %+v", p.Cards, saved)
	}
	if !strings.Contains(m.seen[2].Content, "Bar returns two") || !strings.Contains(m.seen[2].Content, "one column") {
		t.Fatal("the resumed run was not told what it had saved")
	}
}

func TestAgentStopsEndlessReadingAfterTheDesign(t *testing.T) {
	turns := []Message{call("write_design", map[string]any{"markdown": goodDesign})}
	for range maxLateReads + 1 {
		turns = append(turns, call("list_dir", map[string]any{"path": "."}))
	}
	turns = append(turns, call("add_card", goodCard()), call("list_dir", map[string]any{"path": "."}), call("finish", map[string]any{}))
	m := &script{turns: turns}
	a := &Agent{Model: m, Reader: &Reader{Repo: testRepo(t)}}
	if _, err := a.Run(context.Background(), Brief{Title: "x"}); err != nil {
		t.Fatal(err)
	}
	refused := 0
	for _, x := range m.seen {
		if strings.HasPrefix(x.Content, "error: enough reading") {
			refused++
		}
	}
	if refused != 1 {
		t.Fatalf("%d reads were refused, want 1", refused)
	}
}

func TestAgentSurvivesACutOffCall(t *testing.T) {
	broken := call("add_card", goodCard())
	broken.ToolCalls[0].Function.Arguments = broken.ToolCalls[0].Function.Arguments[:80]
	m := &script{turns: []Message{broken, call("add_card", goodCard()), call("finish", map[string]any{})}}
	a := &Agent{Model: m, Reader: &Reader{Repo: testRepo(t)}, Draft: &Plan{Design: goodDesign}}
	p, err := a.Run(context.Background(), Brief{Title: "x"})
	if err != nil || len(p.Cards) != 1 {
		t.Fatalf("%v %+v", err, p)
	}
	told := false
	for _, x := range m.seen {
		for _, c := range x.ToolCalls {
			if !json.Valid([]byte(c.Function.Arguments)) {
				t.Fatal("a broken call was sent back to the engine")
			}
		}
		told = told || strings.Contains(x.Content, "was cut off")
	}
	if !told {
		t.Fatal("the model was not told that its call was cut off")
	}
}

func TestAgentCutOffCallBeforeEngineError(t *testing.T) {
	broken := call("add_card", goodCard())
	broken.ToolCalls[0].Function.Arguments = broken.ToolCalls[0].Function.Arguments[:80]
	engineErr := errors.New("engine unavailable")
	m := &script{turns: []Message{broken}, failAt: 2, err: engineErr}
	saves := 0
	a := &Agent{Model: m, Reader: &Reader{Repo: testRepo(t)}, Draft: &Plan{Design: goodDesign},
		Save: func(*Plan) { saves++ }}
	p, err := a.Run(context.Background(), Brief{Title: "x"})
	if p != nil || !errors.Is(err, engineErr) {
		t.Fatalf("got plan %+v, error %v; want the engine error", p, err)
	}
	if saves != 0 {
		t.Fatalf("a cut-off call saved the draft %d time(s)", saves)
	}
	told := false
	for _, x := range m.seen {
		for _, c := range x.ToolCalls {
			if !json.Valid([]byte(c.Function.Arguments)) {
				t.Fatal("a broken call was sent back to the engine")
			}
		}
		told = told || strings.Contains(x.Content, "was cut off")
	}
	if !told {
		t.Fatal("the model was not told that its call was cut off")
	}
}

func TestAgentRemoveCardOnlySavesRealChanges(t *testing.T) {
	second := goodCard()
	second.ID = "second-card"
	m := &script{turns: []Message{
		call("remove_card", map[string]any{"id": goodCard().ID}),
		call("remove_card", map[string]any{"id": "missing-card"}),
		call("finish", map[string]any{}),
	}}
	saves := 0
	a := &Agent{Model: m, Reader: &Reader{Repo: testRepo(t)},
		Draft: &Plan{Design: goodDesign, Cards: []Card{goodCard(), second}},
		Save:  func(*Plan) { saves++ }}
	p, err := a.Run(context.Background(), Brief{Title: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if saves != 1 {
		t.Fatalf("got %d draft saves, want only the real removal", saves)
	}
	if len(p.Cards) != 1 || p.Cards[0].ID != second.ID {
		t.Fatalf("cards after removal: %+v", p.Cards)
	}
	told := false
	for _, x := range m.seen {
		told = told || strings.Contains(x.Content, "refused: there is no card missing-card")
	}
	if !told {
		t.Fatal("the model was not told that the missing card was refused")
	}
}
