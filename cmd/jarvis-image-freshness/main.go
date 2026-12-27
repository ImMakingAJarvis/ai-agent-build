// jarvis-image-freshness answers one question per compose service that is
// built from this repo: is the image the container runs newer than the last
// commit that goes into that image?
//
// A `jarvis/*:local` image is only as new as the last `docker compose build`
// for that service. jarvis-deploy-apply rebuilds on a merge, but a merge it
// failed on, a service its planner never saw, or a build that errored leaves
// the running container on an older image and nothing says so. This CLI is
// the read-only answer: one row per service, the image's build time, the
// newest source commit behind it, the verdict and — when stale — the exact
// rebuild command.
//
//	jarvis-image-freshness [-tree DIR] [-json] [-stale-only] [-all]
//
// Read-only by design: it runs `docker image inspect`, `docker inspect`,
// `git log` and `go list`, never `build`, `up` or `restart`.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	yaml "go.yaml.in/yaml/v3"
)

// Service is one compose service as the audit sees it.
type Service struct {
	Name       string
	Image      string
	Dockerfile string // repo-relative, "" when the service has no build
	Bin        string // build arg BIN (cmd/<x>), "" when absent
	HasBuild   bool
	Profiles   bool   // started only on demand: deploy never touches it
	Command    string // compose command (what the container runs)
	BuiltBy    string // service whose build: block produces this image, "" when this one builds it (or nothing does)
}

// Row is the audit result for one service.
type Row struct {
	Service      string   `json:"service"`
	Image        string   `json:"image"`
	HasBuild     bool     `json:"has_build"`
	BuiltBy      string   `json:"built_by,omitempty"` // image is built by this service, not this one
	OnDemand     bool     `json:"on_demand"`
	ImageID      string   `json:"image_id,omitempty"` // id of the tag's image
	RunningID    string   `json:"running_image_id,omitempty"`
	Container    string   `json:"container,omitempty"`   // running container name
	Created      string   `json:"image_built,omitempty"` // image build time (RFC3339)
	RunningAt    string   `json:"container_started,omitempty"`
	SourceCommit string   `json:"source_commit,omitempty"` // newest commit behind the image
	SourceTime   string   `json:"source_changed,omitempty"`
	SourcePaths  []string `json:"source_paths,omitempty"`
	RepoCode     bool     `json:"repo_code_in_image"`
	Verdict      string   `json:"verdict"`
	Why          string   `json:"why,omitempty"`
	Rebuild      string   `json:"rebuild,omitempty"`
}

// modulePath is this repo's Go module path (go list prints qualified paths).
const modulePath = "github.com/ImMakingAJarvis/ai-agent-build"

const verdictFresh = "FRESH"
const verdictStale = "STALE"
const verdictNoImage = "NO-IMAGE"         // tag not present locally
const verdictNoContainer = "NO-CONTAINER" // nothing running on it
const verdictUnknown = "UNKNOWN"          // no image or no source date
const verdictRuntimeOnly = "RUNTIME-ONLY" // image is a runtime; code is mounted

func main() {
	tree := flag.String("tree", repoDefault(), "repo tree (compose file, git history)")
	asJSON := flag.Bool("json", false, "JSON array on stdout")
	staleOnly := flag.Bool("stale-only", false, "print only rows that are not FRESH")
	all := flag.Bool("all", false, "include services with no build: block")
	project := flag.String("project", "ai-agent-build", "compose project (for the rebuild command)")
	flag.Parse()

	if err := run(*tree, *project, *asJSON, *staleOnly, *all); err != nil {
		fmt.Fprintf(os.Stderr, "jarvis-image-freshness: %v\n", err)
		os.Exit(1)
	}
}

func repoDefault() string {
	// Running from a checkout: use it. Deploy runs from the deploy tree.
	if wd, err := os.Getwd(); err == nil && fileExists(filepath.Join(wd, "docker-compose.yml")) {
		return wd
	}
	return "/home/agent/deploy/ai-agent-build"
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

func run(tree, project string, asJSON, staleOnly, all bool) error {
	compose, err := os.ReadFile(filepath.Join(tree, "docker-compose.yml"))
	if err != nil {
		return err
	}
	svcs, err := ParseCompose(compose)
	if err != nil {
		return err
	}

	// cmd/<x> -> the repo dirs its binary is built from (itself included).
	deps := goDeps(tree) // empty when go is missing: the audit still works

	names := make([]string, 0, len(svcs))
	for n := range svcs {
		names = append(names, n)
	}
	sort.Strings(names)

	// Dockerfile texts, read once: they name the COPY'd paths.
	dftext := map[string]string{}

	// Several services can run one image: the cpu placement of a capability
	// worker shares its tag with the gpu one (llm-small-worker-cpu runs
	// jarvis/llm-small-worker:local, built by llm-small-worker-gpu). Only the
	// builder's compose block says what the image is made of, so a service
	// without its own build: block inherits the builder's Dockerfile and BIN
	// — otherwise the audit reads no COPY at all and calls the image
	// RUNTIME-ONLY, hiding real drift behind "its code is bind-mounted".
	builders := imageBuilders(svcs, names)

	var rows []Row
	for _, name := range names {
		s := svcs[name]
		if builder := builders[s.Image]; builder != "" && builder != name {
			s.BuiltBy = builder
			if !s.HasBuild {
				b := svcs[builder]
				s.Dockerfile, s.Bin = b.Dockerfile, b.Bin
			}
		}
		if !s.HasBuild && s.BuiltBy == "" {
			if !all {
				continue
			}
		}
		r := Row{Service: name, Image: s.Image, HasBuild: s.HasBuild,
			BuiltBy: s.BuiltBy, OnDemand: s.Profiles}
		if text, err := os.ReadFile(filepath.Join(tree, s.Dockerfile)); err == nil {
			dftext[name] = string(text)
		}
		paths, cmds, repoCode := watch(s, dftext[name], deps)
		r.SourcePaths = paths
		r.Created, r.ImageID = imageCreated(s.Image)
		r.Container, r.RunningID, r.RunningAt = containerFor(name)
		sha, when := newestCommit(tree, paths)
		r.SourceCommit, r.SourceTime = sha, when
		// The build step belongs to the service that has the build: block;
		// `build <name>` on a service without one is a no-op that exits 0 and
		// rebuilds nothing, so naming it here would send the reader to a
		// command that cannot fix the row.
		buildSvc := name
		if s.BuiltBy != "" {
			buildSvc = s.BuiltBy
		}
		r.Rebuild = fmt.Sprintf("docker compose -p %s build %s && docker compose -p %s up -d %s",
			project, buildSvc, project, name)
		r.RepoCode = repoCode
		r.Verdict, r.Why = verdict(r, s, cmds)
		rows = append(rows, r)
	}

	if staleOnly {
		var keep []Row
		for _, r := range rows {
			if r.Verdict != verdictFresh {
				keep = append(keep, r)
			}
		}
		rows = keep
	}

	if asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(rows)
	}
	printTable(rows)
	return nil
}

// mountedCode picks the code path out of a compose command, so the
// RUNTIME-ONLY row points at what to check instead of pasting the whole
// command line.
func mountedCode(command string) string {
	for _, f := range strings.Fields(command) {
		if strings.HasPrefix(f, "/") || strings.Contains(f, ".py") || strings.Contains(f, ".sh") {
			return f
		}
	}
	return ""
}

// watch returns the repo paths an image is built from: the Dockerfile and its
// directory, the COPY'd sources, and the cmd package(s) it compiles with the
// repo dirs they depend on.
// repoCode reports whether any COPY'd source is repo code: a Dockerfile with
// no COPY at all (docker/memory) builds a plain runtime — its service's code
// comes from a bind mount, so the image date says nothing about the code.
func watch(s Service, dfText string, deps map[string][]string) (paths, cmds []string, repoCode bool) {
	if s.Dockerfile != "" {
		paths = append(paths, s.Dockerfile, path.Dir(s.Dockerfile)+"/")
	}
	if s.Bin != "" {
		cmds = append(cmds, strings.TrimPrefix(s.Bin, "cmd/"))
	}
	for _, line := range strings.Split(dfText, "\n") {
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
			repoCode = true
		}
	}
	for _, c := range cmds {
		for _, d := range deps[c] {
			paths = append(paths, d)
		}
	}
	return dedupe(paths), dedupe(cmds), repoCode
}

// imageBuilders maps an image tag to the service whose build: block produces
// it. When two services build the same tag the alphabetically first name wins,
// so the answer is stable across runs.
func imageBuilders(svcs map[string]Service, names []string) map[string]string {
	out := map[string]string{}
	for _, n := range names { // names is sorted
		s := svcs[n]
		if s.HasBuild && s.Image != "" {
			if _, taken := out[s.Image]; !taken {
				out[s.Image] = n
			}
		}
	}
	return out
}

func dedupe(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// verdict classifies one row. The rule is deliberately simple: the image must
// be newer than every path it is built from.
func verdict(r Row, s Service, cmds []string) (string, string) {
	if r.Image == "" {
		return verdictUnknown, "no image: in the service block"
	}
	if r.Created == "" {
		if r.RunningID != "" {
			return verdictNoImage, "image not found locally"
		}
		return verdictNoContainer, "no container and no image"
	}
	if !r.RepoCode {
		why := "the image carries no repo code: its code is bind-mounted, " +
			"so the image date says nothing about what runs"
		if m := mountedCode(s.Command); m != "" {
			why += " (" + m + ")"
		}
		return verdictRuntimeOnly, why
	}
	if r.SourceTime == "" {
		return verdictUnknown, "no commit found for the source paths"
	}
	if r.ImageID != "" && r.RunningID != "" && r.ImageID != r.RunningID {
		return verdictStale, "container runs " + shortID(r.RunningID) + ", the tag is now " + shortID(r.ImageID)
	}
	src, err := time.Parse(time.RFC3339, r.SourceTime)
	created, err2 := time.Parse(time.RFC3339, r.Created)
	if err != nil || err2 != nil {
		return verdictUnknown, "unparsable time"
	}
	if src.After(created) {
		why := "source " + r.SourceCommit + " is newer than the image"
		if s.Profiles {
			why += " (on demand: deploy never rebuilds it)"
		}
		return verdictStale, why
	}
	_ = cmds
	if r.Container == "" {
		return verdictFresh, "image is newer than its source; no container running"
	}
	return verdictFresh, ""
}

func shortID(id string) string {
	id = strings.TrimPrefix(id, "sha256:")
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func printTable(rows []Row) {
	if len(rows) == 0 {
		fmt.Println("no services to audit")
		return
	}
	fmt.Printf("%-24s %-40s %-17s %-17s %-13s %s\n",
		"SERVICE", "IMAGE", "IMAGE BUILT", "SOURCE CHANGED", "VERDICT", "WHY")
	stale := 0
	for _, r := range rows {
		if r.Verdict == verdictStale {
			stale++
		}
		fmt.Printf("%-24s %-40s %-17s %-17s %-13s %s\n",
			r.Service, r.Image, human(r.Created), human(r.SourceTime), r.Verdict, r.Why)
	}
	fmt.Printf("\n%d service(s) audited, %d stale.\n", len(rows), stale)
	for _, r := range rows {
		if r.Verdict == verdictStale {
			fmt.Printf("  rebuild %s: %s\n", r.Service, r.Rebuild)
		}
	}
}

func human(ts string) string {
	if ts == "" {
		return "-"
	}
	t, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		return ts
	}
	return t.Local().Format("2006-01-02 15:04")
}

// ---------------------------------------------------------------- live probes

func imageCreated(image string) (created, id string) {
	if image == "" {
		return "", ""
	}
	out, err := exec.Command("docker", "image", "inspect",
		"--format", "{{.Id}}\t{{.Created}}", image).Output()
	if err != nil {
		return "", ""
	}
	f := strings.Fields(string(out))
	if len(f) < 2 {
		return "", ""
	}
	t, err := time.Parse(time.RFC3339Nano, f[1])
	if err != nil {
		return f[1], f[0]
	}
	return t.Format(time.RFC3339), f[0]
}

func containerFor(svc string) (name, imageID, started string) {
	out, err := exec.Command("docker", "ps", "-a",
		"--filter", "label=com.docker.compose.service="+svc,
		"--format", "{{.Names}}\t{{.Image}}\t{{.Status}}").Output()
	if err != nil {
		return "", "", ""
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.SplitN(line, "\t", 3)
		if len(f) < 2 || f[0] == "" {
			continue
		}
		name = f[0]
		if id, err := exec.Command("docker", "inspect", "--format", "{{.Image}}", f[0]).Output(); err == nil {
			imageID = strings.TrimSpace(string(id))
		}
		started = f[2]
		break
	}
	return name, imageID, started
}

// newestCommit returns the sha and time of the most recent commit touching any
// of the paths.
func newestCommit(tree string, paths []string) (sha, when string) {
	if len(paths) == 0 {
		return "", ""
	}
	args := append([]string{"-C", tree, "log", "-1", "--format=%h\t%cI", "--"}, paths...)
	out, err := exec.Command("git", args...).Output()
	if err != nil {
		return "", ""
	}
	f := strings.SplitN(strings.TrimSpace(string(out)), "\t", 2)
	if len(f) < 2 {
		return "", ""
	}
	return f[0], f[1]
}

// goDeps maps cmd/<x> to the repo package dirs its binary is built from. One
// `go list` call for all commands; an empty map when go is unavailable (the
// audit still runs on the Dockerfile and COPY paths).
func goDeps(tree string) map[string][]string {
	cmd := exec.Command("go", "list", "-deps", "-f",
		"{{.ImportPath}}|{{join .Deps \" \"}}", "./cmd/...")
	cmd.Dir = tree
	outb, err := cmd.Output()
	if err != nil {
		return map[string][]string{}
	}
	out := map[string][]string{}
	for _, line := range strings.Split(string(outb), "\n") {
		self, deps, ok := strings.Cut(line, "|")
		if !ok {
			continue
		}
		// Import paths are fully qualified: <module>/cmd/<x>.
		self = strings.TrimPrefix(self, modulePath+"/")
		if !strings.HasPrefix(self, "cmd/") {
			continue
		}
		var keep []string
		for _, d := range strings.Fields(deps) {
			if strings.HasPrefix(d, modulePath+"/") {
				keep = append(keep, strings.TrimPrefix(d, modulePath+"/"))
			}
		}
		out[strings.TrimPrefix(self, "cmd/")] = keep
	}
	return out
}

// ParseCompose reads docker-compose.yml into per-service build facts.
func ParseCompose(b []byte) (map[string]Service, error) {
	var d struct {
		Services map[string]map[string]any `yaml:"services"`
	}
	if err := yaml.Unmarshal(b, &d); err != nil {
		return nil, err
	}
	out := map[string]Service{}
	for name, blk := range d.Services {
		s := Service{Name: name}
		s.Image, _ = blk["image"].(string)
		switch c := blk["command"].(type) {
		case string:
			s.Command = c
		case []any:
			var parts []string
			for _, x := range c {
				parts = append(parts, fmt.Sprint(x))
			}
			s.Command = strings.Join(parts, " ")
		}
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
			if a, ok := bd["args"].(map[string]any); ok {
				s.Bin, _ = a["BIN"].(string)
			}
		}
		out[name] = s
	}
	return out, nil
}
