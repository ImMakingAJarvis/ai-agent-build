package elements

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

const (
	// A generation can wait for a GPU swap window, so its deadline is a day.
	// The description check is a short CPU/GPU call and has its own deadline.
	imageGenerateWait      = 24 * time.Hour
	imageDescribeWait      = 5 * time.Minute
	defaultImageArtRefsDir = "/var/lib/jarvis/art/refs"
	imageCheckSystemPrompt = `You check a children's storybook illustration against a fixed style. Answer JSON only: {"skin_lavender":bool,"faces_simple":bool,"text_present":bool,"missing_objects":[string],"notes":string}. skin_lavender is true when every figure's skin is lavender (vacuously true with no figures). faces_simple is true when every face is only two black dot eyes and a small smile. text_present is true when any text, letter or number appears. missing_objects lists any of the listed objects that are not visible.`
)

// imageCapabilityCaller is the subset of Caps used by the images stage. The
// production value is *Caps; tests can provide a broker-free implementation.
type imageCapabilityCaller interface {
	Call(ctx context.Context, capability string, input map[string]any, refs []string, outDir string, wait time.Duration) (*queue.Result, error)
}

var newImagesCaps = func(ctx context.Context) (imageCapabilityCaller, error) {
	return NewCaps(ctx)
}

// imageBrain is the JSON-only style checker. It is separate from the
// storyboard brain so tests can supply a deterministic sequence of reports.
type imageBrain interface {
	AskJSON(ctx context.Context, system, user string, out any) error
}

var newImagesBrain = func() imageBrain { return NewBrain() }

// imageScene is a storyboard scene with its one-based position in the sorted
// scene id list. The position is used for deterministic generation seeds.
type imageScene struct {
	ID    string
	Scene StoryboardScene
	Index int
}

// imageSheet records the two names needed by later scene requests. PortraitRef
// is used only while making the sheet; SheetRef is the only reference scenes
// may receive.
type imageSheet struct {
	Person      string
	Key         string
	PortraitRef string
	SheetRef    string
}

type imageRequest struct {
	scene imageScene
	input map[string]any
	refs  []string
}

func imageFileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func imageArtRefsDir() string {
	if dir := os.Getenv("ART_REFS_DIR"); dir != "" {
		return dir
	}
	return defaultImageArtRefsDir
}

// imageScenes returns scenes in id order and rejects ids that could escape the
// episode's images directory through Episode.Path.
func imageScenes(scenes map[string]StoryboardScene) ([]imageScene, error) {
	ids := make([]string, 0, len(scenes))
	for id := range scenes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]imageScene, 0, len(ids))
	for i, id := range ids {
		if id == "" || strings.ContainsAny(id, `/\\`) || strings.Contains(id, "..") {
			return nil, fmt.Errorf("images: invalid scene id %q", id)
		}
		out = append(out, imageScene{ID: id, Scene: scenes[id], Index: i + 1})
	}
	return out, nil
}

// loadImageInputs reads all three inputs used by the stage. flags.json is
// loaded even when empty so a malformed existing file is reported before any
// new generation is submitted.
func loadImageInputs(e *Episode) (map[string]StoryboardScene, []Credit, []Flag, error) {
	if e == nil {
		return nil, nil, nil, fmt.Errorf("images: episode is nil")
	}
	data, err := os.ReadFile(e.Path("storyboard.json"))
	if err != nil {
		return nil, nil, nil, fmt.Errorf("images: read storyboard.json: %w", err)
	}
	var scenes map[string]StoryboardScene
	if err := json.Unmarshal(data, &scenes); err != nil {
		return nil, nil, nil, fmt.Errorf("images: decode storyboard.json: %w", err)
	}
	if len(scenes) == 0 {
		return nil, nil, nil, fmt.Errorf("images: storyboard.json has no scenes")
	}

	data, err = os.ReadFile(e.Path("credits.json"))
	if err != nil {
		return nil, nil, nil, fmt.Errorf("images: read credits.json: %w", err)
	}
	var credits []Credit
	if err := json.Unmarshal(data, &credits); err != nil {
		return nil, nil, nil, fmt.Errorf("images: decode credits.json: %w", err)
	}
	flags, err := loadFlags(e)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("images: load flags.json: %w", err)
	}
	return scenes, credits, flags, nil
}

// imageSafeKey keeps ordinary credit keys intact while preventing a malformed
// key from becoming a path in the shared art refs directory.
func imageSafeKey(key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return "reference"
	}
	if strings.ContainsAny(key, `/\\`) || strings.Contains(key, "..") {
		key = referenceSlug(key)
	}
	if key == "" {
		return "reference"
	}
	return key
}

// imageCreditSource resolves the references stage's refs/<file> path. A bare
// filename is also accepted for small hand-written credits fixtures.
func imageCreditSource(e *Episode, credit Credit) (string, bool) {
	name := filepath.FromSlash(credit.File)
	if name == "" || filepath.IsAbs(name) || strings.ContainsRune(name, '\\') || strings.Contains(name, "..") {
		return "", false
	}
	clean := filepath.Clean(name)
	var path string
	if clean == "refs" || strings.HasPrefix(clean, "refs"+string(os.PathSeparator)) {
		path = filepath.Join(e.Dir, clean)
	} else {
		path = filepath.Join(e.Dir, "refs", clean)
	}
	if !imageFileExists(path) {
		return "", false
	}
	return path, true
}

// imageCreditForPerson matches both the references stage's slugged key and a
// literal person name. Licences and files must be acceptable; otherwise the
// person is deliberately left without a sheet.
func imageCreditForPerson(e *Episode, credits []Credit, person string) (Credit, bool) {
	person = strings.TrimSpace(person)
	if person == "" {
		return Credit{}, false
	}
	wanted := referenceSlug(person)
	for i := range credits {
		credit := credits[i]
		if credit.Key == "" || credit.Key != person && referenceSlug(credit.Key) != wanted {
			continue
		}
		if !acceptableReferenceLicence(credit.Licence) {
			continue
		}
		if _, ok := imageCreditSource(e, credit); !ok {
			continue
		}
		return credit, true
	}
	return Credit{}, false
}

func imagePeople(scenes map[string]StoryboardScene) []string {
	seen := make(map[string]struct{})
	var people []string
	for _, id := range sortedImageSceneIDs(scenes) {
		for _, name := range scenes[id].People {
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			if _, ok := seen[name]; ok {
				continue
			}
			seen[name] = struct{}{}
			people = append(people, name)
		}
	}
	sort.Strings(people)
	return people
}

func sortedImageSceneIDs(scenes map[string]StoryboardScene) []string {
	ids := make([]string, 0, len(scenes))
	for id := range scenes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// copyImageFile copies through a temporary file so an interrupted generation
// never leaves a partial episode or art reference image.
func copyImageFile(source, destination string) error {
	if filepath.Clean(source) == filepath.Clean(destination) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		return fmt.Errorf("images: create %s: %w", filepath.Dir(destination), err)
	}
	in, err := os.Open(source)
	if err != nil {
		return fmt.Errorf("images: open %s: %w", source, err)
	}
	defer in.Close()
	tmp := destination + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("images: create temporary %s: %w", tmp, err)
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("images: copy %s: %w", source, copyErr)
	}
	if closeErr != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("images: close %s: %w", tmp, closeErr)
	}
	if err := os.Rename(tmp, destination); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("images: replace %s: %w", destination, err)
	}
	return nil
}

// imageResultPNG finds the PNG artifact written by image.generate. Relative
// artifact names are resolved below the request's output directory.
func imageResultPNG(result *queue.Result, outDir string) (string, error) {
	if result == nil {
		return "", fmt.Errorf("images: generation returned no result")
	}
	candidates := make([]string, 0, len(result.Artifacts)+8)
	candidates = append(candidates, result.Artifacts...)
	for _, key := range []string{"image", "file", "path", "art_path", "output"} {
		if value, ok := result.Data[key].(string); ok && value != "" {
			candidates = append(candidates, value)
		}
	}
	for _, candidate := range candidates {
		if !strings.EqualFold(filepath.Ext(candidate), ".png") {
			continue
		}
		path := candidate
		if !filepath.IsAbs(path) {
			path = filepath.Join(outDir, path)
		}
		if imageFileExists(path) {
			return path, nil
		}
	}
	return "", fmt.Errorf("images: generation returned no PNG artifact")
}

func copyImageResult(result *queue.Result, outDir, destination string) error {
	path, err := imageResultPNG(result, outDir)
	if err != nil {
		return err
	}
	return copyImageFile(path, destination)
}

func imageCall(ctx context.Context, caps imageCapabilityCaller, capability string, input map[string]any, refs []string, outDir string, wait time.Duration) (*queue.Result, error) {
	result, err := caps.Call(ctx, capability, input, refs, outDir, wait)
	if err != nil {
		return nil, fmt.Errorf("images: %s: %w", capability, err)
	}
	if result == nil {
		return nil, fmt.Errorf("images: %s returned no result", capability)
	}
	if result.Status != queue.ResultOK {
		return nil, fmt.Errorf("images: %s failed: %s: %s", capability, result.Summary, result.Error)
	}
	return result, nil
}

// imageSeed implements the stage's deterministic seed contract: the first
// attempt for one-based scene i is 1000+i; retries use 1000+100*i+attempt.
// Keeping retries in a separate hundred-block avoids reusing another scene's
// initial seed.
func imageSeed(index, attempt int) int64 {
	if attempt == 0 {
		return 1000 + int64(index)
	}
	return 1000 + int64(index)*100 + int64(attempt)
}

func imageSceneInput(scene StoryboardScene, refs []string, seed int64) map[string]any {
	if refs == nil {
		refs = []string{}
	}
	return map[string]any{
		"prompt": StylePrompt(scene.ImagePrompt),
		"model":  "klein",
		"size":   "16x9",
		"seed":   seed,
		"refs":   refs,
	}
}

// imageSceneRefs returns only staged character-sheet PNG names. In particular
// it never falls back to the portrait .jpg when a sheet is unavailable.
func imageSceneRefs(scene StoryboardScene, sheets map[string]imageSheet) []string {
	refs := make([]string, 0, len(scene.People))
	seen := make(map[string]struct{})
	for _, name := range scene.People {
		person := strings.TrimSpace(name)
		sheet, ok := sheets[person]
		if !ok {
			continue
		}
		if _, ok := seen[sheet.SheetRef]; ok {
			continue
		}
		seen[sheet.SheetRef] = struct{}{}
		refs = append(refs, sheet.SheetRef)
	}
	return refs
}

// makeCharacterSheets creates each available person sheet before any scene
// request. The portrait is staged as .jpg only for the sheet request itself.
func makeCharacterSheets(ctx context.Context, caps imageCapabilityCaller, e *Episode, scenes map[string]StoryboardScene, credits []Credit) (map[string]imageSheet, error) {
	sheets := make(map[string]imageSheet)
	artRefs := imageArtRefsDir()
	if err := os.MkdirAll(e.Path("images"), 0o755); err != nil {
		return nil, fmt.Errorf("images: create images directory: %w", err)
	}
	if err := os.MkdirAll(artRefs, 0o755); err != nil {
		return nil, fmt.Errorf("images: create art refs directory: %w", err)
	}
	for _, person := range imagePeople(scenes) {
		credit, ok := imageCreditForPerson(e, credits, person)
		if !ok {
			continue
		}
		key := imageSafeKey(credit.Key)
		portraitRef := fmt.Sprintf("el-%s-sheet-%s.jpg", e.Slug, key)
		source, ok := imageCreditSource(e, credit)
		if !ok {
			continue
		}
		if err := copyImageFile(source, filepath.Join(artRefs, portraitRef)); err != nil {
			return nil, err
		}

		sheetPath := e.Path("images", "sheet-"+key+".png")
		if !imageFileExists(sheetPath) {
			input := map[string]any{
				"prompt": StylePrompt("a full-body character sheet of " + person + ", standing, front view, wearing the clothes and holding the tools this person is known for: " + credit.Title),
				"model":  "klein",
				"size":   "16x9",
				"seed":   int64(700),
				"refs":   []string{portraitRef},
			}
			result, err := imageCall(ctx, caps, "image.generate", input, nil, e.Path("images"), imageGenerateWait)
			if err != nil {
				return nil, err
			}
			if err := copyImageResult(result, e.Path("images"), sheetPath); err != nil {
				return nil, err
			}
		}

		sheetRef := fmt.Sprintf("el-%s-sheet-%s.png", e.Slug, key)
		if err := copyImageFile(sheetPath, filepath.Join(artRefs, sheetRef)); err != nil {
			return nil, err
		}
		sheets[person] = imageSheet{Person: person, Key: key, PortraitRef: portraitRef, SheetRef: sheetRef}
	}
	return sheets, nil
}

// buildImageRequests prepares all missing scene requests before submitting
// them. image.generate's current worker accepts one prompt per request, so the
// batch is submitted in scene order without combining different prompts.
func buildImageRequests(e *Episode, scenes []imageScene, sheets map[string]imageSheet) []imageRequest {
	requests := make([]imageRequest, 0, len(scenes))
	for _, scene := range scenes {
		if imageFileExists(e.Path("images", scene.ID+".png")) {
			continue
		}
		refs := imageSceneRefs(scene.Scene, sheets)
		requests = append(requests, imageRequest{
			scene: scene,
			input: imageSceneInput(scene.Scene, refs, imageSeed(scene.Index, 0)),
			refs:  refs,
		})
	}
	return requests
}

func submitImagesWithCaps(ctx context.Context, caps imageCapabilityCaller, e *Episode, scenes map[string]StoryboardScene, credits []Credit) (map[string]imageSheet, error) {
	if e == nil {
		return nil, fmt.Errorf("images: episode is nil")
	}
	sheets, err := makeCharacterSheets(ctx, caps, e, scenes, credits)
	if err != nil {
		return nil, err
	}
	ordered, err := imageScenes(scenes)
	if err != nil {
		return nil, err
	}
	requests := buildImageRequests(e, ordered, sheets)
	for _, request := range requests {
		destination := e.Path("images", request.scene.ID+".png")
		result, err := imageCall(ctx, caps, "image.generate", request.input, nil, e.Path("images"), imageGenerateWait)
		if err != nil {
			return nil, err
		}
		if err := copyImageResult(result, e.Path("images"), destination); err != nil {
			return nil, err
		}
	}
	return sheets, nil
}

// submitImages is the entry point used by the voice and images stages to
// submit missing sheets and scenes without running the describe checks.
func submitImages(ctx context.Context, e *Episode) error {
	caps, err := newImagesCaps(ctx)
	if err != nil {
		return fmt.Errorf("images: open capability client: %w", err)
	}
	scenes, credits, _, err := loadImageInputs(e)
	if err != nil {
		return err
	}
	_, err = submitImagesWithCaps(ctx, caps, e, scenes, credits)
	return err
}

// imageCaption reads images[0].caption from the describe worker's index.json
// artifact, as required by the image check.
func imageCaption(result *queue.Result, outDir string) (string, error) {
	if result == nil {
		return "", fmt.Errorf("images: description returned no result")
	}
	var indexPath string
	if value, ok := result.Data["index_file"].(string); ok && value != "" {
		indexPath = value
	} else {
		for _, artifact := range result.Artifacts {
			if filepath.Base(artifact) == "index.json" {
				indexPath = artifact
				break
			}
		}
	}
	if indexPath == "" {
		return "", fmt.Errorf("images: description returned no index.json artifact")
	}
	if !filepath.IsAbs(indexPath) {
		indexPath = filepath.Join(outDir, indexPath)
	}
	data, err := os.ReadFile(indexPath)
	if err != nil {
		return "", fmt.Errorf("images: read description index: %w", err)
	}
	var index struct {
		Images []struct {
			Caption string `json:"caption"`
		} `json:"images"`
	}
	if err := json.Unmarshal(data, &index); err != nil {
		return "", fmt.Errorf("images: decode description index: %w", err)
	}
	if len(index.Images) == 0 {
		return "", fmt.Errorf("images: description index has no images")
	}
	return index.Images[0].Caption, nil
}

// checkImageScene describes and style-checks one scene, regenerating only that
// scene at attempts 1 and 2 before recording a flag and keeping the last image.
func checkImageScene(ctx context.Context, caps imageCapabilityCaller, brain imageBrain, e *Episode, scene imageScene, sheets map[string]imageSheet) error {
	if brain == nil {
		return fmt.Errorf("images: nil brain")
	}
	path := e.Path("images", scene.ID+".png")
	refs := imageSceneRefs(scene.Scene, sheets)
	for attempt := 0; ; {
		if !imageFileExists(path) {
			return fmt.Errorf("images: missing image %s", path)
		}
		absolute, err := filepath.Abs(path)
		if err != nil {
			return fmt.Errorf("images: absolute image path: %w", err)
		}
		result, err := imageCall(ctx, caps, "image.describe", map[string]any{}, []string{absolute}, e.Path("images", "check"), imageDescribeWait)
		if err != nil {
			return err
		}
		caption, err := imageCaption(result, e.Path("images", "check"))
		if err != nil {
			return err
		}
		objects, err := json.Marshal(scene.Scene.Objects)
		if err != nil {
			return fmt.Errorf("images: encode scene objects: %w", err)
		}
		user := fmt.Sprintf("Caption:\n%s\nObjects:\n%s", caption, objects)
		var report ImageReport
		if err := brain.AskJSON(ctx, imageCheckSystemPrompt, user, &report); err != nil {
			return fmt.Errorf("images: style check for scene %s: %w", scene.ID, err)
		}
		checkErr := CheckImageReport(report)
		if checkErr == nil {
			return nil
		}
		if attempt >= 2 {
			return addFlag(e, scene.ID, "images", checkErr.Error())
		}
		attempt++
		input := imageSceneInput(scene.Scene, refs, imageSeed(scene.Index, attempt))
		generated, err := imageCall(ctx, caps, "image.generate", input, nil, e.Path("images"), imageGenerateWait)
		if err != nil {
			return err
		}
		if err := copyImageResult(generated, e.Path("images"), path); err != nil {
			return err
		}
	}
}

func runImages(ctx context.Context, e *Episode) error {
	if e == nil {
		return fmt.Errorf("images: episode is nil")
	}
	if err := submitImages(ctx, e); err != nil {
		return err
	}
	caps, err := newImagesCaps(ctx)
	if err != nil {
		return fmt.Errorf("images: open capability client: %w", err)
	}
	scenes, credits, _, err := loadImageInputs(e)
	if err != nil {
		return err
	}
	sheets, err := makeCharacterSheets(ctx, caps, e, scenes, credits)
	if err != nil {
		return err
	}
	brain := newImagesBrain()
	ordered, err := imageScenes(scenes)
	if err != nil {
		return err
	}
	for _, scene := range ordered {
		if err := checkImageScene(ctx, caps, brain, e, scene, sheets); err != nil {
			return err
		}
	}
	return nil
}

func hasImages(e *Episode) bool {
	if e == nil {
		return false
	}
	data, err := os.ReadFile(e.Path("storyboard.json"))
	if err != nil {
		return false
	}
	var scenes map[string]StoryboardScene
	if err := json.Unmarshal(data, &scenes); err != nil || len(scenes) == 0 {
		return false
	}
	ordered, err := imageScenes(scenes)
	if err != nil {
		return false
	}
	for _, scene := range ordered {
		if !imageFileExists(e.Path("images", scene.ID+".png")) {
			return false
		}
	}
	return true
}

func cleanImages(e *Episode) {
	if e != nil {
		_ = os.RemoveAll(e.Path("images"))
	}
}

func init() {
	registerStage("images", runImages, hasImages, cleanImages)
}
