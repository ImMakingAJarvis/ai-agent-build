package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/chat"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/mockups"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planner"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planworker"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
)

// maxTimeouts is how many whole windows one plan may use up before it is
// failed; otherwise a plan that never ends would take the brain every night.
const maxTimeouts = 2

// maxErrors is how many errors without progress fail a plan. Each try
// goes on from the saved draft.
const maxErrors = 3

// brainMockupLimit bounds the brain's side of a mock-up comparison.
const brainMockupLimit = 20 * time.Minute

func notify(msg string) error {
	d, err := chat.NewDiscord(chat.Config{
		Token:   os.Getenv("DISCORD_BOT_TOKEN"),
		OwnerID: os.Getenv("DISCORD_OWNER_ID"),
	})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return d.Notify(ctx, msg)
}

// StartPlans works through everything that waits until StopPlans.
func (b *box) StartPlans() {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	b.mu.Lock()
	b.cancel, b.done = cancel, done
	b.mu.Unlock()
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			if !b.next(ctx) {
				select {
				case <-ctx.Done():
				case <-time.After(5 * time.Second):
				}
			}
		}
	}()
}

// StopPlans cuts the run in progress and waits for it to let go. The job it
// was on stays parked and runs again in the next window.
func (b *box) StopPlans() {
	b.mu.Lock()
	cancel, done := b.cancel, b.done
	b.cancel, b.done = nil, nil
	b.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	<-done
}

func (b *box) working(n int) {
	b.mu.Lock()
	b.busy = n
	b.mu.Unlock()
}

// next runs one piece of waiting work; false when there is none. Mock-ups go
// last: a plan has builders waiting for it.
func (b *box) next(ctx context.Context) bool {
	if !b.EngineReady() {
		return false // it crashed and is loading again; a try now would only count as an error
	}
	model := b.schedule().PlannerModel
	b.working(1)
	defer b.working(0)
	if jobs := b.waiting(); len(jobs) > 0 {
		b.plan(ctx, jobs[0], model)
		return true
	}
	if m := b.wantedMockups(model); len(m) > 0 {
		b.drawMockup(ctx, m[len(m)-1], model)
		return true
	}
	return false
}

// plan runs one planning job and files its result.
func (b *box) plan(ctx context.Context, j agentjob.Job, model string) {
	log.Printf("planner: %s: planning %q on %s", j.ID, j.Title, model)
	msg := queue.Message{ID: j.ID, Type: queue.BackgroundQueue, Kind: queue.KindAgent, Class: j.Class,
		Title: j.Title, Source: j.Source, CreatedAt: j.CreatedAt}
	rec := b.history.Start(msg, model, true, "planning")
	res, err := b.makePlan(ctx, j, model)
	if err != nil && ctx.Err() != nil {
		// Interrupted, not broken: it stays parked for the next window.
		b.history.Parked(rec, errors.New("the planning window closed"), 1)
		log.Printf("planner: %s: interrupted (%s)", j.ID, b.outcome())
		if b.outcome() != "timeout" || b.count("timeouts.json", j.ID) < maxTimeouts {
			return
		}
		err = fmt.Errorf("the plan did not fit in %d whole windows; split the request", maxTimeouts)
	}
	if err != nil && ctx.Err() == nil {
		if n := b.count("errors.json", j.ID); n < maxErrors {
			b.history.Parked(rec, err, n)
			log.Printf("planner: %s: error %d of %d, trying again: %v", j.ID, n, maxErrors, err)
			return
		}
	}
	st := agentjob.State{Status: agentjob.Done, Model: model, FinishedAt: time.Now().UTC().Format(time.RFC3339),
		StartedAt: rec.StartedAt}
	if err != nil {
		st.Status, st.Error = agentjob.Failed, err.Error()
		b.forget("errors.json", j.ID) // a revived plan starts its tally again
		b.history.Fail(rec, err)
		b.Notify(fmt.Sprintf("plan failed: %s: %v", j.Title, err))
	} else {
		st.Summary = agentjob.Summary(res.Design)
		rec.Summary = st.Summary
		b.history.Complete(rec)
		b.Notify(fmt.Sprintf("plan ready: %s: %d task(s), %d page(s) in %d turns", j.Title, len(res.Cards), len(res.Pages), res.Turns))
	}
	if err := b.store.SetStatus(j.ID, st); err != nil {
		log.Printf("planner: %s: settle: %v", j.ID, err)
	}
}

// count adds one to a plan's tally in a file and returns it: the windows it
// has used up whole, or the errors it has hit.
func (b *box) count(file, id string) int {
	n := map[string]int{}
	readJSON(b.data(file), &n)
	n[id]++
	if err := writeJSON(b.data(file), n); err != nil {
		log.Printf("planner: %v", err)
	}
	return n[id]
}

func (b *box) forget(file, id string) {
	n := map[string]int{}
	if readJSON(b.data(file), &n) != nil || n[id] == 0 {
		return
	}
	delete(n, id)
	if err := writeJSON(b.data(file), n); err != nil {
		log.Printf("planner: %v", err)
	}
}

func (b *box) makePlan(ctx context.Context, j agentjob.Job, model string) (*planner.Plan, error) {
	job, err := planworker.Parse(j.Instructions)
	if err != nil {
		return nil, err
	}
	job.StoreID = j.ID
	a, err := b.agent(model, job.Effort)
	if err != nil {
		return nil, err
	}
	// The plan so far, so that an interrupted one goes on where it stopped.
	draft := filepath.Join(b.share, "plans", j.ID, "draft.json")
	var saved planner.Plan
	if readJSON(draft, &saved) == nil {
		log.Printf("planner: %s: resuming with %d page(s) and %d card(s)", j.ID, len(saved.Pages), len(saved.Cards))
		a.Draft = &saved
	}
	a.Save = func(p *planner.Plan) {
		if err := writeJSON(draft, p); err != nil {
			log.Printf("planner: %s: save draft: %v", j.ID, err)
		}
		b.forget("errors.json", j.ID) // it is getting on
	}
	p, err := a.Run(ctx, planner.Brief{Title: job.Item.Name, Description: job.Item.Description, Comments: job.Comments})
	if err != nil {
		return nil, err
	}
	res, err := b.save(j.ID, p)
	if err != nil {
		return nil, err
	}
	reg, err := registry.Load(b.models)
	if err != nil {
		return nil, err
	}
	policy := planworker.DefaultExecutorPolicy()
	d := planworker.Deliverer{Jobs: b.store, Loop: b.conn, Registry: reg, Policy: &policy}
	// Not ctx: a window that closes now must not file half of the cards.
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	if err := d.Deliver(dctx, job, res); err != nil {
		return nil, fmt.Errorf("file the cards: %w", err)
	}
	if err := os.Remove(draft); err != nil {
		log.Printf("planner: %v", err)
	}
	return p, nil
}

// save writes the design and the mock-ups where the workers can read them and
// turns the cards into tasks.
func (b *box) save(id string, p *planner.Plan) (*planworker.Result, error) {
	dir := filepath.Join(b.share, "plans", id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "design.md"), []byte(p.Design), 0o644); err != nil {
		return nil, err
	}
	notes := map[string]string{}
	doc := p.Design
	for _, page := range p.Pages {
		path := filepath.Join(dir, "mockup-"+page.Name+".html")
		if err := os.WriteFile(path, []byte(page.HTML), 0o644); err != nil {
			return nil, err
		}
		notes[page.Name] = "Page design: " + page.Name + "\nMock-up to build to: " + path +
			"\nOpen it first and start from its HTML and CSS. Keep its layout, colours, spacing and type.\n\n" + page.Notes
		doc += "\n# Page: " + page.Name + "\n\nMock-up: " + path + "\n\n" + page.Notes + "\n"
	}
	if err := b.store.WriteFile(id, "plan.md", []byte(doc)); err != nil {
		return nil, err
	}
	res := &planworker.Result{Plan: doc, Local: true}
	executor := planworker.DefaultExecutorPolicy().DefaultExecutor
	for _, c := range p.Cards {
		res.Tasks.Tasks = append(res.Tasks.Tasks, c.Task(executor, notes[c.Page]))
	}
	raw, err := json.MarshalIndent(res.Tasks, "", "  ")
	if err != nil {
		return nil, err
	}
	return res, b.store.WriteFile(id, "tasks.json", raw)
}

// drawMockup makes one model's side of a comparison. The prompt is the same
// for both sides. An interrupted run leaves nothing and is tried again.
func (b *box) drawMockup(ctx context.Context, c mockups.Comparison, model string) {
	side := c.Wants(model)
	start := time.Now()
	html, err := b.mockupPage(ctx, c.Brief, model)
	if errors.Is(ctx.Err(), context.Canceled) {
		return
	}
	r := mockups.Result{Seconds: time.Since(start).Round(time.Second).Seconds(), Finished: time.Now().UTC()}
	if err != nil {
		r.Error = err.Error()
	}
	log.Printf("planner: mock-up %s by %s: %.0f s, err=%v", c.ID, model, r.Seconds, err)
	if err := mockups.Save(mockups.Dir(b.planning), c.ID, side, html, r); err != nil {
		log.Printf("planner: mock-up %s: %v", c.ID, err)
	}
}

func (b *box) mockupPage(ctx context.Context, brief, model string) (string, error) {
	rules, err := os.ReadFile(filepath.Join(b.prompts, "mockup.md"))
	if err != nil {
		return "", err
	}
	llm, _, err := b.llm(model)
	if err != nil {
		return "", err
	}
	return planner.Mockup(ctx, draw(llm), string(rules), brief)
}

// brainMockup lets the brain draw its side of a comparison while it is home
// and idle. It counts as a brain round, so no window opens under it.
func (b *box) brainMockup(ctx context.Context) {
	if b.mockup.Load() || !b.schedule().Enabled || b.Disabled() {
		return
	}
	planModel := b.schedule().PlannerModel
	for _, c := range mockups.List(mockups.Dir(b.planning)) {
		for i, m := range c.Models {
			if m == planModel || c.Results[i] != nil {
				continue
			}
			if n, err := b.BrainRounds(); err != nil || n > 0 || !b.BrainHealthy() {
				return
			}
			b.mockup.Store(true)
			go func() {
				defer b.mockup.Store(false)
				mctx, cancel := context.WithTimeout(ctx, brainMockupLimit)
				defer cancel()
				b.drawMockup(mctx, c, m)
			}()
			return
		}
	}
}
