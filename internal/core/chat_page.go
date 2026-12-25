package core

const DefaultChatPageSize = 80

type ChatItemsPage struct {
	Items         []ChatItem `json:"items"`
	StartIndex    int        `json:"start_index"`
	Total         int        `json:"total"`
	HasMoreBefore bool       `json:"has_more_before"`
}

type ChatInThreadMatch struct {
	Index int      `json:"index"`
	DocID string   `json:"doc_id"`
	Kind  ChatKind `json:"kind"`
}

type ChatTurnSummary struct {
	Index   int    `json:"index"`
	DocID   string `json:"doc_id"`
	Preview string `json:"preview"`
	TimeMS  int64  `json:"time_ms,omitempty"`
}
