package host

import (
	"slices"

	"github.com/ollupi/ollupi/app"
	"github.com/ollupi/ollupi/tool/builtin/ask"
	"github.com/ollupi/ollupi/tool/builtin/conversations"
	"github.com/ollupi/ollupi/tool/builtin/cronjobs"
	"github.com/ollupi/ollupi/tool/builtin/hub"
	"github.com/ollupi/ollupi/tool/builtin/loader"
	memorytool "github.com/ollupi/ollupi/tool/builtin/memory"
	"github.com/ollupi/ollupi/tool/builtin/outputs"
	"github.com/ollupi/ollupi/tool/builtin/plan"
	"github.com/ollupi/ollupi/tool/builtin/skills"
	"github.com/ollupi/ollupi/tool/builtin/subagent"
	"github.com/ollupi/ollupi/tool/builtin/web"
	"github.com/ollupi/ollupi/tool/kit"
)

// Register all providers before constructing the app. Bind the providers
// that call back into it before any scheduler or gateway starts.
func (h *Host) builtins(cfg Config, commands kit.Provider) ([]kit.Provider, func(*app.App)) {
	st := h.Store
	hubTools := &hub.Provider{St: st}
	builtins := append(slices.Clone(cfg.Tools), commands, plan.Provider{}, ask.Provider{}, loader.Provider{}, subagent.Provider{},
		conversations.New(st), outputs.New(st), memorytool.New(h.memories), web.New(h.envs.In), skills.New(st, h.envs.In))
	if cfg.Hub {
		builtins = append(builtins, hubTools)
	}
	builtins = append(builtins, cronjobs.New(st, h.cal))
	return builtins, func(a *app.App) {
		hubTools.App = a
	}
}
