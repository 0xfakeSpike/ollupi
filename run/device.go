package run

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/policy"
	"github.com/0xfakeSpike/ollupi/store"
	"github.com/0xfakeSpike/ollupi/tool"
	"github.com/google/uuid"
)

// ClientWait is how long a call that runs on one of the user's devices
// waits for the device, at each stage; then it fails.
const ClientWait = 2 * time.Minute

// Devices are the user's devices connected now, which run the tools they
// declare.
type Devices interface {
	// Pick is the device that is to run the tool: the first of prefer that
	// is connected and declares it, else the one that connected last.
	Pick(user, tool string, prefer ...string) (id, name string, ok bool)
}

// askDevice hands a call to the device that is to run it, at stage: the
// device the thread's last call of the same provider went to, where its
// state is (a browser's tabs); else the one the turn was sent from; else the
// user's last connected one. reason says why none can be asked.
func (r *Runner) askDevice(s *step, toolName, provider string, stage conversation.ClientStage, match string, files []string) (asked conversation.ClientAsked, reason string) {
	if r.devices == nil {
		return asked, noDevice(toolName)
	}
	var last conversation.Item
	for _, it := range s.v.Items {
		if it.Client != nil && it.Call != nil && it.Call.Server == provider {
			last = it
		}
	}
	var before string
	if last.Client != nil {
		before = last.Client.Device
	}
	id, name, ok := r.devices.Pick(s.th.User, toolName, before, s.turn.Device)
	if !ok {
		return asked, noDevice(toolName)
	}
	asked = conversation.ClientAsked{Stage: stage, Device: id, DeviceName: name, Match: match, Files: files,
		Deadline: time.Now().UTC().Add(ClientWait)}
	if before != "" && before != id {
		asked.Moved = last.Client.DeviceName
	}
	return asked, ""
}

func noDevice(toolName string) string {
	return fmt.Sprintf("%s runs on one of the user's devices, as the ollupi app, and none that runs it is connected now; tell the user, who can open the app and ask again", toolName)
}

// runOnDevice takes a call of a device's tool a step on: a described call
// is judged by its description, as any call is by what it touches, and a
// permitted one is handed to the device to run, from which its result comes.
func (r *Runner) runOnDevice(ctx context.Context, s *step, it conversation.Item) error {
	spec, ok := s.specs[it.Call.Tool]
	// Steering can race with the device description or the policy check.
	// Revalidate before publishing an approval as well as before dispatch.
	commit := func(entries ...conversation.Entry) error {
		return r.st.Update(ctx, func(tx store.Tx) error {
			if ok, err := claimable(tx, s.th.ID, it); err != nil || !ok {
				return err
			}
			return tx.Advance(s.th.ID, entries...)
		})
	}
	result := func(reason string) error {
		return commit(conversation.Entry{Turn: s.turn.ID, Item: it.ID, Body: conversation.ToolResult{Error: reason}})
	}
	if !ok || !spec.Client {
		return result(noDevice(it.Call.Tool))
	}
	var match string
	if it.Client != nil && it.Client.Described != nil {
		d := it.Client.Described
		match = d.Match
		if it.Approval == nil {
			pc := policy.Call{Tool: it.Call.Tool, ReadOnly: spec.Annotations.ReadOnlyHint, OpenWorld: spec.Annotations.OpenWorld(),
				Content: policy.Content{Text: d.Text, Match: d.Match}, HasContent: true}
			switch v := s.checker.Decide(pc, s.v); v.Verdict {
			case policy.Deny:
				return result(v.Reason)
			case policy.Ask:
				return commit(conversation.Entry{Turn: s.turn.ID, Item: it.ID, Body: v.Asked(uuid.NewString(), pc)})
			}
		}
	}
	args, _ := parseArguments(it.Call.Arguments)
	files, err := namedFiles(spec, args)
	if err != nil {
		return result(err.Error())
	}
	asked, reason := r.askDevice(s, it.Call.Tool, spec.Provider, conversation.ClientCall, match, files)
	if reason != "" {
		return result(reason)
	}
	return commit(
		conversation.Entry{Turn: s.turn.ID, Item: it.ID, Body: conversation.ToolStarted{}},
		conversation.Entry{Turn: s.turn.ID, Item: it.ID, Body: asked})
}

// namedFiles are the paths the call's file arguments name, a string or a
// list of them each, as the agent gave them: a relative one is in the
// call's workspace, which the app resolves when the device reads it.
func namedFiles(spec tool.Spec, args map[string]any) ([]string, error) {
	var out []string
	add := func(v any) error {
		p, ok := v.(string)
		if !ok || p == "" {
			return fmt.Errorf("%s names a file by a path", spec.Name)
		}
		out = append(out, filepath.Clean(p))
		return nil
	}
	for _, name := range spec.Files {
		switch v := args[name].(type) {
		case nil:
		case []any:
			for _, e := range v {
				if err := add(e); err != nil {
					return nil, err
				}
			}
		default:
			if err := add(v); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}
