// Package device keeps the user's devices that are connected now and the
// tools each says it runs, as the app's built-in browser. A device declares
// its tools when it connects and they last as long as it stays: the
// registry is what this process heard, nothing is stored. A call of such a
// tool does not reach the device from here: it waits in the conversation
// until the device picks it up and answers over the gateway (run, app).
package device

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"sync"

	"github.com/0xfakeSpike/ollupi/policy"
	"github.com/0xfakeSpike/ollupi/tool"
	"github.com/0xfakeSpike/ollupi/tool/kit"
)

// Device is one of the user's devices, as it named itself when it
// connected, with the tools it runs.
type Device struct {
	// ID stays the same across the device's connections; Name is what people
	// see it by.
	ID        string
	Name      string
	Providers []Provider
}

// Provider is a set of a device's tools, as the agent sees it.
type Provider struct {
	ID          string
	Description string
	Tools       []Tool
}

// Tool is one tool a device runs.
type Tool struct {
	Name        string
	Description string
	InputSchema map[string]any
	Annotations tool.Annotations
	// Describe asks the device what a call would touch before the call is
	// judged; the description is the call's permission content.
	Describe bool
	// Files are the arguments that name files in the caller's environment,
	// which the device may then read.
	Files []string
}

var name = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// Check says whether a device's declaration can be taken: names a tool can
// have, schemas that resolve, nothing declared twice.
func (d Device) Check() error {
	if !name.MatchString(d.ID) {
		return fmt.Errorf("device: %q is not a device id", d.ID)
	}
	providers, tools := map[string]bool{}, map[string]bool{}
	for _, p := range d.Providers {
		if !name.MatchString(p.ID) || providers[p.ID] {
			return fmt.Errorf("device: provider %q is not a name, or is declared twice", p.ID)
		}
		providers[p.ID] = true
		for _, t := range p.Tools {
			if !name.MatchString(t.Name) || tools[t.Name] {
				return fmt.Errorf("device: tool %q is not a name, or is declared twice", t.Name)
			}
			tools[t.Name] = true
			if _, err := kit.ResolveSchema(t.InputSchema); err != nil {
				return fmt.Errorf("device: tool %q: %w", t.Name, err)
			}
		}
	}
	return nil
}

// Registry is the devices connected to this process, by user.
type Registry struct {
	mu      sync.Mutex
	clock   uint64
	version map[string]uint64
	users   map[string][]*online
}

type online struct {
	Device
	// at orders the connections: a later one wins where two declare a tool.
	at uint64
}

func New() *Registry {
	return &Registry{version: map[string]uint64{}, users: map[string][]*online{}}
}

// Connect keeps d as one of user's devices until leave is called. A device
// connected twice, as two windows of the app, is there while either is.
func (r *Registry) Connect(user string, d Device) (leave func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.clock++
	o := &online{Device: d, at: r.clock}
	r.users[user] = append(r.users[user], o)
	r.version[user]++
	var once sync.Once
	return func() {
		once.Do(func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.users[user] = slices.DeleteFunc(r.users[user], func(x *online) bool { return x == o })
			if len(r.users[user]) == 0 {
				delete(r.users, user)
			}
			r.version[user]++
		})
	}
}

// Version changes whenever one of user's devices connects or leaves.
func (r *Registry) Version(user string) uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.version[user]
}

// Name is what a connected device of user calls itself; ok is false when it
// is not connected.
func (r *Registry) Name(user, id string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, o := range r.users[user] {
		if o.ID == id {
			return o.Name, true
		}
	}
	return "", false
}

// Pick is the connected device of user that is to run tool: the first of
// prefer that is connected and declares it, else the one that connected
// last of those that do. ok is false when none does.
func (r *Registry) Pick(user, toolName string, prefer ...string) (id, deviceName string, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	declaring := r.declaring(user, toolName)
	for _, want := range prefer {
		for _, o := range declaring {
			if want != "" && o.ID == want {
				return o.ID, o.Name, true
			}
		}
	}
	if len(declaring) == 0 {
		return "", "", false
	}
	last := declaring[len(declaring)-1]
	return last.ID, last.Name, true
}

// declaring are user's connections that declare the tool, earliest first.
func (r *Registry) declaring(user, toolName string) []*online {
	var out []*online
	for _, o := range r.users[user] {
		if _, ok := o.find(toolName); ok {
			out = append(out, o)
		}
	}
	return out
}

func (o *online) find(toolName string) (Tool, bool) {
	for _, p := range o.Providers {
		for _, t := range p.Tools {
			if t.Name == toolName {
				return t, true
			}
		}
	}
	return Tool{}, false
}

// Providers are the tools user's connected devices run, one provider per
// id: where two devices declare a provider or a tool, the device that
// connected last is the one the agent sees.
func (r *Registry) Providers(user string) []kit.Provider {
	r.mu.Lock()
	defer r.mu.Unlock()
	merged := map[string]*provider{}
	for _, o := range r.users[user] {
		for _, p := range o.Providers {
			m := merged[p.ID]
			if m == nil {
				m = &provider{id: p.ID, tools: map[string]Tool{}}
				merged[p.ID] = m
			}
			m.description = p.Description
			for _, t := range p.Tools {
				m.tools[t.Name] = t
			}
		}
	}
	out := make([]kit.Provider, 0, len(merged))
	for _, m := range merged {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].(*provider).id < out[j].(*provider).id })
	return out
}

// provider is a device provider as a kit.Provider: its specs are the
// agent's, and its calls never run here.
type provider struct {
	id, description string
	tools           map[string]Tool
}

// ErrOnDevice is a device tool's call reaching this process to be run, as
// none should: a device runs it.
var ErrOnDevice = errors.New("this tool runs on one of the user's devices, and cannot run here")

func (p *provider) Name() (string, string) { return p.id, p.description }

func (p *provider) Tools(context.Context) ([]kit.Spec, error) {
	names := make([]string, 0, len(p.tools))
	for n := range p.tools {
		names = append(names, n)
	}
	sort.Strings(names)
	specs := make([]kit.Spec, len(names))
	for i, n := range names {
		t := p.tools[n]
		specs[i] = kit.Spec{Name: t.Name, Description: t.Description, InputSchema: t.InputSchema, Annotations: t.Annotations,
			Client: true, Files: t.Files, Serial: true}
		if t.Describe {
			specs[i].Content = func(context.Context, tool.Call) (policy.Content, error) { return policy.Content{}, ErrOnDevice }
		}
	}
	return specs, nil
}

func (p *provider) Invoke(context.Context, tool.Call) (kit.Result, error) {
	return kit.Result{}, ErrOnDevice
}
