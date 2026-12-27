package main

import (
	"strings"
	"testing"
)

const testCompose = `
services:
  dashboard:
    build:
      context: .
      dockerfile: docker/jarvis-go/Dockerfile
      args: { BIN: cmd/dashboard }
    image: jarvis/jarvis-dashboard:local
  memory:
    build:
      context: .
      dockerfile: docker/memory/Dockerfile
    image: jarvis/memory:local
    command: ["python3", "/opt/jarvis-memory/memory_service.py"]
  redis:
    image: redis:7
  moshi:
    build:
      context: docker/moshi
    image: jarvis/moshi:local
    profiles: [photo]
`

func TestParseCompose(t *testing.T) {
	svcs, err := ParseCompose([]byte(testCompose))
	if err != nil {
		t.Fatal(err)
	}
	if len(svcs) != 4 {
		t.Fatalf("got %d services, want 4", len(svcs))
	}
	d := svcs["dashboard"]
	if !d.HasBuild || d.Bin != "cmd/dashboard" || d.Dockerfile != "docker/jarvis-go/Dockerfile" {
		t.Errorf("dashboard parsed wrong: %+v", d)
	}
	if svcs["redis"].HasBuild {
		t.Error("redis has no build block")
	}
	if !svcs["moshi"].Profiles {
		t.Error("moshi is profile-gated")
	}
	if got := svcs["memory"].Command; got != "python3 /opt/jarvis-memory/memory_service.py" {
		t.Errorf("memory command = %q", got)
	}
}

func TestWatchFollowsCmdDeps(t *testing.T) {
	s := Service{Name: "dashboard", Dockerfile: "docker/jarvis-go/Dockerfile", Bin: "cmd/dashboard"}
	df := "FROM golang\nCOPY go.mod go.sum ./\nCOPY . .\nCOPY --from=build /out/app /app\n"
	paths, cmds, repoCode := watch(s, df, map[string][]string{"dashboard": {"internal/dashboard", "internal/specs"}})
	if !repoCode {
		t.Error("go.mod is repo code")
	}
	joined := strings.Join(paths, " ")
	for _, want := range []string{"docker/jarvis-go/Dockerfile", "docker/jarvis-go/", "go.mod", "internal/dashboard", "internal/specs"} {
		if !strings.Contains(joined, want) {
			t.Errorf("paths missing %q: %v", want, paths)
		}
	}
	if strings.Contains(joined, "/out/app") {
		t.Error("a --from copy is not a build input")
	}
	if len(cmds) != 1 || cmds[0] != "dashboard" {
		t.Errorf("cmds = %v", cmds)
	}
}

func TestWatchRuntimeOnlyDockerfile(t *testing.T) {
	s := Service{Name: "memory", Dockerfile: "docker/memory/Dockerfile"}
	_, _, repoCode := watch(s, "FROM python:3.14-slim\nRUN pip install fastapi\n", nil)
	if repoCode {
		t.Error("a Dockerfile with no COPY carries no repo code")
	}
}

func TestVerdict(t *testing.T) {
	s := Service{Name: "dashboard"}
	base := Row{Image: "jarvis/x:local", Created: "2026-12-13T03:22:00Z",
		SourceTime: "2026-12-12T03:14:00Z", RepoCode: true, ImageID: "sha256:aaa", RunningID: "sha256:aaa"}
	if v, _ := verdict(base, s, nil); v != verdictFresh {
		t.Errorf("newer image over older source = %s, want FRESH", v)
	}
	base.SourceTime = "2026-12-14T03:20:00Z"
	v, why := verdict(base, s, nil)
	if v != verdictStale || !strings.Contains(why, "newer than the image") {
		t.Errorf("older image = %s (%s)", v, why)
	}
	base.RunningID = "sha256:bbb"
	if v, _ := verdict(base, s, nil); v != verdictStale {
		t.Errorf("container on another image = %s, want STALE", v)
	}
	base.Created, base.SourceTime = "", ""
	base.RepoCode = false
	if v, _ := verdict(base, s, nil); v != verdictNoImage {
		t.Errorf("no image with a running container = %s, want NO-IMAGE", v)
	}
	base.RunningID = ""
	if v, _ := verdict(base, s, nil); v != verdictNoContainer {
		t.Errorf("no image and no container = %s, want NO-CONTAINER", v)
	}
	base.Image, base.Created = "jarvis/memory:local", "2026-10-27T18:32:00Z"
	if v, _ := verdict(base, s, nil); v != verdictRuntimeOnly {
		t.Errorf("mounted code = %s, want RUNTIME-ONLY", v)
	}
}

func TestMountedCode(t *testing.T) {
	if got := mountedCode("python3 /opt/jarvis-memory/memory_service.py"); got != "/opt/jarvis-memory/memory_service.py" {
		t.Errorf("got %q", got)
	}
	if got := mountedCode("-m llama-server --host 0.0.0.0 --port 11435"); got != "" {
		t.Errorf("got %q, want empty", got)
	}
}

// The cpu placement of a capability worker runs the gpu one's image and has no
// build: block of its own. Reading it on its own found no COPY, so the audit
// called the image RUNTIME-ONLY and the worker's real drift stayed invisible.
func TestSharedImageInheritsBuilder(t *testing.T) {
	compose := []byte(`
services:
  llm-small-worker-gpu:
    build:
      context: .
      dockerfile: docker/jarvis-go/Dockerfile
      args: { BIN: cmd/llm-small-worker }
    image: jarvis/llm-small-worker:local
  llm-small-worker-cpu:
    image: jarvis/llm-small-worker:local
`)
	svcs, err := ParseCompose(compose)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{"llm-small-worker-cpu", "llm-small-worker-gpu"}
	builders := imageBuilders(svcs, names)
	if builders["jarvis/llm-small-worker:local"] != "llm-small-worker-gpu" {
		t.Fatalf("builders = %v", builders)
	}

	cpu := svcs["llm-small-worker-cpu"]
	if cpu.BuiltBy != "" || cpu.HasBuild {
		t.Fatalf("the compose block itself must not claim a build: %+v", cpu)
	}
	cpu.BuiltBy = builders[cpu.Image]
	gpu := svcs[cpu.BuiltBy]
	cpu.Dockerfile, cpu.Bin = gpu.Dockerfile, gpu.Bin

	paths, cmds, repoCode := watch(cpu, "FROM golang\nCOPY go.mod go.sum ./\nCOPY . .\n",
		map[string][]string{"llm-small-worker": {"internal/capworker"}})
	if !repoCode {
		t.Error("the inherited image does carry repo code — RUNTIME-ONLY would hide the drift")
	}
	if len(cmds) != 1 || cmds[0] != "llm-small-worker" {
		t.Errorf("cmds = %v, want the builder's BIN", cmds)
	}
	if !strings.Contains(strings.Join(paths, " "), "docker/jarvis-go/Dockerfile") {
		t.Errorf("paths = %v", paths)
	}
}

// Two services building one tag must resolve to a stable builder, or the audit
// answer changes between runs.
func TestImageBuildersIsStableAndSkipsBuildless(t *testing.T) {
	svcs := map[string]Service{
		"zz-builder": {Name: "zz-builder", Image: "jarvis/x:local", HasBuild: true},
		"aa-builder": {Name: "aa-builder", Image: "jarvis/x:local", HasBuild: true},
		"runner":     {Name: "runner", Image: "jarvis/x:local"},
		"unbuilt":    {Name: "unbuilt", Image: "jarvis/never:local"},
	}
	names := []string{"aa-builder", "runner", "unbuilt", "zz-builder"}
	got := imageBuilders(svcs, names)
	if got["jarvis/x:local"] != "aa-builder" {
		t.Errorf("first builder in sorted order wins, got %q", got["jarvis/x:local"])
	}
	if _, ok := got["jarvis/never:local"]; ok {
		t.Error("a tag no service builds has no builder")
	}
}
