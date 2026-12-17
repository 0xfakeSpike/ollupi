package products

import (
	"testing"

	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/conversation"
)

func TestDeviceResultRequiresBothRoleAndProvider(t *testing.T) {
	for _, tc := range []struct {
		role                        agent.Name
		provider, tool              string
		image, discardFiles, record bool
	}{
		{RadarMain, agent.BrowserProvider, "browser_x_feed", false, true, true},
		{RadarMain, "other", "browser_x_feed", false, true, false},
		{agent.FullMain, agent.BrowserProvider, "browser_x_feed", false, false, false},
		{HubMain, agent.BrowserProvider, "browser_x_feed", false, false, false},
		{RadarMain, agent.BrowserProvider, "browser_screenshot", true, true, false},
		{agent.FullMain, agent.BrowserProvider, "browser_screenshot", false, false, false},
		{agent.FullMain, agent.BrowserProvider, "browser_x_photo", true, false, false},
		{agent.FullMain, "other", "browser_x_photo", false, false, false},
	} {
		p := DeviceResult(string(tc.role), &conversation.ToolCall{Server: tc.provider, Tool: tc.tool})
		if p.Image != tc.image || p.DiscardFiles != tc.discardFiles || (p.Record != nil) != tc.record {
			t.Errorf("%s %s/%s: got %+v", tc.role, tc.provider, tc.tool, p)
		}
	}
}
