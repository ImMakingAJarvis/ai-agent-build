// plane-sync is the outward Plane syncer (ELR-1, M9.2e): it consumes the
// loop's task-lifecycle events on its own durable plane.sync queue
// (bound loop.events.#, internal/queue/planesync.go) and writes them to
// Plane — create the item on task.submitted, move it to In Progress on
// task.ready and to Done (or Blocked on a failed task.done), and post
// "plane-sync: "-prefixed comments on user.message and the task.done
// summary. Plane is an event-synced UI, not the source of truth and not
// on the hot path: the loop never waits on a Plane write, and the echo
// guard (the listener writes as the bot; its comments carry the prefix
// the inbound filter skips) keeps the sync from feeding back on itself.
//
// Environment (from ~/.config/jarvis/agent.env):
//
//	PLANE_URL       Plane base URL (required)
//	PLANE_API_KEY   v1 API key (required; the Jarvis bot key)
//	PLANE_WORKSPACE workspace slug (default "jarvis")
//	PLANE_PROJECT   project id or identifier the items are created in
//	                (default "AAB")
//	PLANE_EPIC_ITEM optional default parent work item (the epic); a
//	                task.submitted payload's "epic" field overrides it
//	RABBITMQ_URL    broker URL (default amqp://guest:guest@localhost:5672)
//	PLANE_SYNC_MAP  job-to-item map file (default
//	                ~/.local/share/jarvis/plane-sync/map.json)
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/plane"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planesync"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func defaultMapPath() string {
	home, _ := os.UserHomeDir()
	return home + "/.local/share/jarvis/plane-sync/map.json"
}

// retry is the period for the broker-connect, broker-reconnect and
// Plane-reachability waits.
const retry = 30 * time.Second

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil)).With("service", "plane-sync")
	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	planeURL := strings.TrimSpace(os.Getenv("PLANE_URL"))
	apiKey := strings.TrimSpace(os.Getenv("PLANE_API_KEY"))
	if planeURL == "" || apiKey == "" {
		return errors.New("PLANE_URL and PLANE_API_KEY must be set")
	}
	workspace := envOr("PLANE_WORKSPACE", "jarvis")
	projectRef := envOr("PLANE_PROJECT", "AAB")
	epicItem := strings.TrimSpace(os.Getenv("PLANE_EPIC_ITEM"))
	mapPath := envOr("PLANE_SYNC_MAP", defaultMapPath())

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// The broker may be down at startup: retry until it is up. plane.sync
	// is durable, so events published while we are down are held on the
	// broker and consumed when we connect — waiting loses nothing.
	var qconn *queue.Conn
	for {
		var err error
		qconn, err = queue.NewConn()
		if err == nil {
			break
		}
		log.Warn("rabbitmq unavailable, retrying", "err", err)
		if err := wait(ctx, retry); err != nil {
			return err
		}
	}
	defer qconn.Close()

	// MaxRateAttempts 1: a 429 surfaces at once as *plane.APIError and the
	// Syncer's own bounded backoff (retryPlane, m9-2d) rides it out.
	client, err := plane.New(plane.Config{
		BaseURL: planeURL, APIKey: apiKey, Workspace: workspace, MaxRateAttempts: 1,
	})
	if err != nil {
		return err
	}

	// The work-item API takes the project id; the env carries an id or an
	// identifier, resolved the way plane-bridge resolves its watch list.
	// Retried until Plane answers — a Plane outage at boot must not kill
	// the service (the queue holds the events meanwhile).
	projectID, err := resolveProject(ctx, log, client, workspace, projectRef)
	if err != nil {
		return err
	}

	syncer := planesync.New(planesync.Config{
		Conn: qconn, Plane: client, Project: projectID,
		EpicItem: epicItem, MapPath: mapPath, Log: log,
		OnDeadLetter: deadLetterReporter(log),
	})
	log.Info("plane-sync starting", "board", planeURL, "workspace", workspace,
		"project", projectID, "epic_item", epicItem, "map", mapPath)

	// Consume for the life of the service. SIGTERM cancels ctx and Run
	// returns nil. A dead broker instead closes the delivery channel and
	// Run returns an error: reconnect and consume again — plane.sync is
	// durable and Apply is idempotent per event id, so a redelivery is
	// safe.
	for {
		err := syncer.Run(ctx)
		if ctx.Err() != nil {
			log.Info("plane-sync stopped")
			return nil
		}
		if err == nil {
			err = errors.New("consumer stopped without an error")
		}
		log.Warn("plane.sync consumer stopped, reconnecting", "err", err)
		if err := wait(ctx, retry); err != nil {
			return err
		}
		if err := qconn.Reconnect(); err != nil {
			log.Warn("rabbitmq reconnect failed, retrying", "err", err)
			continue
		}
		log.Info("rabbitmq reconnected; plane.sync consumer live again")
	}
}

// resolveProject finds the project by id or identifier and returns its id,
// retrying every retry period until Plane answers.
func resolveProject(ctx context.Context, log *slog.Logger, client *plane.Client, workspace, ref string) (string, error) {
	for {
		id, err := lookupProject(client, workspace, ref)
		if err == nil {
			return id, nil
		}
		log.Warn("plane project not resolved, retrying", "project", ref, "err", err)
		if err := wait(ctx, retry); err != nil {
			return "", err
		}
	}
}

// lookupProject is one resolution attempt (id or identifier, the latter
// case-insensitive — the same match plane-bridge uses for its watch list).
// The call has no context of its own: the plane client's transport
// timeout bounds it, and the retry loop's wait is ctx-bound.
func lookupProject(client *plane.Client, workspace, ref string) (string, error) {
	projects, err := client.ListProjects(context.Background())
	if err != nil {
		return "", fmt.Errorf("listing projects: %w", err)
	}
	for _, p := range projects {
		if p.ID == ref || strings.EqualFold(p.Identifier, ref) {
			return p.ID, nil
		}
	}
	return "", fmt.Errorf("project %q not found in workspace %s", ref, workspace)
}

// wait sleeps d unless ctx is done first (which returns ctx.Err()).
func wait(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
