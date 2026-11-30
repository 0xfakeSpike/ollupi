package mcp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/pkg/sandbox"
	"github.com/0xfakeSpike/ollupi/store"
	"github.com/0xfakeSpike/ollupi/tool"
	"github.com/0xfakeSpike/ollupi/tool/kit"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type Client struct {
	Name    string
	Version string
}

var toolName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

const (
	connectTimeout     = 30 * time.Second
	defaultCallTimeout = 5 * time.Minute
	closeTimeout       = 5 * time.Second
)

// Devices are the tools the user's connected devices run, which join the
// user's own from the next run on.
type Devices interface {
	Version(user string) uint64
	Providers(user string) []kit.Provider
}

type Users struct {
	ctx      context.Context
	client   *mcp.Client
	st       store.Store
	boxes    sandbox.Boxes
	builtins []kit.Provider
	devices  Devices
	sub      *store.Subscription

	mu    sync.Mutex
	users map[string]*connected
}

type connected struct {
	mu    sync.Mutex
	links []link
	// own are the builtins and the MCP servers that connected; set is them
	// with the devices' tools as they were at version.
	own         []kit.Provider
	unavailable []string
	set         tool.Set
	version     uint64
}

type link struct {
	server account.MCPServer
	sess   *Session
	err    error
}

// NewUsers runs each user's MCP servers in the user's first environment:
// the servers are the user's, not one conversation's.
func NewUsers(ctx context.Context, client Client, st store.Store, boxes sandbox.Boxes, devices Devices, builtins ...kit.Provider) *Users {
	u := &Users{ctx: ctx, client: mcp.NewClient(&mcp.Implementation{Name: client.Name, Version: client.Version}, nil),
		st: st, boxes: boxes, builtins: builtins, devices: devices, users: map[string]*connected{}}
	u.sub = st.Feed().SubscribeAll(u.hear)
	return u
}

func (u *Users) hear(e store.Event) {
	changed := e.Owned != nil && (e.Owned.MCPServer != nil || e.Owned.MCPServerDeleted != "")
	if !changed {
		return
	}
	u.mu.Lock()
	c := u.users[e.User]
	delete(u.users, e.User)
	u.mu.Unlock()
	if c != nil {
		go c.close()
	}
}

func (u *Users) of(name string) (*connected, error) {
	u.mu.Lock()
	c := u.users[name]
	if c == nil {
		c = &connected{}
		u.users[name] = c
	}
	u.mu.Unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.own == nil || c.gone() {
		c.closeLocked()
		if err := u.connect(c, name); err != nil {
			return nil, err
		}
	}
	if err := u.withDevices(c, name); err != nil {
		c.closeLocked()
		return nil, err
	}
	return c, nil
}

func (u *Users) Tools(ctx context.Context, name string) (tool.Set, error) {
	c, err := u.of(name)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.set, nil
}

// withDevices makes the user's set their own tools and their devices' as
// the devices are now. A device provider that would clash with one of the
// user's own, as an MCP server of the same name, is left out: the user's
// own tools stay whole.
func (u *Users) withDevices(c *connected, name string) error {
	if u.devices == nil {
		if c.set == nil {
			set, err := kit.New(u.ctx, c.unavailable, c.own...)
			c.set = set
			return err
		}
		return nil
	}
	version := u.devices.Version(name)
	if c.set != nil && c.version == version {
		return nil
	}
	own, err := kit.New(u.ctx, c.unavailable, c.own...)
	if err != nil {
		return err
	}
	taken := map[string]bool{}
	for _, s := range own.Specs() {
		taken[s.Provider], taken[s.Name] = true, true
	}
	providers := slices.Clone(c.own)
	for _, p := range u.devices.Providers(name) {
		id, _ := p.Name()
		specs, err := p.Tools(u.ctx)
		clash := err != nil || taken[id] || slices.ContainsFunc(specs, func(s kit.Spec) bool { return taken[s.Name] })
		if clash {
			slog.Warn("mcp: a device's tools are left out: they clash with the user's own", "user", name, "provider", id)
			continue
		}
		providers = append(providers, p)
	}
	set, err := kit.New(u.ctx, c.unavailable, providers...)
	if err != nil {
		return err
	}
	c.set, c.version = set, version
	return nil
}

func (u *Users) Statuses(name string) ([]account.MCPStatus, error) {
	c, err := u.of(name)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]account.MCPStatus, len(c.links))
	for i, l := range c.links {
		st := account.MCPStatus{Name: l.server.Name}
		err := l.err
		if sess := l.sess; sess != nil {
			st.Tools, st.Skipped = len(sess.specs), sess.skipped
			sess.mu.Lock()
			err = sess.down
			sess.mu.Unlock()
		}
		st.Connected = err == nil
		if err != nil {
			st.Error = err.Error()
		}
		out[i] = st
	}
	return out, nil
}

func (u *Users) Close() error {
	u.sub.Close()
	u.mu.Lock()
	defer u.mu.Unlock()
	var errs []error
	for _, c := range u.users {
		errs = append(errs, c.close())
	}
	return errors.Join(errs...)
}

func (u *Users) connect(c *connected, name string) error {
	var stored []account.MCPServer
	if err := u.st.Read(u.ctx, func(r store.Reader) (err error) { stored, err = r.MCPServers(name); return err }); err != nil {
		return fmt.Errorf("mcp: the servers of the user: %w", err)
	}
	var box sandbox.Box
	var boxErr error
	if len(stored) > 0 {
		box, boxErr = u.boxes(u.ctx, name, "")
		if boxErr != nil {
			boxErr = fmt.Errorf("mcp: the first environment of the user: %w", boxErr)
		}
	}
	c.links = make([]link, len(stored))
	var wg sync.WaitGroup
	for i, s := range stored {
		if boxErr != nil {
			c.links[i] = link{server: s, err: boxErr}
			continue
		}
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(u.ctx, connectTimeout)
			defer cancel()
			sess, err := connect(ctx, u.ctx, u.client, box, s)
			c.links[i] = link{server: s, sess: sess, err: err}
		})
	}
	wg.Wait()
	providers := append([]kit.Provider{}, u.builtins...)
	var unavailable []string
	for _, l := range c.links {
		if l.sess != nil {
			providers = append(providers, l.sess)
		} else {
			unavailable = append(unavailable, l.server.Name)
		}
	}
	c.own, c.unavailable = providers, unavailable
	return nil
}

func (c *connected) gone() bool {
	for _, l := range c.links {
		if l.sess == nil {
			continue
		}
		l.sess.mu.Lock()
		down := l.sess.down
		l.sess.mu.Unlock()
		if down != nil {
			return true
		}
	}
	return false
}

func (c *connected) close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closeLocked()
}

func (c *connected) closeLocked() error {
	var errs []error
	for _, l := range c.links {
		if l.sess != nil {
			errs = append(errs, l.sess.sess.Close())
		}
	}
	c.links, c.own, c.unavailable, c.set = nil, nil, nil, nil
	return errors.Join(errs...)
}
