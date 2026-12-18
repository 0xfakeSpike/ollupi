package sqlite

func (t *tx) BindHubStart(user, request, current string) (string, error) {
	if current != "" {
		if err := t.g.Exec(`INSERT INTO hub_starts(user_id, request_id, thread_id) VALUES (?, ?, ?)
			ON CONFLICT(user_id, request_id) DO NOTHING`, user, request, current).Error; err != nil {
			return "", err
		}
	}
	var id string
	err := t.g.Raw("SELECT thread_id FROM hub_starts WHERE user_id = ? AND request_id = ?", user, request).Scan(&id).Error
	return id, err
}
