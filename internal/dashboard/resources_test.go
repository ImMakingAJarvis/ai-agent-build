package dashboard

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/resources"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

// loadResFixture reads the live-shaped resourced /state fixture.
func loadResFixture(t *testing.T) resources.State {
	t.Helper()
	b, err := os.ReadFile("testdata/resources-state.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var st resources.State
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}
	return st
}

// bucketByKind finds a bucket in a machine by its kind.
func bucketByKind(m ResMachine, kind string) (ResBucket, bool) {
	for _, b := range m.Buckets {
		if b.Kind == kind {
			return b, true
		}
	}
	return ResBucket{}, false
}

func sliceByLease(b ResBucket, id string) (ResSlice, bool) {
	for _, s := range b.Slices {
		if s.LeaseID == id {
			return s, true
		}
	}
	return ResSlice{}, false
}

func TestResourcesFixtureShape(t *testing.T) {
	st := loadResFixture(t)
	// One running local round, plus a non-local job that must be ignored.
	running := []agentjob.Job{
		{Spec: agentjob.Spec{ID: "job-brain", Title: "the round", Owner: "nathan"},
			State: agentjob.State{Status: agentjob.Running, RanWith: "local"}},
		{Spec: agentjob.Spec{ID: "job-loop", Title: "a loopd job", Owner: "nathan"},
			State: agentjob.State{Status: agentjob.Running, RanWith: "loop"}},
	}
	us := []users.User{{ID: "nathan", DisplayName: "Nathan", Role: "owner"}}
	gpu := &machineVRAM{UsedMB: 26000}

	view := buildResources(st, gpu, "qwen4-35b", running, us, users.DefaultUser())

	if len(view.Machines) != 1 {
		t.Fatalf("want 1 machine, got %d", len(view.Machines))
	}
	home := view.Machines[0]
	if home.ID != "homeai" {
		t.Errorf("machine id = %q, want homeai", home.ID)
	}
	if len(home.Buckets) != 2 {
		t.Fatalf("want 2 buckets on homeai, got %d", len(home.Buckets))
	}

	// GPU bucket: vram kind, brain slice named with the model.
	gpub, ok := bucketByKind(home, "vram")
	if !ok {
		t.Fatal("no vram bucket on homeai")
	}
	if gpub.TotalMB != 24576 {
		t.Errorf("gpu total_mb = %d, want 24576", gpub.TotalMB)
	}
	if gpub.MeasuredMB != 26000 {
		t.Errorf("gpu measured_mb = %d, want 26000", gpub.MeasuredMB)
	}
	brain, ok := sliceByLease(gpub, "lease-brain")
	if !ok {
		t.Fatal("no brain slice in gpu bucket")
	}
	if brain.Kind != "brain" {
		t.Errorf("brain kind = %q, want brain", brain.Kind)
	}
	if brain.What != "Brain: qwen4-35b" {
		t.Errorf("brain what = %q, want %q", brain.What, "Brain: qwen4-35b")
	}
	if brain.MB != 24176 {
		t.Errorf("brain mb = %d, want 24176", brain.MB)
	}
	// The single running local job names the brain slice.
	if brain.JobID != "job-brain" || brain.JobTitle != "the round" {
		t.Errorf("brain job attribution = %q/%q, want job-brain/the round", brain.JobID, brain.JobTitle)
	}
	if brain.Owner != "nathan" || brain.OwnerName != "Nathan" {
		t.Errorf("brain owner = %q/%q, want nathan/Nathan", brain.Owner, brain.OwnerName)
	}

	// Untracked slice: measured 26000 - leased 24176 = 1824, above threshold.
	var untracked []ResSlice
	for _, s := range gpub.Slices {
		if s.Kind == "untracked" {
			untracked = append(untracked, s)
		}
	}
	if len(untracked) != 1 {
		t.Fatalf("want 1 untracked slice, got %d", len(untracked))
	}
	if untracked[0].MB != 1824 {
		t.Errorf("untracked mb = %d, want 1824", untracked[0].MB)
	}
	if untracked[0].What != "Not in the ledger" {
		t.Errorf("untracked what = %q, want %q", untracked[0].What, "Not in the ledger")
	}
	// Slices sorted MB largest first: brain (24176) before untracked (1824).
	if gpub.Slices[0].MB < gpub.Slices[len(gpub.Slices)-1].MB {
		t.Errorf("gpu slices not sorted MB-descending: %+v", gpub.Slices)
	}

	// Queued GPU workers land on the gpu bucket's queued.
	if len(gpub.Queued) != 2 {
		t.Fatalf("want 2 queued gpu slices, got %d", len(gpub.Queued))
	}

	// RAM bucket: one unified pool, echo/audio/bench slices present, alex resolved.
	ram, ok := bucketByKind(home, "unified")
	if !ok {
		t.Fatal("no unified ram bucket on homeai")
	}
	if ram.TotalMB != 131072 {
		t.Errorf("ram total_mb = %d, want 131072", ram.TotalMB)
	}
	for _, want := range []string{"cap-echo", "audio-transcribe-worker", "bench-worker"} {
		found := false
		for _, s := range ram.Slices {
			if s.What == want {
				found = true
			}
		}
		if !found {
			t.Errorf("ram bucket missing slice %q", want)
		}
	}
	alex, ok := sliceByLease(ram, "lease-alex")
	if !ok {
		t.Fatal("no alex slice in ram bucket")
	}
	if alex.Owner != "alex" {
		t.Errorf("alex owner = %q, want alex", alex.Owner)
	}
	if alex.OwnerName != "alex" {
		t.Errorf("alex owner_name = %q, want fallback alex", alex.OwnerName)
	}
}

// TestResourcesResourcedDown: an empty state yields homeai with no buckets
// (the handler then appends the "resourced down" error).
func TestResourcesResourcedDown(t *testing.T) {
	view := buildResources(resources.State{}, &machineVRAM{UsedMB: 1000}, "", nil, nil, users.DefaultUser())
	if len(view.Machines) != 1 {
		t.Fatalf("want 1 machine, got %d", len(view.Machines))
	}
	if len(view.Machines[0].Buckets) != 0 {
		t.Errorf("want 0 buckets with empty state, got %d", len(view.Machines[0].Buckets))
	}
}

// TestResourcesNoModel: with no brain model the brain slice says just "Brain".
func TestResourcesNoModel(t *testing.T) {
	st := loadResFixture(t)
	view := buildResources(st, nil, "", nil, nil, users.DefaultUser())
	gpub, _ := bucketByKind(view.Machines[0], "vram")
	brain, _ := sliceByLease(gpub, "lease-brain")
	if brain.What != "Brain" {
		t.Errorf("brain what = %q, want Brain", brain.What)
	}
	// No measured reading (gpu nil) → no untracked slice.
	for _, s := range gpub.Slices {
		if s.Kind == "untracked" {
			t.Errorf("unexpected untracked slice with nil gpu probe")
		}
	}
}

// resFixtureInputs is the shared input set for the uix-8 viewer tests: the
// fixture state, one running local round owned by nathan, both users in the
// store and a measured GPU reading.
func resFixtureInputs(t *testing.T) (resources.State, *machineVRAM, string, []agentjob.Job, []users.User) {
	t.Helper()
	st := loadResFixture(t)
	running := []agentjob.Job{
		{Spec: agentjob.Spec{ID: "job-brain", Title: "the round", Owner: "nathan"},
			State: agentjob.State{Status: agentjob.Running, RanWith: "local"}},
	}
	us := []users.User{
		{ID: "nathan", DisplayName: "Nathan", Role: users.RoleOwner},
		{ID: "alex", DisplayName: "Alex", Role: users.RoleMember},
	}
	return st, &machineVRAM{UsedMB: 26000}, "qwen4-35b", running, us
}

// TestResourcesMemberView: a member viewer (alex) does not see the details of
// nathan's slices — the brain slice keeps kind, mb and since but its what and
// owner_name become "another user" with no job id, job title or model. alex's
// own slice stays attributed, the untracked slice keeps its label, and the
// owners legend carries alex plus the grey "another user" entry — never
// nathan's name.
func TestResourcesMemberView(t *testing.T) {
	st, gpu, model, running, us := resFixtureInputs(t)
	member := users.User{ID: "alex", DisplayName: "Alex", Role: users.RoleMember}

	view := buildResources(st, gpu, model, running, us, member)
	home := view.Machines[0]
	gpub, _ := bucketByKind(home, "vram")
	brain, ok := sliceByLease(gpub, "lease-brain")
	if !ok {
		t.Fatal("no brain slice in gpu bucket")
	}
	if brain.Kind != "brain" {
		t.Errorf("brain kind = %q, want brain (kind stays)", brain.Kind)
	}
	if brain.What != "another user" {
		t.Errorf("brain what = %q, want %q", brain.What, "another user")
	}
	if brain.OwnerName != "another user" {
		t.Errorf("brain owner_name = %q, want %q", brain.OwnerName, "another user")
	}
	if brain.JobID != "" || brain.JobTitle != "" || brain.Model != "" || brain.Capability != "" {
		t.Errorf("brain details not hidden: job=%q/%q model=%q cap=%q", brain.JobID, brain.JobTitle, brain.Model, brain.Capability)
	}
	if brain.MB != 24176 {
		t.Errorf("brain mb = %d, want 24176 (mb stays)", brain.MB)
	}
	if brain.Since.IsZero() {
		t.Error("brain since cleared, want it to stay")
	}

	// The untracked slice has no owner and keeps its label for every viewer.
	var untrackedOK bool
	for _, s := range gpub.Slices {
		if s.Kind == "untracked" && s.What == "Not in the ledger" {
			untrackedOK = true
		}
	}
	if !untrackedOK {
		t.Error("untracked slice lost its label for the member viewer")
	}

	// alex's own worker slice stays whole.
	ram, _ := bucketByKind(home, "unified")
	alex, ok := sliceByLease(ram, "lease-alex")
	if !ok {
		t.Fatal("no alex slice in ram bucket")
	}
	if alex.What != "llm-small-worker" || alex.Capability != "llm.small" || alex.OwnerName != "Alex" {
		t.Errorf("alex slice not attributed: what=%q cap=%q owner_name=%q", alex.What, alex.Capability, alex.OwnerName)
	}
	// nathan's worker slices are hidden from alex too.
	echo, ok := sliceByLease(ram, "lease-echo")
	if !ok {
		t.Fatal("no echo slice in ram bucket")
	}
	if echo.What != "another user" || echo.Capability != "" {
		t.Errorf("echo slice not hidden: what=%q cap=%q", echo.What, echo.Capability)
	}
	// Queued slices are scoped as well.
	if len(gpub.Queued) != 2 {
		t.Fatalf("want 2 queued gpu slices, got %d", len(gpub.Queued))
	}
	for _, q := range gpub.Queued {
		if q.What != "another user" || q.Capability != "" {
			t.Errorf("queued slice %q not hidden: what=%q cap=%q", q.LeaseID, q.What, q.Capability)
		}
	}

	// The legend: alex (palette colour, display name) + grey "another user";
	// nathan never appears for a member who cannot see his slices.
	if len(view.Owners) != 2 {
		t.Fatalf("want 2 owner entries, got %+v", view.Owners)
	}
	if view.Owners[0].ID != "alex" || view.Owners[0].Name != "Alex" {
		t.Errorf("owners[0] = %+v, want alex/Alex", view.Owners[0])
	}
	if view.Owners[0].Colour != ownerColour("alex") {
		t.Errorf("alex colour = %q, want the palette slot %q", view.Owners[0].Colour, ownerColour("alex"))
	}
	last := view.Owners[1]
	if last.ID != "another" || last.Name != "another user" || last.Colour != ownerHidden {
		t.Errorf("owners[1] = %+v, want another/another user/%s", last, ownerHidden)
	}
	for _, o := range view.Owners {
		if o.ID == "nathan" {
			t.Error("nathan in the owners legend for a member viewer")
		}
	}
}

// TestResourcesOwnerView: the owner viewer sees every slice in full and the
// legend lists both owners, nathan first with palette slot 0.
func TestResourcesOwnerView(t *testing.T) {
	st, gpu, model, running, us := resFixtureInputs(t)
	owner := users.DefaultUser() // nathan, RoleOwner

	view := buildResources(st, gpu, model, running, us, owner)
	home := view.Machines[0]
	gpub, _ := bucketByKind(home, "vram")
	brain, _ := sliceByLease(gpub, "lease-brain")
	if brain.What != "Brain: "+model {
		t.Errorf("brain what = %q, want %q", brain.What, "Brain: "+model)
	}
	if brain.JobID != "job-brain" || brain.JobTitle != "the round" || brain.Model != model {
		t.Errorf("brain details hidden from the owner: job=%q/%q model=%q", brain.JobID, brain.JobTitle, brain.Model)
	}
	ram, _ := bucketByKind(home, "unified")
	echo, _ := sliceByLease(ram, "lease-echo")
	if echo.What != "cap-echo" || echo.Capability != "echo" {
		t.Errorf("echo slice hidden from the owner: what=%q cap=%q", echo.What, echo.Capability)
	}
	if len(view.Owners) != 2 {
		t.Fatalf("want 2 owner entries, got %+v", view.Owners)
	}
	if view.Owners[0].ID != "nathan" || view.Owners[0].Name != "Nathan" || view.Owners[0].Colour != ownerPalette[0] {
		t.Errorf("owners[0] = %+v, want nathan/Nathan/%s", view.Owners[0], ownerPalette[0])
	}
	if view.Owners[1].ID != "alex" || view.Owners[1].Name != "Alex" {
		t.Errorf("owners[1] = %+v, want alex/Alex", view.Owners[1])
	}
}

// TestResourcesOwnerColoursStable: the palette assignment is deterministic —
// two builds of the same inputs give identical owners lists, nathan always
// takes palette[0] and every other owner a stable slot from fnv32 of the id.
func TestResourcesOwnerColoursStable(t *testing.T) {
	st, gpu, model, running, us := resFixtureInputs(t)
	owner := users.DefaultUser()

	v1 := buildResources(st, gpu, model, running, us, owner)
	v2 := buildResources(st, gpu, model, running, us, owner)
	if len(v1.Owners) == 0 || !reflect.DeepEqual(v1.Owners, v2.Owners) {
		t.Fatalf("owners not stable across two calls: %+v vs %+v", v1.Owners, v2.Owners)
	}

	inPalette := func(c string) bool {
		for _, p := range ownerPalette {
			if p == c {
				return true
			}
		}
		return false
	}
	for _, o := range v1.Owners {
		if !inPalette(o.Colour) {
			t.Errorf("owner %q colour %q not in the palette", o.ID, o.Colour)
		}
	}
	if ownerColour("nathan") != ownerPalette[0] {
		t.Errorf("nathan colour = %q, want %q", ownerColour("nathan"), ownerPalette[0])
	}
	if ownerColour("alex") != ownerColour("alex") {
		t.Error("ownerColour not deterministic for alex")
	}
	// Non-nathan ids take slots 1..7, never nathan's slot 0.
	for _, id := range []string{"alex", "sonnet", "planner", "opus", "fable", "helper", "someone-else"} {
		c := ownerColour(id)
		if c == ownerPalette[0] || c == ownerHidden {
			t.Errorf("ownerColour(%q) = %q, want a palette[1..7] slot", id, c)
		}
		if !inPalette(c) {
			t.Errorf("ownerColour(%q) = %q not in the palette", id, c)
		}
	}
}