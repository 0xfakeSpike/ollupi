package sqlite

import (
	"encoding/json"
	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/store"
)

func (r reader) RadarItem(owner, id string) (item account.RadarItem, err error) {
	var raw string
	result := r.g.Raw("SELECT data FROM radar_items WHERE user_id=? AND post_id=?", owner, id).Scan(&raw)
	if result.Error != nil {
		return item, result.Error
	}
	if result.RowsAffected == 0 {
		return item, store.ErrNotFound
	}
	return item, json.Unmarshal([]byte(raw), &item)
}

func (r reader) RadarLog(owner string) ([]account.RadarItem, error) {
	var rows []string
	if err := r.g.Raw("SELECT data FROM radar_items WHERE user_id=? ORDER BY json_extract(data,'$.seenAt') DESC, rowid DESC LIMIT 100", owner).Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]account.RadarItem, len(rows))
	for i, raw := range rows {
		if err := json.Unmarshal([]byte(raw), &out[i]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (t *tx) PutRadarItem(owner string, item account.RadarItem) error {
	raw, err := json.Marshal(item)
	if err != nil {
		return err
	}
	return t.g.Exec("INSERT INTO radar_items(user_id,post_id,data) VALUES(?,?,?) ON CONFLICT(user_id,post_id) DO UPDATE SET data=excluded.data", owner, item.Post.ID, string(raw)).Error
}
