package agentjob

import (
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
)

func TestResolveDriverHonoursSpec(t *testing.T) {
	for _, d := range []string{DriverLocal, DriverIGPU, DriverSonnet, DriverOpus, DriverSuperagent} {
		got, reason, err := ResolveDriver(d, false, false)
		if err != nil {
			t.Fatalf("%s: %v", d, err)
		}
		if got != d || reason != ReasonSpec {
			t.Errorf("%s: got (%q, %q), want (%q, %q)", d, got, reason, d, ReasonSpec)
		}
	}
}

// The bug this file exists to end: a job that names no driver used to inherit
// the last round's driver, which moved cloud jobs onto the local brain
// silently. It must take the local default and say so.
func TestResolveDriverWithoutSpecDriverTakesLocalDefault(t *testing.T) {
	got, reason, err := ResolveDriver("", false, false)
	if err != nil {
		t.Fatal(err)
	}
	if got != DriverLocal || reason != ReasonNoSpecDriver {
		t.Errorf("got (%q, %q), want (%q, %q)", got, reason, DriverLocal, ReasonNoSpecDriver)
	}
}

// An unrecognised spec driver is never normalised to local: whatever queued
// the job misread the vocabulary, and running it anywhere by accident is the
// failure mode. The caller notifies and leaves the job ready.
func TestResolveDriverRejectsUnknownDriver(t *testing.T) {
	for _, bad := range []string{"haikku", "gpt-5", "claude-sonnet-5-5", "PHOTO", "local/igpu"} {
		if _, _, err := ResolveDriver(bad, false, false); err == nil {
			t.Errorf("ResolveDriver(%q) accepted an unknown driver", bad)
		}
	}
}

// A padded but valid driver is fine — the spec is read from a file.
func TestResolveDriverTrims(t *testing.T) {
	got, _, err := ResolveDriver("  opus\n", false, false)
	if err != nil || got != DriverOpus {
		t.Errorf("got (%q, %v), want (opus, nil)", got, err)
	}
}

// The loop runtime claims loop jobs itself; agent-run must not start one.
func TestResolveDriverRefusesLoopDriver(t *testing.T) {
	if _, _, err := ResolveDriver(DriverLoop, false, false); err == nil {
		t.Error("ResolveDriver(loop) should refuse: the loop runtime claims it")
	}
}

func TestResolveDriverPhotoWins(t *testing.T) {
	// A photo-tagged job runs as code in the swap window whatever its spec
	// driver says, including a cloud one.
	got, reason, err := ResolveDriver(DriverOpus, false, true)
	if err != nil || got != DriverPhoto || reason != ReasonPhoto {
		t.Errorf("got (%q, %q, %v), want (photo, photo, nil)", got, reason, err)
	}
}

// The owner's no-cloud flag: a cloud-spec job runs on the local brain, and
// the divergence is recorded rather than silent.
func TestResolveDriverNoCloudFlagDowngradesWithReason(t *testing.T) {
	for _, d := range []string{DriverSonnet, DriverOpus, DriverHaiku, DriverFable} {
		got, reason, err := ResolveDriver(d, true, false)
		if err != nil {
			t.Fatal(err)
		}
		if got != DriverLocal || reason != ReasonNoCloudFlag {
			t.Errorf("%s with no-cloud: got (%q, %q), want (local, no-cloud-flag)", d, got, reason)
		}
	}
	// Local drivers are unaffected by the flag.
	got, reason, _ := ResolveDriver(DriverLocal, true, false)
	if got != DriverLocal || reason != ReasonSpec {
		t.Errorf("local with no-cloud: got (%q, %q)", got, reason)
	}
}

// Every divergence ResolveDriver can produce must be in the closed set the
// dashboard and the audit check against — otherwise the reason is worthless.
func TestResolveDriverReasonsAreInClosedSet(t *testing.T) {
	cases := []struct {
		spec            string
		cloudOff, photo bool
	}{
		{"sonnet", true, false}, {"", false, false}, {"opus", false, true},
	}
	for _, c := range cases {
		_, reason, err := ResolveDriver(c.spec, c.cloudOff, c.photo)
		if err != nil {
			continue
		}
		if reason != ReasonSpec && reason != ReasonNoSpecDriver {
			found := false
			for _, r := range DivergenceReasons {
				if r == reason {
					found = true
				}
			}
			if !found {
				t.Errorf("reason %q from (%q,%v,%v) is not in DivergenceReasons", reason, c.spec, c.cloudOff, c.photo)
			}
		}
		if !ValidReason(reason) {
			t.Errorf("reason %q is not in the closed set at all", reason)
		}
	}
}

// The registry is what makes fable and haiku dispatchable: they are cloud
// executors there but had no driver alias, so a job naming them fell through
// ModelFor to the local brain.
func TestCloudDriversComeFromTheRegistry(t *testing.T) {
	reg, err := registry.Parse([]byte(`
models:
  - id: claude-sonnet-5-5
    display_name: Sonnet
    location: cloud
    engine: anthropic
    roles: [executor]
    home_location: cloud
    fallback_location: none
    endpoint: https://api.anthropic.com/v1
    context_tokens: 200000
    vram_gb: 0
    ram_gb: 0
    thinking: ""
    cost_per_mtok: 3
    enabled: true
  - id: claude-fable-5-1
    display_name: Fable
    location: cloud
    engine: anthropic
    roles: [executor]
    home_location: cloud
    fallback_location: none
    endpoint: https://api.anthropic.com/v1
    context_tokens: 200000
    vram_gb: 0
    ram_gb: 0
    thinking: ""
    cost_per_mtok: 3
    enabled: true
  - id: qwen4-35b-a3b
    display_name: Local
    location: local
    engine: llama.cpp
    roles: [executor]
    home_location: gpu
    fallback_location: cpu
    endpoint: http://127.0.0.1:11434
    context_tokens: 256000
    vram_gb: 22
    ram_gb: 0
    thinking: ""
    cost_per_mtok: 0
    enabled: true
  - id: claude-disabled-9-9
    display_name: Off
    location: cloud
    engine: anthropic
    roles: [executor]
    home_location: cloud
    fallback_location: none
    endpoint: https://api.anthropic.com/v1
    context_tokens: 200000
    vram_gb: 0
    ram_gb: 0
    thinking: ""
    cost_per_mtok: 3
    enabled: false
`))
	if err != nil {
		t.Fatal(err)
	}
	got := CloudDrivers(reg)
	joined := strings.Join(got, ",")
	if joined != "sonnet,fable" {
		t.Errorf("CloudDrivers = %v, want [sonnet fable] (local and disabled models excluded)", got)
	}
	// A disabled cloud model is not dispatchable.
	for _, d := range got {
		if d == "disabled" {
			t.Error("a disabled cloud model became a driver")
		}
	}
}

// With no registry the built-in set stands in, so routing never depends on a
// config file being present.
func TestCloudDriversWithoutRegistry(t *testing.T) {
	got := CloudDrivers(nil)
	for _, want := range []string{DriverSonnet, DriverFable, DriverHaiku, DriverOpus} {
		found := false
		for _, d := range got {
			if d == want {
				found = true
			}
		}
		if !found {
			t.Errorf("CloudDrivers(nil) is missing %q: %v", want, got)
		}
	}
}

// Fable is a paid driver everywhere now: it spends money, runs on the cloud
// lane, and ModelFor must not drop it onto the local brain.
func TestFableIsACloudDriverEverywhere(t *testing.T) {
	if !IsCloudDriver(DriverFable) || !IsPaidDriver(DriverFable) {
		t.Errorf("fable is not a cloud/paid driver: IsCloudDriver=%v IsPaidDriver=%v",
			IsCloudDriver(DriverFable), IsPaidDriver(DriverFable))
	}
	if m := ModelFor(DriverFable); m != "fable" {
		t.Errorf("ModelFor(fable) = %q, want fable (it must not fall through to the local brain)", m)
	}
}

func TestValidDriverVocabulary(t *testing.T) {
	for _, d := range KnownDrivers() {
		if !ValidDriver(d) {
			t.Errorf("KnownDrivers() lists %q but ValidDriver rejects it", d)
		}
	}
	if ValidDriver("photo") {
		t.Error("photo is not a spec driver")
	}
	if ValidDriver("") {
		t.Error("the empty string is not a driver")
	}
}
