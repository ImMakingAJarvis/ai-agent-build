package main

import (
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/specs"
)

func fixture() Input {
	sp := []specs.Spec{
		{ID: "svc", Kind: "host-service", Status: "active", Units: []string{"svc.service"}, Binaries: []string{"cmd/svc"}, Health: "http://host.docker.internal:9000/healthz"},
		{ID: "tool", Kind: "cli", Status: "active", Binaries: []string{"cmd/tool"}},
		{ID: "tick", Kind: "timer", Status: "active", Units: []string{"tick.service", "tick.timer"}, Binaries: []string{"cmd/tick"}},
		{ID: "web", Kind: "container", Status: "active", Compose: []string{"web"}, Binaries: []string{"cmd/web"}},
		{ID: "chat", Kind: "container", Status: "active", Compose: []string{"chat"}, Binaries: []string{"cmd/jarvis-chat"}},
		{ID: "engine", Kind: "container", Status: "active", Compose: []string{"engine"}},
		{ID: "loopd", Kind: "container", Status: "active", Compose: []string{"loopd"}, Binaries: []string{"cmd/loopd"}},
		{ID: "plane-bridge", Kind: "host-service", Status: "active", Units: []string{"plane-bridge.service"}, Binaries: []string{"cmd/plane-bridge"}},
		{ID: "task-runner", Kind: "host-service", Status: "active", Units: []string{"task-runner.service"}, Binaries: []string{"cmd/task-runner"}},
		{ID: "hinted", Kind: "host-service", Status: "active", Units: []string{"hinted.service"}, RestartOn: []string{"data/hint/", "conf/*.yaml"}},
		{ID: "resourced", Kind: "host-service", Status: "active", Units: []string{"resourced.service"}, Binaries: []string{"cmd/resourced", "scripts/jarvis-swap"}},
		{ID: "held", Kind: "host-service", Status: "active", Units: []string{"held.service"}, Restart: "manual", Binaries: []string{"cmd/held"}},
	}
	mk := func(n string) Svc {
		return Svc{Name: n, Image: "jarvis/" + n + ":local", HasBuild: true, Dockerfile: "docker/go/Dockerfile", Bin: "cmd/" + n, Block: n + "-v1"}
	}
	compose := map[string]Svc{"web": mk("web"), "chat": mk("jarvis-chat"), "engine": mk("engine"), "loopd": {Name: "loopd", Image: "jarvis/loopd:local", HasBuild: true, Dockerfile: "docker/loopd/Dockerfile", Block: "l1"}}
	compose["chat"] = Svc{Name: "chat", Image: "jarvis/chat:local", HasBuild: true, Dockerfile: "docker/go/Dockerfile", Bin: "cmd/jarvis-chat", Block: "c1"}
	old := map[string]Svc{}
	for k, v := range compose {
		old[k] = v
	}
	return Input{Old: "aaaaaaa1", New: "bbbbbbb2", Specs: sp, Compose: compose, OldCompose: old,
		Deps: map[string][]string{
			"svc": {"cmd/svc", "internal/shared"}, "tool": {"cmd/tool", "internal/shared"},
			"tick": {"cmd/tick"}, "web": {"cmd/web", "internal/web"}, "jarvis-chat": {"cmd/jarvis-chat", "internal/shared"},
			"loopd": {"cmd/loopd", "runtime"}, "plane-bridge": {"cmd/plane-bridge"}, "task-runner": {"cmd/task-runner"},
			"held": {"cmd/held"}, "resourced": {"cmd/resourced"}, "engine": {"cmd/engine"},
		},
		Dockerfiles: map[string]string{
			"docker/go/Dockerfile":    "ARG BIN\nCOPY go.mod go.sum ./\nCOPY . .\nRUN go build ./${BIN}\n",
			"docker/loopd/Dockerfile": "RUN go build ./cmd/loopd && go build ./cmd/jarvis-board\nCOPY scripts/jarvis-notes /usr/local/bin/\n",
		}}
}

func plan(files ...string) Plan {
	in := fixture()
	in.Files = files
	return BuildPlan(in)
}

func names(ts []Target) string {
	var o []string
	for _, t := range ts {
		o = append(o, t.Kind[:1]+":"+t.Name)
	}
	return strings.Join(o, ",")
}

func TestMappingTable(t *testing.T) {
	cases := []struct {
		name  string
		files []string
		bins  string
		units string
		tgts  string
		man   string
	}{
		{"host cmd", []string{"cmd/svc/main.go"}, "svc", "", "h:svc.service", ""},
		{"cli cmd: binary only", []string{"cmd/tool/x.go"}, "tool", "", "", ""},
		{"timer cmd: binary, no restart", []string{"cmd/tick/x.go"}, "tick", "", "", ""},
		{"internal dep fans out", []string{"internal/shared/a.go"}, "svc,tool", "", "h:svc.service,c:chat", ""},
		{"container cmd", []string{"cmd/web/a.go"}, "", "", "c:web", ""},
		{"container dep", []string{"internal/web/a.go"}, "", "", "c:web", ""},
		{"package not imported", []string{"internal/other/a.go"}, "", "", "", ""},
		{"runtime subpkg is not runtime", []string{"runtime/other/a.go"}, "", "", "", ""},
		{"runtime", []string{"runtime/a.go"}, "", "", "c:loopd", ""},
		{"dockerfile only cmd", []string{"cmd/jarvis-board/a.go"}, "", "", "", ""},
		{"copy source", []string{"scripts/jarvis-notes"}, "", "", "c:loopd", ""},
		{"unit", []string{"systemd/svc.service"}, "", "svc.service", "h:svc.service", ""},
		{"timer unit", []string{"systemd/tick.timer"}, "", "tick.timer", "h:tick.timer", ""},
		{"oneshot unit installs only", []string{"systemd/tick.service"}, "", "tick.service", "", ""},
		{"runtime.yaml", []string{"config/runtime.yaml"}, "", "", "c:loopd", ""},
		{"models.yaml", []string{"config/models.yaml"}, "", "", "h:plane-bridge.service,h:task-runner.service", ""},
		{"docs only", []string{"docs/a.md", "specs/svc.md", "notes/x.md", "cmd/svc/main_test.go", "README.md"}, "", "", "", ""},
		{"restart_on dir", []string{"data/hint/a.json"}, "", "", "h:hinted.service", ""},
		{"restart_on glob", []string{"conf/a.yaml"}, "", "", "h:hinted.service", ""},
		{"restart manual hint", []string{"cmd/held/a.go"}, "", "", "", "held.service"},
		{"never engine cmd path", []string{"cmd/engine/a.go"}, "", "", "", "engine"},
	}
	for _, c := range cases {
		p := plan(c.files...)
		var man []string
		for _, m := range p.Manual {
			man = append(man, m.Name)
		}
		if g := strings.Join(p.Bins, ","); g != c.bins {
			t.Errorf("%s: bins %q want %q", c.name, g, c.bins)
		}
		if g := strings.Join(p.Units, ","); g != c.units {
			t.Errorf("%s: units %q want %q", c.name, g, c.units)
		}
		if g := names(p.Targets); g != c.tgts {
			t.Errorf("%s: targets %q want %q", c.name, g, c.tgts)
		}
		if g := strings.Join(man, ","); g != c.man {
			t.Errorf("%s: manual %q want %q", c.name, g, c.man)
		}
	}
}

func TestGoModRebuildsEverythingButNeverList(t *testing.T) {
	p := plan("go.mod")
	for _, m := range p.Manual {
		if m.Name != "engine" && m.Name != "held.service" && m.Name != "held" {
			t.Errorf("unexpected manual %s", m.Name)
		}
	}
	for _, tg := range p.Targets {
		if never(tg.Name, tg.Spec) {
			t.Errorf("never-list target planned: %s", tg.Name)
		}
	}
	if !strings.Contains(names(p.Targets), "c:loopd") {
		t.Errorf("loopd missing: %s", names(p.Targets))
	}
}

// Deploy ab81767..c9274f5 (2026-12-22): the merge added jarvis-benchrun, a
// service the host had never installed. The plan said "install unit" and
// "restart jarvis-benchrun.service"; Apply skipped the unit file (its binary
// is not installed either) and then failed the deploy on
// "Unit jarvis-benchrun.service not found", rolling back what the rest of the
// merge had done. A unit systemd does not know is a manual step, not a
// restart target.
func TestUnitNotOnTheHostIsManual(t *testing.T) {
	in := fixture()
	in.Specs = append(in.Specs, specs.Spec{ID: "bench", Kind: "host-service", Status: "active",
		Units: []string{"bench.service"}, Binaries: []string{"scripts/jarvis-benchrun", "scripts/install_benchrun.sh"}})
	in.Files = []string{"systemd/bench.service", "scripts/jarvis-benchrun"}
	in.HostUnits = map[string]bool{"svc.service": true}
	p := BuildPlan(in)
	if len(p.Targets) != 0 {
		t.Errorf("targets %q: a unit the host does not know must not be a restart target", names(p.Targets))
	}
	if len(p.Units) != 0 {
		t.Errorf("units %q: nothing to (re)install where nothing is installed", p.Units)
	}
	if len(p.Manual) != 1 || p.Manual[0].Name != "bench.service" {
		t.Fatalf("manual %+v", p.Manual)
	}
	for _, want := range []string{"not installed on the host", "scripts/install_benchrun.sh", "specs/bench.md"} {
		if !strings.Contains(p.Manual[0].Why, want) {
			t.Errorf("why %q lacks %q", p.Manual[0].Why, want)
		}
	}
}

// The other half: a host whose units are known still restarts them, and a
// gather that could not ask (nil HostUnits) behaves as it always did.
func TestKnownUnitsStillRestart(t *testing.T) {
	in := fixture()
	in.Files = []string{"systemd/svc.service"}
	in.HostUnits = map[string]bool{"svc.service": true, "tick.timer": true}
	p := BuildPlan(in)
	if names(p.Targets) != "h:svc.service" || strings.Join(p.Units, ",") != "svc.service" || len(p.Manual) != 0 {
		t.Fatalf("targets %q units %q manual %v", names(p.Targets), p.Units, p.Manual)
	}
	in.HostUnits = nil
	p = BuildPlan(in)
	if names(p.Targets) != "h:svc.service" || len(p.Manual) != 0 {
		t.Fatalf("nil HostUnits: targets %q manual %v", names(p.Targets), p.Manual)
	}
}

func TestNeverList(t *testing.T) {
	for _, n := range []string{"engine", "engine-voice", "jarvis-stack.service"} {
		if !never(n, "x") {
			t.Errorf("%s must never auto-restart", n)
		}
	}
	// kafka and its sidekicks were retired 2026-12-15; they are ordinary
	// services now (they just no longer exist in compose).
	for _, n := range []string{"chat", "loopd", "dashboard", "engine-lan", "engine-igpu", "kafka", "kafka-exporter"} {
		if never(n, n) {
			t.Errorf("%s wrongly on the never-list", n)
		}
	}
}

func TestComposeBlockChange(t *testing.T) {
	in := fixture()
	in.Files = []string{"docker-compose.yml"}
	s := in.Compose["web"]
	s.Block = "web-v2"
	in.Compose["web"] = s
	e := in.Compose["engine"]
	e.Block = "engine-v2"
	in.Compose["engine"] = e
	p := BuildPlan(in)
	if names(p.Targets) != "c:web" || len(p.Manual) != 1 || p.Manual[0].Name != "engine" {
		t.Fatalf("targets %q manual %v", names(p.Targets), p.Manual)
	}
}

func TestGatedLast(t *testing.T) {
	p := plan("internal/shared/a.go", "runtime/a.go")
	last := p.Targets[len(p.Targets)-1]
	if !last.Gate || p.Targets[0].Gate {
		t.Fatalf("gated targets must come last: %s", names(p.Targets))
	}
}

// A dependent target must restart after what it talks to (deploy
// 357c56d..92aad64: ha came up while rabbitmq was mid-restart).
func TestDepRestartOrder(t *testing.T) {
	in := fixture()
	in.Specs = append(in.Specs,
		specs.Spec{ID: "broker", Kind: "container", Status: "active", Compose: []string{"broker"}},
		specs.Spec{ID: "publisher", Kind: "container", Status: "active", Compose: []string{"publisher"},
			DependsOn: []specs.Edge{{To: "broker", Why: "MQTT"}}},
		specs.Spec{ID: "loner", Kind: "container", Status: "active", Compose: []string{"loner"}},
	)
	for _, n := range []string{"broker", "publisher", "loner"} {
		in.Compose[n] = Svc{Name: n, Image: "jarvis/" + n + ":local"}
	}
	in.Files = []string{"docker-compose.yml", "specs/broker.md", "specs/publisher.md", "specs/loner.md"}
	p := BuildPlan(in)
	got := names(p.Targets)
	// broker must precede its dependent; the unrelated service keeps its
	// alphabetical place.
	if !strings.Contains(got, "c:broker") || strings.Index(got, "c:broker") > strings.Index(got, "c:publisher") {
		t.Fatalf("broker after publisher: %q", got)
	}
	if !strings.Contains(got, "c:broker") || !strings.Contains(got, "c:publisher") || !strings.Contains(got, "c:loner") {
		t.Fatalf("lost a target: %q", got)
	}
	// A dependency outside the plan is not an edge; a cycle must not hang.
	in.Specs = append(in.Specs, specs.Spec{ID: "cycle-a", Kind: "container", Status: "active",
		Compose: []string{"cycle-a"}, DependsOn: []specs.Edge{{To: "cycle-b", Why: "x"}}})
	in.Specs = append(in.Specs, specs.Spec{ID: "cycle-b", Kind: "container", Status: "active",
		Compose: []string{"cycle-b"}, DependsOn: []specs.Edge{{To: "cycle-a", Why: "x"}}})
	in.Compose["cycle-a"], in.Compose["cycle-b"] = Svc{Name: "cycle-a"}, Svc{Name: "cycle-b"}
	in.Files = append(in.Files, "specs/cycle-a.md", "specs/cycle-b.md")
	p = BuildPlan(in)
	if len(p.Targets) != 5 {
		t.Fatalf("cycle lost targets: %s", names(p.Targets))
	}
}

func indexOf(ts []Target, name string) int {
	for i, t := range ts {
		if t.Name == name {
			return i
		}
	}
	return -1
}

// A spec may list the same dependency twice for different reasons (64c8f241
// added `to: postgres` where it already stood — ha, loopd, chat, resourced,
// dashboard). The duplicate must not leave the dependent stuck with an
// unbreakable count: the incident-range dry-run (2026-12-21) had ha "held
// by" nothing yet unpicked, and the whole tail of the plan dumped into
// alphabetical order — chat back before loopd.
func TestDuplicateDepEdges(t *testing.T) {
	in := fixture()
	in.Specs = append(in.Specs,
		specs.Spec{ID: "z-broker", Kind: "container", Status: "active", Compose: []string{"z-broker"}},
		specs.Spec{ID: "a-dupapp", Kind: "container", Status: "active", Compose: []string{"a-dupapp"},
			DependsOn: []specs.Edge{
				{To: "z-broker", Why: "one"},
				{To: "z-broker", Why: "two"},
			}},
	)
	for _, n := range []string{"z-broker", "a-dupapp"} {
		in.Compose[n] = Svc{Name: n, Image: "jarvis/" + n + ":local"}
	}
	in.Files = []string{"docker-compose.yml", "specs/z-broker.md", "specs/a-dupapp.md"}
	p := BuildPlan(in)
	if len(p.Targets) != 2 {
		t.Fatalf("lost a target: %q", names(p.Targets))
	}
	if indexOf(p.Targets, "a-dupapp") < indexOf(p.Targets, "z-broker") {
		t.Fatalf("duplicate edges deadlocked the order: %q", names(p.Targets))
	}
}

// One spec can own several compose services (llm-small-worker owns its -cpu
// and -gpu containers). Every target it owns must survive the ordering, and
// a dependent waits for all of them: the taken-by-spec bookkeeping used to
// drop every target after the first of a shared spec — 6 of 33 in the
// incident-range plan, the -gpu workers among them never restarted.
func TestSharedSpecKeepsEveryTarget(t *testing.T) {
	in := fixture()
	in.Specs = append(in.Specs,
		specs.Spec{ID: "workerpair", Kind: "container", Status: "active",
			Compose: []string{"workerpair-cpu", "workerpair-gpu"}},
		specs.Spec{ID: "pair-consumer", Kind: "container", Status: "active",
			Compose:   []string{"pair-consumer"},
			DependsOn: []specs.Edge{{To: "workerpair", Why: "leases"}}},
	)
	for _, n := range []string{"workerpair-cpu", "workerpair-gpu", "pair-consumer"} {
		in.Compose[n] = Svc{Name: n, Image: "jarvis/" + n + ":local"}
	}
	in.Files = []string{"docker-compose.yml", "specs/workerpair.md", "specs/pair-consumer.md"}
	p := BuildPlan(in)
	if len(p.Targets) != 3 {
		t.Fatalf("lost a target: %q", names(p.Targets))
	}
	c := indexOf(p.Targets, "pair-consumer")
	for _, n := range []string{"workerpair-cpu", "workerpair-gpu"} {
		if indexOf(p.Targets, n) > c {
			t.Fatalf("%s restarts after its dependent: %q", n, names(p.Targets))
		}
	}
}

// A real cycle (the incident range's art→dashboard→resourced→art) must not
// dump the whole remainder into input order: force-take breaks as few edges
// as possible, and targets outside the cycle keep their dep order.
func TestCycleForcesMinimalBreak(t *testing.T) {
	in := fixture()
	in.Specs = append(in.Specs,
		specs.Spec{ID: "cycle-a", Kind: "container", Status: "active", Compose: []string{"cycle-a"},
			DependsOn: []specs.Edge{{To: "cycle-b", Why: "x"}}},
		specs.Spec{ID: "cycle-b", Kind: "container", Status: "active", Compose: []string{"cycle-b"},
			DependsOn: []specs.Edge{{To: "cycle-a", Why: "x"}}},
		specs.Spec{ID: "a-dep", Kind: "container", Status: "active", Compose: []string{"a-dep"},
			DependsOn: []specs.Edge{{To: "cycle-a", Why: "x"}}},
	)
	for _, n := range []string{"cycle-a", "cycle-b", "a-dep"} {
		in.Compose[n] = Svc{Name: n, Image: "jarvis/" + n + ":local"}
	}
	in.Files = []string{"docker-compose.yml", "specs/cycle-a.md", "specs/cycle-b.md", "specs/a-dep.md"}
	p := BuildPlan(in)
	if len(p.Targets) != 3 {
		t.Fatalf("cycle lost targets: %q", names(p.Targets))
	}
	if indexOf(p.Targets, "a-dep") < indexOf(p.Targets, "cycle-a") {
		t.Fatalf("a-dep restarts before cycle-a: %q", names(p.Targets))
	}
}

// The 2026-12-14 incident commit touched scripts/jarvis-swap: resourced's
// restart must wait for any swap in flight; nothing else carries the gate.
func TestResourcedSwapGated(t *testing.T) {
	for _, f := range []string{"scripts/jarvis-swap", "cmd/resourced/main.go"} {
		p := plan(f)
		if len(p.Targets) != 1 || p.Targets[0].Name != "resourced.service" || !p.Targets[0].SwapGate || p.Targets[0].Gate {
			t.Fatalf("%s: %+v", f, p.Targets)
		}
		if !strings.Contains(p.String(), "when no swap in flight") {
			t.Errorf("plan text lacks the gate: %s", p.String())
		}
	}
	for _, tg := range plan("cmd/svc/a.go", "cmd/web/a.go").Targets {
		if tg.SwapGate {
			t.Fatalf("%s must not be swap-gated", tg.Name)
		}
	}
}

func TestPinnedDeployOn(t *testing.T) {
	in := fixture()
	in.Specs = append(in.Specs,
		specs.Spec{ID: "art", Kind: "container", Status: "active", Compose: []string{"art"},
			Binaries: []string{"scripts/art_service.py", "scripts/install_art.sh"},
			DeployOn: []string{"scripts/art_service.py", "scripts/install_art.sh"}},
		specs.Spec{ID: "bench", Kind: "container", Status: "active", Compose: []string{"bench"},
			Binaries: []string{"scripts/install_bench.sh"}, DeployOn: []string{"bench/", "scripts/install_bench.sh"}},
	)
	in.Files = []string{"scripts/art_service.py", "bench/prompts.yaml", "bench/imgs/ref-red-panda.png"}
	in.Compose["art"] = Svc{Name: "art", Image: "jarvis/art:local", HasBuild: true, Dockerfile: "docker/art/Dockerfile"}
	in.Compose["bench"] = Svc{Name: "bench", Image: "jarvis/art:local"}
	in.Dockerfiles["docker/art/Dockerfile"] = "FROM python:3.12-slim\n"
	p := BuildPlan(in)
	if len(p.Pinned) != 2 {
		t.Fatalf("pinned actions %+v", p.Pinned)
	}
	if p.Pinned[0].Spec != "art" || p.Pinned[0].Script != "scripts/install_art.sh" ||
		p.Pinned[1].Spec != "bench" || p.Pinned[1].Script != "scripts/install_bench.sh" {
		t.Fatalf("wrong pinned actions: %+v", p.Pinned)
	}
	if len(p.Targets) != 0 {
		t.Fatalf("pinned deploy must not restart containers: %q", names(p.Targets))
	}
	if !strings.Contains(p.String(), "install pinned art") || !strings.Contains(p.String(), "install pinned bench") {
		t.Fatalf("plan text lacks pinned actions: %s", p.String())
	}
}

func TestParseCompose(t *testing.T) {
	m, err := ParseCompose([]byte("services:\n  a:\n    build:\n      context: .\n      dockerfile: docker/x/Dockerfile\n      args: { BIN: cmd/a }\n    image: i/a\n  b:\n    image: x\n    profiles: [p]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if m["a"].Bin != "cmd/a" || m["a"].Dockerfile != "docker/x/Dockerfile" || !m["b"].Profiles || m["b"].HasBuild {
		t.Fatalf("%+v", m)
	}
}

// TestHealthURLHostMapping: host.docker.internal is probed on the docker
// gateway (resourced listens only on 172.17.0.1), loopback names stay on
// 127.0.0.1, anything else is not probed.
func TestHealthURLHostMapping(t *testing.T) {
	for in, want := range map[string]string{
		"http://host.docker.internal:9104/healthz": "http://172.17.0.1:9104/healthz",
		"http://localhost:8102/healthz":            "http://127.0.0.1:8102/healthz",
		"http://127.0.0.1:8103/healthz":            "http://127.0.0.1:8103/healthz",
		"http://jarvis-chat:8080/healthz":          "",
		"https://example.com/healthz":              "",
	} {
		if got := healthURL(in); got != want {
			t.Errorf("healthURL(%q) = %q, want %q", in, got, want)
		}
	}
}
