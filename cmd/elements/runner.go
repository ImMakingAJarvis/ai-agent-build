package elements

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

var stageOrder = []string{
	"research",
	"script",
	"storyboard",
	"references",
	"voice",
	"images",
	"animate",
	"assemble",
	"publish",
}

type stage struct {
	run    func(ctx context.Context, e *Episode) error
	output func(e *Episode) bool
	clean  func(e *Episode)
}

var stageRegistry = map[string]stage{}

// notifyFailure is installed by the publish stage when failure notification
// is needed. A nil hook deliberately disables notification.
var notifyFailure func(e *Episode, stageName string, err error)

// episodeRunMutex allows only one episode run in this process.
var episodeRunMutex sync.Mutex

// registerStage adds a stage implementation to the shared registry.
func registerStage(
	name string,
	run func(context.Context, *Episode) error,
	output func(*Episode) bool,
	clean func(*Episode),
) {
	known := false
	for _, candidate := range stageOrder {
		if candidate == name {
			known = true
			break
		}
	}
	if !known {
		panic(fmt.Sprintf("unknown stage %q", name))
	}
	if _, exists := stageRegistry[name]; exists {
		panic(fmt.Sprintf("duplicate stage %q", name))
	}
	stageRegistry[name] = stage{run: run, output: output, clean: clean}
}

// Run walks the stages in order, resuming stages whose output is missing.
func (e *Episode) Run(ctx context.Context) error {
	if !episodeRunMutex.TryLock() {
		return errors.New("another episode is already running")
	}
	defer episodeRunMutex.Unlock()
	return e.run(ctx)
}

// run performs a run while the caller holds episodeRunMutex.
func (e *Episode) run(ctx context.Context) error {
	for _, name := range stageOrder {
		s, ok := stageRegistry[name]
		if !ok {
			return fmt.Errorf("stage %s is not registered", name)
		}
		rec := e.record(name)
		if rec.State == StageDone && s.output != nil && s.output(e) {
			continue
		}

		started := time.Now()
		rec.State = StageRunning
		rec.Error = ""
		rec.StartedAt = &started
		rec.FinishedAt = nil
		rec.Seconds = 0
		if err := e.Save(); err != nil {
			return err
		}

		var runErr error
		if s.run == nil {
			runErr = fmt.Errorf("stage %s has no run function", name)
		} else {
			runErr = s.run(ctx, e)
		}
		if runErr != nil {
			rec.State = StageFailed
			rec.Error = runErr.Error()
			saveErr := e.Save()
			if notifyFailure != nil {
				notifyFailure(e, name, runErr)
			}
			if saveErr != nil {
				return fmt.Errorf("stage %s: %w", name, errors.Join(runErr, saveErr))
			}
			return fmt.Errorf("stage %s: %w", name, runErr)
		}

		finished := time.Now()
		rec.State = StageDone
		rec.Error = ""
		rec.FinishedAt = &finished
		if rec.StartedAt != nil {
			rec.Seconds = time.Since(*rec.StartedAt).Seconds()
		}
		if err := e.Save(); err != nil {
			return err
		}
	}
	return nil
}

// Redo resets a stage and all later stages, cleaning their outputs.
func (e *Episode) Redo(name string) error {
	index := -1
	for i, candidate := range stageOrder {
		if candidate == name {
			index = i
			break
		}
	}
	if index < 0 {
		return fmt.Errorf("unknown stage %q", name)
	}

	for i := index; i < len(stageOrder); i++ {
		stageName := stageOrder[i]
		rec := e.record(stageName)
		*rec = StageRecord{State: StagePending}
		if s, ok := stageRegistry[stageName]; ok && s.clean != nil {
			s.clean(e)
		}
	}
	return e.Save()
}

// RunAsync runs an episode in a goroutine while holding the process run lock.
func (e *Episode) RunAsync(ctx context.Context) error {
	if !episodeRunMutex.TryLock() {
		return errors.New("another episode is already running")
	}
	go func() {
		defer episodeRunMutex.Unlock()
		_ = e.run(ctx)
	}()
	return nil
}
