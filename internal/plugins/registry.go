// Package plugins is the explicit registry of plugin instances (plg-1,
// docs/work-board/plugins-plan.md): registration is one list, no init()
// magic, so grep finds every plugin plugind runs.
package plugins

import (
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugins/echo"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugins/messageboard"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugins/reviewbot"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugins/reviewsettle"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugins/weeklyaudit"
)

// All returns every registered plugin, in the order plugind starts them.
func All() []plugin.Plugin {
	return []plugin.Plugin{
		echo.New(),
		messageboard.New(),
		reviewbot.New(),
		reviewsettle.New(),
		weeklyaudit.New(),
	}
}
