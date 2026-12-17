package host

import (
	"slices"

	"github.com/0xfakeSpike/ollupi/app"
	"github.com/0xfakeSpike/ollupi/tool/builtin/ask"
	"github.com/0xfakeSpike/ollupi/tool/builtin/conversations"
	"github.com/0xfakeSpike/ollupi/tool/builtin/cronjobs"
	"github.com/0xfakeSpike/ollupi/tool/builtin/hub"
	"github.com/0xfakeSpike/ollupi/tool/builtin/loader"
	memorytool "github.com/0xfakeSpike/ollupi/tool/builtin/memory"
	"github.com/0xfakeSpike/ollupi/tool/builtin/outputs"
	"github.com/0xfakeSpike/ollupi/tool/builtin/plan"
	"github.com/0xfakeSpike/ollupi/tool/builtin/radar"
	"github.com/0xfakeSpike/ollupi/tool/builtin/skills"
	"github.com/0xfakeSpike/ollupi/tool/builtin/subagent"
	"github.com/0xfakeSpike/ollupi/tool/builtin/web"
	"github.com/0xfakeSpike/ollupi/tool/kit"
)

// Register all providers before constructing the app. Bind the providers
// that call back into it before any scheduler or gateway starts.
func (h *Host) builtins(cfg Config, commands kit.Provider) ([]kit.Provider, func(*app.App)) {
	st := h.Store
	radarTools := &radar.Provider{}
	hubTools := &hub.Provider{St: st}
	builtins := append(slices.Clone(cfg.Tools), commands, radarTools, plan.Provider{}, ask.Provider{}, loader.Provider{}, subagent.Provider{},
		outputs.New(st), memorytool.New(st), web.New(h.envs.In), skills.New(st, h.envs.In), radar.Reviews{Provider: conversations.New(st)})
	if cfg.Hub {
		builtins = append(builtins, hubTools)
	}
	builtins = append(builtins, cronjobs.New(st, h.cal))
	return builtins, func(a *app.App) {
		hubTools.App = a
		radarTools.App = a
	}
}
