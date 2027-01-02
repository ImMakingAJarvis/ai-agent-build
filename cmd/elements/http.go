package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type stageInfo struct {
	Name  string     `json:"name"`
	State StageState `json:"state"`
	Error string     `json:"error"`
}

type episodeInfo struct {
	Slug      string      `json:"slug"`
	Title     string      `json:"title"`
	DurationS float64     `json:"duration_s"`
	Published bool        `json:"published"`
	Stages    []stageInfo `json:"stages"`
}

func writeHTTPJSON(w http.ResponseWriter, status int, value any) {
	data, err := json.Marshal(value)
	if err != nil {
		writeHTTPError(w, http.StatusInternalServerError, "encode response")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

func writeHTTPError(w http.ResponseWriter, status int, message string) {
	writeHTTPJSON(w, status, map[string]string{"error": message})
}

func validEpisodeSlug(slug string) bool {
	return slugPattern.MatchString(slug) && !strings.Contains(slug, "..")
}

func knownStage(name string) bool {
	for _, candidate := range stageOrder {
		if candidate == name {
			return true
		}
	}
	return false
}

func episodeInfoFromState(slug string, state *State) episodeInfo {
	if state == nil {
		state = &State{}
	}
	title := state.Title
	if title == "" {
		title = slug
	}
	stages := make([]stageInfo, 0, len(stageOrder))
	for _, name := range stageOrder {
		rec := state.Stages[name]
		if rec == nil {
			stages = append(stages, stageInfo{Name: name, State: StagePending})
			continue
		}
		stages = append(stages, stageInfo{
			Name:  name,
			State: rec.State,
			Error: rec.Error,
		})
	}
	return episodeInfo{
		Slug:   slug,
		Title:  title,
		Stages: stages,
	}
}

func readEpisodeInfo(dir, slug string) (episodeInfo, error) {
	data, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		return episodeInfo{}, err
	}
	var state State
	if err := json.Unmarshal(data, &state); err != nil {
		return episodeInfo{}, fmt.Errorf("decode episode state: %w", err)
	}
	info := episodeInfoFromState(slug, &state)

	// Keep compatibility with episodes that recorded metadata in state.json,
	// while preferring the publish stage's published.json when it exists.
	var metadata struct {
		DurationS *float64 `json:"duration_s"`
		Published *bool    `json:"published"`
	}
	if err := json.Unmarshal(data, &metadata); err == nil {
		if metadata.DurationS != nil {
			info.DurationS = *metadata.DurationS
		}
		if metadata.Published != nil {
			info.Published = *metadata.Published
		}
	}
	if publishedData, err := os.ReadFile(filepath.Join(dir, "published.json")); err == nil {
		var record publishedRecord
		if err := json.Unmarshal(publishedData, &record); err == nil {
			info.DurationS = record.Duration
			info.Published = record.Ready
		}
	}
	return info, nil
}

func handleRun(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if !validEpisodeSlug(slug) {
		writeHTTPError(w, http.StatusBadRequest, "invalid episode slug")
		return
	}
	e, err := OpenEpisode(slug)
	if err != nil {
		writeHTTPError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// The request context is deliberately not used: a completed HTTP response
	// must not cancel the episode that is running in the background.
	if err := e.RunAsync(context.Background()); err != nil {
		status := http.StatusInternalServerError
		if strings.Contains(err.Error(), "already running") {
			status = http.StatusConflict
		}
		writeHTTPError(w, status, err.Error())
		return
	}
	writeHTTPJSON(w, http.StatusAccepted, map[string]string{
		"slug":    slug,
		"episode": slug,
		"status":  "accepted",
	})
}

func handleRedo(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	stage := r.PathValue("stage")
	if !validEpisodeSlug(slug) {
		writeHTTPError(w, http.StatusBadRequest, "invalid episode slug")
		return
	}
	if !knownStage(stage) {
		writeHTTPError(w, http.StatusBadRequest, fmt.Sprintf("unknown stage %q", stage))
		return
	}
	e, err := OpenEpisode(slug)
	if err != nil {
		writeHTTPError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := e.Redo(stage); err != nil {
		writeHTTPError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeHTTPJSON(w, http.StatusOK, episodeInfoFromState(e.Slug, e.State))
}

func handleEpisodes(w http.ResponseWriter, _ *http.Request) {
	root := ElementsDir()
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			writeHTTPJSON(w, http.StatusOK, make([]episodeInfo, 0))
			return
		}
		writeHTTPError(w, http.StatusInternalServerError, err.Error())
		return
	}
	episodes := make([]episodeInfo, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		statePath := filepath.Join(dir, "state.json")
		info, err := os.Stat(statePath)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			writeHTTPError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if info.IsDir() {
			continue
		}
		episode, err := readEpisodeInfo(dir, entry.Name())
		if err != nil {
			writeHTTPError(w, http.StatusInternalServerError, err.Error())
			return
		}
		episodes = append(episodes, episode)
	}
	sort.Slice(episodes, func(i, j int) bool {
		return episodes[i].Slug < episodes[j].Slug
	})
	writeHTTPJSON(w, http.StatusOK, episodes)
}

func newMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /episodes/{slug}/run", handleRun)
	mux.HandleFunc("POST /episodes/{slug}/stages/{stage}/redo", handleRedo)
	mux.HandleFunc("GET /episodes", handleEpisodes)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeHTTPJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
	return mux
}
