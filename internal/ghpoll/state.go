package ghpoll

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// StateVersion is the on-disk schema version. A state file carrying any other
// version is not adopted: the poller starts fresh and seeds instead, because a
// shape it cannot read would replay history as events.
const StateVersion = 1

// MaxPRs bounds the per-PR map so a long-lived state file cannot grow without
// limit on a repo with a busy PR history. The oldest entries by UpdatedAt go
// first; a PR that falls out of the map looks unseen again, and the unseen rule
// (see Diff) then emits it once more, so the cap is set far above any page the
// poller reads.
const MaxPRs = 500

// MaxPublished bounds the dedupe list of message ids already published.
const MaxPublished = 200

// PRState is what the poller remembers about one pull request between polls:
// the fields Diff compares to decide whether an event happened.
type PRState struct {
	UpdatedAt time.Time `json:"updated_at"`
	State     string    `json:"state"` // open | closed
	Merged    bool      `json:"merged"`
	HeadSHA   string    `json:"head_sha"`
	Title     string    `json:"title"`
}

// State is the poller's whole persisted world. One file, rewritten atomically
// after every poll, so a restart resumes where the last poll left off rather
// than re-deriving (and re-emitting) the repo's history.
type State struct {
	Version           int                `json:"version"`
	Repo              string             `json:"repo"`
	Seeded            bool               `json:"seeded"`
	PRs               map[string]PRState `json:"prs"`
	ETags             map[string]string  `json:"etags"`
	Published         []string           `json:"published"`
	LastPoll          time.Time          `json:"last_poll,omitempty"`
	ConsecutiveErrors int                `json:"consecutive_errors"`
}

// NewState returns an empty, unseeded state for a repo. Unseeded is the
// migration guard: the first successful poll records every PR it sees without
// emitting, so adopting the poller never replays the repo's history into the
// events exchange.
func NewState(repo string) *State {
	return &State{
		Version: StateVersion,
		Repo:    repo,
		PRs:     map[string]PRState{},
		ETags:   map[string]string{},
	}
}

// LoadState reads the state file at path. A missing file is not an error: it
// means a first run, and the caller seeds. A file that exists but cannot be
// read or decoded is an error — silently starting fresh would replay history.
func LoadState(path string) (*State, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read state %s: %w", path, err)
	}
	var s State
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("decode state %s: %w", path, err)
	}
	if s.Version != StateVersion {
		return nil, fmt.Errorf("state %s has version %d, this build reads %d", path, s.Version, StateVersion)
	}
	if s.PRs == nil {
		s.PRs = map[string]PRState{}
	}
	if s.ETags == nil {
		s.ETags = map[string]string{}
	}
	return &s, nil
}

// Save writes the state atomically: a temp file in the same directory,
// fsynced, then renamed over the target. A crash mid-write leaves the previous
// state intact rather than a half-written JSON file the next start would reject.
func (s *State) Save(path string) error {
	s.trim()
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("encode state: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create state dir: %w", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if f, err := os.Open(tmp); err == nil {
		_ = f.Sync()
		_ = f.Close()
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("rename state into place: %w", err)
	}
	return nil
}

// trim enforces the two caps. Called by Save so no path can leave the state
// oversized.
func (s *State) trim() {
	if len(s.PRs) > MaxPRs {
		type kv struct {
			k string
			v PRState
		}
		all := make([]kv, 0, len(s.PRs))
		for k, v := range s.PRs {
			all = append(all, kv{k, v})
		}
		sort.Slice(all, func(i, j int) bool {
			return all[i].v.UpdatedAt.After(all[j].v.UpdatedAt)
		})
		keep := map[string]PRState{}
		for _, e := range all[:MaxPRs] {
			keep[e.k] = e.v
		}
		s.PRs = keep
	}
	if len(s.Published) > MaxPublished {
		s.Published = s.Published[len(s.Published)-MaxPublished:]
	}
}

// AlreadyPublished reports whether a message id was already published — the
// guard for the window between a successful publish and the state save that
// follows it.
func (s *State) AlreadyPublished(id string) bool {
	for _, p := range s.Published {
		if p == id {
			return true
		}
	}
	return false
}

// MarkPublished records a message id. Ids are kept in publish order; the
// oldest are dropped by trim.
func (s *State) MarkPublished(id string) {
	s.Published = append(s.Published, id)
}

// Put records the current view of one PR.
func (s *State) Put(n int, p PR) {
	s.PRs[fmt.Sprint(n)] = PRState{
		UpdatedAt: p.UpdatedAt,
		State:     p.State,
		Merged:    p.Merged,
		HeadSHA:   p.HeadSHA,
		Title:     p.Title,
	}
}

// Get returns the remembered view of a PR.
func (s *State) Get(n int) (PRState, bool) {
	v, ok := s.PRs[fmt.Sprint(n)]
	return v, ok
}
