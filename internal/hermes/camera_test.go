package hermes

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var testCams = []CameraInfo{
	{Entity: "camera.front_door_high_resolution_channel", Name: "Front Door High resolution channel", State: "recording"},
	{Entity: "camera.back_door_high_resolution_channel", Name: "Back Door High resolution channel", State: "recording"},
	{Entity: "camera.g4_doorbell_pro_high_resolution_channel", Name: "G4 Doorbell Pro High resolution channel", State: "unavailable"},
	{Entity: "camera.doorbell_lite_high_resolution_channel", Name: "Mom’s Doorbell High resolution channel", State: "recording"},
}

func TestResolveCamera(t *testing.T) {
	for _, tc := range []struct{ q, want string }{
		{"front door", "camera.front_door_high_resolution_channel"},
		{"Camera Front Door", "camera.front_door_high_resolution_channel"},
		{"back", "camera.back_door_high_resolution_channel"},
		{"moms doorbell", "camera.doorbell_lite_high_resolution_channel"},
		{"camera.back_door_high_resolution_channel", "camera.back_door_high_resolution_channel"},
	} {
		got, err := ResolveCamera(tc.q, testCams)
		if err != nil || got.Entity != tc.want {
			t.Errorf("%q: got %v %v, want %s", tc.q, got.Entity, err, tc.want)
		}
	}
	if _, err := ResolveCamera("door", testCams); err == nil || !strings.Contains(err.Error(), "several") {
		t.Errorf("ambiguous door: %v", err)
	}
	if _, err := ResolveCamera("garage", testCams); err == nil || !strings.Contains(err.Error(), "Front Door") {
		t.Errorf("unknown should list cameras: %v", err)
	}
}

func TestSplitCameraArgs(t *testing.T) {
	cam, q, err := SplitCameraArgs("front door is anyone there?", testCams)
	if err != nil || cam.Name[:5] != "Front" || q != "is anyone there?" {
		t.Fatalf("%v %q %v", cam, q, err)
	}
	cam, q, err = SplitCameraArgs(`"back door" any cars?`, testCams)
	if err != nil || cam.Name[:4] != "Back" || q != "any cars?" {
		t.Fatalf("%v %q %v", cam, q, err)
	}
	cam, q, err = SplitCameraArgs("front door", testCams)
	if err != nil || q != "" {
		t.Fatalf("%v %q %v", cam, q, err)
	}
	if _, _, err = SplitCameraArgs("", testCams); err == nil {
		t.Fatal("empty should fail")
	}
}

func TestCameraIntent(t *testing.T) {
	cam, q, ok := CameraIntent("what do you see on camera front door", testCams)
	if !ok || cam.Name[:5] != "Front" || q == "" {
		t.Fatalf("%v %q %v", cam, q, ok)
	}
	if _, _, ok := CameraIntent("is anyone at the back door camera?", testCams); !ok {
		t.Error("back door camera question missed")
	}
	if _, _, ok := CameraIntent("what do you see on camera garage", testCams); ok {
		t.Error("unknown camera must not match")
	}
	if _, _, ok := CameraIntent("is the front door locked?", testCams); ok {
		t.Error("no camera word: not a camera question")
	}
}

func TestParseEvery(t *testing.T) {
	d, rest := ParseEvery("every 20s is anyone there?")
	if d != 20*time.Second || rest != "is anyone there?" {
		t.Fatalf("%v %q", d, rest)
	}
	if d, _ := ParseEvery("every 2 minutes x"); d != 2*time.Minute {
		t.Fatalf("%v", d)
	}
	if d, rest := ParseEvery("is anyone there?"); d != 0 || rest != "is anyone there?" {
		t.Fatalf("%v %q", d, rest)
	}
}

func solid(w, h int, c color.RGBA) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var b bytes.Buffer
	_ = jpeg.Encode(&b, img, nil)
	return b.Bytes()
}

func TestPrepareFrameDownscales(t *testing.T) {
	jpg, sig, err := PrepareFrame(solid(3000, 1500, color.RGBA{200, 10, 10, 255}), 1024)
	if err != nil {
		t.Fatal(err)
	}
	im, err := jpeg.Decode(bytes.NewReader(jpg))
	if err != nil {
		t.Fatal(err)
	}
	if b := im.Bounds(); b.Dx() != 1024 || b.Dy() != 512 {
		t.Fatalf("size %v", b)
	}
	if len(sig) != 256 {
		t.Fatalf("sig %d", len(sig))
	}
	// small frames are not upscaled
	jpg, _, _ = PrepareFrame(solid(640, 360, color.RGBA{1, 2, 3, 255}), 1024)
	im, _ = jpeg.Decode(bytes.NewReader(jpg))
	if b := im.Bounds(); b.Dx() != 640 || b.Dy() != 360 {
		t.Fatalf("upscaled: %v", b)
	}
	if _, _, err := PrepareFrame([]byte("not an image"), 1024); err == nil {
		t.Fatal("garbage should fail")
	}
}

func TestFrameChanged(t *testing.T) {
	_, a, _ := PrepareFrame(solid(320, 180, color.RGBA{100, 100, 100, 255}), 1024)
	_, a2, _ := PrepareFrame(solid(320, 180, color.RGBA{101, 100, 100, 255}), 1024)
	_, b, _ := PrepareFrame(solid(320, 180, color.RGBA{200, 200, 200, 255}), 1024)
	if FrameChanged(a, a2) {
		t.Error("a 1-level shimmer is not a change")
	}
	if !FrameChanged(a, b) {
		t.Error("a bright frame is a change")
	}
	if !FrameChanged(nil, a) {
		t.Error("no previous frame = changed")
	}
}

func TestAnswerChanged(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"No, the porch is empty.", "No. Nobody is on the porch.", false},
		{"No, the porch is empty.", "Yes, a person is standing at the door.", true},
		{"A car is parked.", "a car is parked", false},
		{"A car is parked. It is red.", "A car is parked. It is blue.", false},
		{"A car is parked.", "The driveway is empty.", true},
	} {
		if got := AnswerChanged(tc.a, tc.b); got != tc.want {
			t.Errorf("%q vs %q: %v want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

// haServer serves one camera snapshot whose colour the test can switch.
func haServer(t *testing.T, frame *atomic.Value, hits *int32) *HACameras {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.URL.Path == "/api/states":
			_, _ = w.Write([]byte(`[{"entity_id":"light.x","state":"on","attributes":{}},{"entity_id":"camera.front_door_high_resolution_channel","state":"recording","attributes":{"friendly_name":"Front Door High resolution channel"}}]`))
		case strings.HasPrefix(r.URL.Path, "/api/camera_proxy/"):
			atomic.AddInt32(hits, 1)
			_, _ = w.Write(frame.Load().([]byte))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return &HACameras{BaseURL: srv.URL, Token: func() string { return "tok" }}
}

func TestLookFetchesAndAsks(t *testing.T) {
	var frame atomic.Value
	frame.Store(solid(1600, 900, color.RGBA{50, 60, 70, 255}))
	var hits int32
	cam := NewCamera(haServer(t, &frame, &hits), func(q string, jpg []byte) (string, error) {
		im, err := jpeg.Decode(bytes.NewReader(jpg))
		if err != nil || im.Bounds().Dx() != 1024 {
			t.Errorf("brain got a bad frame: %v %v", err, im)
		}
		return "Seen: " + q, nil
	})
	got, err := cam.Look(context.Background(), "front door", "is anyone there?")
	if err != nil || got != "Seen: is anyone there?" {
		t.Fatalf("%q %v", got, err)
	}
	if got, _ := cam.Look(context.Background(), "front door", ""); got != "Seen: What do you see?" {
		t.Fatalf("default question: %q", got)
	}
	if _, err := cam.Look(context.Background(), "garage", "x"); err == nil {
		t.Fatal("unknown camera should fail")
	}
}

type sink struct {
	mu   sync.Mutex
	msgs []string
}

func (s *sink) add(m string) { s.mu.Lock(); s.msgs = append(s.msgs, m); s.mu.Unlock() }
func (s *sink) n() int       { s.mu.Lock(); defer s.mu.Unlock(); return len(s.msgs) }

func TestWatchTicksNotifyOnlyOnChange(t *testing.T) {
	var frame atomic.Value
	frame.Store(solid(320, 180, color.RGBA{90, 90, 90, 255}))
	var hits int32
	var asks int32
	var answer atomic.Value
	answer.Store("No, nobody.")
	cam := NewCamera(haServer(t, &frame, &hits), func(q string, jpg []byte) (string, error) {
		atomic.AddInt32(&asks, 1)
		return answer.Load().(string), nil
	})
	var out sink
	cam.Notify = out.add
	cams, _ := cam.Cameras(context.Background())
	w := &watchState{cam: cams[0], question: "is anyone at the door?"}
	ctx := context.Background()

	cam.tick(ctx, w) // baseline: asks, notifies
	cam.tick(ctx, w) // same frame: no ask
	cam.tick(ctx, w)
	if atomic.LoadInt32(&asks) != 1 || out.n() != 1 {
		t.Fatalf("asks=%d notes=%d, want 1/1", asks, out.n())
	}
	// frame changes but answer does not (reworded): ask, no notify
	frame.Store(solid(320, 180, color.RGBA{160, 160, 160, 255}))
	answer.Store("No. The porch is empty.")
	cam.tick(ctx, w)
	if atomic.LoadInt32(&asks) != 2 || out.n() != 1 {
		t.Fatalf("asks=%d notes=%d, want 2/1", asks, out.n())
	}
	// frame and answer change: notify with the previous answer
	frame.Store(solid(320, 180, color.RGBA{20, 20, 20, 255}))
	answer.Store("Yes, a person is at the door.")
	cam.tick(ctx, w)
	if out.n() != 2 || !strings.Contains(out.msgs[1], "was: No") {
		t.Fatalf("notes=%v", out.msgs)
	}
}

func TestWatchOneImageRequestInFlight(t *testing.T) {
	var frame atomic.Value
	frame.Store(solid(320, 180, color.RGBA{90, 90, 90, 255}))
	var hits int32
	var cur, peak int32
	release := make(chan struct{})
	cam := NewCamera(haServer(t, &frame, &hits), func(q string, jpg []byte) (string, error) {
		n := atomic.AddInt32(&cur, 1)
		for {
			p := atomic.LoadInt32(&peak)
			if n <= p || atomic.CompareAndSwapInt32(&peak, p, n) {
				break
			}
		}
		<-release
		atomic.AddInt32(&cur, -1)
		return "No.", nil
	})
	var out sink
	cam.Notify = out.add
	cams, _ := cam.Cameras(context.Background())
	w := &watchState{cam: cams[0], question: "q"}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); _, _ = cam.Look(context.Background(), "front door", "x") }()
	for atomic.LoadInt32(&cur) == 0 {
		time.Sleep(time.Millisecond)
	}
	// a watch tick while a look is in flight skips instead of queueing
	if !cam.tick(context.Background(), w) {
		t.Fatal("busy gate must not end the watch")
	}
	if atomic.LoadInt32(&peak) != 1 || w.asked {
		t.Fatalf("peak=%d asked=%v", peak, w.asked)
	}
	close(release)
	wg.Wait()
}

func TestWatchStartStop(t *testing.T) {
	var frame atomic.Value
	frame.Store(solid(320, 180, color.RGBA{90, 90, 90, 255}))
	var hits int32
	cam := NewCamera(haServer(t, &frame, &hits), func(string, []byte) (string, error) { return "No.", nil })
	var out sink
	cam.Notify = out.add
	if _, err := cam.StartWatch(context.Background(), "front door", "", 0); err == nil {
		t.Fatal("watch without a question must fail")
	}
	msg, err := cam.StartWatch(context.Background(), "front door", "is anyone at the door?", time.Second)
	if err != nil || !strings.Contains(msg, "every 5s") {
		t.Fatalf("%q %v (interval is floored to 5s)", msg, err)
	}
	for i := 0; i < 200 && out.n() == 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if out.n() != 1 || !strings.Contains(cam.WatchStatus(), "Front Door") {
		t.Fatalf("notes=%v status=%s", out.msgs, cam.WatchStatus())
	}
	if !cam.StopWatch() || cam.StopWatch() {
		t.Fatal("stop should succeed once")
	}
	if !strings.Contains(cam.WatchStatus(), "No camera watch") {
		t.Fatal(cam.WatchStatus())
	}
}
