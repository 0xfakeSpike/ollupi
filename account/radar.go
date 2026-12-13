package account

type RadarPost struct {
	ID        string `json:"id"`
	Author    string `json:"author"`
	Text      string `json:"text"`
	Published string `json:"published,omitempty"`
	Photos    int    `json:"photos,omitempty"`
}

type RadarItem struct {
	Post    RadarPost     `json:"post"`
	SeenAt  int64         `json:"seenAt"`
	Reason  string        `json:"reason,omitempty"`
	Targets []RadarTarget `json:"targets,omitempty"`
}

type RadarTarget struct {
	WorkspaceID string `json:"workspaceId"`
	ThreadID    string `json:"threadId"`
	Reason      string `json:"reason"`
}
