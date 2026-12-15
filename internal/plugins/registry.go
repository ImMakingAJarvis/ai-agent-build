// Package plugins is the registry of the plugins plugind runs: one
// package under this one per plugin, and All() lists them. It is
// deliberately empty until the first plugin card lands (plg-6), so the
// service ships and serves /healthz, /plugins and /metrics before any
// plugin exists; each later plugin appends its package to All().
package plugins

import "github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"

// All returns every registered plugin, in the order Status reports.
func All() []plugin.Plugin { return nil }