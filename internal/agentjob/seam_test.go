package agentjob

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// TestAddTagTwoWritersLoseNoTags is the race the write seam exists for
// (card pgq-7): AddTag reads the spec, appends and writes job.json back, so
// two writers on one job used to overwrite each other and the job kept half
// of the tags. Every mutation now happens under the job's flock inside
// update, so both writers' tags are there.
//
// 2 goroutines x 100 distinct tags on one job: without the lock this loses
// tags on nearly every run.
func TestAddTagTwoWritersLoseNoTags(t *testing.T) {
	s := newStore(t)
	ingest(t, s, Spec{ID: "race", Title: "race", Priority: 1, CreatedAt: time.Now().UTC()})

	const per = 100
	tag := func(w, i int) string { return fmt.Sprintf("w%d-%d", w, i) }
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for w := 0; w < 2; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < per; i++ {
				if err := s.AddTag("race", tag(w, i)); err != nil {
					errs[w] = err
					return
				}
			}
		}(w)
	}
	wg.Wait()

	for w, err := range errs {
		if err != nil {
			t.Fatalf("writer %d: %v", w, err)
		}
	}
	j, err := s.Get("race")
	if err != nil {
		t.Fatal(err)
	}
	if len(j.Tags) != 2*per {
		t.Fatalf("tags = %d, want %d (a writer's tags were lost)", len(j.Tags), 2*per)
	}
	seen := map[string]bool{}
	for _, t := range j.Tags {
		seen[t] = true
	}
	for w := 0; w < 2; w++ {
		for i := 0; i < per; i++ {
			if !seen[tag(w, i)] {
				t.Fatalf("tag %q is missing", tag(w, i))
			}
		}
	}
}

// TestUpdateWritesNothingWhenNothingChanged: fn returning ErrNoChange, or an
// error, leaves both files as it found them — the seam writes only what a
// mutator changed.
func TestUpdateWritesNothingWhenNothingChanged(t *testing.T) {
	s := newStore(t)
	ingest(t, s, Spec{ID: "nc", Title: "no change", Priority: 1, CreatedAt: time.Now().UTC()})
	read := func() string {
		b, err := os.ReadFile(filepath.Join(s.JobDir("nc"), "state.json"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	before := read()

	j, err := s.update("nc", Event{Kind: EventHeld}, func(j *Job) error { return ErrNoChange })
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if j.Status != Ready {
		t.Errorf("status = %q, want ready", j.Status)
	}
	if read() != before {
		t.Error("state.json changed on a no-op update")
	}

	// A failed fn writes nothing either and hands the error back.
	wantErr := errors.New("boom")
	if _, err := s.update("nc", Event{}, func(j *Job) error { return wantErr }); !errors.Is(err, wantErr) {
		t.Errorf("update error = %v, want %v", err, wantErr)
	}
	if read() != before {
		t.Error("state.json changed on a failed update")
	}
}

// TestUpdateWritesOnlyTheHalfThatChanged: a spec-only mutation (AddTag)
// leaves state.json alone and a state-only one (SetStatus) leaves job.json
// alone — the seam compares each marshalled half and writes only the one fn
// touched.
func TestUpdateWritesOnlyTheHalfThatChanged(t *testing.T) {
	s := newStore(t)
	ingest(t, s, Spec{ID: "half", Title: "half", Priority: 1, CreatedAt: time.Now().UTC()})
	jobFile := filepath.Join(s.JobDir("half"), "job.json")
	stateFile := filepath.Join(s.JobDir("half"), "state.json")

	if err := s.AddTag("half", "tagged"); err != nil {
		t.Fatal(err)
	}
	st, err := os.ReadFile(stateFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(st) != "{\n  \"status\": \"ready\"\n}" {
		t.Errorf("state.json after a spec-only write = %q", st)
	}

	before, err := os.ReadFile(jobFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetStatus("half", State{Status: Running}); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(jobFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Error("job.json changed on a state-only write")
	}
}
