// HERMES-2: Hermes looks at a camera with the brain (Qwen4 on Strata,
// vision on). "Look" fetches one frame from the Home Assistant camera
// snapshot API, downscales it, and sends it straight to the brain's
// /v1/chat/completions as an image_url — no other model, no capability
// worker (image.describe stays the path for bulk photo folders). "Watch"
// repeats that every N seconds for a question the owner sets and speaks only
// when the answer changes.
package hermes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// CameraMaxSide is the long side, in pixels, a frame is downscaled to
	// before it goes to the brain.
	CameraMaxSide = 1024
	// DefaultWatchInterval is the watch period when the owner names none.
	DefaultWatchInterval = 30 * time.Second
	// MinWatchInterval keeps a typo from turning a watch into a flood.
	MinWatchInterval = 5 * time.Second

	// frameChangeThreshold is the mean absolute difference (0-255) between
	// two 16x16 grayscale thumbnails above which a frame counts as changed.
	frameChangeThreshold = 3.0
	jpegQuality          = 80
	// watchFailNotify / watchFailStop: consecutive failed ticks before the
	// owner is told once, and before the watch gives up.
	watchFailNotify = 3
	watchFailStop   = 20
	maxFrameBytes   = 16 << 20
)

// LookSystemPrompt keeps camera answers short and, for a yes/no question,
// leading with the yes or no (the watch's change detection reads that).
const LookSystemPrompt = "You are looking at one still frame from a home security camera. " +
	"Answer the question about the frame in one or two short sentences. " +
	"If it is a yes/no question, begin with Yes or No. Say only what is visible."

// ---- Home Assistant camera access --------------------------------------

// CameraInfo is one HA camera entity.
type CameraInfo struct {
	Entity string // camera.front_door_high_resolution_channel
	Name   string // friendly name
	State  string // recording, idle, unavailable, ...
}

// HACameras reads cameras and snapshots from Home Assistant's REST API.
type HACameras struct {
	BaseURL string        // http://111.1.2.200
	Token   func() string // long-lived access token; never logged
	HTTP    *http.Client
}

func (h *HACameras) get(ctx context.Context, path string) ([]byte, error) {
	if h == nil || h.BaseURL == "" || h.Token == nil || h.Token() == "" {
		return nil, errors.New("Home Assistant is not configured (HA_URL / ha-token secret)")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(h.BaseURL, "/")+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+h.Token())
	cl := h.HTTP
	if cl == nil {
		cl = &http.Client{Timeout: 20 * time.Second}
	}
	resp, err := cl.Do(req)
	if err != nil {
		return nil, fmt.Errorf("Home Assistant: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Home Assistant %s returned %d", path, resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxFrameBytes))
}

// Cameras lists the camera.* entities.
func (h *HACameras) Cameras(ctx context.Context) ([]CameraInfo, error) {
	b, err := h.get(ctx, "/api/states")
	if err != nil {
		return nil, err
	}
	var states []struct {
		EntityID   string `json:"entity_id"`
		State      string `json:"state"`
		Attributes struct {
			FriendlyName string `json:"friendly_name"`
		} `json:"attributes"`
	}
	if err := json.Unmarshal(b, &states); err != nil {
		return nil, fmt.Errorf("decode HA states: %w", err)
	}
	var out []CameraInfo
	for _, s := range states {
		if strings.HasPrefix(s.EntityID, "camera.") {
			out = append(out, CameraInfo{Entity: s.EntityID, Name: s.Attributes.FriendlyName, State: s.State})
		}
	}
	return out, nil
}

// Snapshot fetches one frame (a JPEG) from camera_proxy.
func (h *HACameras) Snapshot(ctx context.Context, entity string) ([]byte, error) {
	return h.get(ctx, "/api/camera_proxy/"+entity)
}

var nonAlnum = regexp.MustCompile(`[^a-z0-9]+`)

// nameWords lowercases s into alphanumeric words, dropping the
// "high resolution channel" suffix every UniFi stream entity carries and the
// word "camera" so "camera front door" matches "Front Door".
func nameWords(s string) []string {
	s = strings.ToLower(s)
	for _, apos := range []string{"'", "’"} {
		s = strings.ReplaceAll(s, apos, "")
	}
	s = strings.ReplaceAll(s, "high resolution channel", " ")
	var out []string
	for _, w := range nonAlnum.Split(s, -1) {
		if w != "" && w != "camera" && w != "cam" && w != "the" {
			out = append(out, w)
		}
	}
	return out
}

func sameWords(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func containsAll(have, want []string) bool {
	if len(want) == 0 {
		return false
	}
	set := map[string]bool{}
	for _, w := range have {
		set[w] = true
	}
	for _, w := range want {
		if !set[w] {
			return false
		}
	}
	return true
}

// ResolveCamera picks the camera a spoken name means: an exact entity id,
// then an exact name, then every word of the query appearing in the name.
// Several matches prefer the ones that are not unavailable; if still more
// than one, the error lists them so the owner can be specific.
func ResolveCamera(query string, cams []CameraInfo) (CameraInfo, error) {
	q := strings.TrimSpace(query)
	qw := nameWords(q)
	if len(qw) == 0 {
		return CameraInfo{}, fmt.Errorf("no camera named; I know: %s", CameraNames(cams))
	}
	for _, c := range cams {
		if strings.EqualFold(c.Entity, q) || strings.EqualFold(c.Entity, "camera."+q) {
			return c, nil
		}
	}
	var exact, partial []CameraInfo
	for _, c := range cams {
		cw := append(nameWords(c.Name), nameWords(strings.TrimPrefix(c.Entity, "camera."))...)
		if sameWords(nameWords(c.Name), qw) {
			exact = append(exact, c)
		} else if containsAll(cw, qw) {
			partial = append(partial, c)
		}
	}
	for _, set := range [][]CameraInfo{exact, partial} {
		if len(set) == 0 {
			continue
		}
		if len(set) > 1 {
			var live []CameraInfo
			for _, c := range set {
				if c.State != "unavailable" {
					live = append(live, c)
				}
			}
			if len(live) >= 1 {
				set = live
			}
		}
		if len(set) == 1 {
			return set[0], nil
		}
		return CameraInfo{}, fmt.Errorf("%q matches several cameras: %s", q, CameraNames(set))
	}
	return CameraInfo{}, fmt.Errorf("no camera matches %q; I know: %s", q, CameraNames(cams))
}

// CameraNames renders cameras for a reply: "Front Door, Sunrise (unavailable)".
func CameraNames(cams []CameraInfo) string {
	var parts []string
	for _, c := range cams {
		n := strings.TrimSpace(strings.Replace(c.Name, "High resolution channel", "", 1))
		if n == "" {
			n = c.Entity
		}
		if c.State == "unavailable" {
			n += " (unavailable)"
		}
		parts = append(parts, n)
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, ", ")
}

// SplitCameraArgs splits "front door is anyone there?" into the camera and
// the rest: it tries the longest word prefix first and takes the first that
// resolves to one camera. Quotes around the name are accepted.
func SplitCameraArgs(args string, cams []CameraInfo) (CameraInfo, string, error) {
	args = strings.TrimSpace(args)
	if strings.HasPrefix(args, `"`) {
		if end := strings.Index(args[1:], `"`); end >= 0 {
			cam, err := ResolveCamera(args[1:1+end], cams)
			return cam, strings.TrimSpace(args[end+2:]), err
		}
	}
	words := strings.Fields(args)
	if len(words) == 0 {
		return CameraInfo{}, "", fmt.Errorf("which camera? I know: %s", CameraNames(cams))
	}
	var lastErr error
	for n := len(words); n >= 1; n-- {
		cam, err := ResolveCamera(strings.Join(words[:n], " "), cams)
		if err == nil {
			return cam, strings.TrimSpace(strings.Join(words[n:], " ")), nil
		}
		if lastErr == nil || n == len(words) {
			lastErr = err
		}
	}
	return CameraInfo{}, "", lastErr
}

// ---- frames --------------------------------------------------------------

// PrepareFrame decodes a camera image, downscales it so its long side is at
// most maxSide (a box average; never upscaled) and re-encodes it as JPEG.
// It also returns a 16x16 grayscale signature for change detection.
func PrepareFrame(raw []byte, maxSide int) (jpg []byte, sig []uint8, err error) {
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, nil, fmt.Errorf("decode frame: %w", err)
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w == 0 || h == 0 {
		return nil, nil, errors.New("empty frame")
	}
	out := img
	if long := max(w, h); long > maxSide {
		nw, nh := max(1, w*maxSide/long), max(1, h*maxSide/long)
		out = boxResize(img, nw, nh)
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: jpegQuality}); err != nil {
		return nil, nil, fmt.Errorf("encode frame: %w", err)
	}
	return buf.Bytes(), signature(out), nil
}

// boxResize averages the source pixels that fall in each destination pixel.
func boxResize(src image.Image, nw, nh int) *image.RGBA {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	for y := 0; y < nh; y++ {
		y0, y1 := y*sh/nh, max((y+1)*sh/nh, y*sh/nh+1)
		for x := 0; x < nw; x++ {
			x0, x1 := x*sw/nw, max((x+1)*sw/nw, x*sw/nw+1)
			var r, g, bl, n uint64
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					cr, cg, cb, _ := src.At(b.Min.X+sx, b.Min.Y+sy).RGBA()
					r, g, bl, n = r+uint64(cr>>8), g+uint64(cg>>8), bl+uint64(cb>>8), n+1
				}
			}
			dst.SetRGBA(x, y, color.RGBA{uint8(r / n), uint8(g / n), uint8(bl / n), 255})
		}
	}
	return dst
}

// signature is a 16x16 grayscale thumbnail used to tell whether a frame
// changed. Averaging blocks hides sensor noise and compression shimmer.
func signature(img image.Image) []uint8 {
	const n = 16
	t := boxResize(img, n, n)
	sig := make([]uint8, 0, n*n)
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			c := t.RGBAAt(x, y)
			sig = append(sig, uint8((299*uint32(c.R)+587*uint32(c.G)+114*uint32(c.B))/1000))
		}
	}
	return sig
}

// FrameChanged reports whether two signatures differ by more than the
// threshold. A missing previous signature always counts as changed.
func FrameChanged(prev, cur []uint8) bool {
	if len(prev) != len(cur) || len(prev) == 0 {
		return true
	}
	var sum int
	for i := range prev {
		d := int(prev[i]) - int(cur[i])
		if d < 0 {
			d = -d
		}
		sum += d
	}
	return float64(sum)/float64(len(prev)) > frameChangeThreshold
}

// ---- answer change detection --------------------------------------------

var (
	yesNoRe   = regexp.MustCompile(`^(yes|no)\b`)
	sentEndRe = regexp.MustCompile(`[.!?]\s`)
)

// answerKey reduces an answer to what decides "did it change": a leading
// yes/no when the answer has one (the model rewords the rest every time),
// otherwise the normalized first sentence.
func answerKey(ans string) string {
	s := strings.ToLower(strings.TrimSpace(ans))
	if m := yesNoRe.FindString(s); m != "" {
		return m
	}
	if loc := sentEndRe.FindStringIndex(s); loc != nil {
		s = s[:loc[0]]
	}
	return strings.TrimSpace(nonAlnum.ReplaceAllString(s, " "))
}

// AnswerChanged reports whether two answers differ in substance.
func AnswerChanged(prev, cur string) bool { return answerKey(prev) != answerKey(cur) }

// ---- the service ---------------------------------------------------------

// Camera is the look/watch service. It owns the one-image-at-a-time gate:
// at most one image request is ever in flight (look and watch share it), so
// the brain's other slot stays free for chat.
type Camera struct {
	HA *HACameras
	// Ask sends the prepared JPEG and a question to the brain.
	Ask func(question string, jpeg []byte) (string, error)
	// Notify posts a watch message to the owner; set by the daemon.
	Notify func(text string)
	// Logf logs; nil is silent.
	Logf func(format string, args ...any)

	gate chan struct{} // capacity 1: the in-flight image request

	mu    sync.Mutex
	watch *watchState
}

type watchState struct {
	cam      CameraInfo
	question string
	interval time.Duration
	cancel   context.CancelFunc
	done     chan struct{}

	lastSig    []uint8
	lastAnswer string
	asked      bool
	fails      int
	failTold   bool
	frames     int // ticks seen
	asks       int // image requests made
}

// NewCamera builds the service.
func NewCamera(ha *HACameras, ask func(string, []byte) (string, error)) *Camera {
	return &Camera{HA: ha, Ask: ask, gate: make(chan struct{}, 1)}
}

func (c *Camera) logf(f string, a ...any) {
	if c.Logf != nil {
		c.Logf(f, a...)
	}
}

func (c *Camera) say(text string) {
	if c.Notify != nil {
		c.Notify(text)
	}
}

// Cameras lists the HA cameras.
func (c *Camera) Cameras(ctx context.Context) ([]CameraInfo, error) { return c.HA.Cameras(ctx) }

// ask runs one image request through the gate. wait=false returns
// errGateBusy instead of queueing.
var errGateBusy = errors.New("an image request is already running")

func (c *Camera) askGated(ctx context.Context, wait bool, question string, jpg []byte) (string, error) {
	if wait {
		select {
		case c.gate <- struct{}{}:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	} else {
		select {
		case c.gate <- struct{}{}:
		default:
			return "", errGateBusy
		}
	}
	defer func() { <-c.gate }()
	type res struct {
		s   string
		err error
	}
	ch := make(chan res, 1)
	go func() { s, err := c.Ask(question, jpg); ch <- res{s, err} }()
	select {
	case r := <-ch:
		return strings.TrimSpace(r.s), r.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// Look fetches one frame from the named camera and answers the question
// about it. An empty question asks for a description.
func (c *Camera) Look(ctx context.Context, name, question string) (string, error) {
	cams, err := c.HA.Cameras(ctx)
	if err != nil {
		return "", err
	}
	cam, err := ResolveCamera(name, cams)
	if err != nil {
		return "", err
	}
	return c.lookAt(ctx, cam, question)
}

func (c *Camera) lookAt(ctx context.Context, cam CameraInfo, question string) (string, error) {
	if strings.TrimSpace(question) == "" {
		question = "What do you see?"
	}
	if cam.State == "unavailable" {
		return "", fmt.Errorf("%s is unavailable in Home Assistant right now", cam.Name)
	}
	raw, err := c.HA.Snapshot(ctx, cam.Entity)
	if err != nil {
		return "", err
	}
	jpg, _, err := PrepareFrame(raw, CameraMaxSide)
	if err != nil {
		return "", err
	}
	ans, err := c.askGated(ctx, true, question, jpg)
	if err != nil {
		return "", fmt.Errorf("the brain could not read the frame: %w", err)
	}
	return ans, nil
}

// StartWatch begins watching a camera, replacing any watch already running
// (one watch at a time). interval<=0 uses DefaultWatchInterval.
func (c *Camera) StartWatch(ctx context.Context, name, question string, interval time.Duration) (string, error) {
	cams, err := c.HA.Cameras(ctx)
	if err != nil {
		return "", err
	}
	cam, err := ResolveCamera(name, cams)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(question) == "" {
		return "", errors.New("what should I watch for? give a question, e.g. \"is anyone at the door?\"")
	}
	if interval <= 0 {
		interval = DefaultWatchInterval
	}
	if interval < MinWatchInterval {
		interval = MinWatchInterval
	}
	c.StopWatch()
	wctx, cancel := context.WithCancel(context.Background())
	w := &watchState{cam: cam, question: strings.TrimSpace(question), interval: interval, cancel: cancel, done: make(chan struct{})}
	c.mu.Lock()
	c.watch = w
	c.mu.Unlock()
	go func() {
		defer close(w.done)
		c.tick(wctx, w) // first look right away: the baseline
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-wctx.Done():
				return
			case <-t.C:
				if !c.tick(wctx, w) {
					c.mu.Lock()
					if c.watch == w {
						c.watch = nil
					}
					c.mu.Unlock()
					cancel()
					return
				}
			}
		}
	}()
	return fmt.Sprintf("Watching %s every %s: %q. I will message you when the answer changes. Stop with !watch stop.",
		strings.TrimSpace(strings.Replace(cam.Name, "High resolution channel", "", 1)), interval, w.question), nil
}

// StopWatch ends the running watch; it reports whether there was one.
func (c *Camera) StopWatch() bool {
	c.mu.Lock()
	w := c.watch
	c.watch = nil
	c.mu.Unlock()
	if w == nil {
		return false
	}
	w.cancel()
	<-w.done
	return true
}

// WatchStatus describes the running watch.
func (c *Camera) WatchStatus() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	w := c.watch
	if w == nil {
		return "No camera watch is running."
	}
	last := w.lastAnswer
	if last == "" {
		last = "(no answer yet)"
	}
	return fmt.Sprintf("Watching %s every %s for %q — %d ticks, %d image requests, last answer: %s",
		w.cam.Name, w.interval, w.question, w.frames, w.asks, last)
}

// tick is one watch cycle. It returns false when the watch should end.
func (c *Camera) tick(ctx context.Context, w *watchState) bool {
	if ctx.Err() != nil {
		return false
	}
	tctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	c.mu.Lock()
	w.frames++
	c.mu.Unlock()

	fail := func(err error) bool {
		c.logf("camera watch %s: %v", w.cam.Entity, err)
		c.mu.Lock()
		w.fails++
		n, told := w.fails, w.failTold
		if n >= watchFailNotify {
			w.failTold = true
		}
		c.mu.Unlock()
		if n >= watchFailStop {
			c.say(fmt.Sprintf("Camera watch on %s stopped: %d failures in a row (last: %v).", w.cam.Name, n, err))
			return false
		}
		if n >= watchFailNotify && !told {
			c.say(fmt.Sprintf("Camera watch on %s is failing (%v). I keep trying and will stop after %d failures.", w.cam.Name, err, watchFailStop))
		}
		return true
	}

	raw, err := c.HA.Snapshot(tctx, w.cam.Entity)
	if err != nil {
		return fail(err)
	}
	jpg, sig, err := PrepareFrame(raw, CameraMaxSide)
	if err != nil {
		return fail(err)
	}
	c.mu.Lock()
	skip := w.asked && !FrameChanged(w.lastSig, sig)
	c.mu.Unlock()
	if skip {
		return true // nothing moved: no image request
	}
	ans, err := c.askGated(tctx, false, w.question, jpg)
	if errors.Is(err, errGateBusy) {
		return true // a look is in flight; try the next tick
	}
	if err != nil {
		return fail(err)
	}
	c.mu.Lock()
	recovered := w.failTold
	w.fails, w.failTold = 0, false
	first, prev := !w.asked, w.lastAnswer
	w.asked, w.lastSig, w.lastAnswer = true, sig, ans
	w.asks++
	c.mu.Unlock()
	name := strings.TrimSpace(strings.Replace(w.cam.Name, "High resolution channel", "", 1))
	switch {
	case first:
		c.say(fmt.Sprintf("**%s** — %s\n%s", name, w.question, ans))
	case AnswerChanged(prev, ans):
		c.say(fmt.Sprintf("**%s** — %s\n%s\n(was: %s)", name, w.question, ans, prev))
	case recovered:
		c.logf("camera watch %s recovered", w.cam.Entity)
	}
	return true
}

// ---- parsing the owner's words --------------------------------------------

var everyRe = regexp.MustCompile(`(?i)^\s*every\s+(\d+)\s*(s|sec|secs|second|seconds|m|min|mins|minute|minutes)?\b\s*`)

// ParseEvery strips a leading "every 20s" from s and returns the interval
// (0 when absent) and the rest.
func ParseEvery(s string) (time.Duration, string) {
	m := everyRe.FindStringSubmatch(s)
	if m == nil {
		return 0, s
	}
	n, _ := strconv.Atoi(m[1])
	d := time.Duration(n) * time.Second
	if u := strings.ToLower(m[2]); strings.HasPrefix(u, "m") {
		d *= 60
	}
	return d, strings.TrimSpace(s[len(m[0]):])
}

var cameraWordRe = regexp.MustCompile(`(?i)\bcam(era)?s?\b`)
var seeVerbRe = regexp.MustCompile(`(?i)\b(see|sees|seeing|look|looks|show|shows|watch|anyone|anybody|who|what'?s|whats|check|there)\b`)

// CameraIntent recognises a plain-language camera question ("what do you see
// on camera front door", "is anyone on the front door camera?"). It needs the
// word camera, a looking word, and a camera named in the message. The whole
// message becomes the question. ok=false means: not a camera question.
func CameraIntent(msg string, cams []CameraInfo) (CameraInfo, string, bool) {
	if !cameraWordRe.MatchString(msg) || !seeVerbRe.MatchString(msg) {
		return CameraInfo{}, "", false
	}
	mw := map[string]bool{}
	for _, w := range nameWords(msg) {
		mw[w] = true
	}
	var best CameraInfo
	bestN := 0
	for _, c := range cams {
		nw := nameWords(c.Name)
		if len(nw) == 0 {
			continue
		}
		all := true
		for _, w := range nw {
			if !mw[w] {
				all = false
				break
			}
		}
		if all && len(nw) > bestN {
			best, bestN = c, len(nw)
		}
	}
	if bestN == 0 {
		return CameraInfo{}, "", false
	}
	return best, strings.TrimSpace(msg), true
}

// ---- Hermes actions ---------------------------------------------------------

// CameraActions are the actions the classifier can pick: look, watch, stop.
// Full access only — a camera is the owner's house.
func CameraActions(c *Camera) []Action {
	return []Action{
		{
			Key:                "look_at_camera",
			RequiresFullAccess: true,
			Description:        "Look at a house camera now and answer a question about what it shows, using the brain's own vision. Parameters: camera (name, e.g. 'front door'), question (what to answer; default 'What do you see?').",
			Run: func(ctx context.Context, p map[string]string) (string, error) {
				return c.Look(ctx, p["camera"], p["question"])
			},
		},
		{
			Key:                "watch_camera",
			RequiresFullAccess: true,
			Description:        "Watch a house camera and message the owner only when the answer to a question changes. Parameters: camera (name), question (e.g. 'is anyone at the door?'), interval_seconds (optional, default 30).",
			Run: func(ctx context.Context, p map[string]string) (string, error) {
				var iv time.Duration
				if n, err := strconv.Atoi(strings.TrimSpace(p["interval_seconds"])); err == nil {
					iv = time.Duration(n) * time.Second
				}
				return c.StartWatch(ctx, p["camera"], p["question"], iv)
			},
		},
		{
			Key:                "stop_camera_watch",
			RequiresFullAccess: true,
			Description:        "Stop the running camera watch. No parameters.",
			Run: func(context.Context, map[string]string) (string, error) {
				if c.StopWatch() {
					return "Camera watch stopped.", nil
				}
				return "No camera watch was running.", nil
			},
		},
	}
}

// ---- configuration -----------------------------------------------------------

// HAFromEnv builds the HA client: HA_URL (default http://111.1.2.200) and the
// token from HA_TOKEN, else the file HA_TOKEN_FILE, else the dashboard secret
// "ha-token" under ~/.local/share/jarvis/secrets. The token is re-read on
// every call so re-adding the secret needs no restart.
func HAFromEnv() *HACameras {
	base := os.Getenv("HA_URL")
	if base == "" {
		base = "http://111.1.2.200"
	}
	return &HACameras{BaseURL: base, Token: func() string {
		if t := strings.TrimSpace(os.Getenv("HA_TOKEN")); t != "" {
			return t
		}
		path := os.Getenv("HA_TOKEN_FILE")
		if path == "" {
			home := os.Getenv("HOME")
			if home == "" {
				home, _ = os.UserHomeDir()
			}
			path = filepath.Join(home, ".local", "share", "jarvis", "secrets", "ha-token")
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(b))
	}}
}

// WatchIntervalFromEnv reads CAMERA_WATCH_INTERVAL (seconds), the default
// period for a watch that names none.
func WatchIntervalFromEnv() time.Duration {
	if n, err := strconv.Atoi(os.Getenv("CAMERA_WATCH_INTERVAL")); err == nil && n > 0 {
		return time.Duration(n) * time.Second
	}
	return DefaultWatchInterval
}
