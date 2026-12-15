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