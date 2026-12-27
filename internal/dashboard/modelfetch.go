package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The Models section of /benchmarks (templates/models.html): find a GGUF
// model on Hugging Face, see its quants and sizes, download one to homeai,
// and see where every model file lives. No LLM anywhere in the path.
//
// The dashboard asks Hugging Face what exists; jarvis-modelfetch (a host
// service, specs/jarvis-modelfetch.md) downloads. They meet as files, the
// way the benchmark runner does (benchrunsubmit.go):
//
//	DATA/library.json     the service publishes: downloads, models, free space
//	DATA/requests/*.json  we write; the service ingests within seconds

const (
	// hfTimeout bounds one Hugging Face call.
	hfTimeout = 15 * time.Second
	// hfMaxBody caps a reply; the largest repositories list a few MB of files.
	hfMaxBody = 16 << 20
	// modelSearchLimit is how many repositories a search returns.
	modelSearchLimit = 20
	// modelStaleAfter is the liveness verdict on library.json, which the
	// service rewrites every 2 s.
	modelStaleAfter = 60 * time.Second
	// The box the fit hint speaks about: the 4090's 24 GB less room for the
	// context, and RAM plus VRAM less the system's share.
	fitGPUBytes = 20e9
	fitBoxBytes = 120e9
)

// hfPart is one path component of a repository or file name. The service
// applies the same rule.
const hfPart = `[A-Za-z0-9_][A-Za-z0-9._+\-]*`

var (
	hfRepoRE = regexp.MustCompile(`^` + hfPart + `/` + hfPart + `$`)
	hfFileRE = regexp.MustCompile(`^(?:` + hfPart + `/)*` + hfPart + `\.gguf$`)
	// ggufSplitRE is llama.cpp's name for one part of a split model.
	ggufSplitRE = regexp.MustCompile(`-\d{5}-of-(\d{5})\.gguf$`)
	// ggufQuantRE finds the quantisation in a file name: UD-Q4_K_XL, IQ4_XS,
	// Q8_0, BF16, MXFP4...
	ggufQuantRE = regexp.MustCompile(`(?i)(?:^|[-._/])((?:UD-)?(?:I?Q\d+(?:_[A-Z0-9]+)*|TQ\d_\d|BF16|FP?16|F32|MXFP4(?:_[A-Z]+)*))(?:$|[-._/])`)
)

// hfBaseURL is Hugging Face, or a fake one in tests.
func hfBaseURL() string {
	if u := strings.TrimRight(os.Getenv("MODELFETCH_HF_URL"), "/"); u != "" {
		return u
	}
	return "https://huggingface.co"
}

// modelFetchDir is the service's $DATA.
func modelFetchDir() string {
	if d := os.Getenv("MODELFETCH_DATA"); d != "" {
		return d
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = "/home/agent"
	}
	return filepath.Join(home, ".local", "share", "jarvis", "modelfetch")
}

// modelDownload is one download in library.json.
type modelDownload struct {
	ID         int      `json:"id"`
	Repo       string   `json:"repo"`
	Names      []string `json:"names"`
	State      string   `json:"state"` // queued downloading checking done failed cancelled
	Error      string   `json:"error"`
	DoneBytes  int64    `json:"done_bytes"`
	TotalBytes int64    `json:"total_bytes"`
	QueuedAt   float64  `json:"queued_at"`
	FinishedAt float64  `json:"finished_at"`
	Path       string   `json:"path"`
}

// modelOnDisk is one model the service found on the drives.
type modelOnDisk struct {
	Name     string  `json:"name"`
	Path     string  `json:"path"`
	Files    int     `json:"files"`
	Size     int64   `json:"size"`
	Repo     string  `json:"repo"` // "" when it was not downloaded from here
	Modified float64 `json:"modified"`
	Quant    string  `json:"quant"` // read from the name, not published
}

// modelLibrary is library.json plus the liveness verdict.
type modelLibrary struct {
	Alive     bool            `json:"alive"`
	Present   bool            `json:"present"`
	AgeS      float64         `json:"age_s"`
	Now       float64         `json:"now"`
	Store     string          `json:"store"`
	Free      int64           `json:"free_bytes"`
	KeepFree  int64           `json:"keep_free_bytes"`
	Downloads []modelDownload `json:"downloads"`
	Models    []modelOnDisk   `json:"models"`
	Pending   int             `json:"pending"` // requests the service has not taken yet
}

func loadModelLibrary(dir string) modelLibrary {
	lib := modelLibrary{}
	file := filepath.Join(dir, "library.json")
	if fi, err := os.Stat(file); err == nil {
		age := time.Since(fi.ModTime())
		lib.Present, lib.AgeS, lib.Alive = true, age.Seconds(), age < modelStaleAfter
		if b, err := os.ReadFile(file); err != nil || json.Unmarshal(b, &lib) != nil {
			lib.Alive = false // unreadable is as good as absent
		}
	}
	for i := range lib.Models {
		lib.Models[i].Quant = ggufQuant(lib.Models[i].Name)
	}
	if lib.Downloads == nil {
		lib.Downloads = []modelDownload{} // never null: the page's JS walks them
	}
	if lib.Models == nil {
		lib.Models = []modelOnDisk{}
	}
	lib.Pending = len(loadBenchRequests(filepath.Join(dir, "requests"), time.Time{}))
	lib.Now = float64(time.Now().UnixMilli()) / 1000
	return lib
}

// downloadedModel is one row of the settings page's list of model files.
type downloadedModel struct {
	Name, Quant, Size, Path string
}

// downloadedModels picks the language models out of the library, newest
// first and one row per file name. The library also lists image models,
// picture add-ons and parts of other programs.
func downloadedModels(all []modelOnDisk) []downloadedModel {
	all = append([]modelOnDisk(nil), all...)
	sort.SliceStable(all, func(i, j int) bool { return all[i].Modified > all[j].Modified })
	seen := map[string]bool{}
	var out []downloadedModel
	for _, m := range all {
		name := strings.ToLower(m.Name)
		// What the owner downloaded here always shows, however small.
		small := m.Repo == "" && m.Size < 1e9
		if seen[name] || small || !strings.HasSuffix(name, ".gguf") || strings.HasPrefix(name, "mmproj") {
			continue
		}
		seen[name] = true
		out = append(out, downloadedModel{m.Name, ggufQuant(m.Name), fmt.Sprintf("%.1f GB", float64(m.Size)/1e9), m.Path})
	}
	return out
}

func (s *Server) handleModelLibrary(w http.ResponseWriter, r *http.Request) {
	respondJSONStatus(w, loadModelLibrary(modelFetchDir()), http.StatusOK)
}

var errHFNotFound = errors.New("not found on Hugging Face, or private")

// hfGet reads one Hugging Face API reply into out.
func hfGet(ctx context.Context, p string, q url.Values, out any) error {
	ctx, cancel := context.WithTimeout(ctx, hfTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, hfBaseURL()+p+"?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("Hugging Face did not answer: %w", err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized, resp.StatusCode == http.StatusNotFound:
		return errHFNotFound // it says 401 for a repository that does not exist
	case resp.StatusCode != http.StatusOK:
		return fmt.Errorf("Hugging Face answered HTTP %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, hfMaxBody)).Decode(out); err != nil {
		return fmt.Errorf("unreadable answer from Hugging Face: %w", err)
	}
	return nil
}

func respondHFError(w http.ResponseWriter, err error) {
	code := http.StatusBadGateway
	if errors.Is(err, errHFNotFound) {
		code = http.StatusNotFound
	}
	respondJSONStatus(w, map[string]any{"error": err.Error()}, code)
}

// hfRepoFrom accepts org/repo or any huggingface.co link into the repository.
func hfRepoFrom(s string) string {
	s = strings.TrimSpace(s)
	for _, p := range []string{"https://", "http://", "www.", "huggingface.co/", "hf.co/"} {
		s = strings.TrimPrefix(s, p)
	}
	s, _, _ = strings.Cut(s, "?")
	parts := strings.Split(strings.Trim(s, "/"), "/")
	if len(parts) < 2 {
		return ""
	}
	if repo := parts[0] + "/" + parts[1]; hfRepoRE.MatchString(repo) {
		return repo
	}
	return ""
}

type modelHit struct {
	Repo      string `json:"repo"`
	Downloads int64  `json:"downloads"`
	Likes     int64  `json:"likes"`
	Updated   string `json:"updated"`
}

// handleModelSearch is GET /api/models/search?q=: repositories with GGUF
// files, most downloaded first. A pasted link or org/repo answers with that
// repository alone, so the page can open it.
func (s *Server) handleModelSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" || len(q) > 300 {
		respondJSONStatus(w, map[string]any{"error": "type a model name or paste a Hugging Face link"}, http.StatusBadRequest)
		return
	}
	if repo := hfRepoFrom(q); repo != "" {
		respondJSONStatus(w, map[string]any{"exact": true, "results": []modelHit{{Repo: repo}}}, http.StatusOK)
		return
	}
	var found []struct {
		ID        string `json:"id"`
		Downloads int64  `json:"downloads"`
		Likes     int64  `json:"likes"`
		Updated   string `json:"lastModified"`
	}
	err := hfGet(r.Context(), "/api/models", url.Values{
		"search": {q}, "filter": {"gguf"}, "sort": {"downloads"}, "direction": {"-1"},
		"limit": {strconv.Itoa(modelSearchLimit)}, "full": {"true"},
	}, &found)
	if err != nil {
		respondHFError(w, err)
		return
	}
	hits := []modelHit{}
	for _, f := range found {
		if hfRepoRE.MatchString(f.ID) {
			hits = append(hits, modelHit{f.ID, f.Downloads, f.Likes, f.Updated})
		}
	}
	respondJSONStatus(w, map[string]any{"exact": false, "results": hits}, http.StatusOK)
}

// modelQuant is one downloadable choice of a repository: a file, or all
// parts of a split one.
type modelQuant struct {
	Label  string   `json:"label"`
	Files  []string `json:"files"`
	Size   int64    `json:"size"`
	Fit    string   `json:"fit"`    // gpu, ram or disk
	Vision bool     `json:"vision"` // an mmproj add-on, not a model
}

type hfSibling struct {
	Name string `json:"rfilename"`
	LFS  *struct {
		Size   int64  `json:"size"`
		SHA256 string `json:"sha256"`
	} `json:"lfs"`
}

// ggufQuant reads the quantisation from a file name; "" when it has none.
func ggufQuant(name string) string {
	base := strings.TrimSuffix(ggufSplitRE.ReplaceAllString(path.Base(name), ""), ".gguf")
	// The last match: "Model-F16-Q4_K_M" is a Q4.
	out := ""
	for base != "" {
		m := ggufQuantRE.FindStringSubmatchIndex(base)
		if m == nil {
			break
		}
		out = strings.ToUpper(base[m[2]:m[3]])
		base = base[m[3]:]
	}
	return out
}

// groupQuants turns a repository's file list into choices, smallest first,
// vision add-ons last. A split model with a part missing is left out: it
// could not be loaded.
func groupQuants(files []hfSibling) []modelQuant {
	byName := map[string]*modelQuant{}
	want := map[string]int{}
	for _, f := range files {
		if f.LFS == nil || f.LFS.SHA256 == "" || !hfFileRE.MatchString(f.Name) {
			continue
		}
		key, parts := f.Name, 1
		if m := ggufSplitRE.FindStringSubmatch(f.Name); m != nil {
			key = strings.TrimSuffix(f.Name, m[0]) + ".gguf"
			parts, _ = strconv.Atoi(m[1])
		}
		q := byName[key]
		if q == nil {
			q = &modelQuant{Label: ggufQuant(f.Name), Vision: strings.HasPrefix(strings.ToLower(path.Base(f.Name)), "mmproj")}
			if q.Label == "" {
				q.Label = path.Base(key)
			}
			byName[key], want[key] = q, parts
		}
		q.Files = append(q.Files, f.Name)
		q.Size += f.LFS.Size
	}
	out := []modelQuant{}
	for key, q := range byName {
		if len(q.Files) != want[key] {
			continue
		}
		sort.Strings(q.Files)
		switch {
		case q.Size <= fitGPUBytes:
			q.Fit = "gpu"
		case q.Size <= fitBoxBytes:
			q.Fit = "ram"
		default:
			q.Fit = "disk"
		}
		out = append(out, *q)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Vision != b.Vision {
			return b.Vision
		}
		if a.Size != b.Size {
			return a.Size < b.Size
		}
		return a.Files[0] < b.Files[0]
	})
	return out
}

// handleModelFiles is GET /api/models/files?repo=org/name: the quants one
// repository offers.
func (s *Server) handleModelFiles(w http.ResponseWriter, r *http.Request) {
	repo := r.URL.Query().Get("repo")
	if !hfRepoRE.MatchString(repo) {
		respondJSONStatus(w, map[string]any{"error": "bad repository name"}, http.StatusBadRequest)
		return
	}
	var info struct {
		Gated    any         `json:"gated"` // false, "auto" or "manual"
		Siblings []hfSibling `json:"siblings"`
	}
	if err := hfGet(r.Context(), "/api/models/"+repo, url.Values{"blobs": {"true"}}, &info); err != nil {
		respondHFError(w, err)
		return
	}
	gated := info.Gated != nil && info.Gated != false
	respondJSONStatus(w, map[string]any{"repo": repo, "gated": gated, "quants": groupQuants(info.Siblings)}, http.StatusOK)
}

// modelFetchDown answers 409 and reports true when the service would not see
// a request.
func modelFetchDown(w http.ResponseWriter, lib modelLibrary) bool {
	if lib.Alive {
		return false
	}
	respondJSONStatus(w, map[string]any{
		"error": "the download service is not responding (systemctl status jarvis-modelfetch)",
	}, http.StatusConflict)
	return true
}

func writeModelRequest(w http.ResponseWriter, dir, action string, payload map[string]any) {
	if _, err := writeBenchRequest(dir, action, payload); err != nil {
		respondJSONStatus(w, map[string]any{"error": "could not write the request file: " + err.Error()}, http.StatusInternalServerError)
		return
	}
	respondJSONStatus(w, map[string]any{"ok": true}, http.StatusOK)
}

// handleModelDownload is POST /api/models/download {"repo","files":[...]}.
// Sizes and checksums are not taken from the browser: the service asks
// Hugging Face itself.
func (s *Server) handleModelDownload(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Repo  string   `json:"repo"`
		Files []string `json:"files"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body); err != nil {
		respondJSONStatus(w, map[string]any{"error": "bad JSON body: " + err.Error()}, http.StatusBadRequest)
		return
	}
	ok := hfRepoRE.MatchString(body.Repo) && len(body.Files) > 0 && len(body.Files) <= 200
	for _, f := range body.Files {
		ok = ok && hfFileRE.MatchString(f)
	}
	if !ok {
		respondJSONStatus(w, map[string]any{"error": "a repository and 1-200 GGUF file names are required"}, http.StatusBadRequest)
		return
	}
	dir := modelFetchDir()
	if modelFetchDown(w, loadModelLibrary(dir)) {
		return
	}
	writeModelRequest(w, dir, "download", map[string]any{"action": "download", "repo": body.Repo, "files": body.Files})
}

// handleModelCancel is POST /api/models/cancel {"id":N}, for a download that
// has not ended.
func (s *Server) handleModelCancel(w http.ResponseWriter, r *http.Request) {
	id, err := benchRequestID(r)
	if err != nil {
		respondJSONStatus(w, map[string]any{"error": err.Error()}, http.StatusBadRequest)
		return
	}
	dir := modelFetchDir()
	lib := loadModelLibrary(dir)
	if modelFetchDown(w, lib) {
		return
	}
	for _, d := range lib.Downloads {
		if d.ID == id && (d.State == "queued" || d.State == "downloading" || d.State == "checking") {
			writeModelRequest(w, dir, "cancel", map[string]any{"action": "cancel", "id": id})
			return
		}
	}
	respondJSONStatus(w, map[string]any{"error": fmt.Sprintf("download #%d is not in progress", id)}, http.StatusBadRequest)
}
