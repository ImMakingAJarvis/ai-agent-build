// Package mockups is the store behind the blind mock-up comparison on the
// Benchmarks page: one brief, one HTML page from each of two models, shown
// side by side without names until the owner picks. The dashboard writes the
// request and the pick; the planner (specs/planner.md) writes the pages.
//
//	<dir>/<id>/request.json   the brief and which model is side A and side B
//	<dir>/<id>/a.html, b.html the pages
//	<dir>/<id>/a.json, b.json how each run went
//	<dir>/<id>/pick.json      the owner's choice
package mockups

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Request is one comparison. Models[0] is side A, Models[1] side B; the order
// is random and must not reach the page before the pick.
type Request struct {
	ID      string    `json:"id"`
	Brief   string    `json:"brief"`
	Created time.Time `json:"created"`
	Models  [2]string `json:"models"`
}

// Result is how one side's run went. An Error without a page is final.
type Result struct {
	Seconds  float64   `json:"seconds"`
	Finished time.Time `json:"finished"`
	Error    string    `json:"error,omitempty"`
}

// Pick is the owner's choice: a, b or tie.
type Pick struct {
	Side string    `json:"side"`
	At   time.Time `json:"at"`
}

// Comparison is a request with whatever has been written for it so far.
type Comparison struct {
	Request
	Results [2]*Result
	Pick    *Pick
}

// Sides are the file names of Models[0] and Models[1].
var Sides = [2]string{"a", "b"}

// MaxBrief bounds a brief; both models read it whole.
const MaxBrief = 6000

var idRe = regexp.MustCompile(`^m-[0-9]{10}-[0-9a-f]{4}$`)

// Dir is where comparisons live under the planner's data directory.
func Dir(planningDir string) string { return filepath.Join(planningDir, "mockups") }

// Create stores a new comparison between two models in random order.
func Create(dir, brief string, models [2]string, now time.Time) (Request, error) {
	brief = strings.TrimSpace(brief)
	if len(brief) < 20 || len(brief) > MaxBrief {
		return Request{}, fmt.Errorf("the brief must be 20 to %d characters", MaxBrief)
	}
	var b [3]byte
	if _, err := rand.Read(b[:]); err != nil {
		return Request{}, err
	}
	if b[2]&1 == 1 {
		models[0], models[1] = models[1], models[0]
	}
	r := Request{ID: fmt.Sprintf("m-%d-%x", now.Unix(), b[:2]), Brief: brief, Created: now.UTC(), Models: models}
	return r, write(filepath.Join(dir, r.ID, "request.json"), r)
}

// List returns every comparison, newest first; unreadable ones are skipped.
func List(dir string) []Comparison {
	ents, _ := os.ReadDir(dir)
	var out []Comparison
	for _, e := range ents {
		if c, err := Get(dir, e.Name()); err == nil {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	return out
}

// Get reads one comparison.
func Get(dir, id string) (Comparison, error) {
	var c Comparison
	if !idRe.MatchString(id) {
		return c, errors.New("bad comparison id")
	}
	base := filepath.Join(dir, id)
	if err := read(filepath.Join(base, "request.json"), &c.Request); err != nil {
		return c, err
	}
	for i, s := range Sides {
		var r Result
		if read(filepath.Join(base, s+".json"), &r) == nil {
			c.Results[i] = &r
		}
	}
	var p Pick
	if read(filepath.Join(base, "pick.json"), &p) == nil {
		c.Pick = &p
	}
	return c, nil
}

// Ready reports whether both pages exist, so a pick is possible.
func (c Comparison) Ready() bool {
	return c.Results[0] != nil && c.Results[1] != nil && c.Results[0].Error == "" && c.Results[1].Error == ""
}

// Failed reports whether a side has given up, so there is nothing to compare.
func (c Comparison) Failed() bool {
	return (c.Results[0] != nil && c.Results[0].Error != "") || (c.Results[1] != nil && c.Results[1].Error != "")
}

// Wants returns the side model still has to make in c, or -1.
func (c Comparison) Wants(model string) int {
	for i, m := range c.Models {
		if m == model && c.Results[i] == nil {
			return i
		}
	}
	return -1
}

// Save writes one side's page and result; the result comes last because it is
// what marks the side finished.
func Save(dir, id string, side int, html string, r Result) error {
	base := filepath.Join(dir, id)
	if html != "" {
		if err := writeBytes(filepath.Join(base, Sides[side]+".html"), []byte(html)); err != nil {
			return err
		}
	}
	return write(filepath.Join(base, Sides[side]+".json"), r)
}

// HTML reads one side's page.
func HTML(dir, id, side string) ([]byte, error) {
	if !idRe.MatchString(id) || (side != "a" && side != "b") {
		return nil, os.ErrNotExist
	}
	return os.ReadFile(filepath.Join(dir, id, side+".html"))
}

// Choose records the pick. The first one stands: after it the names are out.
func Choose(dir, id, side string, now time.Time) error {
	c, err := Get(dir, id)
	switch {
	case err != nil:
		return err
	case side != "a" && side != "b" && side != "tie":
		return errors.New("pick a, b or tie")
	case !c.Ready():
		return errors.New("both mock-ups must be finished first")
	case c.Pick != nil:
		return errors.New("already picked")
	}
	return write(filepath.Join(dir, id, "pick.json"), Pick{Side: side, At: now.UTC()})
}

func read(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func write(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return writeBytes(path, append(b, '\n'))
}

func writeBytes(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
