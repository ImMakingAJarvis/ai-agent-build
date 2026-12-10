// Package planeepic scaffolds a new "one project per epic" board (the
// board standard — see docs/work-board/NOTES.md): a Plane project with
// the standard state set, the epic label, and the workspace's members
// added as editors so they can move items.
package planeepic

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/plane"
)

// stateSpec is one column of the standard board.
type stateSpec struct {
	name     string
	group    string
	color    string
	sequence float64
}

// StandardStates is the state set every epic project gets — the same
// columns as AAB (scripts/plane-setup.sh). Sequences are (i+1)*1000 so
// new states can be inserted later without renumbering.
var StandardStates = []stateSpec{
	{"Backlog", "backlog", "#94A3B8", 1000},
	{"Planning", "unstarted", "#0EA5E9", 2000},
	{"Plan review", "unstarted", "#6366F1", 3000},
	{"Plan approved", "unstarted", "#8B5CF6", 4000},
	{"Ready", "unstarted", "#22C55E", 5000},
	{"In progress", "started", "#F59E0B", 6000},
	{"Blocked", "started", "#EF4444", 7000},
	{"Done", "completed", "#10B981", 8000},
}

// EpicLabelName and EpicLabelColor are the label that marks an epic item
// (the plan_epic trigger looks for it).
const (
	EpicLabelName  = "epic"
	EpicLabelColor = "#6366F1"
)

// EditorRole is the Plane project role code for editor — viewer (the
// default on a bare add) cannot move work items.
const EditorRole = 20

// SanitizeProjectName makes a title usable as a Plane project name. This
// Plane build rejects a long list of "special characters" in project
// names ("." ":" "+" "(" ")" "&" "-" "," "@" ...), so anything outside
// the known-safe set (letters, digits, space, /, _, ') becomes a space.
// Work-item names have no such restriction — only project names.
func SanitizeProjectName(name string) string {
	var b strings.Builder
	b.Grow(len(name))
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == ' ' || r == '/' || r == '_' || r == '\'':
			b.WriteRune(r)
		default:
			b.WriteRune(' ')
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// EnsureProject finds the project by name or identifier
// (case-insensitive) or creates it with the given identifier. Plane
// requires the identifier at creation — it is not auto-generated. The
// name is sanitized (Plane rejects special characters in project names);
// work items created elsewhere keep the unsanitized title.
func EnsureProject(ctx context.Context, c *plane.Client, name, identifier string) (*plane.Project, error) {
	name = SanitizeProjectName(name)
	projects, err := c.ListProjects(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing projects: %w", err)
	}
	for i := range projects {
		if strings.EqualFold(projects[i].Name, name) || strings.EqualFold(projects[i].Identifier, identifier) {
			return &projects[i], nil
		}
	}
	p, err := c.CreateProject(ctx, name, identifier)
	if err != nil {
		return nil, fmt.Errorf("creating project %q (%s): %w", name, identifier, err)
	}
	return p, nil
}

// EnsureBoard gives the project the standard board: the standard states
// and the epic label. Idempotent — existing states and labels (matched
// by name, case-insensitively) are left alone. It also prunes the extra
// default states Plane auto-creates on new projects (Todo, Cancelled,
// ...), but only when no work item references one — same rule as
// scripts/plane-setup.sh.
func EnsureBoard(ctx context.Context, c *plane.Client, projectID string) error {
	states, err := c.ListStates(ctx, projectID)
	if err != nil {
		return fmt.Errorf("listing states: %w", err)
	}
	have := make(map[string]bool, len(states))
	for _, s := range states {
		have[strings.ToLower(s.Name)] = true
	}
	for _, spec := range StandardStates {
		if have[strings.ToLower(spec.name)] {
			continue
		}
		if _, err := c.CreateState(ctx, projectID, spec.name, spec.group, spec.color, spec.sequence); err != nil {
			return fmt.Errorf("creating state %q: %w", spec.name, err)
		}
	}
	// Prune non-standard states Plane auto-creates, once the project has
	// states of its own. Re-list after creating: the new states are not in
	// the original listing.
	states, err = c.ListStates(ctx, projectID)
	if err != nil {
		return fmt.Errorf("listing states: %w", err)
	}
	used, err := usedStateIDs(ctx, c, projectID)
	if err != nil {
		return err
	}
	for _, s := range states {
		if isStandard(s.Name) || used[s.ID] {
			continue
		}
		if err := c.DeleteState(ctx, projectID, s.ID); err != nil {
			return fmt.Errorf("deleting unused state %q: %w", s.Name, err)
		}
	}
	labels, err := c.ListLabels(ctx, projectID)
	if err != nil {
		return fmt.Errorf("listing labels: %w", err)
	}
	found := false
	for _, l := range labels {
		if strings.EqualFold(l.Name, EpicLabelName) {
			found = true
			break
		}
	}
	if !found {
		if _, err := c.CreateLabel(ctx, projectID, EpicLabelName, EpicLabelColor); err != nil {
			return fmt.Errorf("creating %q label: %w", EpicLabelName, err)
		}
	}
	return nil
}

// isStandard reports whether name is one of the standard board states
// (case-insensitive).
func isStandard(name string) bool {
	for _, spec := range StandardStates {
		if strings.EqualFold(spec.name, name) {
			return true
		}
	}
	return false
}

// usedStateIDs returns the set of state IDs referenced by work items in
// the project — a state in use must not be deleted.
func usedStateIDs(ctx context.Context, c *plane.Client, projectID string) (map[string]bool, error) {
	items, err := c.ListWorkItems(ctx, projectID)
	if err != nil {
		return nil, fmt.Errorf("listing work items: %w", err)
	}
	used := make(map[string]bool, len(items))
	for _, it := range items {
		used[it.State] = true // WorkItem.State is the state ID
	}
	return used, nil
}

// EnsureMembers adds the given workspace-member emails to the project as
// editors. Idempotent: members already in the project are skipped (the
// member list carries no role, so membership is the only check).
// Emails that are not workspace members are skipped with a note — the
// caller decides what to do about them.
func EnsureMembers(ctx context.Context, c *plane.Client, projectID string, emails []string) (added, skipped []string, err error) {
	wsMembers, err := c.ListWorkspaceMembers(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("listing workspace members: %w", err)
	}
	return ensureMembers(ctx, c, wsMembers, projectID, emails)
}

// ensureMembers is EnsureMembers with the workspace member list already
// fetched — a sweep calls it once per project and lists the workspace
// once for all of them (EnsureMembers re-listed per call, which doubled
// the sweep's API traffic).
func ensureMembers(ctx context.Context, c *plane.Client, wsMembers []plane.WorkspaceMember, projectID string, emails []string) (added, skipped []string, err error) {
	byEmail := make(map[string]string, len(wsMembers))
	for _, m := range wsMembers {
		byEmail[strings.ToLower(m.Email)] = m.ID
	}
	projMembers, err := c.ListProjectMembers(ctx, projectID)
	if err != nil {
		return nil, nil, fmt.Errorf("listing project members: %w", err)
	}
	inProject := make(map[string]bool, len(projMembers))
	for _, m := range projMembers {
		inProject[m.ID] = true
	}
	for _, email := range emails {
		userID, ok := byEmail[strings.ToLower(strings.TrimSpace(email))]
		if !ok {
			skipped = append(skipped, email)
			continue
		}
		if inProject[userID] {
			continue
		}
		if err := c.AddProjectMember(ctx, projectID, userID, EditorRole); err != nil {
			return added, skipped, fmt.Errorf("adding %s as editor: %w", email, err)
		}
		added = append(added, email)
	}
	return added, skipped, nil
}

// MemberAdd is one editor membership SyncMembers created.
type MemberAdd struct {
	Project string // project identifier
	Email   string
}

// MemberSync is the result of putting every workspace member on every
// project. Inaccessible projects are ones this key cannot read (it is
// not a member); the rest of the workspace is still updated.
type MemberSync struct {
	Projects     int
	Added        []MemberAdd
	Inaccessible []string
	// Skipped is set when a MemberSyncer found the workspace unchanged
	// since its last successful sweep: no per-project calls were made.
	Skipped bool
}

// SyncMembers adds every workspace member to every project as an editor.
// It is the membership rule for the board: a project created earlier, and
// a user added to the workspace later, both end up with the full set.
// Idempotent — someone already on the project is left alone, including
// their role. A project this key cannot see is listed in Inaccessible
// and does not fail the sync. This is the one-shot sweep (CLI use); a
// long-running caller wants a MemberSyncer, which sweeps only when the
// workspace changed.
func SyncMembers(ctx context.Context, c *plane.Client) (MemberSync, error) {
	wsMembers, err := c.ListWorkspaceMembers(ctx)
	if err != nil {
		return MemberSync{}, fmt.Errorf("listing workspace members: %w", err)
	}
	projects, err := c.ListProjects(ctx)
	if err != nil {
		return MemberSync{}, fmt.Errorf("listing projects: %w", err)
	}
	return sweepMembers(ctx, c, wsMembers, projects, 0)
}

// sweepMembers runs the full per-project sweep over an already-listed
// workspace. pause is the gap between per-project member reads (0 for
// the one-shot CLI path); a rate-limited or repeatedly failing project
// aborts the rest of the pass so a 429 storm cannot stall it — the
// caller retries on its next pass.
func sweepMembers(ctx context.Context, c *plane.Client, wsMembers []plane.WorkspaceMember, projects []plane.Project, pause time.Duration) (MemberSync, error) {
	var emails []string
	for _, m := range wsMembers {
		if strings.TrimSpace(m.Email) == "" {
			continue
		}
		emails = append(emails, m.Email)
	}
	var sync MemberSync
	sync.Projects = len(projects)
	var errs []error
	consecutive := 0
	for i, p := range projects {
		if pause > 0 && i > 0 {
			select {
			case <-ctx.Done():
				return sync, errors.Join(append(errs, ctx.Err())...)
			case <-time.After(pause):
			}
		}
		added, _, err := ensureMembers(ctx, c, wsMembers, p.ID, emails)
		if err != nil {
			var apiErr *plane.APIError
			if errors.As(err, &apiErr) && (apiErr.Status == http.StatusForbidden || apiErr.Status == http.StatusNotFound) {
				sync.Inaccessible = append(sync.Inaccessible, projectRef(p))
				consecutive = 0
				continue
			}
			errs = append(errs, fmt.Errorf("%s: %w", projectRef(p), err))
			consecutive++
			if plane.IsRateLimited(err) {
				errs = append(errs, fmt.Errorf("member sweep aborted at %s: Plane rate limit; the remaining %d project(s) are deferred to the next pass", projectRef(p), len(projects)-i-1))
				break
			}
			if consecutive >= sweepMaxConsecutiveErrors {
				errs = append(errs, fmt.Errorf("member sweep aborted at %s: %d consecutive project failures; the rest are deferred to the next pass", projectRef(p), consecutive))
				break
			}
			continue
		}
		consecutive = 0
		for _, email := range added {
			sync.Added = append(sync.Added, MemberAdd{Project: projectRef(p), Email: email})
		}
	}
	return sync, errors.Join(errs...)
}

// sweepMaxConsecutiveErrors aborts a sweep after this many consecutive
// project failures. A rate-limited project aborts it at once regardless.
const sweepMaxConsecutiveErrors = 5

// DefaultSyncPause is the gap between per-project member reads inside a
// sweep. The workspace holds ~95 projects and one bot API key is shared
// by every service, so a sweep spaces its reads out (~10 s over the
// workspace) instead of firing them as a burst that trips Plane's rate
// limiter.
const DefaultSyncPause = 100 * time.Millisecond

// MemberSyncer runs the member sweep incrementally: it sweeps only when
// the workspace-member set or the project set changed since its last
// successful sweep.
//
// It exists because the bridge used to sweep the whole workspace on
// every start and every 5-minute catch-up tick (~95 projects → ~190 API
// calls per pass), which slowed the bridge and tripped Plane's burst
// limiter (m9-2g, 2026-12). An unchanged pass now costs two listing
// calls; the sweep spaces its per-project reads, aborts the rest of a
// pass on a rate limit, and only records the workspace state once the
// sweep fully succeeded — a failed or aborted sweep retries next pass.
// The state is in-memory: a bridge restart sweeps once, then skips.
type MemberSyncer struct {
	client *plane.Client
	// Pause is the gap between per-project reads in a sweep; set it to 0
	// in tests.
	Pause time.Duration

	mu sync.Mutex
	fp string // fingerprint of the workspace state the last full sweep covered
}

// NewMemberSyncer builds a syncer over c with the default sweep pause.
// Give it a client whose MaxRateAttempts is 1 so a 429 surfaces at once
// and the sweep aborts instead of sleeping inside the call.
func NewMemberSyncer(c *plane.Client) *MemberSyncer {
	return &MemberSyncer{client: c, Pause: DefaultSyncPause}
}

// Sync puts every workspace member on every project as an editor, the
// same rule SyncMembers enforces, but skips the per-project work when
// neither the workspace members nor the projects changed since the last
// successful sweep (Skipped in that case). Errors mean the state was
// not recorded, so the next pass retries the sweep.
func (s *MemberSyncer) Sync(ctx context.Context) (MemberSync, error) {
	wsMembers, err := s.client.ListWorkspaceMembers(ctx)
	if err != nil {
		return MemberSync{}, fmt.Errorf("listing workspace members: %w", err)
	}
	projects, err := s.client.ListProjects(ctx)
	if err != nil {
		return MemberSync{}, fmt.Errorf("listing projects: %w", err)
	}
	fp := workspaceFingerprint(wsMembers, projects)
	s.mu.Lock()
	unchanged := s.fp != "" && s.fp == fp
	s.mu.Unlock()
	if unchanged {
		return MemberSync{Projects: len(projects), Skipped: true}, nil
	}
	sync, err := sweepMembers(ctx, s.client, wsMembers, projects, s.Pause)
	if err != nil {
		return sync, err
	}
	s.mu.Lock()
	s.fp = fp
	s.mu.Unlock()
	return sync, nil
}

// workspaceFingerprint hashes the workspace-member emails and the project
// ids — the only inputs that decide whether a sweep could change
// anything. Same hash → the last successful sweep already covered this
// state.
func workspaceFingerprint(wsMembers []plane.WorkspaceMember, projects []plane.Project) string {
	h := sha256.New()
	emails := make([]string, 0, len(wsMembers))
	for _, m := range wsMembers {
		if e := strings.ToLower(strings.TrimSpace(m.Email)); e != "" {
			emails = append(emails, e)
		}
	}
	sort.Strings(emails)
	for _, e := range emails {
		fmt.Fprintf(h, "m %s\n", e)
	}
	ids := make([]string, 0, len(projects))
	for _, p := range projects {
		ids = append(ids, p.ID)
	}
	sort.Strings(ids)
	for _, id := range ids {
		fmt.Fprintf(h, "p %s\n", id)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func projectRef(p plane.Project) string {
	if p.Identifier != "" {
		return p.Identifier
	}
	return p.ID
}
