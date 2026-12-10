package planeepic

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/plane"
)

func TestSanitizeProjectName(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"Test", "Test"},
		{"Full e2e test and fix of voice chat.", "Full e2e test and fix of voice chat"},
		{"Work board: Plane + Plan with model", "Work board Plane Plan with model"},
		{"Own voice channel: camera mics + direct Sonos/Google speakers (no Home Assistant)",
			"Own voice channel camera mics direct Sonos/Google speakers no Home Assistant"},
		{"NoBrakes & friends", "NoBrakes friends"},
		{"a - b", "a b"},
		{"  spaced   out  ", "spaced out"},
	}
	for _, tc := range cases {
		if got := SanitizeProjectName(tc.in); got != tc.want {
			t.Errorf("SanitizeProjectName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// memberBoard is a tiny Plane: three users (u1-u3), projects "open"
// (starts with u1 as a member) and "closed" (refuses member reads with
// 403). Tests mutate it mid-run (add projects, add users, block a
// project with another status) and read per-endpoint hit counts to
// assert how much API traffic a pass made.
type memberBoard struct {
	mu       sync.Mutex
	ws       []map[string]string        // workspace members (id, email)
	projects []map[string]string        // projects (id, name, identifier)
	members  map[string]map[string]bool // project id -> user id
	blocked  map[string]int             // project id -> status to answer member reads with
	hits     map[string]int             // endpoint key -> requests served
	posts    []string
}

func newMemberBoard() *memberBoard {
	return &memberBoard{
		ws: []map[string]string{
			{"id": "u1", "email": "u1"},
			{"id": "u2", "email": "u2"},
			{"id": "u3", "email": "u3"},
		},
		projects: []map[string]string{
			{"id": "open", "name": "Open", "identifier": "OPEN"},
			{"id": "closed", "name": "Closed", "identifier": "CLOSED"},
		},
		members: map[string]map[string]bool{"open": {"u1": true}},
		blocked: map[string]int{"closed": http.StatusForbidden},
		hits:    map[string]int{},
	}
}

// addProject appends a project to the workspace listing.
func (b *memberBoard) addProject(id, name, identifier string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.projects = append(b.projects, map[string]string{"id": id, "name": name, "identifier": identifier})
}

// addWorkspaceMember appends a user to the workspace member listing.
func (b *memberBoard) addWorkspaceMember(id, email string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ws = append(b.ws, map[string]string{"id": id, "email": email})
}

// blockProject makes member reads of one project answer with status (0
// removes the block).
func (b *memberBoard) blockProject(id string, status int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if status == 0 {
		delete(b.blocked, id)
		return
	}
	b.blocked[id] = status
}

func (b *memberBoard) hit(name string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.hits[name]
}

func (b *memberBoard) count(name string) {
	b.mu.Lock()
	b.hits[name]++
	b.mu.Unlock()
}

func TestSyncMembersAddsEveryUserToEveryProject(t *testing.T) {
	board := newMemberBoard()
	srv := httptest.NewServer(board)
	defer srv.Close()
	c, err := plane.New(plane.Config{BaseURL: srv.URL, APIKey: "k", Workspace: "jarvis"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	sync, err := SyncMembers(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	if sync.Projects != 2 {
		t.Fatalf("projects = %d, want 2", sync.Projects)
	}
	if len(sync.Inaccessible) != 1 || sync.Inaccessible[0] != "CLOSED" {
		t.Fatalf("inaccessible = %v, want [CLOSED]", sync.Inaccessible)
	}
	got := addedSet(sync.Added)
	want := []string{"OPEN u2", "OPEN u3"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("added = %v, want %v", got, want)
	}
	again, err := SyncMembers(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Added) != 0 {
		t.Fatalf("second sync added %v, want nothing", again.Added)
	}
}

func addedSet(adds []MemberAdd) []string {
	var out []string
	for _, a := range adds {
		out = append(out, a.Project+" "+a.Email)
	}
	sort.Strings(out)
	return out
}

func (b *memberBoard) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/api/v1/workspaces/jarvis/members/" && r.Method == http.MethodGet:
		b.count("ws")
		b.mu.Lock()
		out := append([]map[string]string(nil), b.ws...)
		b.mu.Unlock()
		json.NewEncoder(w).Encode(out)
	case r.URL.Path == "/api/v1/workspaces/jarvis/projects/" && r.Method == http.MethodGet:
		b.count("projects")
		b.mu.Lock()
		out := append([]map[string]string(nil), b.projects...)
		b.mu.Unlock()
		json.NewEncoder(w).Encode(map[string]any{
			"results":            out,
			"next_page_results": false,
		})
	case strings.HasPrefix(r.URL.Path, "/api/v1/workspaces/jarvis/projects/") && strings.HasSuffix(r.URL.Path, "/members/"):
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/workspaces/jarvis/projects/"), "/members/")
		verb := "get"
		if r.Method == http.MethodPost {
			verb = "add"
		}
		b.count(verb + ":" + id)
		b.mu.Lock()
		status, blocked := b.blocked[id]
		b.mu.Unlock()
		if blocked {
			http.Error(w, `{"detail":"no"}`, status)
			return
		}
		if r.Method == http.MethodGet {
			b.mu.Lock()
			var out []map[string]string
			for uid := range b.members[id] {
				out = append(out, map[string]string{"id": uid, "email": uid})
			}
			b.mu.Unlock()
			json.NewEncoder(w).Encode(out)
			return
		}
		if r.Method == http.MethodPost {
			var body struct {
				Member string `json:"member"`
				Role   int    `json:"role"`
			}
			json.NewDecoder(r.Body).Decode(&body)
			if body.Role != EditorRole {
				http.Error(w, "role", http.StatusBadRequest)
				return
			}
			b.mu.Lock()
			if b.members[id] == nil {
				b.members[id] = map[string]bool{}
			}
			b.members[id][body.Member] = true
			b.posts = append(b.posts, id+" "+body.Member)
			b.mu.Unlock()
			w.WriteHeader(http.StatusCreated)
			json.NewEncoder(w).Encode(map[string]any{"id": "mem", "role": body.Role})
			return
		}
		http.NotFound(w, r)
	default:
		http.NotFound(w, r)
	}
}

// syncerClient is a plane client for MemberSyncer tests: MaxRateAttempts
// 1 like the bridge's member-sync client, so a 429 surfaces at once
// instead of the test sleeping out the client's retry windows.
func syncerClient(t *testing.T, srv *httptest.Server) *plane.Client {
	t.Helper()
	c, err := plane.New(plane.Config{BaseURL: srv.URL, APIKey: "k", Workspace: "jarvis", MaxRateAttempts: 1})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestMemberSyncerSkipsUnchangedWorkspace(t *testing.T) {
	b := newMemberBoard()
	srv := httptest.NewServer(b)
	defer srv.Close()
	s := NewMemberSyncer(syncerClient(t, srv))
	s.Pause = 0
	ctx := context.Background()

	first, err := s.Sync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if first.Skipped {
		t.Fatal("first sync should sweep, not skip")
	}
	if len(first.Added) != 2 {
		t.Fatalf("first sync added %v, want OPEN u2 + OPEN u3", first.Added)
	}
	memberReads, wsHits := b.hit("get:open"), b.hit("ws")

	second, err := s.Sync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !second.Skipped {
		t.Fatal("unchanged workspace should skip the sweep")
	}
	if len(second.Added) != 0 {
		t.Fatalf("skipped pass added %v, want nothing", second.Added)
	}
	if got := b.hit("get:open") - memberReads; got != 0 {
		t.Fatalf("unchanged pass made %d per-project member reads, want 0", got)
	}
	if got := b.hit("ws") - wsHits; got != 1 {
		t.Fatalf("unchanged pass listed workspace members %d times, want exactly 1", got)
	}
}

func TestMemberSyncerSweepsWhenMemberAdded(t *testing.T) {
	b := newMemberBoard()
	srv := httptest.NewServer(b)
	defer srv.Close()
	s := NewMemberSyncer(syncerClient(t, srv))
	s.Pause = 0
	ctx := context.Background()

	if _, err := s.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	b.addWorkspaceMember("u4", "u4")

	second, err := s.Sync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if second.Skipped {
		t.Fatal("a new workspace member should trigger a sweep")
	}
	got := addedSet(second.Added)
	if len(got) != 1 || got[0] != "OPEN u4" {
		t.Fatalf("added = %v, want [OPEN u4]", got)
	}

	third, err := s.Sync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !third.Skipped {
		t.Fatal("sync after the sweep should skip")
	}
}

func TestMemberSyncerSweepsWhenProjectAdded(t *testing.T) {
	b := newMemberBoard()
	srv := httptest.NewServer(b)
	defer srv.Close()
	s := NewMemberSyncer(syncerClient(t, srv))
	s.Pause = 0
	ctx := context.Background()

	if _, err := s.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	b.addProject("fresh", "Fresh", "FRESH")

	second, err := s.Sync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if second.Skipped {
		t.Fatal("a new project should trigger a sweep")
	}
	if b.hit("get:fresh") == 0 {
		t.Fatal("the new project's members were never read")
	}
	got := addedSet(second.Added)
	want := []string{"FRESH u1", "FRESH u2", "FRESH u3"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("added = %v, want %v", got, want)
	}

	third, err := s.Sync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !third.Skipped {
		t.Fatal("sync after the sweep should skip")
	}
}

func TestMemberSyncerAbortsOnRateLimit(t *testing.T) {
	b := newMemberBoard()
	b.addProject("third", "Third", "THIRD")
	b.blockProject("closed", http.StatusTooManyRequests) // 429 instead of 403
	srv := httptest.NewServer(b)
	defer srv.Close()
	s := NewMemberSyncer(syncerClient(t, srv))
	s.Pause = 0
	ctx := context.Background()

	first, err := s.Sync(ctx)
	if err == nil {
		t.Fatal("a rate-limited sweep should fail the pass")
	}
	if !strings.Contains(err.Error(), "rate limit") {
		t.Fatalf("error = %v, want it to mention the rate limit", err)
	}
	if b.hit("get:third") != 0 {
		t.Fatal("the sweep continued past the rate limit")
	}
	if len(first.Added) != 2 {
		t.Fatalf("projects before the limit added %v, want OPEN u2 + OPEN u3", first.Added)
	}

	// The failed pass recorded nothing: next pass sweeps again, and once
	// the limit is lifted the workspace ends up complete.
	b.blockProject("closed", http.StatusForbidden)
	second, err := s.Sync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if second.Skipped {
		t.Fatal("an aborted pass should not be treated as done")
	}
	if b.hit("get:third") == 0 {
		t.Fatal("the deferred project was never swept after the limit lifted")
	}
	thirdPass, err := s.Sync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !thirdPass.Skipped {
		t.Fatal("sync after the completed sweep should skip")
	}
}

func TestSyncMembersListsWorkspaceOncePerSweep(t *testing.T) {
	b := newMemberBoard()
	b.addProject("third", "Third", "THIRD")
	srv := httptest.NewServer(b)
	defer srv.Close()
	c, err := plane.New(plane.Config{BaseURL: srv.URL, APIKey: "k", Workspace: "jarvis"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SyncMembers(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	// The old sweep re-listed the workspace inside EnsureMembers, once
	// per project (3 projects → 4 listings). A sweep lists it once.
	if got := b.hit("ws"); got != 1 {
		t.Fatalf("sweep listed workspace members %d times, want 1", got)
	}
	for _, id := range []string{"open", "closed", "third"} {
		if got := b.hit("get:" + id); got != 1 {
			t.Fatalf("project %s member list read %d times, want 1", id, got)
		}
	}
}
