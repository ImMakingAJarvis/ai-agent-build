package main

// pools_test.go — card pgq-18: the lane/pool table and the pool gate. A
// lane offers only its own pools, so a job whose pool is somewhere else —
// a test pool, a driver this box does not have — is never handed to it.

import (
	"reflect"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// The table: "" serves everything, local serves this box's engines, cloud
// serves the paid drivers.
func TestLanePools(t *testing.T) {
	cases := []struct {
		lane string
		want []string
	}{
		{"", []string{agentjob.PoolBrain, agentjob.PoolIGPU, agentjob.PoolCloud}},
		{laneLocal, []string{agentjob.PoolBrain, agentjob.PoolIGPU}},
		{laneCloud, []string{agentjob.PoolCloud}},
	}
	for _, c := range cases {
		if got := lanePools(c.lane); !reflect.DeepEqual(got, c.want) {
			t.Errorf("lanePools(%q) = %v, want %v", c.lane, got, c.want)
		}
	}
	// parsePools trims and drops empties.
	if got := parsePools(" brain , , igpu ,"); !reflect.DeepEqual(got, []string{"brain", "igpu"}) {
		t.Errorf("parsePools = %v", got)
	}
	if got := parsePools("  "); len(got) != 0 {
		t.Errorf("parsePools(blank) = %v, want empty", got)
	}
}

// A job whose pool is outside the lane's set is never offered by plain
// next — a test pool (driver "pgqtest") and a pool for hardware this box
// does not have both stay out, while a pool inside the set is picked.
func TestUnknownPoolNeverOffered(t *testing.T) {
	s := laneStore(t)
	// Priority puts the odd job first: if the gate did not hold, this is
	// the one next would hand out.
	seedWithDriver(t, s, "weirdjob", "pgqtest", 100)
	seedWithDriver(t, s, "remotejob", "m1", 90)
	seedWithDriver(t, s, "realjob", "local", 10)

	// The default lane ("") serves brain, igpu and cloud — not pgqtest,
	// not a node's pool.
	j, err := nextRunnableLane(s, "", lanePools(""))
	if err != nil {
		t.Fatal(err)
	}
	if j == nil || j.ID != "realjob" {
		t.Fatalf("default lane offered %v, want realjob", j)
	}
	// And so does the local lane, and so does a lane asked for pools it
	// does not serve.
	if id := nextID(t, s, laneLocal); id != "realjob" {
		t.Fatalf("local lane offered %q", id)
	}
	if j, err := nextRunnableLane(s, laneCloud, lanePools(laneCloud)); err != nil || j != nil {
		t.Fatalf("cloud lane got (%v, %v), want nothing", j, err)
	}

	// -pool overrides the lane: the test pool is then offered, which is
	// how a pgq test node takes its own jobs.
	j, err = nextRunnableLane(s, "", parsePools("pgqtest"))
	if err != nil {
		t.Fatal(err)
	}
	if j == nil || j.ID != "weirdjob" {
		t.Fatalf("-pool pgqtest offered %v, want weirdjob", j)
	}
	// An explicit empty set offers everything (the pre-pool behaviour).
	if ok := inPools(nil, "pgqtest"); !ok {
		t.Fatal("an empty pool set must offer every pool")
	}
}

// The pool a job needs comes from its driver and tags (agentjob.PoolFor).
func TestJobPool(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	seedWithDriver(t, s, "a", "sonnet", 10)
	seedWithDriver(t, s, "b", "igpu", 10)
	j, err := s.Get("a")
	if err != nil {
		t.Fatal(err)
	}
	if got := jobPool(j); got != agentjob.PoolCloud {
		t.Errorf("sonnet job pool = %q", got)
	}
	j, err = s.Get("b")
	if err != nil {
		t.Fatal(err)
	}
	if got := jobPool(j); got != agentjob.PoolIGPU {
		t.Errorf("igpu job pool = %q", got)
	}
}
