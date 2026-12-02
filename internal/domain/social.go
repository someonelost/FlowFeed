package domain

import "context"

type DirectMessage struct {
	ID          int64  `json:"id"`
	SenderID    int64  `json:"sender_id"`
	RecipientID int64  `json:"recipient_id"`
	Body        string `json:"body"`
	CreatedAt   int64  `json:"created_at"`
	Read        bool   `json:"read"`
}

type Conversation struct {
	Peer        User          `json:"peer"`
	LastMessage DirectMessage `json:"last_message"`
	UnreadCount int64         `json:"unread_count"`
}

type RealtimeEvent struct {
	ID        int64  `json:"id"`
	Kind      string `json:"kind"`
	CreatedAt int64  `json:"created_at"`
}

type SocialRepository interface {
	SendDirectMessage(context.Context, int64, int64, string, string, int64) (DirectMessage, error)
	DirectMessages(context.Context, int64, int64, int64, int) ([]DirectMessage, error)
	Conversations(context.Context, int64, int64, int) ([]Conversation, error)
	UnreadMessages(context.Context, int64) (int64, error)
	ReadDirectMessages(context.Context, int64, int64, int64, int64) error
	RealtimeEvents(context.Context, int64, int64, int) ([]RealtimeEvent, error)
	RealtimeHead(context.Context, int64) (int64, error)
}
