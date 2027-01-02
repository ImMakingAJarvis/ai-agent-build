package elements

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

const claudiaInstruction = "Warm, friendly adult woman's voice in standard American English. A gentle storyteller for curious children and adults: clear articulation, unhurried pace, a smile in the voice, quietly amazed by science."
const claudiaText = "Hello, I'm Claudia. Everything around you is made of elements, and every element has a story. Shall we find out where this one begins?"

const (
	voiceMinSeconds = 50.0
	voiceMaxSeconds = 75.0
	voiceMaxWER     = 0.10
	voiceRetries    = 2
)

// Flag is one unresolved voice-quality problem. The dashboard reads this
// file directly; flags are appended rather than replacing earlier findings.
type Flag struct {
	Scene   string `json:"scene"`
	Stage   string `json:"stage"`
	Message string `json:"message"`
}

// voiceScene is the part of script.json needed by the voice stage. It is
// deliberately local to this stage so stacked script stages can own Scene.
type voiceScene struct {
	ID        string `json:"id"`
	Narration string `json:"narration"`
}

type voiceLine struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// voiceCapabilityCaller is the subset of Caps used by this stage. The
// production value is *Caps; tests can provide a broker-free implementation.
type voiceCapabilityCaller interface {
	Call(ctx context.Context, capability string, input map[string]any, refs []string, outDir string, wait time.Duration) (*queue.Result, error)
}

var newVoiceCaps = func(ctx context.Context) (voiceCapabilityCaller, error) {
	return NewCaps(ctx)
}

var voiceDigitRun = regexp.MustCompile(`[0-9]+`)

var voiceNumberWords = map[string]struct{}{
	"zero": {}, "one": {}, "two": {}, "three": {}, "four": {}, "five": {},
	"six": {}, "seven": {}, "eight": {}, "nine": {}, "ten": {}, "eleven": {},
	"twelve": {}, "thirteen": {}, "fourteen": {}, "fifteen": {}, "sixteen": {},
	"seventeen": {}, "eighteen": {}, "nineteen": {}, "twenty": {}, "thirty": {},
	"forty": {}, "fifty": {}, "sixty": {}, "seventy": {}, "eighty": {}, "ninety": {},
	"hundred": {}, "thousand": {}, "million": {}, "billion": {},
}

func isVoiceNumberWord(word string) bool {
	_, ok := voiceNumberWords[word]
	return ok
}

// normalise prepares speech for comparison. Digit runs become num. A run of
// spoken number words also becomes one num, so "1766" and "seventeen sixty
// six" compare equal instead of producing a spurious WER.
func normalise(text string) string {
	text = strings.ToLower(text)
	text = strings.Map(func(r rune) rune {
		if unicode.IsPunct(r) {
			return ' '
		}
		return r
	}, text)
	words := strings.Fields(text)
	out := make([]string, 0, len(words))
	for i := 0; i < len(words); {
		word := words[i]
		if voiceDigitRun.MatchString(word) {
			// Replace each run separately, including runs attached to letters.
			replaced := voiceDigitRun.ReplaceAllString(word, " num ")
			for _, part := range strings.Fields(replaced) {
				out = append(out, part)
			}
			i++
			continue
		}
		if isVoiceNumberWord(word) {
			j := i + 1
			for j < len(words) {
				if isVoiceNumberWord(words[j]) {
					j++
					continue
				}
				// "and" is a connector inside a spoken number, as in
				// "one hundred and five".
				if words[j] == "and" && j+1 < len(words) && isVoiceNumberWord(words[j+1]) {
					j += 2
					continue
				}
				break
			}
			out = append(out, "num")
			i = j
			continue
		}
		out = append(out, word)
		i++
	}
	return strings.Join(out, " ")
}

// voiceLevenshtein returns the word-edit distance between two token lists.
func voiceLevenshtein(reference, hypothesis []string) int {
	previous := make([]int, len(hypothesis)+1)
	for j := range previous {
		previous[j] = j
	}
	for i, refWord := range reference {
		current := make([]int, len(hypothesis)+1)
		current[0] = i + 1
		for j, hypWord := range hypothesis {
			cost := 0
			if refWord != hypWord {
				cost = 1
			}
			deletion := previous[j+1] + 1
			insertion := current[j] + 1
			substitution := previous[j] + cost
			current[j+1] = min(deletion, insertion, substitution)
		}
		previous = current
	}
	return previous[len(hypothesis)]
}

// wordErrorRate compares normalized words. The longer list is the denominator:
// this is the symmetric insertion/deletion normalization implied by the
// stage's specified "a b c d" -> "a b c d e" = 0.2 example.
func wordErrorRate(reference, hypothesis string) float64 {
	refWords := strings.Fields(normalise(reference))
	hypWords := strings.Fields(normalise(hypothesis))
	if len(refWords) == 0 && len(hypWords) == 0 {
		return 0
	}
	denominator := len(refWords)
	if len(hypWords) > denominator {
		denominator = len(hypWords)
	}
	if denominator == 0 {
		return 1
	}
	return float64(voiceLevenshtein(refWords, hypWords)) / float64(denominator)
}

// voiceNumber converts JSON and Go numeric values to a duration.
func voiceNumber(value any) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, true
	case float32:
		return float64(v), true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case json.Number:
		n, err := v.Float64()
		return n, err == nil
	case string:
		n, err := strconv.ParseFloat(v, 64)
		return n, err == nil
	default:
		return 0, false
	}
}

// voiceDurationEntries decodes the several shapes used by speech workers:
// {id: seconds}, [{id, seconds}], and a bare list of seconds.
func voiceDurationEntries(data any) (map[string]float64, error) {
	if data == nil {
		return nil, fmt.Errorf("voice: no duration data")
	}
	if object, ok := data.(map[string]any); ok {
		if seconds, exists := object["seconds"]; exists {
			data = seconds
		}
	}
	encoded, err := json.Marshal(data)
	if err != nil {
		return nil, fmt.Errorf("voice: encode duration data: %w", err)
	}
	var byID map[string]float64
	if err := json.Unmarshal(encoded, &byID); err == nil && byID != nil {
		return byID, nil
	}
	var list []struct {
		ID      string  `json:"id"`
		Seconds float64 `json:"seconds"`
	}
	if err := json.Unmarshal(encoded, &list); err == nil && list != nil {
		byID = make(map[string]float64, len(list))
		for i, item := range list {
			id := item.ID
			if id == "" {
				id = strconv.Itoa(i)
			}
			byID[id] = item.Seconds
		}
		return byID, nil
	}
	var values []float64
	if err := json.Unmarshal(encoded, &values); err == nil && values != nil {
		byID = make(map[string]float64, len(values))
		for i, value := range values {
			byID[strconv.Itoa(i)] = value
		}
		return byID, nil
	}
	if number, ok := voiceNumber(data); ok {
		return map[string]float64{"0": number}, nil
	}
	return nil, fmt.Errorf("voice: invalid duration data %T", data)
}

// totalSeconds sums durations and enforces the inclusive 50–75 second window.
// It accepts a duration map/list or a Result/Data value so callers can use the
// same gate for initial narration and regenerated lines.
func totalSeconds(data any) (float64, error) {
	switch value := data.(type) {
	case queue.Result:
		data = value.Data
	case *queue.Result:
		if value == nil {
			return 0, fmt.Errorf("voice: nil result")
		}
		data = value.Data
	case []queue.Result:
		var total float64
		for i := range value {
			entries, err := voiceDurationEntries(value[i].Data)
			if err != nil {
				return 0, err
			}
			for _, seconds := range entries {
				total += seconds
			}
		}
		data = total
	}
	entries, err := voiceDurationEntries(data)
	if err != nil {
		return 0, err
	}
	var total float64
	for _, seconds := range entries {
		total += seconds
	}
	if total < voiceMinSeconds || total > voiceMaxSeconds {
		return total, fmt.Errorf("voice: narration is %.1f s in total, need 50-75 s", total)
	}
	return total, nil
}

func voiceResultDurations(result *queue.Result) (map[string]float64, error) {
	if result == nil || result.Data == nil {
		return nil, fmt.Errorf("voice: speech result has no duration data")
	}
	return voiceDurationEntries(result.Data)
}

func voiceFileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func copyVoiceFile(source, destination string) error {
	in, err := os.Open(source)
	if err != nil {
		return fmt.Errorf("voice: open %s: %w", source, err)
	}
	defer in.Close()
	out, err := os.Create(destination)
	if err != nil {
		return fmt.Errorf("voice: create %s: %w", destination, err)
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return fmt.Errorf("voice: copy %s: %w", source, copyErr)
	}
	if closeErr != nil {
		return fmt.Errorf("voice: close %s: %w", destination, closeErr)
	}
	return nil
}

func voiceCall(ctx context.Context, caps voiceCapabilityCaller, capability string, input map[string]any, refs []string, outDir string, wait time.Duration) (*queue.Result, error) {
	result, err := caps.Call(ctx, capability, input, refs, outDir, wait)
	if err != nil {
		return nil, fmt.Errorf("voice: %s: %w", capability, err)
	}
	if result == nil {
		return nil, fmt.Errorf("voice: %s returned no result", capability)
	}
	if result.Status != queue.ResultOK {
		return nil, fmt.Errorf("voice: %s failed: %s: %s", capability, result.Summary, result.Error)
	}
	return result, nil
}

func ensureClaudia(ctx context.Context, caps voiceCapabilityCaller) (string, error) {
	dir := filepath.Join(ElementsDir(), "voices", "claudia")
	selected := filepath.Join(dir, "claudia.wav")
	if voiceFileExists(selected) {
		return selected, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("voice: create Claudia directory: %w", err)
	}
	input := map[string]any{
		"mode":        "design",
		"text":        claudiaText,
		"instruction": claudiaInstruction,
		"count":       3,
	}
	if _, err := voiceCall(ctx, caps, "audio.speak", input, nil, dir, 20*time.Minute); err != nil {
		return "", err
	}
	if voiceFileExists(selected) {
		return selected, nil
	}
	candidate := filepath.Join(dir, "voice-1.wav")
	if !voiceFileExists(candidate) {
		return "", fmt.Errorf("voice: audio.speak design did not create %s", candidate)
	}
	if err := copyVoiceFile(candidate, selected); err != nil {
		return "", err
	}
	return selected, nil
}

func loadVoiceScript(e *Episode) ([]voiceScene, error) {
	if e == nil {
		return nil, fmt.Errorf("voice: episode is nil")
	}
	data, err := os.ReadFile(e.Path("script.json"))
	if err != nil {
		return nil, fmt.Errorf("voice: read script.json: %w", err)
	}
	var scenes []voiceScene
	if err := json.Unmarshal(data, &scenes); err != nil {
		return nil, fmt.Errorf("voice: decode script.json: %w", err)
	}
	if len(scenes) == 0 {
		return nil, fmt.Errorf("voice: script.json has no scenes")
	}
	for _, scene := range scenes {
		if scene.ID == "" || strings.ContainsAny(scene.ID, `/\\`) || strings.Contains(scene.ID, "..") {
			return nil, fmt.Errorf("voice: invalid scene id %q", scene.ID)
		}
	}
	return scenes, nil
}

func speakVoiceLines(ctx context.Context, caps voiceCapabilityCaller, e *Episode, claudia string, lines []voiceLine) (*queue.Result, error) {
	input := map[string]any{
		"mode":      "speak",
		"voice_wav": claudia,
		"lines":     lines,
	}
	return voiceCall(ctx, caps, "audio.speak", input, nil, e.Path("audio"), 30*time.Minute)
}

// voiceIndexText reads the text contract written by audio.transcribe. The
// worker's Result.Data names index.json; the index names each clip's text.
func voiceIndexText(path, wav string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("voice: read transcription index: %w", err)
	}
	var index struct {
		Clips []struct {
			File       string `json:"file"`
			TextFile   string `json:"text_file"`
			ResultFile string `json:"result_file"`
			Text       string `json:"text"`
		} `json:"clips"`
	}
	if err := json.Unmarshal(data, &index); err != nil {
		return "", fmt.Errorf("voice: decode transcription index: %w", err)
	}
	for _, clip := range index.Clips {
		if clip.File != wav && filepath.Clean(clip.File) != filepath.Clean(wav) {
			continue
		}
		if clip.Text != "" {
			return clip.Text, nil
		}
		if clip.TextFile != "" {
			text, err := os.ReadFile(clip.TextFile)
			if err == nil {
				return string(text), nil
			}
		}
		if clip.ResultFile != "" {
			resultData, err := os.ReadFile(clip.ResultFile)
			if err == nil {
				var result struct {
					Text string `json:"text"`
				}
				if json.Unmarshal(resultData, &result) == nil && result.Text != "" {
					return result.Text, nil
				}
			}
		}
	}
	return "", fmt.Errorf("voice: transcription index has no text for %s", wav)
}

// voiceTranscript prefers structured Data, then the worker's index and
// artifacts. This supports both small fake results and the real CPU worker.
func voiceTranscript(result *queue.Result, wav string) (string, error) {
	if result.Data != nil {
		for _, key := range []string{"text", "transcript", "hypothesis"} {
			if text, ok := result.Data[key].(string); ok && text != "" {
				return text, nil
			}
		}
		if index, ok := result.Data["index_file"].(string); ok && index != "" {
			if text, err := voiceIndexText(index, wav); err == nil {
				return text, nil
			}
		}
	}
	stem := strings.TrimSuffix(filepath.Base(wav), filepath.Ext(wav))
	for _, artifact := range result.Artifacts {
		ext := strings.ToLower(filepath.Ext(artifact))
		if ext == ".txt" && filepath.Base(artifact) == stem+".txt" {
			text, err := os.ReadFile(artifact)
			if err == nil {
				return string(text), nil
			}
		}
		if ext == ".json" {
			if filepath.Base(artifact) == "index.json" {
				if text, err := voiceIndexText(artifact, wav); err == nil {
					return text, nil
				}
				continue
			}
			data, err := os.ReadFile(artifact)
			if err != nil {
				continue
			}
			var payload struct {
				Text string `json:"text"`
			}
			if json.Unmarshal(data, &payload) == nil && payload.Text != "" {
				return payload.Text, nil
			}
		}
	}
	return "", fmt.Errorf("voice: transcription returned no text for %s", wav)
}

func addFlag(e *Episode, scene, stage, message string) error {
	if e == nil {
		return fmt.Errorf("voice: episode is nil")
	}
	flags, err := loadFlags(e)
	if err != nil {
		return err
	}
	for _, flag := range flags {
		if flag.Scene == scene && flag.Stage == stage && flag.Message == message {
			return nil
		}
	}
	flags = append(flags, Flag{Scene: scene, Stage: stage, Message: message})
	data, err := json.MarshalIndent(flags, "", "  ")
	if err != nil {
		return fmt.Errorf("voice: encode flags.json: %w", err)
	}
	tmp := e.Path("flags.json.tmp")
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("voice: write flags.json: %w", err)
	}
	if err := os.Rename(tmp, e.Path("flags.json")); err != nil {
		return fmt.Errorf("voice: replace flags.json: %w", err)
	}
	return nil
}

func loadFlags(e *Episode) ([]Flag, error) {
	if e == nil {
		return nil, fmt.Errorf("voice: episode is nil")
	}
	data, err := os.ReadFile(e.Path("flags.json"))
	if os.IsNotExist(err) {
		return []Flag{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("voice: read flags.json: %w", err)
	}
	var flags []Flag
	if err := json.Unmarshal(data, &flags); err != nil {
		return nil, fmt.Errorf("voice: decode flags.json: %w", err)
	}
	return flags, nil
}

func checkVoiceScene(ctx context.Context, caps voiceCapabilityCaller, e *Episode, claudia string, scene voiceScene, durations map[string]float64) error {
	wav := e.Path("audio", scene.ID+".wav")
	absolute, err := filepath.Abs(wav)
	if err != nil {
		return fmt.Errorf("voice: absolute audio path: %w", err)
	}
	retries := 0
	for {
		if !voiceFileExists(wav) {
			return fmt.Errorf("voice: audio/%s.wav is missing", scene.ID)
		}
		input := map[string]any{"clips": []string{absolute}}
		result, err := voiceCall(ctx, caps, "audio.transcribe", input, []string{absolute}, e.Path("audio", "check"), 10*time.Minute)
		if err != nil {
			return err
		}
		text, err := voiceTranscript(result, absolute)
		if err != nil {
			return err
		}
		wer := wordErrorRate(scene.Narration, text)
		if wer <= voiceMaxWER {
			return nil
		}
		if retries == voiceRetries {
			message := fmt.Sprintf("word error rate %.3f after %d retries", wer, retries)
			if err := addFlag(e, scene.ID, "voice", message); err != nil {
				return err
			}
			return nil
		}
		retries++
		line := []voiceLine{{ID: scene.ID, Text: scene.Narration}}
		speech, err := speakVoiceLines(ctx, caps, e, claudia, line)
		if err != nil {
			return err
		}
		newDurations, err := voiceResultDurations(speech)
		if err != nil {
			return err
		}
		for id, seconds := range newDurations {
			durations[id] = seconds
		}
	}
}

func runVoice(ctx context.Context, e *Episode) error {
	if e == nil {
		return fmt.Errorf("voice: episode is nil")
	}
	caps, err := newVoiceCaps(ctx)
	if err != nil {
		return fmt.Errorf("voice: open capability client: %w", err)
	}
	claudia, err := ensureClaudia(ctx, caps)
	if err != nil {
		return err
	}
	scenes, err := loadVoiceScript(e)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(e.Path("audio"), 0o755); err != nil {
		return fmt.Errorf("voice: create audio directory: %w", err)
	}

	durations := make(map[string]float64)
	lines := make([]voiceLine, 0, len(scenes))
	for _, scene := range scenes {
		if !voiceFileExists(e.Path("audio", scene.ID+".wav")) {
			lines = append(lines, voiceLine{ID: scene.ID, Text: scene.Narration})
		}
	}
	if len(lines) > 0 {
		result, err := speakVoiceLines(ctx, caps, e, claudia, lines)
		if err != nil {
			return err
		}
		newDurations, err := voiceResultDurations(result)
		if err != nil {
			return err
		}
		for id, seconds := range newDurations {
			durations[id] = seconds
		}
	}

	if err := submitImages(ctx, e); err != nil {
		return fmt.Errorf("voice: images: %w", err)
	}
	log.Printf("voice: submitted the scene images in the same window")

	for _, scene := range scenes {
		if err := checkVoiceScene(ctx, caps, e, claudia, scene, durations); err != nil {
			return err
		}
	}

	allDurations := make(map[string]float64, len(scenes))
	for _, scene := range scenes {
		seconds, ok := durations[scene.ID]
		if !ok {
			durationText, err := runFFprobe(ctx, e.Path("audio", scene.ID+".wav"))
			if err != nil {
				return fmt.Errorf("voice: duration for scene %s: %w", scene.ID, err)
			}
			seconds, err = strconv.ParseFloat(strings.TrimSpace(durationText), 64)
			if err != nil {
				return fmt.Errorf("voice: invalid duration for scene %s: %w", scene.ID, err)
			}
		}
		allDurations[scene.ID] = seconds
	}
	_, err = totalSeconds(allDurations)
	return err
}

func hasVoice(e *Episode) bool {
	if e == nil {
		return false
	}
	scenes, err := loadVoiceScript(e)
	if err != nil {
		return false
	}
	for _, scene := range scenes {
		if !voiceFileExists(e.Path("audio", scene.ID+".wav")) {
			return false
		}
	}
	return true
}

func cleanVoice(e *Episode) {
	if e != nil {
		_ = os.RemoveAll(e.Path("audio"))
	}
}

func init() {
	registerStage("voice", runVoice, hasVoice, cleanVoice)
}
