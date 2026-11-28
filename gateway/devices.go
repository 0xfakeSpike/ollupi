package gateway

import (
	"context"
	"encoding/base64"
	"errors"
	"time"

	"github.com/0xfakeSpike/ollupi/app"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/device"
	"github.com/0xfakeSpike/ollupi/pkg/jsonrpc"
	"github.com/0xfakeSpike/ollupi/tool"
)

// DeviceInfo names the device a connection is from. The id stays the same
// across its connections: a call handed to the device waits for whichever
// of them picks it up.
type DeviceInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// DeviceProvider is a set of tools the connection's device runs, as the
// agent sees it.
type DeviceProvider struct {
	ID          string       `json:"id"`
	Description string       `json:"description"`
	Tools       []DeviceTool `json:"tools"`
}

type DeviceTool struct {
	Name        string           `json:"name"`
	Description string           `json:"description"`
	InputSchema map[string]any   `json:"inputSchema"`
	Annotations tool.Annotations `json:"annotations"`
	// Describe asks the device, by clientTool/describe, what a call would
	// touch before the call is judged; Match is what the permission rules
	// match it by.
	Describe bool `json:"describe,omitempty"`
	// FileArguments are the arguments that name files in the caller's
	// environment; the device reads them with clientTool/readFile.
	FileArguments []string `json:"fileArguments,omitempty"`
}

// ClientRow is what a call that runs on a device last asked of it.
type ClientRow struct {
	Stage      conversation.ClientStage `json:"stage"`
	DeviceID   string                   `json:"deviceId"`
	DeviceName string                   `json:"deviceName"`
	// Match is what the call was judged by: the device runs it only while
	// what it acts on still matches, and answers why not otherwise.
	Match     string    `json:"match,omitempty"`
	Files     []string  `json:"files,omitempty"`
	AskedAt   time.Time `json:"askedAt"`
	Deadline  time.Time `json:"deadline"`
	Described bool      `json:"described,omitempty"`
}

func clientRow(c conversation.ClientRequest) *ClientRow {
	return &ClientRow{Stage: c.Stage, DeviceID: c.Device, DeviceName: c.DeviceName, Match: c.Match, Files: c.Files,
		AskedAt: c.AskedAt, Deadline: c.Deadline, Described: c.Described != nil}
}

// device takes the device a connection says it is from, with its tools.
func deviceOf(info *DeviceInfo, providers []DeviceProvider) (device.Device, error) {
	if info == nil {
		if len(providers) > 0 {
			return device.Device{}, errors.New("tools are declared by a device: name it in device")
		}
		return device.Device{}, nil
	}
	d := device.Device{ID: info.ID, Name: info.Name}
	for _, p := range providers {
		dp := device.Provider{ID: p.ID, Description: p.Description}
		for _, t := range p.Tools {
			dp.Tools = append(dp.Tools, device.Tool{Name: t.Name, Description: t.Description, InputSchema: t.InputSchema,
				Annotations: t.Annotations, Describe: t.Describe, Files: t.FileArguments})
		}
		d.Providers = append(d.Providers, dp)
	}
	if err := d.Check(); err != nil {
		return device.Device{}, err
	}
	return d, nil
}

type ClientToolListResult struct {
	Data []ClientToolRequest `json:"data"`
}

// ClientToolRequest is a call that waits for this connection's device.
type ClientToolRequest struct {
	ThreadID string  `json:"threadId"`
	Item     ItemRow `json:"item"`
}

type ClientToolDescribeParams struct {
	ThreadID string `json:"threadId"`
	ItemID   string `json:"itemId"`
	Text     string `json:"text"`
	Match    string `json:"match"`
}

type ClientToolResultParams struct {
	ThreadID string `json:"threadId"`
	ItemID   string `json:"itemId"`
	// Output is what the agent reads; Error, when set, says why the call
	// failed, as a page that refused the action, and Output is ignored. A
	// call waiting to be described is answered only with Error, when the
	// device cannot say what it would do (no page open): it fails unrun.
	Output string           `json:"output,omitempty"`
	Error  string           `json:"error,omitempty"`
	Files  []ClientToolFile `json:"files,omitempty"`
}

// ClientToolFile is a file, base64 in data.
type ClientToolFile struct {
	Name     string `json:"name"`
	MimeType string `json:"mimeType"`
	Data     string `json:"data"`
}

type ClientToolReadFileParams struct {
	ThreadID string `json:"threadId"`
	ItemID   string `json:"itemId"`
	Path     string `json:"path"`
}

var errNoDevice = jsonrpc.Errorf(errForbidden, "this connection names no device")

func (c *conn) deviceID() (string, *jsonrpc.Error) {
	if c.device == "" {
		return "", errNoDevice
	}
	return c.device, nil
}

func (c *conn) clientToolList(ctx context.Context, _ Empty) (ClientToolListResult, error) {
	id, rerr := c.deviceID()
	if rerr != nil {
		return ClientToolListResult{}, rerr
	}
	requests, err := c.s.app.DeviceRequests(ctx, c.user, id)
	out := ClientToolListResult{Data: []ClientToolRequest{}}
	for _, r := range requests {
		out.Data = append(out.Data, ClientToolRequest{ThreadID: r.Thread.ID, Item: itemRow(r.Item)})
	}
	return out, err
}

func (c *conn) clientToolDescribe(ctx context.Context, p ClientToolDescribeParams) (Empty, error) {
	id, rerr := c.deviceID()
	if rerr != nil {
		return Empty{}, rerr
	}
	return Empty{}, c.s.app.Describe(ctx, c.user, p.ThreadID, p.ItemID, id, p.Text, p.Match)
}

func (c *conn) clientToolResult(ctx context.Context, p ClientToolResultParams) (Empty, error) {
	id, rerr := c.deviceID()
	if rerr != nil {
		return Empty{}, rerr
	}
	res := app.DeviceResult{Output: p.Output, Error: p.Error}
	for _, f := range p.Files {
		data, err := base64.StdEncoding.DecodeString(f.Data)
		if err != nil {
			return Empty{}, jsonrpc.Errorf(jsonrpc.CodeInvalidParams, "file %s: data is not base64: %v", f.Name, err)
		}
		res.Files = append(res.Files, app.DeviceFile{Name: f.Name, MimeType: f.MimeType, Data: data})
	}
	return Empty{}, c.s.app.Report(ctx, c.user, p.ThreadID, p.ItemID, id, res)
}

func (c *conn) clientToolReadFile(ctx context.Context, p ClientToolReadFileParams) (ClientToolFile, error) {
	id, rerr := c.deviceID()
	if rerr != nil {
		return ClientToolFile{}, rerr
	}
	f, err := c.s.app.ReadDeviceFile(ctx, c.user, p.ThreadID, p.ItemID, id, p.Path)
	if err != nil {
		return ClientToolFile{}, err
	}
	return ClientToolFile{Name: f.Name, MimeType: f.MimeType, Data: base64.StdEncoding.EncodeToString(f.Data)}, nil
}

// connectDevice keeps the connection's device among the user's until the
// connection ends.
func (c *conn) connectDevice(d device.Device) {
	if d.ID == "" || c.s.devices == nil {
		return
	}
	leave := c.s.devices.Connect(c.user, d)
	c.mu.Lock()
	c.leave = leave
	c.mu.Unlock()
}
