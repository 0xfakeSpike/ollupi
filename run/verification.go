package run

import (
	"maps"
	"slices"
	"strings"

	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/policy"
	"github.com/ollupi/ollupi/tool"
)

// Describe only the evidence sources authorized in this session. The child
// still rechecks access and may encounter missing dependencies or devices.
func verificationAccess(authorized []policy.Tool) string {
	var names []string
	for _, t := range authorized {
		if agent.VerificationSource(t) {
			names = append(names, t.Name)
		}
	}
	text := " Evidence tools here: " + strings.Join(names, ", ") + "."
	if slices.Contains(names, agent.RunCommandTool) {
		return text + " Can attempt existing tests or short inline checks without interactive input."
	}
	return text + " No command execution."
}

// The registry is shared. Copy only schema branches affected by the
// existing prohibition on interactive commands for restricted roles.
func nonInteractive(spec tool.Spec) tool.Spec {
	if spec.Name != agent.RunCommandTool && spec.Name != "command_session" {
		return spec
	}
	props, ok := spec.Schema["properties"].(map[string]any)
	if !ok {
		return spec
	}
	spec.Schema = maps.Clone(spec.Schema)
	props = maps.Clone(props)
	spec.Schema["properties"] = props
	delete(spec.Schema, "if")
	delete(spec.Schema, "then")
	if spec.Name == "command_session" {
		delete(props, "input")
		props["action"] = map[string]any{"type": "string", "enum": []any{"status", "read", "cancel"}}
		spec.Description = "Check status, read logs or cancel a background command started in this conversation."
		return spec
	}
	delete(props, "interactive")
	// The escalation condition still requires justification.
	m := spec.Schema
	for _, key := range []string{"dependentSchemas", "sandbox_permissions", "then", "properties"} {
		next, ok := m[key].(map[string]any)
		if !ok {
			return spec
		}
		next = maps.Clone(next)
		m[key] = next
		m = next
	}
	delete(m, "interactive")
	return spec
}
