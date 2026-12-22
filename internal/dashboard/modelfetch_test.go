package dashboard

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

func modelReq(t *testing.T, s *Server, method, path, body string, viewer *users.User) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if viewer != nil {
		req = req.WithContext(context.WithValue(req.Context(), ctxUserKey{}, *viewer))
	}
	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

func modelData(t *testing.T, library string) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("MODELFETCH_DATA", dir)
	if library != "" {
		benchWriteJSON(t, filepath.Join(dir, "library.json"), library)
	}
	return dir
}

func TestGGUFQuant(t *testing.T) {
	for name, want := range map[string]string{
		"Qwen3.5-4B-UD-Q4_K_XL.gguf":        "UD-Q4_K_XL",
		"Qwen3.5-4B-IQ4_XS.gguf":            "IQ4_XS",
		"Qwen3.5-4B-Q8_0.gguf":              "Q8_0",
		"BF16/Big-BF16-00001-of-00003.gguf": "BF16",
		"model.Q5_K_M.gguf":                 "Q5_K_M",
		"tiny-q4_k_m.gguf":                  "Q4_K_M",
		"Model-F16-Q4_0.gguf":               "Q4_0",
		"mmproj-F16.gguf":                   "F16",
		"jarvis-brain.gguf":                 "",
		"cascade-3-Q4_0-experts-Q8_0.gguf":  "Q8_0",
		"gpt-oss-20b-MXFP4.gguf":            "MXFP4",
	} {
		if got := ggufQuant(name); got != want {
			t.Errorf("ggufQuant(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestHFRepoFrom(t *testing.T) {
	for in, want := range map[string]string{
		"unsloth/Qwen3.5-4B-GGUF": "unsloth/Qwen3.5-4B-GGUF",
		"https://huggingface.co/unsloth/Qwen3.5-4B-GGUF/blob/main/x.gguf?download=true": "unsloth/Qwen3.5-4B-GGUF",
		" hf.co/a/b/ ":  "a/b",
		"qwen3.5 4b":    "",
		"qwen":          "",
		"../../etc/pwd": "",
	} {
		if got := hfRepoFrom(in); got != want {
			t.Errorf("hfRepoFrom(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestModelSearchAndFiles: both lookups against a fake Hugging Face, in the
// shapes the real API answers.
func TestModelSearchAndFiles(t *testing.T) {
	hf := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/models":
			if r.URL.Query().Get("filter") != "gguf" || r.URL.Query().Get("search") != "qwen 4b" {
				t.Errorf("query = %s", r.URL.RawQuery)
			}
			w.Write([]byte(`[{"id":"unsloth/Qwen-GGUF","downloads":12,"likes":3,"lastModified":"2026-12-01T00:00:00.000Z"}]`))
		case "/api/models/unsloth/Qwen-GGUF":
			w.Write([]byte(`{"sha":"r","gated":"auto","siblings":[
				{"rfilename":"README.md"},
				{"rfilename":"Q-Q8_0.gguf","lfs":{"size":30000000000,"sha256":"a"}},
				{"rfilename":"Q-Q4_K_M.gguf","lfs":{"size":9000000000,"sha256":"b"}},
				{"rfilename":"mmproj-F16.gguf","lfs":{"size":600,"sha256":"c"}},
				{"rfilename":"F16/Q-F16-00002-of-00002.gguf","lfs":{"size":80000000000,"sha256":"d"}},
				{"rfilename":"F16/Q-F16-00001-of-00002.gguf","lfs":{"size":80000000000,"sha256":"e"}},
				{"rfilename":"Q-Q6_K-00001-of-00002.gguf","lfs":{"size":5,"sha256":"f"}},
				{"rfilename":"../evil.gguf","lfs":{"size":5,"sha256":"f"}}]}`))
		default:
			http.Error(w, "no", http.StatusUnauthorized)
		}
	}))
	defer hf.Close()
	t.Setenv("MODELFETCH_HF_URL", hf.URL)
	modelData(t, "")
	s := newTestServer(t)

	if code, body := modelReq(t, s, "GET", "/api/models/search?q=qwen+4b", "", nil); code != 200 || !strings.Contains(body, `"repo":"unsloth/Qwen-GGUF"`) {
		t.Errorf("search = %d %s", code, body)
	}
	if code, body := modelReq(t, s, "GET", "/api/models/search?q=https://huggingface.co/a/b", "", nil); code != 200 || !strings.Contains(body, `"exact":true`) {
		t.Errorf("pasted link = %d %s", code, body)
	}
	code, body := modelReq(t, s, "GET", "/api/models/files?repo=unsloth/Qwen-GGUF", "", nil)
	var got struct {
		Gated  bool
		Quants []modelQuant
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil || code != 200 {
		t.Fatalf("files = %d %s", code, body)
	}
	var labels []string
	for _, q := range got.Quants {
		labels = append(labels, q.Label+":"+q.Fit)
	}
	// Smallest first, vision last; no Q6_K (a part is missing), no ../evil.
	if want := "Q4_K_M:gpu Q8_0:ram F16:disk F16:gpu"; strings.Join(labels, " ") != want {
		t.Errorf("quants = %v, want %s", labels, want)
	}
	if f := got.Quants[2]; len(f.Files) != 2 || f.Size != 160e9 || !strings.HasSuffix(f.Files[0], "00001-of-00002.gguf") {
		t.Errorf("split quant = %+v", f)
	}
	if !got.Gated || !got.Quants[3].Vision {
		t.Errorf("gated/vision lost: %+v", got)
	}
	if code, _ := modelReq(t, s, "GET", "/api/models/files?repo=no/such", "", nil); code != http.StatusNotFound {
		t.Errorf("missing repository = %d, want 404", code)
	}
	if code, _ := modelReq(t, s, "GET", "/api/models/files?repo=../../x", "", nil); code != http.StatusBadRequest {
		t.Errorf("bad repository = %d, want 400", code)
	}
}

func TestModelDownloadAndCancel(t *testing.T) {
	dir := modelData(t, `{"store":"/m","downloads":[{"id":1,"state":"done"},{"id":2,"state":"downloading"}],
		"models":[{"name":"x-Q4_0.gguf","path":"/m/x"}]}`)
	s := newTestServer(t)

	good := `{"repo":"a/b","files":["d/m-Q4_0.gguf"]}`
	for _, bad := range []string{`{`, `{"repo":"a/b","files":[]}`, `{"repo":"a","files":["m.gguf"]}`, `{"repo":"a/b","files":["m.bin"]}`,
		`{"repo":"a/b","files":["../m.gguf"]}`, `{"repo":"../b","files":["m.gguf"]}`} {
		if code, body := modelReq(t, s, "POST", "/api/models/download", bad, nil); code != http.StatusBadRequest {
			t.Errorf("%s = %d %s, want 400", bad, code, body)
		}
	}
	for _, id := range []string{"1", "9"} {
		if code, _ := modelReq(t, s, "POST", "/api/models/cancel", `{"id":`+id+`}`, nil); code != http.StatusBadRequest {
			t.Errorf("cancel %s = %d, want 400", id, code)
		}
	}
	member := &users.User{ID: "partner", Role: users.RoleMember}
	if code, _ := modelReq(t, s, "POST", "/api/models/download", good, member); code != http.StatusForbidden {
		t.Errorf("member = %d, want 403", code)
	}
	if files := benchRequestFiles(t, dir); len(files) != 0 {
		t.Fatalf("refused requests wrote %v", files)
	}

	if code, body := modelReq(t, s, "POST", "/api/models/download", good, nil); code != 200 {
		t.Fatalf("download = %d %s", code, body)
	}
	if code, body := modelReq(t, s, "POST", "/api/models/cancel", `{"id":2}`, nil); code != 200 {
		t.Fatalf("cancel = %d %s", code, body)
	}
	files := benchRequestFiles(t, dir)
	if len(files) != 2 || !strings.HasSuffix(files[0], "-download.json") || !strings.HasSuffix(files[1], "-cancel.json") {
		t.Fatalf("request files = %v", files)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "requests", files[0]))
	if !strings.Contains(string(b), `"repo": "a/b"`) || !strings.Contains(string(b), "d/m-Q4_0.gguf") {
		t.Errorf("payload = %s", b)
	}
	if _, body := modelReq(t, s, "GET", "/api/models/library", "", nil); !strings.Contains(body, `"quant":"Q4_0"`) || !strings.Contains(body, `"pending":2`) {
		t.Errorf("library = %s", body)
	}

	old := time.Now().Add(-2 * modelStaleAfter)
	if err := os.Chtimes(filepath.Join(dir, "library.json"), old, old); err != nil {
		t.Fatal(err)
	}
	if code, _ := modelReq(t, s, "POST", "/api/models/download", good, nil); code != http.StatusConflict {
		t.Errorf("service down = %d, want 409", code)
	}
}
