package app

import (
	"context"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/products/radar"
	"github.com/0xfakeSpike/ollupi/store"
)

type RadarDecision = radar.Decision

func (a *App) RadarLog(ctx context.Context, user string) (items []account.RadarItem, connection string, err error) {
	connection, _ = radar.Connection(a.catalog.Providers())
	err = a.st.Read(ctx, func(r store.Reader) error { items, err = radar.Log(r, user); return err })
	return
}

func (a *App) DecideRadar(ctx context.Context, user, source string, decisions []RadarDecision) ([]account.RadarTarget, error) {
	return radar.Decide(ctx, a.st, a.catalog.Providers(), user, source, decisions, func(tx store.Tx, user, workspace, title, connection string, msg conversation.UserMessage) (string, error) {
		th, _, _, err := a.startProjectTurn(tx, user, workspace, title, connection, msg)
		return th.ID, err
	})
}
