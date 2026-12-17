package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/pkg/sandbox"
	"github.com/0xfakeSpike/ollupi/products"
	"github.com/0xfakeSpike/ollupi/run"
	"github.com/0xfakeSpike/ollupi/store"
)

const (
	// MaxDeviceOutputBytes is the most of a device's output the agent reads;
	// the rest is cut, as a tool's is.
	MaxDeviceOutputBytes = 1 << 20
	// MaxDeviceFileBytes is the largest file a device reads from the
	// environment, or saves to it.
	MaxDeviceFileBytes = 8 << 20
)

var ErrInvalidDeviceFile = errors.New("invalid file")

// DeviceRequests are the calls that wait for the user's device, oldest
// first: the device picks them up when it connects and as they come.
func (a *App) DeviceRequests(ctx context.Context, user, device string) ([]Request, error) {
	var out []Request
	err := a.st.Read(ctx, func(r store.Reader) error {
		ids, err := r.WaitingOnClient(user)
		if err != nil {
			return err
		}
		for _, id := range ids {
			th, err := r.Thread(id)
			if err != nil {
				return err
			}
			v, err := r.View(id)
			if err != nil {
				return err
			}
			for _, it := range v.ClientRequests() {
				if it.Client.Device == device {
					out = append(out, Request{Thread: th, Item: it})
				}
			}
		}
		return nil
	})
	sort.SliceStable(out, func(i, j int) bool { return out[i].Item.Client.AskedAt.Before(out[j].Item.Client.AskedAt) })
	return out, err
}

// deviceRequest is the call item of thread that waits for device at one of
// stages.
func deviceRequest(v conversation.View, item, device string, stages ...conversation.ClientStage) (conversation.Item, error) {
	requests := v.ClientRequests()
	i := slices.IndexFunc(requests, func(it conversation.Item) bool {
		return it.ID == item && it.Client.Device == device && slices.Contains(stages, it.Client.Stage)
	})
	if i < 0 {
		return conversation.Item{}, ErrNoSuchRequest
	}
	return requests[i], nil
}

// Describe is the device's description of a call it was asked to describe:
// what the call would do, and what the permission rules match it by, as the
// site a browser's tab is on. The call is judged by it next.
func (a *App) Describe(ctx context.Context, user, thread, item, device, text, match string) error {
	return a.st.Update(ctx, func(tx store.Tx) error {
		v, err := view(tx, user, thread)
		if err != nil {
			return err
		}
		it, err := deviceRequest(v, item, device, conversation.ClientDescribe)
		if err != nil {
			return err
		}
		_, err = tx.Append(thread, conversation.Entry{Turn: it.Turn, Item: it.ID, Body: conversation.ClientDescribed{Text: text, Match: match}})
		return err
	})
}

// DeviceFile is a file a device reads from the environment or saves to it.
type DeviceFile struct {
	Name     string
	MimeType string
	Data     []byte
}

// DeviceResult is how a call ran on the device: its output for the agent or
// why it failed, and the files it made.
type DeviceResult struct {
	Output string
	Error  string
	Files  []DeviceFile
}

// Report ends a call the device ran with its result. The files it made are
// saved in the folder the call's environment keeps for the tool's provider
// first, and the output says where each is. A call the device was asked to
// describe ends only with why it cannot be: it was not run.
func (a *App) Report(ctx context.Context, user, thread, item, device string, res DeviceResult) error {
	stages := []conversation.ClientStage{conversation.ClientCall}
	if res.Error != "" {
		stages = append(stages, conversation.ClientDescribe)
	}
	var it conversation.Item
	var th store.Thread
	var turn conversation.Turn
	err := a.st.Read(ctx, func(r store.Reader) error {
		v, err := view(r, user, thread)
		if err != nil {
			return err
		}
		if th, err = r.Thread(thread); err != nil {
			return err
		}
		it, err = deviceRequest(v, item, device, stages...)
		turn, _ = v.TurnOf(it.Turn)
		return err
	})
	if err != nil {
		return err
	}
	body := conversation.ToolResult{Error: res.Error}
	if res.Error == "" {
		output := res.Output
		radarScreenshot := turn.Role == string(products.RadarMain) && it.Call.Tool == "browser_screenshot"
		photo := it.Call.Server == "browser" && (it.Call.Tool == "browser_x_photo" || radarScreenshot)
		if photo {
			switch {
			case !turn.Model.Images:
				body.Error = "Image input is disabled on this connection. Enable images for your vision model."
			case len(res.Files) != 1 || len(res.Files[0].Data) > MaxDeviceFileBytes:
				body.Error = "Expected one bounded browser image."
			default:
				file := res.Files[0]
				att, e := describe(file.Data, attachmentName(file.Name), file.MimeType)
				if e != nil || att.Kind != imageKind {
					body.Error = "Invalid browser image."
				} else {
					att.File = thread + "/" + att.File
					if err := a.attachments.Put(ctx, att.File, file.Data); err != nil {
						return err
					}
					body.Attachments = []conversation.Attachment{att}
				}
			}
		} else if len(res.Files) > 0 && turn.Role != string(products.RadarMain) {
			saved, err := a.saveDeviceFiles(ctx, th, it.Call.Server, res.Files)
			if err != nil {
				body.Error = fmt.Sprintf("the call ran, but what it made was not saved: %v", err)
			}
			output += saved
		}
		if moved := it.Client.Moved; moved != "" {
			output = fmt.Sprintf("[This ran on %s; the conversation's earlier %s calls ran on %s, whose state is not there.]\n\n",
				it.Client.DeviceName, it.Call.Server, moved) + output
		}
		if body.Error == "" {
			body.Output, _ = json.Marshal(clipOutput(output))
		}
	}
	err = a.st.Update(ctx, func(tx store.Tx) error {
		v, err := view(tx, user, thread)
		if err != nil {
			return err
		}
		if it, err = deviceRequest(v, item, device, stages...); err != nil {
			return err
		}
		if body.Error == "" && it.Call.Tool == "browser_x_feed" && it.Call.Server == "browser" && turn.Role == string(products.RadarMain) {
			pending, e := ingestFeed(tx, user, res.Output)
			if errors.Is(e, errFeed) {
				body = conversation.ToolResult{Error: e.Error()}
			} else if e != nil {
				return e
			} else {
				body.Output, _ = json.Marshal(pending)
			}
		}
		_, err = tx.Append(thread, conversation.Entry{Turn: it.Turn, Item: it.ID, Body: body})
		return err
	})
	if err != nil {
		a.detach(ctx, body.Attachments)
	}
	return err
}

func clipOutput(text string) string {
	if len(text) <= MaxDeviceOutputBytes {
		return text
	}
	cut := MaxDeviceOutputBytes
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + fmt.Sprintf("\n[output truncated: %d of %d bytes shown]", cut, len(text))
}

// saveDeviceFiles saves files in the folder the thread's environment keeps
// for provider, each under its own name unless one of that name is there,
// and says where they are.
func (a *App) saveDeviceFiles(ctx context.Context, th store.Thread, provider string, files []DeviceFile) (string, error) {
	box, _, err := a.threadPlace(ctx, th)
	if err != nil {
		return "", err
	}
	dir, err := box.Folder(ctx, provider)
	if err != nil {
		return "", err
	}
	var said strings.Builder
	for _, f := range files {
		name := path.Base(filepath.ToSlash(f.Name))
		if name == "" || name == "." || name == ".." || name == "/" || len(f.Data) > MaxDeviceFileBytes {
			return said.String(), fmt.Errorf("%w: %q", ErrInvalidDeviceFile, f.Name)
		}
		at := freeName(ctx, box, dir, name)
		if err := box.WriteFile(ctx, at, f.Data, 0o644); err != nil {
			return said.String(), err
		}
		fmt.Fprintf(&said, "\n\nSaved %s (%d bytes, %s).", at, len(f.Data), cmpMime(f.MimeType, name))
	}
	return said.String(), nil
}

// freeName is dir/name, or dir/name-2.ext and on when that is taken.
func freeName(ctx context.Context, box sandbox.Box, dir, name string) string {
	ext := path.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	at := filepath.Join(dir, name)
	for n := 2; ; n++ {
		if _, err := box.Stat(ctx, at); err != nil {
			return at
		}
		at = filepath.Join(dir, fmt.Sprintf("%s-%d%s", stem, n, ext))
	}
}

func cmpMime(given, name string) string {
	if given != "" {
		return given
	}
	if t := mime.TypeByExtension(path.Ext(name)); t != "" {
		return t
	}
	return "application/octet-stream"
}

// ReadDeviceFile is a file a call the device runs names, read from the
// call's environment for the device, as a browser uploads it: only the files
// the call names, and only as the environment lets them be read.
func (a *App) ReadDeviceFile(ctx context.Context, user, thread, item, device, name string) (DeviceFile, error) {
	var it conversation.Item
	var th store.Thread
	err := a.st.Read(ctx, func(r store.Reader) error {
		v, err := view(r, user, thread)
		if err != nil {
			return err
		}
		if th, err = r.Thread(thread); err != nil {
			return err
		}
		it, err = deviceRequest(v, item, device, conversation.ClientCall)
		return err
	})
	if err != nil {
		return DeviceFile{}, err
	}
	if !slices.Contains(it.Client.Files, name) {
		return DeviceFile{}, fmt.Errorf("%w: the call names no file %s", ErrInvalidDeviceFile, name)
	}
	box, root, err := a.threadPlace(ctx, th)
	if err != nil {
		return DeviceFile{}, err
	}
	at := name
	if !filepath.IsAbs(at) {
		at = filepath.Join(root, at)
	}
	if err := box.CheckRead(at); err != nil {
		return DeviceFile{}, fmt.Errorf("%w: %v", ErrInvalidDeviceFile, err)
	}
	f, err := box.Open(ctx, at)
	if err != nil {
		return DeviceFile{}, fmt.Errorf("%w: %v", ErrInvalidDeviceFile, err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxDeviceFileBytes+1))
	if err != nil {
		return DeviceFile{}, err
	}
	if len(data) > MaxDeviceFileBytes {
		return DeviceFile{}, fmt.Errorf("%w: %s is larger than %d bytes", ErrInvalidDeviceFile, name, MaxDeviceFileBytes)
	}
	base := path.Base(filepath.ToSlash(name))
	return DeviceFile{Name: base, MimeType: cmpMime("", base), Data: data}, nil
}

// threadPlace is the environment the thread's workspace is in, and the
// folder a relative path of its calls is in: the workspace's, or the
// environment's own for a workspace that is none of a project.
func (a *App) threadPlace(ctx context.Context, th store.Thread) (sandbox.Box, string, error) {
	p, err := a.place(InWorkspaceEnvironment(ctx, th.Environment), th.User, th.Workspace, prepareCheckout)
	return p.box, p.root, err
}

// ExpireDeviceCalls fails each call that waits for a device past its
// deadline, so the agent hears the device is not there, until ctx ends. The
// deadlines are in the conversations, so a restart keeps them.
func (a *App) ExpireDeviceCalls(ctx context.Context) error {
	wake := make(chan struct{}, 1)
	sub := a.st.Feed().SubscribeAll(func(e store.Event) {
		if e.Change == nil || !slices.ContainsFunc(e.Change.Items, conversation.Item.WaitsForClient) {
			return
		}
		select {
		case wake <- struct{}{}:
		default:
		}
	})
	defer sub.Close()
	for {
		next, err := a.expire(ctx, time.Now().UTC())
		if err != nil && ctx.Err() == nil {
			return err
		}
		var timer <-chan time.Time
		var t *time.Timer
		if !next.IsZero() {
			t = time.NewTimer(time.Until(next))
			timer = t.C
		}
		select {
		case <-ctx.Done():
		case <-wake:
		case <-timer:
		}
		if t != nil {
			t.Stop()
		}
		if ctx.Err() != nil {
			return nil
		}
	}
}

// expire fails the calls whose deadline is past at now, and says the next
// deadline, zero when no call waits.
func (a *App) expire(ctx context.Context, now time.Time) (next time.Time, err error) {
	type due struct {
		thread string
		item   conversation.Item
	}
	var past []due
	err = a.st.Read(ctx, func(r store.Reader) error {
		ids, err := r.WaitingOnClient("")
		if err != nil {
			return err
		}
		for _, id := range ids {
			v, err := r.View(id)
			if err != nil {
				return err
			}
			for _, it := range v.ClientRequests() {
				switch d := it.Client.Deadline; {
				case !d.After(now):
					past = append(past, due{id, it})
				case next.IsZero() || d.Before(next):
					next = d
				}
			}
		}
		return nil
	})
	if err != nil {
		return next, err
	}
	for _, d := range past {
		err := a.st.Update(ctx, func(tx store.Tx) error {
			v, err := tx.View(d.thread)
			if err != nil {
				return err
			}
			it, ok := v.ItemOf(d.item.ID)
			if !ok || !it.WaitsForClient() || !it.Client.AskedAt.Equal(d.item.Client.AskedAt) {
				return nil
			}
			_, err = tx.Append(d.thread, conversation.Entry{Turn: it.Turn, Item: it.ID, Body: conversation.ToolResult{Error: unanswered(it)}})
			return err
		})
		if err != nil {
			return next, err
		}
	}
	return next, nil
}

func unanswered(it conversation.Item) string {
	c := it.Client
	what := "nothing was done"
	if c.Stage == conversation.ClientCall {
		what = "whether the call did anything is not known, so check before trying it again"
	}
	return fmt.Sprintf("%s runs on the user's device %s, which did not answer within %s: it may be asleep, offline or closed; %s. Tell the user if it keeps happening.",
		it.Call.Tool, c.DeviceName, run.ClientWait, what)
}
