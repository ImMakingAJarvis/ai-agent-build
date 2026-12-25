package main

import (
	"fmt"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/specs"
	yaml "go.yaml.in/yaml/v3"
)

// Svc is one compose service as the planner sees it.
type Svc struct {
	Name       string
	Image      string
	Dockerfile string // repo-relative path, "" when the service has no build
	Bin        string // build arg BIN (cmd/<x>), "" when absent
	HasBuild   bool
	Profiles   bool   // started only on demand: never touched by a deploy
	Block      string // canonical YAML of the whole service block
}

// ParseCompose reads docker-compose.yml into per-service facts.
func ParseCompose(b []byte) (map[string]Svc, error) {
	var d struct {
		Services map[string]map[string]any `yaml:"services"`
	}
	if err := yaml.Unmarshal(b, &d); err != nil {
		return nil, err
	}
	out := map[string]Svc{}
	for name, blk := range d.Services {
		s := Svc{Name: name}
		s.Image, _ = blk["image"].(string)
		_, s.Profiles = blk["profiles"]
		switch bd := blk["build"].(type) {
		case string:
			s.HasBuild = true
			s.Dockerfile = path.Join(bd, "Dockerfile")
		case map[string]any:
			s.HasBuild = true
			ctx, _ := bd["context"].(string)
			df, _ := bd["dockerfile"].(string)
			if df == "" {
				df = "Dockerfile"
			}
			s.Dockerfile = path.Join(ctx, df)
			switch a := bd["args"].(type) {
			case map[string]any:
				s.Bin, _ = a["BIN"].(string)
			}
		}
		raw, err := yaml.Marshal(blk)
		if err != nil {
			return nil, err
		}
		s.Block = string(raw)
		out[name] = s
	}
	return out, nil
}

// Input is everything the planner needs; main gathers it, tests fake it.
type Input struct {
	Old, New    string
	Files       []string            // git diff --name-only old new
	Specs       []specs.Spec        // the specs of the new commit
	Compose     map[string]Svc      // new docker-compose.yml
	OldCompose  map[string]Svc      // docker-compose.yml at old
	Deps        map[string][]string // cmd name -> package dirs it builds from (itself included)
	Dockerfiles map[string]string   // Dockerfile path -> text
	// HostUnits names the systemd units the host knows about (gather asks
	// `systemctl list-unit-files`). A unit the host has never seen cannot
	// be restarted — `systemctl restart` answers "Unit not found" — so the
	// planner turns it into a manual step instead. nil means gather could
	// not ask: every unit is then assumed installed (the old behaviour).
	HostUnits map[string]bool
}

// Target is one thing to (re)start.
type Target struct {
	Kind  string // "host" (a systemd unit) or "container" (a compose service)
	Name  string // unit file name or compose service
	Spec  string // owning spec id
	Build bool   // container: rebuild the image first
	Bins  []string
	Gate  bool // wait for chat to be idle first
	// SwapGate: wait until resourced reports no brain swap in flight
	// (GET /state swap.busy); still busy at the bound = skip the restart.
	SwapGate bool
	Health   string // http probe the host can reach, "" if none
	Why      []string
}

// Manual is something a merge touched that must not be restarted by a script.
type Manual struct{ Name, Why string }

// Pinned is a spec-declared install of a pinned deploy point. It copies code
// with the spec's install script and deliberately does not restart a service.
type Pinned struct {
	Spec   string
	Script string
	Why    []string
}

// Plan is the deterministic answer to "what does this merge touch".
type Plan struct {
	Old, New string
	Files    []string
	Bins     []string // host binaries to build and install
	Units    []string // unit files to (re)install
	Targets  []Target
	Pinned   []Pinned
	Manual   []Manual
	Notes    []string
}

// Empty reports that the merge needs no action at all.
func (p Plan) Empty() bool {
	return len(p.Bins) == 0 && len(p.Units) == 0 && len(p.Targets) == 0 && len(p.Pinned) == 0 && len(p.Manual) == 0
}

// never names are not auto-restarted, whatever a spec says: the Strata
// brain serves the running round, voice owns the GPU.
func never(name, specID string) bool {
	for _, n := range []string{name, specID} {
		// jarvis-stack: its ExecStop is `compose stop` for every container.
		if n == "engine" || n == "engine-voice" || n == "jarvis-stack" || n == "jarvis-stack.service" {
			return true
		}
	}
	return false
}

// swapGated: resourced runs jarvis-swap as its child; a restart mid-swap
// kills it and strands the box with the brain stopped and no call engine
// (incident 2026-12-14 16:44). It restarts only between swaps.
func swapGated(name, specID string) bool {
	return name == "resourced.service" || specID == "resourced"
}

// gated services restart only when no chat reply is in flight.
func gated(name, specID string) bool {
	return name == "chat" || name == "loopd" || specID == "chat" || specID == "loopd"
}

// byDepRestart orders targets so a target comes after every target whose
// spec it depends on: a service is never brought up while the thing it
// talks to is mid-restart. Alphabetical order restarted ha next to
// rabbitmq (deploy 357c56d..92aad64, 2026-12-16): the broker went down
// under ha, its publisher crash-looped on the dead MQTT link and sat in
// docker's restart backoff, and verify gave up on it.
//
// Edges come from the specs' depends_on (spec id -> spec id) and apply to
// whatever targets those specs own — compose service, unit file or none.
// Unknown and self edges are dropped, duplicate edges count once, every
// target is kept even when two share one spec id, and a cycle is broken by
// force-taking the target with the fewest unresolved deps — not by
// deadlocking the deploy or dumping the remainder into alphabetical order.
func byDepRestart(targets []Target, all []specs.Spec) []Target {
	present := map[string]bool{}
	for _, t := range targets {
		present[t.Spec] = true
	}
	// depsOf[id] = the planned spec ids that must come before id. A spec
	// may legitimately list the same dependency twice for different
	// reasons (64c8f241 added `to: postgres` to specs that already
	// declared it — ha, loopd, chat, resourced, dashboard and more);
	// count each edge once. dependents dedupes below, so a duplicated
	// edge would otherwise leave left[] stuck above 0 forever and the
	// target never ready: the incident-range dry-run had ha "held by"
	// nothing yet unpicked, and the whole tail of the plan dumped.
	depsOf := map[string][]string{}
	for _, s := range all {
		if !present[s.ID] {
			continue
		}
		seen := map[string]bool{}
		for _, e := range s.DependsOn {
			if e.To != s.ID && present[e.To] && !seen[e.To] {
				seen[e.To] = true
				depsOf[s.ID] = append(depsOf[s.ID], e.To)
			}
		}
	}
	// dependents[id] = planned spec ids waiting on id (deduplicated); it
	// only feeds the unblocks() heuristic, which needs the spec-level view.
	dependents := map[string][]string{}
	for _, t := range targets {
		for _, d := range depsOf[t.Spec] {
			if !has(dependents[d], t.Spec) {
				dependents[d] = append(dependents[d], t.Spec)
			}
		}
	}
	// idxOf[spec] = the target indices the spec owns. One spec can own
	// several targets (llm-small-worker owns its -cpu and -gpu containers),
	// so the bookkeeping is per index: the old taken-by-spec map skipped
	// every target after the first of a shared spec and silently dropped
	// 6 of the 33 targets in the incident-range plan (2026-12-21).
	idxOf := map[string][]int{}
	for i, t := range targets {
		idxOf[t.Spec] = append(idxOf[t.Spec], i)
	}
	// Kahn: take the ready target whose dependencies are all out.
	// left[i] = how many planned targets must still come before target i —
	// one per target owned by a spec that target i's spec depends on, so a
	// dependent waits for every variant of its dependency. waiting[j] = the
	// indices decremented once target j is taken.
	left := make([]int, len(targets))
	waiting := make([][]int, len(targets))
	for i, t := range targets {
		for _, d := range depsOf[t.Spec] {
			left[i] += len(idxOf[d])
			for _, j := range idxOf[d] {
				waiting[j] = append(waiting[j], i)
			}
		}
	}
	var out []Target
	taken := make([]bool, len(targets))
	for len(out) < len(targets) {
		// The ready target that unblocks the most goes first, so a broker and
		// its publisher are not split by an unrelated service; a tie keeps the
		// input order.
		best := -1
		for i := range targets {
			if taken[i] || left[i] > 0 {
				continue
			}
			if best < 0 || unblocks(dependents, targets[i].Spec) > unblocks(dependents, targets[best].Spec) {
				best = i
			}
		}
		if best < 0 {
			// A real cycle among what is left: force-take the target with
			// the fewest unresolved deps — it breaks the fewest edges —
			// ties go to the one that unblocks the most, then to input
			// order. The forced target restarts before one of its
			// dependencies; every other target keeps dep order. Dumping
			// the rest in input order (the old behavior) threw ordering
			// away for targets outside the cycle too: the
			// art→dashboard→resourced→art cycle dumped ha, chat, loopd
			// and a dozen workers into alphabetical order, chat back
			// before loopd (2026-12-21 dry-run of 357c56d..92aad64).
			for i := range targets {
				if taken[i] {
					continue
				}
				if best < 0 || left[i] < left[best] ||
					(left[i] == left[best] && unblocks(dependents, targets[i].Spec) > unblocks(dependents, targets[best].Spec)) {
					best = i
				}
			}
		}
		t := targets[best]
		taken[best] = true
		out = append(out, t)
		for _, i := range waiting[best] {
			left[i]--
		}
	}
	return out
}

// unblocks counts the planned targets waiting on specID, directly or
// through a chain of targets that only this one holds up.
func unblocks(dependents map[string][]string, specID string) int {
	seen := map[string]bool{specID: true}
	var walk func(id string)
	walk = func(id string) {
		for _, d := range dependents[id] {
			if !seen[d] {
				seen[d] = true
				walk(d)
			}
		}
	}
	walk(specID)
	return len(seen) - 1
}

var cmdRef = regexp.MustCompile(`cmd/[A-Za-z0-9._-]+`)

// dockerfileWatch returns the repo paths a compose service's image is built
// from: its Dockerfile directory, the cmd packages it builds and the files
// it COPYs (a bare "." copies everything and is ignored).
func dockerfileWatch(s Svc, text string) (paths, cmds []string) {
	if s.Dockerfile != "" {
		paths = append(paths, s.Dockerfile, path.Dir(s.Dockerfile)+"/")
	}
	if s.Bin != "" {
		cmds = append(cmds, strings.TrimPrefix(s.Bin, "cmd/"))
	}
	for _, m := range cmdRef.FindAllString(text, -1) {
		cmds = append(cmds, strings.TrimPrefix(m, "cmd/"))
	}
	for _, line := range strings.Split(text, "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || !strings.EqualFold(f[0], "COPY") {
			continue
		}
		args := f[1:]
		skip := false
		for len(args) > 0 && strings.HasPrefix(args[0], "--") {
			if strings.HasPrefix(args[0], "--from") {
				skip = true
			}
			args = args[1:]
		}
		if skip || len(args) < 2 {
			continue
		}
		for _, src := range args[:len(args)-1] {
			src = strings.TrimPrefix(src, "./")
			if src == "." || src == "" || strings.ContainsAny(src, "*?") {
				continue
			}
			paths = append(paths, src)
		}
	}
	return paths, cmds
}

func hit(file string, watch string) bool {
	if strings.HasSuffix(watch, "/") {
		return strings.HasPrefix(file, watch)
	}
	return file == watch || strings.HasPrefix(file, watch+"/")
}

func ignored(f string) bool {
	return strings.HasPrefix(f, "docs/") || strings.HasPrefix(f, "specs/") ||
		strings.HasPrefix(f, "notes/") || strings.HasSuffix(f, "_test.go") ||
		strings.HasSuffix(f, ".md")
}

func hostKind(k string) bool { return k == "host-service" || k == "cli" || k == "timer" }

// dockerGateway is the default docker bridge gateway, which is what
// host.docker.internal resolves to inside containers on this box.
const dockerGateway = "172.17.0.1"

// healthURL returns spec health as an address the host can probe, or "".
func healthURL(h string) string {
	if !strings.HasPrefix(h, "http://") {
		return ""
	}
	u, err := url.Parse(h)
	if err != nil {
		return ""
	}
	switch u.Hostname() {
	case "host.docker.internal":
		// On the host, host.docker.internal is the docker bridge gateway.
		// Services that containers reach this way may listen only there
		// (resourced: 172.17.0.1:9104), so 127.0.0.1 is refused and the
		// verify failed a healthy service (2026-12-12). The gateway also
		// reaches services bound to every address.
		u.Host = dockerGateway + ":" + u.Port()
		return u.String()
	case "localhost", "127.0.0.1":
		u.Host = "127.0.0.1:" + u.Port()
		return u.String()
	}
	return ""
}

type planner struct {
	in      Input
	byID    map[string]specs.Spec
	targets map[string]*Target
	pinned  map[string]*Pinned
	bins    map[string][]string
	units   map[string]bool
	manual  []Manual
	notes   []string
}

// unitInstalled reports that the host knows the unit (see Input.HostUnits).
func (p *planner) unitInstalled(u string) bool {
	return p.in.HostUnits == nil || p.in.HostUnits[u]
}

// markManual records a thing a merge touched that the deploy must not do
// itself, once per name however many files or specs point at it.
func (p *planner) markManual(name, why string) {
	for _, m := range p.manual {
		if m.Name == name {
			return
		}
	}
	p.manual = append(p.manual, Manual{name, why})
}

// addPinned coalesces all matching paths for one spec into one install action.
func (p *planner) addPinned(spec, script, why string) {
	cur, ok := p.pinned[spec]
	if !ok {
		cur = &Pinned{Spec: spec, Script: script}
		p.pinned[spec] = cur
	}
	if !has(cur.Why, why) {
		cur.Why = append(cur.Why, why)
	}
}

// notInstalledWhy is the manual reason for a unit the host has never seen.
// The first install of a service needs its binary too, which only the
// component's install script does, so the deploy hands it over.
func notInstalledWhy(unit string, s specs.Spec, found bool) string {
	w := unit + " is not installed on the host: install it by hand"
	if found {
		if h := installScript(s); h != "" {
			w += " (" + h + ")"
		}
		w += "; specs/" + s.ID + ".md"
	}
	return w
}

// installScript is the spec's scripts/install_*.sh, if it names one.
func installScript(s specs.Spec) string {
	for _, b := range s.Binaries {
		if strings.HasPrefix(b, "scripts/install_") && strings.HasSuffix(b, ".sh") {
			return b
		}
	}
	return ""
}

func (p *planner) addTarget(t Target, why string) {
	key := t.Kind + ":" + t.Name
	cur, ok := p.targets[key]
	if !ok {
		t.Why = nil
		cur = &t
		p.targets[key] = cur
	}
	cur.Build = cur.Build || t.Build
	for _, b := range t.Bins {
		if !has(cur.Bins, b) {
			cur.Bins = append(cur.Bins, b)
		}
	}
	if !has(cur.Why, why) {
		cur.Why = append(cur.Why, why)
	}
}

func has(l []string, v string) bool {
	for _, x := range l {
		if x == v {
			return true
		}
	}
	return false
}

// specTargets adds a restart for everything the spec runs: its service
// units (a timer spec: the timers, since its oneshots pick up a new binary
// on their next run) or its compose services.
func (p *planner) specTargets(s specs.Spec, build bool, bins []string, why string) {
	if s.Status != "active" {
		return
	}
	switch s.Kind {
	case "host-service":
		for _, u := range s.Units {
			if !strings.HasSuffix(u, ".service") {
				continue
			}
			if !p.unitInstalled(u) {
				p.markManual(u, notInstalledWhy(u, s, true))
				continue
			}
			p.addTarget(Target{Kind: "host", Name: u, Spec: s.ID, Bins: bins, Health: healthURL(s.Health)}, why)
		}
	case "timer":
		for _, u := range s.Units {
			if !strings.HasSuffix(u, ".timer") || len(bins) > 0 {
				continue
			}
			if !p.unitInstalled(u) {
				p.markManual(u, notInstalledWhy(u, s, true))
				continue
			}
			p.addTarget(Target{Kind: "host", Name: u, Spec: s.ID}, why)
		}
	case "container":
		for _, c := range s.Compose {
			sv, ok := p.in.Compose[c]
			if !ok || sv.Profiles {
				continue
			}
			p.addTarget(Target{Kind: "container", Name: c, Spec: s.ID, Build: build && sv.HasBuild}, why)
		}
	}
}

func (p *planner) owner(cmd string) (specs.Spec, bool) {
	for _, s := range p.in.Specs {
		if has(s.Binaries, "cmd/"+cmd) {
			return s, true
		}
	}
	return specs.Spec{}, false
}

func (p *planner) specOfUnit(u string) (specs.Spec, bool) {
	for _, s := range p.in.Specs {
		if has(s.Units, u) {
			return s, true
		}
	}
	return specs.Spec{}, false
}

// BuildPlan maps the changed files to actions. Deterministic, no side effects.
func BuildPlan(in Input) Plan {
	p := &planner{in: in, byID: map[string]specs.Spec{}, targets: map[string]*Target{},
		pinned: map[string]*Pinned{}, bins: map[string][]string{}, units: map[string]bool{}}
	for _, s := range in.Specs {
		p.byID[s.ID] = s
	}

	// 1. cmd/** and internal/** (any Go package): which commands changed.
	changedDirs := map[string]bool{}
	allCmds := false
	var live []string
	for _, f := range in.Files {
		if ignored(f) {
			continue
		}
		live = append(live, f)
		if f == "go.mod" || f == "go.sum" {
			allCmds = true
			continue
		}
		changedDirs[path.Dir(f)+"|"+boolStr(strings.HasSuffix(f, ".go"))] = true
	}
	affected := map[string]string{}
	var cmds []string
	for c := range in.Deps {
		cmds = append(cmds, c)
	}
	sort.Strings(cmds)
	for _, c := range cmds {
		if allCmds {
			affected[c] = "go.mod/go.sum changed"
			continue
		}
		for _, dep := range in.Deps[c] {
			for k := range changedDirs {
				dir, isGo, _ := strings.Cut(k, "|")
				if dir == dep || (isGo == "false" && strings.HasPrefix(dir, dep+"/")) {
					if dep == "cmd/"+c {
						affected[c] = dep + " changed"
					} else {
						affected[c] = dep + " changed (dependency)"
					}
				}
			}
			if _, ok := affected[c]; ok {
				break
			}
		}
	}

	// 2. affected cmds -> host binaries + unit restarts, container rebuilds.
	for _, c := range cmds {
		_, ok := affected[c]
		if !ok {
			continue
		}
		s, owned := p.owner(c)
		if owned && hostKind(s.Kind) {
			if !has(p.bins[s.ID], c) {
				p.bins[s.ID] = append(p.bins[s.ID], c)
			}
		} else if !owned {
			p.notes = append(p.notes, fmt.Sprintf("cmd/%s changed but no spec claims it", c))
		}
	}
	for _, s := range in.Specs {
		if len(p.bins[s.ID]) > 0 {
			p.specTargets(s, false, p.bins[s.ID], strings.Join(whys(affected, p.bins[s.ID]), "; "))
		}
	}
	var svcNames []string
	for n := range in.Compose {
		svcNames = append(svcNames, n)
	}
	sort.Strings(svcNames)
	for _, n := range svcNames {
		sv := in.Compose[n]
		if !sv.HasBuild || sv.Profiles {
			continue
		}
		spec, hasSpec := p.specForCompose(n)
		if !hasSpec || spec.Status != "active" {
			continue
		}
		paths, refs := dockerfileWatch(sv, in.Dockerfiles[sv.Dockerfile])
		var why string
		for _, c := range refs {
			if w, ok := affected[c]; ok {
				why = w
				break
			}
		}
		if why == "" {
			for _, f := range live {
				for _, w := range paths {
					if hit(f, w) {
						why = f + " changed (image input)"
					}
				}
			}
		}
		if why != "" {
			p.addTarget(Target{Kind: "container", Name: n, Spec: spec.ID, Build: true}, why)
		}
	}

	// 3. docker-compose.yml: services whose block changed or is new.
	if hasFile(in.Files, "docker-compose.yml") && in.OldCompose != nil {
		for _, n := range svcNames {
			sv := in.Compose[n]
			if sv.Profiles {
				continue
			}
			if old, ok := in.OldCompose[n]; ok && old.Block == sv.Block {
				continue
			}
			spec, ok := p.specForCompose(n)
			if !ok || spec.Status != "active" {
				continue
			}
			p.addTarget(Target{Kind: "container", Name: n, Spec: spec.ID, Build: sv.HasBuild}, "docker-compose.yml block changed")
		}
	}

	// 4. systemd/<unit>: install, restart.
	for _, f := range in.Files {
		if !strings.HasPrefix(f, "systemd/") {
			continue
		}
		rest := strings.TrimPrefix(f, "systemd/")
		if strings.Contains(rest, "/") {
			p.markManual(rest, "systemd drop-in changed; install it by hand")
			continue
		}
		s, hasSpec := p.specOfUnit(rest)
		if !p.unitInstalled(rest) {
			// New in this merge, never installed here. Apply skips the unit
			// file (its ExecStart binary is not installed either — only the
			// component's install script does that), so restarting it would
			// fail the whole deploy: "Unit jarvis-benchrun.service not
			// found", deploy ab81767..c9274f5, 2026-12-22.
			p.markManual(rest, notInstalledWhy(rest, s, hasSpec))
			continue
		}
		p.units[rest] = true
		if hasSpec {
			switch {
			case s.Kind == "host-service" && strings.HasSuffix(rest, ".service"):
				p.addTarget(Target{Kind: "host", Name: rest, Spec: s.ID, Health: healthURL(s.Health)}, f+" changed")
			case strings.HasSuffix(rest, ".timer"):
				p.addTarget(Target{Kind: "host", Name: rest, Spec: s.ID}, f+" changed")
			}
		}
	}

	// 5. config files with no spec-visible link, then spec hints and scripts.
	for _, f := range in.Files {
		switch f {
		case "config/runtime.yaml":
			p.specByID("loopd", f+" changed")
		case "config/models.yaml":
			p.specByID("plane-bridge", f+" changed")
			p.specByID("task-runner", f+" changed")
		}
	}
	for _, s := range in.Specs {
		for _, f := range in.Files {
			for _, w := range s.RestartOn {
				if ok, _ := path.Match(w, f); ok || hit(f, w) {
					p.specTargets(s, false, nil, f+" changed (restart_on)")
				}
			}
			if hostKind(s.Kind) && s.Kind == "host-service" && has(s.Binaries, f) &&
				strings.HasPrefix(f, "scripts/") && !strings.Contains(path.Base(f), "install_") &&
				!strings.Contains(path.Base(f), "test_") {
				p.specTargets(s, false, nil, f+" changed (script)")
			}
			if s.Status == "active" {
				for _, w := range s.DeployOn {
					if ok, _ := path.Match(w, f); !ok && !hit(f, w) {
						continue
					}
					script := installScript(s)
					if script == "" {
						p.markManual(s.ID, f+" changed (deploy_on), but the spec has no scripts/install_*.sh")
						continue
					}
					p.addPinned(s.ID, script, f+" changed (deploy_on)")
				}
			}
		}
	}

	// 6. safety: manual / never.
	var keys []string
	for k := range p.targets {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []Target
	for _, k := range keys {
		t := *p.targets[k]
		s := p.byID[t.Spec]
		switch {
		case never(t.Name, t.Spec) || s.Restart == "manual":
			p.markManual(t.Name, strings.Join(t.Why, "; "))
		case s.Restart == "never":
			p.notes = append(p.notes, fmt.Sprintf("%s: %s, spec says restart: never", t.Name, strings.Join(t.Why, "; ")))
		default:
			t.Gate = gated(t.Name, t.Spec)
			t.SwapGate = swapGated(t.Name, t.Spec)
			out = append(out, t)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Gate != out[j].Gate {
			return !out[i].Gate
		}
		return out[i].Kind+out[i].Name < out[j].Kind+out[j].Name
	})
	// …then pull dependencies forward, keeping the order above within each
	// dependency tier. The gated-last rule survives: a stable re-sort on
	// Gate alone undoes nothing but pushing gated targets back down.
	out = byDepRestart(out, p.in.Specs)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Gate != out[j].Gate && !out[i].Gate })

	// binaries of specs that are neither manual nor never.
	var bins []string
	for id, l := range p.bins {
		if s := p.byID[id]; ownedManual(s) || never("", id) {
			continue
		}
		bins = append(bins, l...)
	}
	sort.Strings(bins)
	var units []string
	for u := range p.units {
		units = append(units, u)
	}
	sort.Strings(units)
	sort.Slice(p.manual, func(i, j int) bool { return p.manual[i].Name < p.manual[j].Name })
	pinned := make([]Pinned, 0, len(p.pinned))
	for _, x := range p.pinned {
		pinned = append(pinned, *x)
	}
	sort.Slice(pinned, func(i, j int) bool { return pinned[i].Spec < pinned[j].Spec })
	for i := range pinned {
		sort.Strings(pinned[i].Why)
	}
	sort.Strings(p.notes)
	return Plan{Old: in.Old, New: in.New, Files: in.Files, Bins: bins, Units: units,
		Targets: out, Pinned: pinned, Manual: p.manual, Notes: p.notes}
}

// ownedManual: the spec keeps its binary out of automatic deploys.
func ownedManual(s specs.Spec) bool { return s.Restart == "manual" || s.Restart == "never" }

func (p *planner) specForCompose(name string) (specs.Spec, bool) {
	for _, s := range p.in.Specs {
		if has(s.Compose, name) {
			return s, true
		}
	}
	return specs.Spec{}, false
}

func (p *planner) specByID(id, why string) {
	if s, ok := p.byID[id]; ok {
		p.specTargets(s, false, nil, why)
	}
}

func whys(m map[string]string, cmds []string) []string {
	var out []string
	for _, c := range cmds {
		out = append(out, m[c])
	}
	return out
}

func hasFile(files []string, f string) bool { return has(files, f) }

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// String renders the plan for the journal and dry-run.
func (p Plan) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "plan %s..%s (%d files)\n", short(p.Old), short(p.New), len(p.Files))
	for _, x := range p.Bins {
		fmt.Fprintf(&b, "  build binary   %s\n", x)
	}
	for _, x := range p.Units {
		fmt.Fprintf(&b, "  install unit   %s\n", x)
	}
	for _, x := range p.Pinned {
		fmt.Fprintf(&b, "  install pinned %s (%s) — %s\n", x.Spec, x.Script, strings.Join(x.Why, "; "))
	}
	for _, t := range p.Targets {
		verb := "restart"
		if t.Build {
			verb = "rebuild+up"
		}
		gate := ""
		if t.Gate {
			gate = " (when chat idle)"
		}
		if t.SwapGate {
			gate += " (when no swap in flight)"
		}
		fmt.Fprintf(&b, "  %-11s %-9s %s%s — %s\n", verb, t.Kind, t.Name, gate, strings.Join(t.Why, "; "))
	}
	for _, m := range p.Manual {
		fmt.Fprintf(&b, "  MANUAL         %s — %s\n", m.Name, m.Why)
	}
	for _, n := range p.Notes {
		fmt.Fprintf(&b, "  note           %s\n", n)
	}
	if p.Empty() {
		b.WriteString("  nothing to do\n")
	}
	return b.String()
}

func short(s string) string {
	if len(s) > 7 {
		return s[:7]
	}
	return s
}
