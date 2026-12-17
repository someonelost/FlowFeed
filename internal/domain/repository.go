package domain

import "context"

const DefaultFanoutThreshold int64 = 1000

type UserStore interface {
	CreateUser(context.Context, User) (User, error)
	UserByName(context.Context, string) (User, error)
	UpdateProfile(context.Context, int64, string, string) error
	SaveSession(context.Context, Session) error
	Session(context.Context, string) (Session, error)
	DeleteSession(context.Context, string) error
}

type ContentStore interface {
	CreateVideo(context.Context, Video) (Video, error)
	DeleteVideo(context.Context, int64, int64) error
	CreateComment(context.Context, Comment) (Comment, error)
	DeleteComment(context.Context, int64, int64) error
	RecordBehavior(context.Context, Behavior) error
}

type RelationStore interface {
	SetFollow(context.Context, int64, int64, bool) (bool, error)
	SetReaction(context.Context, string, int64, int64, bool) (bool, error)
}

type CommentReader interface {
	Users(context.Context, []int64) (map[int64]User, error)
	Comments(context.Context, int64, Cursor, int) ([]Comment, error)
}

type RequestStore interface {
	PublishingRepository
	ReactionRequests
	CommunityRepository
	FollowerCount(context.Context, int64) (int64, error)
	UserStore
	ContentStore
	RelationStore
	CommentReader
	User(context.Context, int64) (User, error)
	Video(context.Context, int64) (Video, error)
}

type APIStore interface {
	PublicMedia(context.Context, string) (bool, error)
	Ping(context.Context) error
	User(context.Context, int64) (User, error)
	Video(context.Context, int64) (Video, error)
	FollowerCount(context.Context, int64) (int64, error)
	FollowingIDs(context.Context, int64) ([]int64, error)
	Notifications(context.Context, int64, int64, int) ([]Notification, error)
	MarkNotificationsRead(context.Context, int64, []int64) error
}

type TaskStore interface {
	Video(context.Context, int64) (Video, error)
	Followers(context.Context, int64, int64, int) ([]int64, error)
	FollowerCount(context.Context, int64) (int64, error)
	FollowingIDs(context.Context, int64) ([]int64, error)
	ListVideos(context.Context, VideoQuery) ([]Video, error)
	AppendInbox(context.Context, []InboxItem) error
	Enqueue(context.Context, []Event) error
	ApplyCounter(context.Context, Event) error
	ApplyNotification(context.Context, Event) error
}

type BehaviorStore interface {
	ApplyBehavior(context.Context, Event) error
}

type OutboxStore interface {
	ClaimOutbox(context.Context, string, int, int64) ([]Event, error)
	AckOutbox(context.Context, string, string) error
	FailOutbox(context.Context, string, string, string, int64) error
}

// Repository joins the smaller contracts for adapter checks and test doubles. Times are Unix milliseconds; cursors use
// published_at DESC,id DESC. Mutations MUST atomically enqueue their domain events.
// Returned collections are non-nil. MySQL is authoritative; cache failures cannot
// revert committed operations. Context cancellation must reach database calls.
type Repository interface {
	RequestStore
	APIStore
	TaskStore
	BehaviorStore
	OutboxStore
	Videos(context.Context, []int64) ([]Video, error)
	Reactions(context.Context, int64, []int64) (map[int64]Reaction, error)
	Counts(context.Context, []int64) (map[int64]Counts, error)
	FollowingPage(context.Context, int64, Cursor, int) ([]Video, error)
	HotScores(context.Context, int64, int64, int) ([]Score, error)
}
