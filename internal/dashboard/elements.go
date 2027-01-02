// Owner-only HTTP access to the elements episode store. Listing reads the
// episode files directly; run and redo remain proxied to the elements service.
package dashboard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const elementsProxyTimeout = 15 * time.Second

var (
	elementSlugPattern      = regexp.MustCompile(`^[a-z0-9-]+$`)
	elementFilePartPattern  = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	elementVoiceNamePattern = regexp.MustCompile(`^voice-([1-3])\.wav$`)
	elementStageOrder       = []string{
		"research", "script", "storyboard", "references", "voice",
		"images", "animate", "assemble", "publish",
	}
)

type elementStageInfo struct {
	Name  string `json:"name"`
	State string `json:"state"`
	Error string `json:"error"`
}

type elementVoiceInfo struct {
	Candidate int    `json:"candidate"`
	File      string `json:"file"`
	InUse     bool   `json:"in_use"`
}

type elementEpisodeInfo struct {
	Slug      string             `json:"slug"`
	Title     string             `json:"title"`
	DurationS float64            `json:"duration_s"`
	Published bool               `json:"published"`
	Stages    []elementStageInfo `json:"stages"`
	Flags     []json.RawMessage  `json:"flags"`
	Script    []json.RawMessage  `json:"script"`
	Facts     []json.RawMessage  `json:"facts"`
	Credits   []json.RawMessage  `json:"credits"`
	Voices    []elementVoiceInfo `json:"voices"`
}

type elementStageRecord struct {
	State string `json:"state"`
	Error string `json:"error"`
}

type elementState struct {
	Slug      string                         `json:"slug"`
	Title     string                         `json:"title"`
	DurationS *float64                       `json:"duration_s"`
	Published *bool                          `json:"published"`
	Stages    map[string]*elementStageRecord `json:"stages"`
}

type elementPublishedRecord struct {
	Ready     bool    `json:"ready"`
	DurationS float64 `json:"duration_s"`
}

// elementsDir is the shared episode root. The dashboard container's existing
// Jarvis data mount makes the default path available inside the container.
func (s *Server) elementsDir() string {
	if dir := strings.TrimSpace(os.Getenv("ELEMENTS_DIR")); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = os.Getenv("HOME")
	}
	return filepath.Join(home, ".local", "share", "jarvis", "elements")
}

// elementsURL is the elements service's compose-network base. The explicit
// default is kept for host runs; deployments can override it with ELEMENTS_URL.
func (s *Server) elementsURL() string {
	if url := strings.TrimSpace(os.Getenv("ELEMENTS_URL")); url != "" {
		return strings.TrimRight(url, "/")
	}
	return "http://127.0.0.1:8091"
}

func validElementSlug(slug string) bool {
	return elementSlugPattern.MatchString(slug)
}

func knownElementStage(name string) bool {
	for _, candidate := range elementStageOrder {
		if candidate == name {
			return true
		}
	}
	return false
}

// readElementArray reads one of the episode's JSON array sidecars. A missing
// sidecar is an empty array; malformed JSON is an error rather than a silent
// reset of the episode's data.
func readElementArray(path string) ([]json.RawMessage, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return make([]json.RawMessage, 0), nil
	}
	if err != nil {
		return nil, err
	}
	var values []json.RawMessage
	if err := json.Unmarshal(data, &values); err != nil {
		return nil, fmt.Errorf("decode %s: %w", path, err)
	}
	if values == nil {
		values = make([]json.RawMessage, 0)
	}
	return values, nil
}

// sameElementContent compares two regular files without loading an audio file
// into memory. os.SameFile also covers a hard link to the selected voice.
func sameElementContent(a, b string) bool {
	aInfo, err := os.Stat(a)
	if err != nil || !aInfo.Mode().IsRegular() {
		return false
	}
	bInfo, err := os.Stat(b)
	if err != nil || !bInfo.Mode().IsRegular() || aInfo.Size() != bInfo.Size() {
		return false
	}
	if os.SameFile(aInfo, bInfo) {
		return true
	}
	aFile, err := os.Open(a)
	if err != nil {
		return false
	}
	defer aFile.Close()
	bFile, err := os.Open(b)
	if err != nil {
		return false
	}
	defer bFile.Close()
	aBuf, bBuf := make([]byte, 128*1024), make([]byte, 128*1024)
	for {
		aN, aErr := aFile.Read(aBuf)
		bN, bErr := bFile.Read(bBuf)
		if aN != bN || !bytes.Equal(aBuf[:aN], bBuf[:bN]) {
			return false
		}
		if aErr == io.EOF || bErr == io.EOF {
			return aErr == io.EOF && bErr == io.EOF
		}
		if aErr != nil || bErr != nil {
			return false
		}
	}
}

// elementVoices lists the generated Claudia candidates and marks the candidate
// whose bytes are currently selected as claudia.wav.
func (s *Server) elementVoices() ([]elementVoiceInfo, error) {
	dir := filepath.Join(s.elementsDir(), "voices", "claudia")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return make([]elementVoiceInfo, 0), nil
	}
	if err != nil {
		return nil, err
	}
	selected := filepath.Join(dir, "claudia.wav")
	selectedOK := false
	if info, statErr := os.Stat(selected); statErr == nil && info.Mode().IsRegular() {
		selectedOK = true
	}
	voices := make([]elementVoiceInfo, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		match := elementVoiceNamePattern.FindStringSubmatch(entry.Name())
		if match == nil {
			continue
		}
		candidate, err := strconv.Atoi(match[1])
		if err != nil {
			continue
		}
		file := filepath.Join(dir, entry.Name())
		inUse := selectedOK && sameElementContent(file, selected)
		voices = append(voices, elementVoiceInfo{
			Candidate: candidate,
			File:      entry.Name(),
			InUse:     inUse,
		})
	}
	sort.Slice(voices, func(i, j int) bool { return voices[i].Candidate < voices[j].Candidate })
	return voices, nil
}

func readElementEpisode(dir, slug string, voices []elementVoiceInfo) (elementEpisodeInfo, error) {
	data, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		return elementEpisodeInfo{}, err
	}
	var state elementState
	if err := json.Unmarshal(data, &state); err != nil {
		return elementEpisodeInfo{}, fmt.Errorf("decode episode state: %w", err)
	}
	title := state.Title
	if title == "" {
		title = slug
	}
	info := elementEpisodeInfo{
		Slug:   slug,
		Title:  title,
		Stages: make([]elementStageInfo, 0, len(elementStageOrder)),
		Voices: voices,
	}
	for _, name := range elementStageOrder {
		record := state.Stages[name]
		if record == nil {
			info.Stages = append(info.Stages, elementStageInfo{Name: name, State: "pending"})
			continue
		}
		info.Stages = append(info.Stages, elementStageInfo{
			Name: name, State: record.State, Error: record.Error,
		})
	}
	if state.DurationS != nil {
		info.DurationS = *state.DurationS
	}
	if state.Published != nil {
		info.Published = *state.Published
	}
	// published.json is the publish stage's current metadata and wins over
	// legacy values stored in state.json.
	if publishedData, err := os.ReadFile(filepath.Join(dir, "published.json")); err == nil {
		var record elementPublishedRecord
		if json.Unmarshal(publishedData, &record) == nil {
			info.DurationS = record.DurationS
			info.Published = record.Ready
		}
	}
	for name, destination := range map[string]*[]json.RawMessage{
		"flags.json":   &info.Flags,
		"script.json":  &info.Script,
		"facts.json":   &info.Facts,
		"credits.json": &info.Credits,
	} {
		values, err := readElementArray(filepath.Join(dir, name))
		if err != nil {
			return elementEpisodeInfo{}, err
		}
		*destination = values
	}
	return info, nil
}

// handleElementsList lists episode folders directly from disk, so it works
// while the elements HTTP service is down. The response is a slug-sorted array.
func (s *Server) handleElementsList(w http.ResponseWriter, r *http.Request) {
	root := s.elementsDir()
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		respondJSON(w, make([]elementEpisodeInfo, 0))
		return
	}
	if err != nil {
		respondJSONStatus(w, map[string]string{"error": err.Error()}, http.StatusInternalServerError)
		return
	}
	voices, err := s.elementVoices()
	if err != nil {
		respondJSONStatus(w, map[string]string{"error": err.Error()}, http.StatusInternalServerError)
		return
	}
	episodes := make([]elementEpisodeInfo, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		stateInfo, err := os.Stat(filepath.Join(dir, "state.json"))
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			respondJSONStatus(w, map[string]string{"error": err.Error()}, http.StatusInternalServerError)
			return
		}
		if stateInfo.IsDir() {
			continue
		}
		episode, err := readElementEpisode(dir, entry.Name(), voices)
		if err != nil {
			respondJSONStatus(w, map[string]string{"error": err.Error()}, http.StatusInternalServerError)
			return
		}
		episodes = append(episodes, episode)
	}
	sort.Slice(episodes, func(i, j int) bool { return episodes[i].Slug < episodes[j].Slug })
	respondJSON(w, episodes)
}

func elementsProxyError(w http.ResponseWriter, err error) {
	respondJSONStatus(w, map[string]string{"error": "elements service unreachable: " + err.Error()}, http.StatusBadGateway)
}

// proxyElements forwards one run/redo request with a 15 s deadline and passes
// through the service's status and body.
func (s *Server) proxyElements(w http.ResponseWriter, r *http.Request, suffix string) {
	ctx, cancel := context.WithTimeout(r.Context(), elementsProxyTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.elementsURL()+suffix, r.Body)
	if err != nil {
		elementsProxyError(w, err)
		return
	}
	if contentType := r.Header.Get("Content-Type"); contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		elementsProxyError(w, err)
		return
	}
	defer resp.Body.Close()
	if contentType := resp.Header.Get("Content-Type"); contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func (s *Server) handleElementsRun(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if !validElementSlug(slug) {
		respondJSONStatus(w, map[string]string{"error": "invalid episode slug"}, http.StatusBadRequest)
		return
	}
	s.proxyElements(w, r, "/episodes/"+slug+"/run")
}

func (s *Server) handleElementsRedo(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	stage := r.PathValue("stage")
	if !validElementSlug(slug) {
		respondJSONStatus(w, map[string]string{"error": "invalid episode slug"}, http.StatusBadRequest)
		return
	}
	if !knownElementStage(stage) {
		respondJSONStatus(w, map[string]string{"error": fmt.Sprintf("unknown stage %q", stage)}, http.StatusBadRequest)
		return
	}
	s.proxyElements(w, r, "/episodes/"+slug+"/stages/"+stage+"/redo")
}

// invalidElementsRequestPath catches paths before ServeMux cleans them. In
// particular, a literal or encoded .. segment must reach the owner gate and
// answer 400, not be redirected to a different episode path.
func invalidElementsRequestPath(r *http.Request) bool {
	if !strings.HasPrefix(r.URL.Path, "/api/elements/") {
		return false
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/elements/")
	if marker := "/file/"; strings.Contains(rest, marker) {
		index := strings.Index(rest, marker)
		prefix := rest[:index]
		if strings.Contains(prefix, "/") || !validElementSlug(prefix) {
			return true
		}
		filePath := rest[index+len(marker):]
		for _, part := range strings.Split(filePath, "/") {
			if part == "." || part == ".." || !elementFilePartPattern.MatchString(part) {
				return true
			}
		}
		return false
	}
	for _, marker := range []string{"/run", "/stages/", "/voices/choose"} {
		if index := strings.Index(rest, marker); index >= 0 {
			prefix := rest[:index]
			if strings.Contains(prefix, "/") || !validElementSlug(prefix) {
				return true
			}
		}
	}
	return false
}

// handleElementsFile serves one regular file below the episode folder. os.Root
// keeps symlink escapes out as well as the segment validation keeping .. out.
func (s *Server) handleElementsFile(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if !validElementSlug(slug) {
		respondJSONStatus(w, map[string]string{"error": "invalid episode slug"}, http.StatusBadRequest)
		return
	}
	filePath := r.PathValue("path")
	if filePath == "" {
		respondJSONStatus(w, map[string]string{"error": "empty file path"}, http.StatusBadRequest)
		return
	}
	parts := strings.Split(filePath, "/")
	for _, part := range parts {
		if part == "." || part == ".." || !elementFilePartPattern.MatchString(part) {
			respondJSONStatus(w, map[string]string{"error": "invalid episode file path"}, http.StatusBadRequest)
			return
		}
	}
	relPath := filepath.Join(parts...)
	root, err := os.OpenRoot(filepath.Join(s.elementsDir(), slug))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			respondJSONStatus(w, map[string]string{"error": "episode not found"}, http.StatusNotFound)
		} else {
			respondJSONStatus(w, map[string]string{"error": err.Error()}, http.StatusInternalServerError)
		}
		return
	}
	defer root.Close()
	file, err := root.Open(relPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			respondJSONStatus(w, map[string]string{"error": "file not found"}, http.StatusNotFound)
		} else {
			respondJSONStatus(w, map[string]string{"error": err.Error()}, http.StatusInternalServerError)
		}
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		respondJSONStatus(w, map[string]string{"error": err.Error()}, http.StatusInternalServerError)
		return
	}
	if !info.Mode().IsRegular() {
		respondJSONStatus(w, map[string]string{"error": "not a regular file"}, http.StatusNotFound)
		return
	}
	w.Header().Set("Accept-Ranges", "bytes")
	http.ServeContent(w, r, filepath.Base(relPath), info.ModTime(), file)
}

// copyElementVoice copies through a temporary file in the destination
// directory, then renames it so readers never see a partial claudia.wav.
func copyElementVoice(source, destination string) error {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	temporary, err := os.CreateTemp(filepath.Dir(destination), ".claudia-*.tmp")
	if err != nil {
		return err
	}
	temporaryName := temporary.Name()
	defer os.Remove(temporaryName)
	if _, err := io.Copy(temporary, input); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Chmod(0o644); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporaryName, destination)
}

func (s *Server) handleElementsVoiceChoose(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if !validElementSlug(slug) {
		respondJSONStatus(w, map[string]string{"error": "invalid episode slug"}, http.StatusBadRequest)
		return
	}
	var request struct {
		Candidate int `json:"candidate"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&request); err != nil {
		respondJSONStatus(w, map[string]string{"error": "invalid JSON body: " + err.Error()}, http.StatusBadRequest)
		return
	}
	if request.Candidate < 1 || request.Candidate > 3 {
		respondJSONStatus(w, map[string]string{"error": "candidate must be 1..3"}, http.StatusBadRequest)
		return
	}
	dir := filepath.Join(s.elementsDir(), "voices", "claudia")
	source := filepath.Join(dir, fmt.Sprintf("voice-%d.wav", request.Candidate))
	if info, err := os.Stat(source); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			respondJSONStatus(w, map[string]string{"error": "voice candidate not found"}, http.StatusNotFound)
		} else {
			respondJSONStatus(w, map[string]string{"error": err.Error()}, http.StatusInternalServerError)
		}
		return
	} else if !info.Mode().IsRegular() {
		respondJSONStatus(w, map[string]string{"error": "voice candidate is not a regular file"}, http.StatusNotFound)
		return
	}
	if err := copyElementVoice(source, filepath.Join(dir, "claudia.wav")); err != nil {
		respondJSONStatus(w, map[string]string{"error": err.Error()}, http.StatusInternalServerError)
		return
	}
	respondJSON(w, map[string]int{"in_use": request.Candidate})
}
