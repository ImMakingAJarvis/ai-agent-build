package mockups

import (
	"testing"
	"time"
)

func TestComparisonLifecycle(t *testing.T) {
	dir, now := t.TempDir(), time.Now()
	if _, err := Create(dir, "short", [2]string{"x", "y"}, now); err == nil {
		t.Fatal("a brief of five characters was accepted")
	}
	r, err := Create(dir, "a status page for the washing machine", [2]string{"x", "y"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if Choose(dir, r.ID, "a", now) == nil {
		t.Fatal("picked before the pages exist")
	}
	for _, m := range []string{"x", "y"} {
		c, _ := Get(dir, r.ID)
		side := c.Wants(m)
		if side < 0 || c.Models[side] != m {
			t.Fatalf("%s: side %d of %v", m, side, c.Models)
		}
		if err := Save(dir, r.ID, side, "<html>"+m, Result{Seconds: 3, Finished: now}); err != nil {
			t.Fatal(err)
		}
	}
	c, _ := Get(dir, r.ID)
	if !c.Ready() || c.Wants("x") != -1 {
		t.Fatalf("not ready: %+v", c)
	}
	if err := Choose(dir, r.ID, "b", now); err != nil {
		t.Fatal(err)
	}
	if Choose(dir, r.ID, "a", now) == nil {
		t.Fatal("the pick was changed after the names were shown")
	}
	if l := List(dir); len(l) != 1 || l[0].Pick == nil || l[0].Pick.Side != "b" {
		t.Fatalf("%+v", l)
	}
	if _, err := HTML(dir, "../x", "a"); err == nil {
		t.Fatal("read outside the store")
	}
}

func TestOrderIsRandom(t *testing.T) {
	dir, seen := t.TempDir(), map[string]bool{}
	for range 64 {
		r, err := Create(dir, "a status page for the washing machine", [2]string{"x", "y"}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		seen[r.Models[0]] = true
	}
	if len(seen) != 2 {
		t.Fatal("side A is always the same model")
	}
}
