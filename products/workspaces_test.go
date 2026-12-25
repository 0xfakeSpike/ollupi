package products

import (
	"testing"

	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/conversation"
)

func TestDeviceResultImagePolicy(t *testing.T) {
	for _, tc := range []struct {
		role            agent.Name
		provider, tool  string
		image           bool
	}{
		{agent.FullMain, agent.BrowserProvider, "browser_x_feed", false},
		{HubMain, agent.BrowserProvider, "browser_x_feed", false},
		{agent.FullMain, agent.BrowserProvider, "browser_screenshot", true},
		{agent.FullMain, agent.BrowserProvider, "browser_x_photo", true},
		{agent.FullMain, "other", "browser_x_photo", false},
	} {
		p := DeviceResult(string(tc.role), &conversation.ToolCall{Server: tc.provider, Tool: tc.tool})
		if p.Image != tc.image || p.DiscardFiles || p.Record != nil {
			t.Errorf("%s %s/%s: got %+v", tc.role, tc.provider, tc.tool, p)
		}
	}
}
