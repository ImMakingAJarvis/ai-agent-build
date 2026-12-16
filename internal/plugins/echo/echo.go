// Package echo is the probe plugin of the plugin system (plg-6,
// docs/work-board/plugins-plan.md): it listens on plugin.echo.ping and
// publishes plugin.echo.pong with the configured prefix, the same way
// cap-echo probes the capability workers. A ping that comes back as a
// pong proves the host binds, delivers, resolves settings and publishes.
package echo

import (
	"context"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

// ID is the plugin's manifest id: the queue plugin.echo, the settings
// key and specs/plugin-echo.md.
const ID = "echo"

// Plugin answers pings with pongs. It holds no state.
type Plugin struct{}

// New returns the echo plugin instance.
func New() Plugin { return Plugin{} }

// Manifest declares the probe: one string setting, prefix, default
// "pong"; enabled until Nathan switches it off; one delivery at a time;
// 30 s per delivery.
func (Plugin) Manifest() plugin.Manifest {
	return plugin.Manifest{
		ID:      ID,
		Name:    "Echo",
		Summary: "probe plugin: pings come back as pongs, proving the host is alive",
		Listens: []string{"plugin.echo.ping"},
		Settings: []plugin.Field{
			{
				Key:     "prefix",
				Label:   "Prefix",
				Help:    "value echoed back in the pong's prefix field",
				Type:    plugin.TypeString,
				Default: "pong",
			},
		},
		DefaultEnabled: true,
		Concurrency:    plugin.DefaultConcurrency,
		Timeout:        plugin.DefaultTimeout,
	}
}

// Handle decodes the queue.Event that arrived on plugin.echo.ping and
// publishes plugin.echo.pong carrying the ping's id and the resolved
// prefix. A delivery whose body is not an event is an error (the host
// retries it, then dead-letters it — a malformed probe is worth seeing).
// A failed publish is logged, not returned: events are fire-and-forget
// (internal/queue/events.go), and the pong is the whole effect.
func (Plugin) Handle(ctx context.Context, d plugin.Delivery, env plugin.Env) error {
	prefix, err := env.Values().String("prefix")
	if err != nil {
		return err
	}
	in, err := queue.DecodeEvent(d.Body)
	if err != nil {
		return err
	}
	pingID, _ := in.Data["id"].(string)
	pong := queue.PluginEvent(ID, "pong", map[string]any{
		"ping_id": pingID,
		"prefix":  prefix,
	})
	if err := env.Publish(ctx, pong); err != nil {
		env.Log().Error("echo: publish pong", "err", err, "ping_id", pingID)
	}
	return nil
}

var _ plugin.Plugin = Plugin{}
