// Package improve is the file store behind the improve loop's proposals
// (docs/improve-loop.md): system improvements an idle improve run found
// but did not implement, waiting for the owner's decision. Approved
// proposals are scheduled as planning jobs; rejected ones are never
// queued. One JSON file per proposal under
// <dataDir>/improve/proposals/<id>.json.
package improve

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"
)

// Proposal statuses, in lifecycle order: proposed -> approved -> scheduled;
// proposed -> rejected is the other terminal state.
const (
	StatusProposed  = "proposed"
	StatusApproved  = "approved"
	StatusRejected  = "rejected"
	StatusScheduled = "scheduled"
)

// ErrDecided: the proposal already carries a decision (first decision
// wins — the same rule the job store's approval files use).
var ErrDecided = errors.New("improve: proposal already decided")

// ErrNotFound: no proposal with that id.
var ErrNotFound = errors.New("improve: proposal not found")

// ErrBadStatus: the operation does not apply to the proposal's status
// (e.g. scheduling something that is not approved).
var ErrBadStatus = errors.New("improve: proposal not in the right status for this operation")

// Proposal is one improvement suggestion. Why and Proposal carry the
// argument: Why is the problem or opportunity, Proposal is what to change
// and how, concretely — the text the scheduled planning job receives.
type Proposal struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Area      string    `json:"area,omitempty"`
	Why       string    `json:"why,omitempty"`
	Proposal  string    `json:"proposal"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
	DecidedBy string    `json:"decided_by,omitempty"`
	DecidedAt *time.Time `json:"decided_at,omitempty"`
	Note      string    `json:"note,omitempty"`
	JobID     string    `json:"job_id,omitempty"`
}

var idRe = regexp.MustCompile(`^imp-[0-9]{8}-[0-9a-f]{6}$`)

// JobID is the agent-job id an approved proposal is scheduled under. The
// improveplan- prefix keeps it clear of the top-up's improve-<slug>
// inspection jobs (docs/improve-loop.md).
func JobID(id string) string { return "improveplan-" + id }

// Store is a proposal directory.
type Store struct{ Dir string }

// NewStore returns the store under <dataDir>/improve/proposals.
func NewStore(dataDir string) *Store {
	return &Store{Dir: filepath.Join(dataDir, "improve", "proposals")}
}

func validID(id string) bool { return idRe.MatchString(id) }

func newID(now time.Time) (string, error) {
	var b [3]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return fmt.Sprintf("imp-%s-%s", now.Format("20060102"), hex.EncodeToString(b[:])), nil
}

// Add validates and writes a new proposal with a generated id, returning
// the stored copy. Title and Proposal are required.
func (s *Store) Add(p Proposal) (Proposal, error) {
	if p.Title == "" || p.Proposal == "" {
		return Proposal{}, errors.New("improve: title and proposal are required")
	}
	now := time.Now().UTC()
	id, err := newID(now)
	if err != nil {
		return Proposal{}, err
	}
	p.ID, p.Status, p.CreatedAt = id, StatusProposed, now
	if err := s.write(p); err != nil {
		return Proposal{}, err
	}
	return p, nil
}

func (s *Store) path(id string) string {
	return filepath.Join(s.Dir, id+".json")
}

func (s *Store) write(p Proposal) error {
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path(p.ID) + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.path(p.ID))
}

// Get reads one proposal.
func (s *Store) Get(id string) (Proposal, error) {
	if !validID(id) {
		return Proposal{}, fmt.Errorf("%w: bad id %q", ErrNotFound, id)
	}
	b, err := os.ReadFile(s.path(id))
	if err != nil {
		if os.IsNotExist(err) {
			return Proposal{}, fmt.Errorf("%w: %s", ErrNotFound, id)
		}
		return Proposal{}, err
	}
	var p Proposal
	if err := json.Unmarshal(b, &p); err != nil {
		return Proposal{}, fmt.Errorf("improve: corrupt proposal %s: %w", id, err)
	}
	return p, nil
}

// List returns proposals, oldest first. An empty status lists all;
// otherwise only that status.
func (s *Store) List(status string) ([]Proposal, error) {
	ents, err := os.ReadDir(s.Dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []Proposal
	for _, e := range ents {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		id := e.Name()[:len(e.Name())-len(".json")]
		p, err := s.Get(id)
		if err != nil {
			continue // skip corrupt files rather than fail the list
		}
		if status != "" && p.Status != status {
			continue
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

// Decide records the one decision for a proposal: approve or reject, with
// the decider and an optional note. A proposal that already carries a
// decision is refused (ErrDecided) — first decision wins. Approving does
// not schedule; the caller (CLI or dashboard) schedules via MarkScheduled
// after the planning job is queued, so a failed enqueue never loses the
// approval.
func (s *Store) Decide(id, by, note string, approve bool) (Proposal, error) {
	p, err := s.Get(id)
	if err != nil {
		return Proposal{}, err
	}
	switch p.Status {
	case StatusProposed:
	case StatusApproved, StatusRejected, StatusScheduled:
		return Proposal{}, fmt.Errorf("%w: %s is %s", ErrDecided, id, p.Status)
	default:
		return Proposal{}, fmt.Errorf("improve: %s has unknown status %q", id, p.Status)
	}
	now := time.Now().UTC()
	if approve {
		p.Status = StatusApproved
	} else {
		p.Status = StatusRejected
	}
	p.DecidedBy, p.DecidedAt, p.Note = by, &now, note
	if err := s.write(p); err != nil {
		return Proposal{}, err
	}
	return p, nil
}

// MarkScheduled records that the approved proposal's planning job
// (JobID(id)) is queued: status scheduled, JobID set. Only an approved
// proposal can be scheduled, and only once.
func (s *Store) MarkScheduled(id, jobID string) (Proposal, error) {
	p, err := s.Get(id)
	if err != nil {
		return Proposal{}, err
	}
	if p.Status != StatusApproved {
		return Proposal{}, fmt.Errorf("%w: %s is %s, not approved", ErrBadStatus, id, p.Status)
	}
	if p.JobID != "" {
		return Proposal{}, fmt.Errorf("%w: %s already scheduled as %s", ErrBadStatus, id, p.JobID)
	}
	p.Status, p.JobID = StatusScheduled, jobID
	if err := s.write(p); err != nil {
		return Proposal{}, err
	}
	return p, nil
}