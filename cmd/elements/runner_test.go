package elements

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

type fakeRun func(context.Context, *Episode) error

func writeFakeOutput(name string, e *Episode) error {
	return os.WriteFile(e.Path(name+".out"), []byte(name), 0o644)
}

func fakeOutput(name string) func(*Episode) bool {
	return func(e *Episode) bool {
		_, err := os.Stat(e.Path(name + ".out"))
		return err == nil
	}
}

func fakeClean(name string) func(*Episode) {
	return func(e *Episode) {
		_ = os.Remove(e.Path(name + ".out"))
	}
}

func loadFakeState(e *Episode) (*State, error) {
	data, err := os.ReadFile(filepath.Join(e.Dir, "state.json"))
	if err != nil {
		return nil, err
	}
	var state State
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, err
	}
	return &state, nil
}

// setupFake installs the three fake stages using the production registration
// path. The caller must not run these subtests in parallel: stageOrder and the
// registry are package globals.
func setupFake(t *testing.T, runs map[string]fakeRun, observe func(string, *Episode) error) *Episode {
	t.Helper()
	oldOrder := stageOrder
	oldRegistry := stageRegistry
	oldNotify := notifyFailure
	t.Cleanup(func() {
		stageOrder = oldOrder
		stageRegistry = oldRegistry
		notifyFailure = oldNotify
	})
	stageOrder = []string{"alpha", "beta", "gamma"}
	stageRegistry = make(map[string]stage)
	t.Setenv("ELEMENTS_DIR", t.TempDir())

	for _, name := range stageOrder {
		name := name
		run := runs[name]
		if run == nil {
			run = func(_ context.Context, e *Episode) error {
				return writeFakeOutput(name, e)
			}
		}
		if observe != nil {
			next := run
			run = func(ctx context.Context, e *Episode) error {
				if err := observe(name, e); err != nil {
					return err
				}
				return next(ctx, e)
			}
		}
		registerStage(name, run, fakeOutput(name), fakeClean(name))
	}
	e, err := OpenEpisode("demo")
	if err != nil {
		t.Fatalf("open episode: %v", err)
	}
	return e
}

func TestRunner(t *testing.T) {
	t.Run("fresh run is ordered and persisted", func(t *testing.T) {
		names := []string{"alpha", "beta", "gamma"}
		order := make([]string, 0, len(names))
		runs := make(map[string]fakeRun, len(names))
		for _, name := range names {
			name := name
			runs[name] = func(_ context.Context, e *Episode) error {
				order = append(order, name)
				return writeFakeOutput(name, e)
			}
		}
		observe := func(name string, e *Episode) error {
			state, err := loadFakeState(e)
			if err != nil {
				return err
			}
			if rec := state.Stages[name]; rec == nil || rec.State != StageRunning {
				return fmt.Errorf("%s was not running in state.json", name)
			}
			if name == "beta" && state.Stages["alpha"].State != StageDone {
				return fmt.Errorf("alpha was not done before beta")
			}
			if name == "gamma" && state.Stages["beta"].State != StageDone {
				return fmt.Errorf("beta was not done before gamma")
			}
			return nil
		}
		e := setupFake(t, runs, observe)
		if err := e.Run(context.Background()); err != nil {
			t.Fatalf("run: %v", err)
		}
		if !reflect.DeepEqual(order, names) {
			t.Fatalf("run order = %v, want %v", order, names)
		}
		for _, name := range names {
			rec := e.State.Stages[name]
			if rec.State != StageDone || rec.StartedAt == nil || rec.FinishedAt == nil {
				t.Errorf("%s record = %+v, want done with timestamps", name, rec)
			}
		}
		state, err := loadFakeState(e)
		if err != nil {
			t.Fatalf("read saved state: %v", err)
		}
		for _, name := range names {
			if state.Stages[name].State != StageDone {
				t.Errorf("saved %s state = %q", name, state.Stages[name].State)
			}
		}
		if _, err := os.Stat(filepath.Join(e.Dir, "state.json.tmp")); !os.IsNotExist(err) {
			t.Errorf("temporary state file remains: %v", err)
		}
	})

	t.Run("existing outputs are skipped", func(t *testing.T) {
		order := []string{}
		runs := make(map[string]fakeRun)
		for _, name := range []string{"alpha", "beta", "gamma"} {
			name := name
			runs[name] = func(_ context.Context, e *Episode) error {
				order = append(order, name)
				return writeFakeOutput(name, e)
			}
		}
		e := setupFake(t, runs, nil)
		if err := e.Run(context.Background()); err != nil {
			t.Fatalf("initial run: %v", err)
		}
		if err := os.Remove(e.Path("beta.out")); err != nil {
			t.Fatalf("remove beta output: %v", err)
		}
		if err := os.Remove(e.Path("gamma.out")); err != nil {
			t.Fatalf("remove gamma output: %v", err)
		}
		order = nil
		if err := e.Run(context.Background()); err != nil {
			t.Fatalf("second run: %v", err)
		}
		if want := []string{"beta", "gamma"}; !reflect.DeepEqual(order, want) {
			t.Fatalf("second run order = %v, want %v", order, want)
		}
	})

	t.Run("failure notifies and restart resumes", func(t *testing.T) {
		failBeta := true
		runs := map[string]fakeRun{
			"beta": func(_ context.Context, e *Episode) error {
				if failBeta {
					return errors.New("boom")
				}
				return writeFakeOutput("beta", e)
			},
		}
		e := setupFake(t, runs, nil)
		var notifiedStage string
		var notifiedErr error
		notifyFailure = func(_ *Episode, stageName string, err error) {
			notifiedStage = stageName
			notifiedErr = err
		}
		err := e.Run(context.Background())
		if err == nil || !strings.Contains(err.Error(), "stage beta") || !strings.Contains(err.Error(), "boom") {
			t.Fatalf("failure error = %v", err)
		}
		if rec := e.State.Stages["beta"]; rec.State != StageFailed || rec.Error != "boom" {
			t.Errorf("beta record = %+v, want failed with boom", rec)
		}
		if rec := e.State.Stages["gamma"]; rec.State != StagePending {
			t.Errorf("gamma state = %q, want pending", rec.State)
		}
		if notifiedStage != "beta" || notifiedErr == nil || notifiedErr.Error() != "boom" {
			t.Errorf("notification = stage %q, err %v", notifiedStage, notifiedErr)
		}
		state, loadErr := loadFakeState(e)
		if loadErr != nil {
			t.Fatalf("read failed state: %v", loadErr)
		}
		if state.Stages["beta"].State != StageFailed || state.Stages["beta"].Error != "boom" {
			t.Errorf("saved beta record = %+v", state.Stages["beta"])
		}

		failBeta = false
		if err := e.Run(context.Background()); err != nil {
			t.Fatalf("restart run: %v", err)
		}
		if e.State.Stages["beta"].State != StageDone || e.State.Stages["gamma"].State != StageDone {
			t.Errorf("restart states: beta=%q gamma=%q", e.State.Stages["beta"].State, e.State.Stages["gamma"].State)
		}
	})

	t.Run("redo resets later stages and cleans outputs", func(t *testing.T) {
		e := setupFake(t, nil, nil)
		if err := e.Run(context.Background()); err != nil {
			t.Fatalf("run: %v", err)
		}
		if err := e.Redo("beta"); err != nil {
			t.Fatalf("redo: %v", err)
		}
		if e.State.Stages["alpha"].State != StageDone {
			t.Errorf("alpha state = %q, want done", e.State.Stages["alpha"].State)
		}
		for _, name := range []string{"beta", "gamma"} {
			rec := e.State.Stages[name]
			if rec.State != StagePending || rec.Error != "" || rec.StartedAt != nil || rec.FinishedAt != nil || rec.Seconds != 0 {
				t.Errorf("%s record after redo = %+v", name, rec)
			}
			if _, err := os.Stat(e.Path(name + ".out")); !os.IsNotExist(err) {
				t.Errorf("%s output was not removed: %v", name, err)
			}
		}
		if _, err := os.Stat(e.Path("alpha.out")); err != nil {
			t.Errorf("alpha output should remain: %v", err)
		}
	})

	t.Run("concurrent runs are refused", func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})
		runs := map[string]fakeRun{
			"alpha": func(_ context.Context, e *Episode) error {
				close(started)
				<-release
				return writeFakeOutput("alpha", e)
			},
		}
		e := setupFake(t, runs, nil)
		result := make(chan error, 1)
		go func() {
			result <- e.Run(context.Background())
		}()
		<-started
		err := e.Run(context.Background())
		if err == nil || !strings.Contains(err.Error(), "already running") {
			t.Errorf("concurrent run error = %v, want already running", err)
		}
		close(release)
		if err := <-result; err != nil {
			t.Fatalf("first run: %v", err)
		}
	})
}
