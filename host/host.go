package host

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"

	"github.com/ollupi/ollupi/account"
	"github.com/ollupi/ollupi/app"
	"github.com/ollupi/ollupi/blob"
	"github.com/ollupi/ollupi/cron"
	"github.com/ollupi/ollupi/device"
	"github.com/ollupi/ollupi/environment"
	"github.com/ollupi/ollupi/extract"
	"github.com/ollupi/ollupi/gateway"
	"github.com/ollupi/ollupi/memory/local"
	"github.com/ollupi/ollupi/pkg/llm"
	"github.com/ollupi/ollupi/pkg/sandbox"
	"github.com/ollupi/ollupi/policy"
	"github.com/ollupi/ollupi/products"
	"github.com/ollupi/ollupi/run"
	"github.com/ollupi/ollupi/schedule"
	"github.com/ollupi/ollupi/store"
	"github.com/ollupi/ollupi/store/sqlite"
	"github.com/ollupi/ollupi/tool/builtin/workspace"
	"github.com/ollupi/ollupi/tool/kit"
	"github.com/ollupi/ollupi/tool/mcp"
	"github.com/ollupi/ollupi/usage"
	"github.com/ollupi/ollupi/workspace/history"
	"golang.org/x/sync/errgroup"
)

const (
	defaultSlots         = 32
	defaultRunLimit      = 4 * time.Hour
	defaultTaskSlots     = 100
	defaultUserTaskSlots = 100
	defaultTaskLimit     = time.Hour
)

type Config struct {
	Home   string
	Name   string
	Prompt string
	// Dial makes the client of each model; nil calls the provider's API.
	Dial Dial
	// ClientFor, when set, picks the client a user's call goes through
	// instead of the catalog's, as a deployment that bills each user's own
	// account would.
	ClientFor   func(user, connection string) (llm.Client, error)
	AllTools    bool // Explicit baseline for scripted clients that do not discover tools.
	Tools       []kit.Provider
	Hub         bool
	OptIn       []string
	Allowlist   []string
	Permissions policy.Settings
	// Sandboxes are the providers a user's environments are sandboxes of,
	// by id: this machine, a cloud's. Sandbox names the one every user's
	// first environment is a sandbox of.
	Sandboxes map[string]sandbox.Provider
	Sandbox   string
	// Commands is how commands run in every environment: timeouts and the
	// commands never run.
	Commands  workspace.Config
	Slots     int
	UserSlots int
	RunLimit  time.Duration
	// TaskSlots and UserTaskSlots bound foreground and background tools together.
	TaskSlots     int
	UserTaskSlots int
	TaskLimit     time.Duration
	Location      *time.Location
	Gateway       *gateway.Options
}

type Host struct {
	Store store.Store
	App   *app.App
	Users *mcp.Users
	// Devices are the users' devices connected to the gateway now, which run
	// the tools they declare, as the app's browser.
	Devices *device.Registry

	models    *models
	envs      *environment.Boxes
	scheduler *schedule.Scheduler
	tasks     *schedule.Scheduler
	extractor *extract.Extractor
	memories  *local.Service
	usage     *usage.Recorder
	cal       cron.Calendar
	Gateway   *gateway.Server
}

func New(ctx context.Context, cfg Config) (*Host, error) {
	if strings.TrimSpace(cfg.Name) == "" {
		return nil, errors.New("host: a name is required")
	}
	cfg.Permissions.ApprovalPolicy = cmp.Or(cfg.Permissions.ApprovalPolicy, string(policy.OnRequest))
	if err := cfg.Permissions.Check(); err != nil {
		return nil, fmt.Errorf("host: the permissions: %w", err)
	}
	st, err := sqlite.Open(cfg.Home)
	if err != nil {
		return nil, err
	}
	modelSet, err := newModels(ctx, st, cfg.Dial, cfg.ClientFor)
	if err != nil {
		st.Close()
		return nil, err
	}
	envs, err := environment.New(st, cfg.Sandboxes, cfg.Sandbox)
	if err != nil {
		modelSet.close()
		st.Close()
		return nil, fmt.Errorf("host: %w", err)
	}
	files := blob.Dir(filepath.Join(cfg.Home, "attachments"))
	commands, err := workspace.New(workspace.Options{Config: cfg.Commands, Boxes: envs.In, SavePreview: app.PreviewSaver(files)})
	if err != nil {
		envs.Close()
		modelSet.close()
		st.Close()
		return nil, fmt.Errorf("host: %w", err)
	}

	h := &Host{Store: st, memories: local.New(st, cfg.Home), models: modelSet, envs: envs, cal: cron.NewCalendar(cmp.Or(cfg.Location, time.Local))}
	builtins, bind := h.builtins(cfg, commands)
	h.Devices = device.New()
	h.Users = mcp.NewUsers(ctx, mcp.Client{Name: cfg.Name, Version: version()}, st, envs.In, h.Devices, builtins...)
	h.App = app.New(st, modelSet, h.Users.Tools, h.Users.Statuses, envs, files, h.cal, cfg.Permissions, cfg.Hub)
	if err := h.App.ClearUploads(ctx); err != nil {
		slog.Warn("host: the uploads of an earlier run are left in the store", "error", err)
	}
	h.usage = usage.New(st)
	bind(h.App)
	hist := history.New(st, envs.In)
	lifecycle := turnLifecycle{rec: hist}
	ending := &turnEnd{st: st, lifecycle: lifecycle, prepare: h.App.PrepareWorkspace}
	h.App.SetBeforeEnd(ending.BeforeEnd)
	runner := run.New(st, modelSet, h.Users.Tools, files,
		run.Deployment{Memory: h.memories, AllTools: cfg.AllTools || os.Getenv("OLLUPI_TOOL_MODE") == "all", Profile: products.Profile{}, Name: cfg.Name, Prompt: cfg.Prompt, Permissions: cfg.Permissions, Allowlist: cfg.Allowlist, OptIn: cfg.OptIn,
			Environment: h.describe, PrepareWorkspace: h.App.PrepareWorkspace, Lifecycle: lifecycle, Devices: h.Devices})
	pool := &schedule.ToolPool{}
	h.tasks = schedule.New(st, schedule.Tools(runner.Task, pool), cmp.Or(cfg.TaskSlots, defaultTaskSlots),
		cmp.Or(cfg.UserTaskSlots, defaultUserTaskSlots), cmp.Or(cfg.TaskLimit, defaultTaskLimit))
	threads := schedule.Agents(runner, modelSet.resolve, pool)
	threads.BeforeEnd = ending.BeforeEnd
	slots := cmp.Or(cfg.Slots, defaultSlots)
	h.scheduler = schedule.New(st, threads, slots, cmp.Or(cfg.UserSlots, slots), cmp.Or(cfg.RunLimit, defaultRunLimit))
	h.extractor = extract.New(st, modelSet.memory, modelSet.learningClient, "")
	h.App.SetMemorySearch(h.memories.PrepareLibrarySearch)
	h.App.SetMemoryReviewer(h.extractor.RequestReview)
	if cfg.Gateway != nil {
		opts := *cfg.Gateway
		opts.Devices = h.Devices
		if h.Gateway, err = gateway.NewServer(h.App, st.Feed(), opts); err != nil {
			h.Close()
			return nil, err
		}
	}
	return h, nil
}

func (h *Host) Run(ctx context.Context) error {
	g, ctx := errgroup.WithContext(ctx)
	g.Go(func() error { return h.scheduler.Run(ctx) })
	g.Go(func() error { return h.tasks.Run(ctx) })
	g.Go(func() error { return cron.Run(ctx, h.Store, h.cal, h.App.Scheduled) })
	g.Go(func() error { return h.usage.Run(ctx) })
	g.Go(func() error { return h.extractor.Run(ctx) })
	g.Go(func() error { return h.memories.Run(ctx) })
	g.Go(func() error { return h.App.ExpireDeviceCalls(ctx) })
	err := g.Wait()
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

func (h *Host) Close() error {
	h.App.CloseTerminals()
	h.models.close()
	return errors.Join(h.Users.Close(), h.envs.Close(), h.Store.Close())
}

// describe says where a conversation's commands and files are, for its
// system prompt.
func (h *Host) describe(ctx context.Context, user, id string, fullAccess bool) (string, error) {
	var env account.Environment
	err := h.Store.Read(ctx, func(r store.Reader) (err error) { env, err = r.Environment(user, id); return err })
	if err != nil {
		return "", err
	}
	box, err := h.envs.In(ctx, user, env.ID)
	if err != nil {
		return "", err
	}
	return workspace.Describe(env.Name, box, fullAccess), nil
}

func version() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "unknown"
}

// SchedulerStats exposes the agent and background task queues independently.
func (h *Host) SchedulerStats() (agents, tasks schedule.Stats) {
	return h.scheduler.Stats(), h.tasks.Stats()
}
