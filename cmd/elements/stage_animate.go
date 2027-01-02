package elements

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

const animateCapabilityWait = 100 * time.Minute

// animateCapabilityCaller is the subset of Caps used by the animate stage.
// The production value is *Caps; tests provide a broker-free implementation.
type animateCapabilityCaller interface {
	Call(ctx context.Context, capability string, input map[string]any, refs []string, outDir string, wait time.Duration) (*queue.Result, error)
}

var newAnimateCaps = func(ctx context.Context) (animateCapabilityCaller, error) {
	return NewCaps(ctx)
}

// animateStoryboardScene is the part of storyboard.json needed for animation.
// Keeping this local also lets this stage build on the capability-client
// stack without requiring the storyboard stage's Go type.
type animateStoryboardScene struct {
	MotionPrompt string `json:"motion_prompt"`
}

type animateScene struct {
	ID           string
	MotionPrompt string
	Index        int
}

type animateResultClip struct {
	ID      string   `json:"id"`
	File    string   `json:"file"`
	Path    string   `json:"path"`
	Seconds *float64 `json:"seconds"`
}

type animateResultData struct {
	Clips   []animateResultClip `json:"clips"`
	Seconds map[string]float64  `json:"seconds"`
}

func animateFileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func validAnimateSceneID(id string) bool {
	return id != "" && !strings.ContainsAny(id, `/\\`) && !strings.Contains(id, "..")
}

// loadAnimateScenes reads storyboard.json in scene-id order. The sorted
// one-based index is the seed index, not the map's random iteration order.
func loadAnimateScenes(e *Episode) ([]animateScene, error) {
	if e == nil {
		return nil, fmt.Errorf("animate: episode is nil")
	}
	data, err := os.ReadFile(e.Path("storyboard.json"))
	if err != nil {
		return nil, fmt.Errorf("animate: read storyboard.json: %w", err)
	}
	var raw map[string]animateStoryboardScene
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("animate: decode storyboard.json: %w", err)
	}
	if len(raw) == 0 {
		return nil, fmt.Errorf("animate: storyboard.json has no scenes")
	}
	ids := make([]string, 0, len(raw))
	for id := range raw {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	scenes := make([]animateScene, 0, len(ids))
	for i, id := range ids {
		if !validAnimateSceneID(id) {
			return nil, fmt.Errorf("animate: invalid scene id %q", id)
		}
		scenes = append(scenes, animateScene{
			ID:           id,
			MotionPrompt: raw[id].MotionPrompt,
			Index:        i + 1,
		})
	}
	return scenes, nil
}

// pendingAnimateClips leaves existing clips out of the request. Images are
// checked only for pending scenes, so a completed clip remains resumable even
// if a later images-stage cleanup removed its source image.
func pendingAnimateClips(e *Episode, scenes []animateScene) ([]map[string]any, error) {
	clips := make([]map[string]any, 0, len(scenes))
	for _, scene := range scenes {
		if animateFileExists(e.Path("clips", scene.ID+".mp4")) {
			continue
		}
		image := e.Path("images", scene.ID+".png")
		absolute, err := filepath.Abs(image)
		if err != nil {
			return nil, fmt.Errorf("animate: absolute image path for %s: %w", scene.ID, err)
		}
		if !animateFileExists(absolute) {
			return nil, fmt.Errorf("animate: missing image %s — run the images stage", absolute)
		}
		clips = append(clips, map[string]any{
			"id":     scene.ID,
			"image":  absolute,
			"prompt": scene.MotionPrompt,
			"seed":   int64(1000 + 100*scene.Index),
		})
	}
	return clips, nil
}

func decodeAnimateResultData(result *queue.Result) (animateResultData, error) {
	if result.Data == nil {
		return animateResultData{}, nil
	}
	data, err := json.Marshal(result.Data)
	if err != nil {
		return animateResultData{}, fmt.Errorf("animate: encode result data: %w", err)
	}
	var decoded animateResultData
	if err := json.Unmarshal(data, &decoded); err != nil {
		return animateResultData{}, fmt.Errorf("animate: decode result data: %w", err)
	}
	return decoded, nil
}

func animateMP4ID(path string) (string, bool) {
	base := filepath.Base(path)
	if filepath.Ext(base) != ".mp4" {
		return "", false
	}
	id := strings.TrimSuffix(base, ".mp4")
	if !validAnimateSceneID(id) {
		return "", false
	}
	return id, true
}

// animateArtifactCandidates collects MP4 references by scene id. Relative
// artifact names are resolved below the request's output directory.
func animateArtifactCandidates(result *queue.Result, decoded animateResultData, outDir string) map[string][]string {
	candidates := make(map[string][]string)
	add := func(id, path string) {
		if !validAnimateSceneID(id) || path == "" {
			return
		}
		candidates[id] = append(candidates[id], path)
	}
	for _, artifact := range result.Artifacts {
		if id, ok := animateMP4ID(artifact); ok {
			add(id, artifact)
		}
	}
	for _, clip := range decoded.Clips {
		if !validAnimateSceneID(clip.ID) {
			continue
		}
		path := clip.File
		if path == "" {
			path = clip.Path
		}
		if path == "" {
			path = filepath.Join(outDir, clip.ID+".mp4")
		}
		add(clip.ID, path)
	}
	return candidates
}

func findAnimateArtifact(candidates []string, outDir string) string {
	for _, candidate := range candidates {
		path := candidate
		if !filepath.IsAbs(path) {
			path = filepath.Join(outDir, path)
		}
		if animateFileExists(path) {
			return path
		}
	}
	return ""
}

// copyAnimateFile copies through a temporary file so an interrupted batch
// never leaves a partial clip in the episode.
func copyAnimateFile(source, destination string) error {
	if filepath.Clean(source) == filepath.Clean(destination) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		return fmt.Errorf("animate: create %s: %w", filepath.Dir(destination), err)
	}
	in, err := os.Open(source)
	if err != nil {
		return fmt.Errorf("animate: open %s: %w", source, err)
	}
	defer in.Close()
	tmp := destination + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("animate: create temporary %s: %w", tmp, err)
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("animate: copy %s: %w", source, copyErr)
	}
	if closeErr != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("animate: close %s: %w", tmp, closeErr)
	}
	if err := os.Rename(tmp, destination); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("animate: replace %s: %w", destination, err)
	}
	return nil
}

// copyAnimateResults copies only clips that were pending when the request was
// built. Existing clips are deliberately left untouched.
func copyAnimateResults(e *Episode, result *queue.Result, clips []map[string]any) error {
	decoded, err := decodeAnimateResultData(result)
	if err != nil {
		return err
	}
	seconds := make(map[string]float64, len(decoded.Seconds)+len(decoded.Clips))
	for id, value := range decoded.Seconds {
		seconds[id] = value
	}
	for _, clip := range decoded.Clips {
		if clip.ID != "" && clip.Seconds != nil {
			seconds[clip.ID] = *clip.Seconds
		}
	}
	candidates := animateArtifactCandidates(result, decoded, e.Path("clips"))
	outDir := e.Path("clips")
	for _, clip := range clips {
		id, ok := clip["id"].(string)
		if !ok || !validAnimateSceneID(id) {
			return fmt.Errorf("animate: invalid clip id %#v", clip["id"])
		}
		destination := e.Path("clips", id+".mp4")
		source := findAnimateArtifact(candidates[id], outDir)
		if source == "" && animateFileExists(destination) {
			source = destination
		}
		if source == "" {
			return fmt.Errorf("animate: result has no MP4 for scene %s", id)
		}
		if err := copyAnimateFile(source, destination); err != nil {
			return err
		}
		if value, ok := seconds[id]; ok {
			log.Printf("animate: %s finished (%.0fs)", id, value)
		}
	}
	return nil
}

func runAnimate(ctx context.Context, e *Episode) error {
	if e == nil {
		return fmt.Errorf("animate: episode is nil")
	}
	scenes, err := loadAnimateScenes(e)
	if err != nil {
		return err
	}
	clips, err := pendingAnimateClips(e, scenes)
	if err != nil {
		return err
	}
	if len(clips) == 0 {
		return nil
	}
	if err := os.MkdirAll(e.Path("clips"), 0o755); err != nil {
		return fmt.Errorf("animate: create clips directory: %w", err)
	}
	caps, err := newAnimateCaps(ctx)
	if err != nil {
		return fmt.Errorf("animate: open capability client: %w", err)
	}
	if caps == nil {
		return fmt.Errorf("animate: open capability client: no client")
	}
	result, err := caps.Call(
		ctx,
		"video.animate",
		map[string]any{"clips": clips},
		nil,
		e.Path("clips"),
		animateCapabilityWait,
	)
	if err != nil {
		return fmt.Errorf("animate: video.animate: %w", err)
	}
	if result == nil {
		return fmt.Errorf("animate: video.animate returned no result")
	}
	if result.Status != queue.ResultOK {
		return fmt.Errorf("animate: video.animate failed: %s: %s", result.Summary, result.Error)
	}
	return copyAnimateResults(e, result, clips)
}

func hasClips(e *Episode) bool {
	if e == nil {
		return false
	}
	scenes, err := loadAnimateScenes(e)
	if err != nil {
		return false
	}
	for _, scene := range scenes {
		if !animateFileExists(e.Path("clips", scene.ID+".mp4")) {
			return false
		}
	}
	return true
}

func cleanClips(e *Episode) {
	if e != nil {
		_ = os.RemoveAll(e.Path("clips"))
	}
}

func init() {
	registerStage("animate", runAnimate, hasClips, cleanClips)
}
