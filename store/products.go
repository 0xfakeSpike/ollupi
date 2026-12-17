package store

import "github.com/0xfakeSpike/ollupi/account"

// Product data participates in the same transaction as turns without
// expanding the workspace and conversation interfaces.
type RadarReader interface {
	RadarItem(owner, id string) (account.RadarItem, error)
	RadarLog(owner string) ([]account.RadarItem, error)
}

type RadarWriter interface {
	PutRadarItem(owner string, item account.RadarItem) error
}

type HubWriter interface {
	// BindHubStart remembers the current conversation that accepted another
	// device's first message. A retry returns the original binding.
	BindHubStart(user, request, current string) (string, error)
}
