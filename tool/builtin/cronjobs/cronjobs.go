package cronjobs

import (
	"context"
	"fmt"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/cron"
	"github.com/ollupi/ollupi/store"
	"github.com/ollupi/ollupi/tool"
	"github.com/ollupi/ollupi/tool/kit"
)

const (
	createTool = "create_scheduled_job"
	deleteTool = "delete_scheduled_job"
	pauseTool  = "pause_scheduled_job"
	listTool   = "list_scheduled_jobs"
)

type Provider struct {
	st  store.Store
	cal cron.Calendar
}

func New(st store.Store, cal cron.Calendar) Provider {
	return Provider{st: st, cal: cal}
}

func (Provider) Name() (string, string) {
	return agent.CronProvider, "Scheduled jobs: messages sent to this conversation later, on a cron schedule, repeatedly or a set number of times."
}

type createArgs struct {
	Name   string `json:"name" jsonschema:"Short job name, unique in this conversation, e.g. daily-market-report."`
	Spec   string `json:"spec" jsonschema:"5-field cron expression (minute hour day-of-month month day-of-week), or @hourly/@daily/@weekly/@monthly/@yearly."`
	Prompt string `json:"prompt" jsonschema:"The message sent at each run, as the user would write it."`
	Times  *int   `json:"times,omitempty" jsonschema:"How many times the job runs before it ends. Leave it out to repeat until deleted. For a job that runs once, give a spec naming its date and time (minute hour day-of-month month *) and times 1."`
}

func (createArgs) Constrain(s *jsonschema.Schema) {
	s.Properties["name"].Pattern = cron.NamePattern.String()
	s.Properties["prompt"].MinLength, s.Properties["prompt"].MaxLength = jsonschema.Ptr(1), jsonschema.Ptr(cron.MaxPromptRunes)
	s.Properties["times"].Minimum = jsonschema.Ptr(1.0)
}

type pauseArgs struct {
	Name   string `json:"name" jsonschema:"Exact name from list_scheduled_jobs."`
	Paused bool   `json:"paused" jsonschema:"true to pause, false to resume."`
}

type nameArgs struct {
	Name string `json:"name" jsonschema:"Exact name from list_scheduled_jobs."`
}

func (p Provider) Tools(context.Context) ([]kit.Spec, error) {
	return []kit.Spec{
		{
			Name:        createTool,
			Annotations: tool.Annotations{DestructiveHint: new(false), OpenWorldHint: new(false)},
			Description: fmt.Sprintf("Schedule a job in this conversation: at each time the cron schedule names (timezone %s), "+
				"prompt is sent here as a new message and you work on it with this conversation's history, project, and settings. "+
				"If a turn is still running then, the message waits as the next turn. "+
				"With times, the job ends after that many runs; a spec has no year, so a one-time job must name a date still ahead.",
				p.cal.Location),
			InputSchema: kit.InputSchema[createArgs](),
		},
		{
			Name:        pauseTool,
			Description: "Pause or resume a scheduled job of this conversation. A resumed job runs next at its next scheduled time.",
			Annotations: tool.Annotations{DestructiveHint: new(false), OpenWorldHint: new(false)},
			InputSchema: kit.InputSchema[pauseArgs](),
		},
		{
			Name:        deleteTool,
			Description: "Delete a scheduled job of this conversation by name.",
			Annotations: tool.Annotations{DestructiveHint: new(true), OpenWorldHint: new(false)},
			InputSchema: kit.InputSchema[nameArgs](),
		},
		{
			Name:        listTool,
			Description: "List the scheduled jobs of this conversation with their next run time.",
			Annotations: tool.Annotations{ReadOnlyHint: true, OpenWorldHint: new(false)},
			InputSchema: kit.InputSchema[struct{}](),
		},
	}, nil
}

type listedJob struct {
	Name    string     `json:"name"`
	Spec    string     `json:"spec"`
	Prompt  string     `json:"prompt"`
	Times   *int       `json:"times,omitempty"`
	Runs    int        `json:"runs"`
	Paused  bool       `json:"paused"`
	NextRun time.Time  `json:"nextRun"`
	LastRun *time.Time `json:"lastRun,omitempty"`
}

func shown(j store.CronJobView) listedJob {
	return listedJob{Name: j.Name, Spec: j.Spec, Prompt: j.Prompt, Times: j.Times, Runs: j.Runs, Paused: j.Paused, NextRun: j.NextRun, LastRun: j.LastRun}
}

func (p Provider) Invoke(ctx context.Context, c tool.Call) (kit.Result, error) {
	var job store.CronJobView
	var out any
	var err error
	switch c.Tool {
	case createTool:
		args, _ := kit.DecodeArguments[createArgs](c.Arguments)
		err = p.update(ctx, c, func(tx store.Tx, th store.Thread) (err error) {
			job, err = cron.Create(tx, p.cal, th, cron.Draft{Name: args.Name, Spec: args.Spec, Prompt: args.Prompt, Times: args.Times}, time.Now().UTC())
			return err
		})
		out = shown(job)
	case pauseTool:
		args, _ := kit.DecodeArguments[pauseArgs](c.Arguments)
		err = p.update(ctx, c, func(tx store.Tx, th store.Thread) (err error) {
			job, err = cron.Pause(tx, p.cal, th, args.Name, args.Paused, time.Now().UTC())
			return err
		})
		out = shown(job)
	case deleteTool:
		args, _ := kit.DecodeArguments[nameArgs](c.Arguments)
		err = p.update(ctx, c, func(tx store.Tx, th store.Thread) error { return cron.Delete(tx, th, args.Name) })
		out = map[string]string{"deleted": args.Name}
	case listTool:
		var jobs []store.CronJobView
		err = p.st.Read(ctx, func(r store.Reader) (err error) { jobs, err = r.CronJobs(c.User, c.Thread); return err })
		listed := []listedJob{}
		for _, j := range jobs {
			listed = append(listed, shown(j))
		}
		out = map[string]any{"jobs": listed}
	default:
		return kit.Result{}, fmt.Errorf("cronjobs: unknown tool %q", c.Tool)
	}
	if err != nil {
		return kit.Result{}, err
	}
	return kit.Result{Output: out}, nil
}

func (p Provider) update(ctx context.Context, c tool.Call, change func(tx store.Tx, th store.Thread) error) error {
	return p.st.Update(ctx, func(tx store.Tx) error {
		th, err := tx.Thread(c.Thread)
		if err != nil {
			return err
		}
		return change(tx, th)
	})
}
