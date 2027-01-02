package elements

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	assembleWidth          = 1280
	assembleHeight         = 720
	assembleFPS            = 24
	assembleTailSeconds    = 0.3
	assembleScaleFilter    = "scale=1280:720:force_original_aspect_ratio=decrease,pad=1280:720:(ow-iw)/2:(oh-ih)/2:colour=black,fps=24"
	assembleSubtitleFilter = "subtitles=captions.srt:force_style='FontName=DejaVu Sans,FontSize=18,Outline=1,Alignment=2'"
)

// Scene is the script.json representation shared by the pipeline stages.
// The two duration fields are runtime values, not script data.
type Scene struct {
	ID               string   `json:"id"`
	Narration        string   `json:"narration"`
	FactIDs          []string `json:"fact_ids,omitempty"`
	NarrationSeconds float64  `json:"-"`
	TargetSeconds    float64  `json:"-"`
}

type scenePlan struct {
	Action string
	Pad    float64
	Target float64
}

// runFFmpeg is replaceable in tests so command construction can be recorded.
var runFFmpeg = execFFmpeg

// runFFprobeDimensions is replaceable in tests for output validation.
var runFFprobeDimensions = execFFprobeDimensions

func execFFmpeg(ctx context.Context, args ...string) error {
	err := runFFmpegOnce(ctx, args...)
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "option 'colour'") && strings.Contains(err.Error(), "filter 'pad'") {
		compatible := append([]string(nil), args...)
		for i, arg := range compatible {
			compatible[i] = strings.ReplaceAll(arg, "colour=black", "color=black")
		}
		err = runFFmpegOnce(ctx, compatible...)
	}
	return err
}

func runFFmpegOnce(ctx context.Context, args ...string) error {
	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	// Every assemble command ends in its output path. Running from that
	// directory makes the relative captions.srt subtitle filter resolve at
	// the episode root for the final video command.
	if len(args) > 0 {
		cmd.Dir = filepath.Dir(args[len(args)-1])
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return commandError("ffmpeg", err, stderr.String())
	}
	return nil
}

func commandError(tool string, err error, stderr string) error {
	detail := strings.TrimSpace(stderr)
	if detail != "" {
		return fmt.Errorf("%s: %w: %s", tool, err, detail)
	}
	return fmt.Errorf("%s: %w", tool, err)
}

func execFFprobeDimensions(ctx context.Context, path string) (int, int, error) {
	cmd := exec.CommandContext(ctx, "ffprobe",
		"-v", "error",
		"-select_streams", "v:0",
		"-show_entries", "stream=width,height",
		"-of", "json",
		path,
	)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		return 0, 0, commandError("ffprobe", err, stderr.String())
	}
	var info struct {
		Streams []struct {
			Width  int `json:"width"`
			Height int `json:"height"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(output, &info); err != nil {
		return 0, 0, fmt.Errorf("ffprobe: decode dimensions: %w", err)
	}
	if len(info.Streams) == 0 {
		return 0, 0, fmt.Errorf("ffprobe: no video stream in %s", path)
	}
	return info.Streams[0].Width, info.Streams[0].Height, nil
}

func sceneDuration(narrationSeconds float64) float64 {
	return narrationSeconds + assembleTailSeconds
}

func planScene(clipSeconds, narrationSeconds float64) scenePlan {
	target := sceneDuration(narrationSeconds)
	switch {
	case clipSeconds > target:
		return scenePlan{Action: "trim", Target: target}
	case clipSeconds < target:
		return scenePlan{Action: "pad", Pad: target - clipSeconds, Target: target}
	default:
		return scenePlan{Action: "none", Target: target}
	}
}

func formatSeconds(seconds float64) string {
	return strconv.FormatFloat(seconds, 'f', -1, 64)
}

func formatSRT(seconds float64) string {
	milliseconds := int64(math.Round(seconds * 1000))
	if milliseconds < 0 {
		milliseconds = 0
	}
	hours := milliseconds / 3600000
	milliseconds %= 3600000
	minutes := milliseconds / 60000
	milliseconds %= 60000
	secs := milliseconds / 1000
	milliseconds %= 1000
	return fmt.Sprintf("%02d:%02d:%02d,%03d", hours, minutes, secs, milliseconds)
}

// buildSRT writes one cue per scene. TargetSeconds is the assembled target
// duration; when it is unset, derive it from the narration duration.
func buildSRT(scenes []Scene) string {
	var out strings.Builder
	start := 0.0
	for i, scene := range scenes {
		target := scene.TargetSeconds
		if target <= 0 {
			target = sceneDuration(scene.NarrationSeconds)
		}
		end := start + target
		fmt.Fprintf(&out, "%d\n%s --> %s\n%s\n\n", i+1, formatSRT(start), formatSRT(end), scene.Narration)
		start = end
	}
	return out.String()
}

func loadAssembleScenes(e *Episode) ([]Scene, error) {
	data, err := os.ReadFile(e.Path("script.json"))
	if err != nil {
		return nil, fmt.Errorf("assemble: read script.json: %w", err)
	}
	var scenes []Scene
	if err := json.Unmarshal(data, &scenes); err != nil {
		return nil, fmt.Errorf("assemble: decode script.json: %w", err)
	}
	if len(scenes) == 0 {
		return nil, fmt.Errorf("assemble: script.json has no scenes")
	}
	seen := make(map[string]bool, len(scenes))
	for _, scene := range scenes {
		if scene.ID == "" || strings.Contains(scene.ID, "..") || strings.Contains(scene.ID, "/") || strings.Contains(scene.ID, "\\") {
			return nil, fmt.Errorf("assemble: invalid scene id %q", scene.ID)
		}
		if seen[scene.ID] {
			return nil, fmt.Errorf("assemble: duplicate scene id %q", scene.ID)
		}
		seen[scene.ID] = true
		if scene.Narration == "" {
			return nil, fmt.Errorf("assemble: scene %s has empty narration", scene.ID)
		}
	}
	return scenes, nil
}

func probeAssembleSeconds(ctx context.Context, path string) (float64, error) {
	text, err := runFFprobe(ctx, path)
	if err != nil {
		return 0, fmt.Errorf("assemble: probe %s: %w", path, err)
	}
	seconds, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
	if err != nil || seconds < 0 {
		return 0, fmt.Errorf("assemble: invalid duration %q for %s", strings.TrimSpace(text), path)
	}
	return seconds, nil
}

func clipPath(e *Episode, scene *Scene) string {
	return e.Path("clips", scene.ID+".mp4")
}

func audioPath(e *Episode, scene *Scene) string {
	return e.Path("audio", scene.ID+".wav")
}

func buildClipPath(e *Episode, scene *Scene) string {
	return e.Path("build", "clip-"+scene.ID+".mp4")
}

func lastFramePath(e *Episode, scene *Scene) string {
	return e.Path("build", "last-"+scene.ID+".png")
}

func padSegmentPath(e *Episode, scene *Scene) string {
	return e.Path("build", "pad-"+scene.ID+".mp4")
}

func joinedScenePath(e *Episode, scene *Scene) string {
	return e.Path("build", "joined-"+scene.ID+".mp4")
}

func sceneOutputPath(e *Episode, scene *Scene) string {
	return e.Path("build", "scene-"+scene.ID+".mp4")
}

func normalizedClipArgs(e *Episode, scene *Scene, target float64, trim bool) []string {
	args := []string{"-y", "-i", clipPath(e, scene)}
	if trim {
		args = append(args, "-t", formatSeconds(target))
	}
	return append(args,
		"-vf", assembleScaleFilter,
		"-an",
		"-c:v", "libx264",
		"-pix_fmt", "yuv420p",
		buildClipPath(e, scene),
	)
}

func lastFrameArgs(e *Episode, scene *Scene) []string {
	return []string{
		"-y", "-sseof", "-0.1",
		"-i", clipPath(e, scene),
		"-frames:v", "1",
		lastFramePath(e, scene),
	}
}

func padSegmentArgs(e *Episode, scene *Scene, pad float64) []string {
	frames := int(math.Ceil(pad * assembleFPS))
	if frames < 1 {
		frames = 1
	}
	filter := fmt.Sprintf(
		"zoompan=z='min(zoom+0.0006,1.12)':d=%d:s=1280x720:fps=24,tpad=stop_mode=clone:stop_duration=%s",
		frames, formatSeconds(pad),
	)
	return []string{
		"-y", "-loop", "1",
		"-i", lastFramePath(e, scene),
		"-t", formatSeconds(pad),
		"-vf", filter,
		"-an",
		"-c:v", "libx264",
		"-pix_fmt", "yuv420p",
		padSegmentPath(e, scene),
	}
}

func muxSceneArgs(e *Episode, scene *Scene, target float64) []string {
	return []string{
		"-y",
		"-i", joinedScenePath(e, scene),
		"-i", audioPath(e, scene),
		"-map", "0:v:0", "-map", "1:a:0",
		"-c:v", "copy",
		"-c:a", "aac",
		"-ar", "48000",
		"-ac", "2",
		"-af", "apad",
		"-shortest",
		"-t", formatSeconds(target),
		sceneOutputPath(e, scene),
	}
}

func writeConcatList(path string, inputs ...string) error {
	var out strings.Builder
	for _, input := range inputs {
		escaped := strings.ReplaceAll(input, "'", "'\\''")
		fmt.Fprintf(&out, "file '%s'\n", escaped)
	}
	if err := os.WriteFile(path, []byte(out.String()), 0o644); err != nil {
		return fmt.Errorf("write concat list %s: %w", path, err)
	}
	return nil
}

func sceneConcatArgs(e *Episode, scene *Scene) []string {
	return []string{
		"-y", "-f", "concat", "-safe", "0",
		"-i", e.Path("build", "concat-"+scene.ID+".txt"),
		"-an",
		"-c:v", "libx264",
		"-pix_fmt", "yuv420p",
		joinedScenePath(e, scene),
	}
}

func finalConcatPath(e *Episode) string {
	return e.Path("build", "final-concat.txt")
}

func finalAssembleArgs(e *Episode) []string {
	return []string{
		"-y", "-f", "concat", "-safe", "0",
		"-i", finalConcatPath(e),
		"-vf", assembleSubtitleFilter,
		"-af", "loudnorm=I=-16:TP=-1.5:LRA=11",
		"-r", "24",
		"-c:v", "libx264",
		"-pix_fmt", "yuv420p",
		"-c:a", "aac",
		"-s", "1280x720",
		"-movflags", "+faststart",
		e.Path(e.Slug + ".mp4"),
	}
}

func posterSeek(duration float64) string {
	if duration < 1 {
		return "0"
	}
	return "1"
}

func posterArgs(e *Episode, seek string) []string {
	return []string{
		"-y", "-ss", seek,
		"-i", e.Path(e.Slug + ".mp4"),
		"-frames:v", "1",
		"-q:v", "3",
		e.Path("poster.jpg"),
	}
}

func verifyOutputDimensions(width, height int) error {
	if width != assembleWidth || height != assembleHeight {
		return fmt.Errorf("assemble: output is %dx%d, want 1280x720", width, height)
	}
	return nil
}

func assembleOneScene(ctx context.Context, e *Episode, scene *Scene) error {
	clipSeconds, err := probeAssembleSeconds(ctx, clipPath(e, scene))
	if err != nil {
		return err
	}
	narrationSeconds, err := probeAssembleSeconds(ctx, audioPath(e, scene))
	if err != nil {
		return err
	}
	if clipSeconds == 0 || narrationSeconds == 0 {
		return fmt.Errorf("assemble: scene %s has a zero-length clip or narration", scene.ID)
	}
	target := sceneDuration(narrationSeconds)
	scene.NarrationSeconds = narrationSeconds
	scene.TargetSeconds = target
	plan := planScene(clipSeconds, narrationSeconds)

	if err := runFFmpeg(ctx, normalizedClipArgs(e, scene, target, plan.Action == "trim")...); err != nil {
		return fmt.Errorf("assemble: scene %s normalize: %w", scene.ID, err)
	}
	inputs := []string{buildClipPath(e, scene)}
	if plan.Action == "pad" {
		if err := runFFmpeg(ctx, lastFrameArgs(e, scene)...); err != nil {
			return fmt.Errorf("assemble: scene %s last frame: %w", scene.ID, err)
		}
		if err := runFFmpeg(ctx, padSegmentArgs(e, scene, plan.Pad)...); err != nil {
			return fmt.Errorf("assemble: scene %s pad: %w", scene.ID, err)
		}
		inputs = append(inputs, padSegmentPath(e, scene))
	}
	listPath := e.Path("build", "concat-"+scene.ID+".txt")
	if err := writeConcatList(listPath, inputs...); err != nil {
		return fmt.Errorf("assemble: scene %s: %w", scene.ID, err)
	}
	if err := runFFmpeg(ctx, sceneConcatArgs(e, scene)...); err != nil {
		return fmt.Errorf("assemble: scene %s concat: %w", scene.ID, err)
	}
	if err := runFFmpeg(ctx, muxSceneArgs(e, scene, target)...); err != nil {
		return fmt.Errorf("assemble: scene %s mux: %w", scene.ID, err)
	}
	return nil
}

func writeAssembleFile(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("replace %s: %w", path, err)
	}
	return nil
}

func runAssemble(ctx context.Context, e *Episode) error {
	if e == nil {
		return fmt.Errorf("assemble: nil episode")
	}
	scenes, err := loadAssembleScenes(e)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(e.Path("build"), 0o755); err != nil {
		return fmt.Errorf("assemble: create build directory: %w", err)
	}
	for i := range scenes {
		if err := assembleOneScene(ctx, e, &scenes[i]); err != nil {
			return err
		}
	}

	captions := []byte(buildSRT(scenes))
	if err := writeAssembleFile(e.Path("captions.srt"), captions); err != nil {
		return fmt.Errorf("assemble: write captions: %w", err)
	}
	inputs := make([]string, 0, len(scenes))
	for i := range scenes {
		inputs = append(inputs, sceneOutputPath(e, &scenes[i]))
	}
	if err := writeConcatList(finalConcatPath(e), inputs...); err != nil {
		return fmt.Errorf("assemble: write final concat list: %w", err)
	}
	if err := runFFmpeg(ctx, finalAssembleArgs(e)...); err != nil {
		return fmt.Errorf("assemble: final video: %w", err)
	}

	videoPath := e.Path(e.Slug + ".mp4")
	width, height, err := runFFprobeDimensions(ctx, videoPath)
	if err != nil {
		return fmt.Errorf("assemble: verify output dimensions: %w", err)
	}
	if err := verifyOutputDimensions(width, height); err != nil {
		return err
	}
	durationText, err := runFFprobe(ctx, videoPath)
	if err != nil {
		return fmt.Errorf("assemble: read output duration: %w", err)
	}
	duration, err := strconv.ParseFloat(strings.TrimSpace(durationText), 64)
	if err != nil {
		return fmt.Errorf("assemble: invalid output duration %q: %w", strings.TrimSpace(durationText), err)
	}
	if err := runFFmpeg(ctx, posterArgs(e, posterSeek(duration))...); err != nil {
		return fmt.Errorf("assemble: poster: %w", err)
	}
	return nil
}

func hasVideo(e *Episode) bool {
	if e == nil {
		return false
	}
	for _, name := range []string{e.Slug + ".mp4", "captions.srt", "poster.jpg"} {
		info, err := os.Stat(e.Path(name))
		if err != nil || !info.Mode().IsRegular() {
			return false
		}
	}
	return true
}

func cleanVideo(e *Episode) {
	if e == nil {
		return
	}
	for _, name := range []string{e.Slug + ".mp4", "captions.srt", "poster.jpg"} {
		_ = os.Remove(e.Path(name))
	}
	_ = os.RemoveAll(e.Path("build"))
}

func init() {
	registerStage("assemble", runAssemble, hasVideo, cleanVideo)
}
