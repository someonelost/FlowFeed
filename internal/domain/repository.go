package domain

import "context"

const DefaultFanoutThreshold int64 = 1000

// Repository is the persistence contract. Times are Unix milliseconds; cursors use
// published_at DESC,id DESC. Mutations MUST atomically enqueue their domain events.
// Returned collections are non-nil. MySQL is authoritative; cache failures cannot
// revert committed operations. Context cancellation must reach database calls.
type Repository interface {
	Ping(context.Context) error
	CreateUser(context.Context, User) (User, error)
	User(context.Context, int64) (User, error)
	UserByName(context.Context, string) (User, error)
	Users(context.Context, []int64) (map[int64]User, error)
	UpdateProfile(context.Context, int64, string, string) error
	SaveSession(context.Context, Session) error
	Session(context.Context, string) (Session, error)
	DeleteSession(context.Context, string) error
	CreateVideo(context.Context, Video) (Video, error)
	Video(context.Context, int64) (Video, error)
	Videos(context.Context, []int64) ([]Video, error)
	ListVideos(context.Context, VideoQuery) ([]Video, error)
	DeleteVideo(context.Context, int64, int64) error
	SetFollow(context.Context, int64, int64, bool) (bool, error)
	FollowingIDs(context.Context, int64) ([]int64, error)
	Followers(context.Context, int64, int64, int) ([]int64, error)
	FollowerCount(context.Context, int64) (int64, error)
	SetReaction(context.Context, string, int64, int64, bool) (bool, error)
	Reactions(context.Context, int64, []int64) (map[int64]Reaction, error)
	Counts(context.Context, []int64) (map[int64]Counts, error)
	CreateComment(context.Context, Comment) (Comment, error)
	Comments(context.Context, int64, Cursor, int) ([]Comment, error)
	DeleteComment(context.Context, int64, int64) error
	Notifications(context.Context, int64, int64, int) ([]Notification, error)
	MarkNotificationsRead(context.Context, int64, []int64) error
	RecordBehavior(context.Context, Behavior) error
	Enqueue(context.Context, []Event) error
	ClaimOutbox(context.Context, string, int, int64) ([]Event, error)
	AckOutbox(context.Context, string, string) error
	FailOutbox(context.Context, string, string, string, int64) error
	AppendInbox(context.Context, []InboxItem) error
	FollowingPage(context.Context, int64, Cursor, int) ([]Video, error)
	ApplyCounter(context.Context, Event) error
	ApplyNotification(context.Context, Event) error
	ApplyBehavior(context.Context, Event) error
	HotScores(context.Context, int64, int64, int) ([]Score, error)
}
