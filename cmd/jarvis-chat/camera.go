// HERMES-2: the owner's camera commands. The brain (Qwen4, vision on) reads
// the frames; see internal/hermes/camera.go.
//
//	!cameras                              list the house cameras
//	!look <camera> [question]             one frame, one answer
//	!watch <camera> [every N[s|m]] <q>    answer changes -> a DM; one watch
//	!watch stop | !watch                  stop / status
//
// and in plain language: "what do you see on camera front door".
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/hermes"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/models"
)

// newCameraService wires the look/watch service to the brain. Image requests
// go straight to the engine (not the runtime, not the iGPU helper — they do
// not read pictures), pinned to the chat slot so a round on the work slot is
// not disturbed; the service's gate keeps it to one request at a time.
func newCameraService(modelName string) *hermes.Camera {
	eng := models.NewClient()
	slot := models.ChatSlotFromEnv()
	cam := hermes.NewCamera(hermes.HAFromEnv(), func(question string, jpg []byte) (string, error) {
		return eng.ChatImage(modelName, hermes.LookSystemPrompt, question, jpg, slot)
	})
	cam.Logf = log.Printf
	return cam
}

// handleCameraCmd handles the camera commands and the plain-language camera
// question. It reports whether it consumed the message.
func handleCameraCmd(d sender, cam *hermes.Camera, content string) bool {
	if cam == nil {
		return false
	}
	reply := func(text string) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = d.Notify(ctx, text)
	}
	work := func(fn func(ctx context.Context) (string, error)) {
		_ = d.Typing()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		out, err := fn(ctx)
		if err != nil {
			out = "Camera: " + err.Error()
		}
		reply(out)
	}

	if _, ok := cutCmdPrefix(content, "!cameras"); ok {
		work(func(ctx context.Context) (string, error) {
			cams, err := cam.Cameras(ctx)
			if err != nil {
				return "", err
			}
			return "Cameras: " + hermes.CameraNames(cams), nil
		})
		return true
	}
	if rest, ok := cutCmdPrefix(content, "!look"); ok {
		work(func(ctx context.Context) (string, error) {
			cams, err := cam.Cameras(ctx)
			if err != nil {
				return "", err
			}
			c, q, err := hermes.SplitCameraArgs(rest, cams)
			if err != nil {
				return "", err
			}
			return cam.Look(ctx, c.Entity, q)
		})
		return true
	}
	if rest, ok := cutCmdPrefix(content, "!watch"); ok {
		switch strings.ToLower(strings.TrimSpace(rest)) {
		case "stop", "off":
			if cam.StopWatch() {
				reply("Camera watch stopped.")
			} else {
				reply("No camera watch was running.")
			}
		case "":
			reply(cam.WatchStatus())
		default:
			work(func(ctx context.Context) (string, error) {
				cams, err := cam.Cameras(ctx)
				if err != nil {
					return "", err
				}
				c, after, err := hermes.SplitCameraArgs(rest, cams)
				if err != nil {
					return "", err
				}
				iv, q := hermes.ParseEvery(after)
				if iv == 0 {
					iv = hermes.WatchIntervalFromEnv()
				}
				return cam.StartWatch(ctx, c.Entity, q, iv)
			})
		}
		return true
	}

	// Plain language. Only when a camera is named, so ordinary chat that
	// mentions "camera" still goes to the brain as text.
	if strings.HasPrefix(content, "!") {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	cams, err := cam.Cameras(ctx)
	cancel()
	if err != nil {
		return false
	}
	c, q, ok := hermes.CameraIntent(content, cams)
	if !ok {
		return false
	}
	work(func(ctx context.Context) (string, error) { return cam.Look(ctx, c.Entity, q) })
	return true
}

// stdoutSender prints replies instead of sending them to Discord.
type stdoutSender struct{}

func (stdoutSender) Notify(_ context.Context, t string) error { fmt.Println(t); return nil }
func (stdoutSender) Typing() error                            { return nil }

// cameraCheck implements -camera-check: the daemon's camera handler with a
// stdout sender. Exit 0 = the message was handled, 1 = it was not.
func cameraCheck(msg string) int {
	model := os.Getenv("LOCAL_MODEL")
	if model == "" {
		model = defaultModel
	}
	if !handleCameraCmd(stdoutSender{}, newCameraService(model), msg) {
		log.Printf("camera-check: %q is not a camera command", msg)
		return 1
	}
	return 0
}
