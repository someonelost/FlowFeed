package core

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"flowfeed/internal/domain"
)

type stubRepo struct {
	domain.Repository
	createUser     func(context.Context, domain.User) (domain.User, error)
	user           func(context.Context, int64) (domain.User, error)
	byName         func(context.Context, string) (domain.User, error)
	saveSession    func(context.Context, domain.Session) error
	session        func(context.Context, string) (domain.Session, error)
	deleteSession  func(context.Context, string) error
	updateProfile  func(context.Context, int64, string, string) error
	createVideo    func(context.Context, domain.Video) (domain.Video, error)
	video          func(context.Context, int64) (domain.Video, error)
	deleteVideo    func(context.Context, int64, int64) error
	setFollow      func(context.Context, int64, int64, bool) (bool, error)
	setReaction    func(context.Context, string, int64, int64, bool) (bool, error)
	createComment  func(context.Context, domain.Comment) (domain.Comment, error)
	deleteComment  func(context.Context, int64, int64) error
	recordBehavior func(context.Context, domain.Behavior) error
}

func (r *stubRepo) CreateUser(c context.Context, u domain.User) (domain.User, error) {
	return r.createUser(c, u)
}
func (r *stubRepo) User(c context.Context, id int64) (domain.User, error) { return r.user(c, id) }
func (r *stubRepo) UserByName(c context.Context, n string) (domain.User, error) {
	return r.byName(c, n)
}
func (r *stubRepo) SaveSession(c context.Context, s domain.Session) error { return r.saveSession(c, s) }
func (r *stubRepo) Session(c context.Context, h string) (domain.Session, error) {
	return r.session(c, h)
}
func (r *stubRepo) DeleteSession(c context.Context, h string) error { return r.deleteSession(c, h) }
func (r *stubRepo) UpdateProfile(c context.Context, id int64, n, b string) error {
	return r.updateProfile(c, id, n, b)
}
func (r *stubRepo) CreateVideo(c context.Context, v domain.Video) (domain.Video, error) {
	return r.createVideo(c, v)
}
func (r *stubRepo) Video(c context.Context, id int64) (domain.Video, error) { return r.video(c, id) }
func (r *stubRepo) DeleteVideo(c context.Context, id, actor int64) error {
	return r.deleteVideo(c, id, actor)
}
func (r *stubRepo) SetFollow(c context.Context, a, b int64, v bool) (bool, error) {
	return r.setFollow(c, a, b, v)
}
func (r *stubRepo) SetReaction(c context.Context, k string, a, b int64, v bool) (bool, error) {
	return r.setReaction(c, k, a, b, v)
}
func (r *stubRepo) CreateComment(c context.Context, v domain.Comment) (domain.Comment, error) {
	return r.createComment(c, v)
}
func (r *stubRepo) DeleteComment(c context.Context, id, actor int64) error {
	return r.deleteComment(c, id, actor)
}
func (r *stubRepo) RecordBehavior(c context.Context, b domain.Behavior) error {
	return r.recordBehavior(c, b)
}

var testNow = time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)

func testService(r domain.Repository) *Service {
	return New(r, Config{PasswordIterations: 100000, Now: func() time.Time { return testNow }})
}

func TestRegisterValidatesAndHashesPassword(t *testing.T) {
	r := &stubRepo{createUser: func(_ context.Context, u domain.User) (domain.User, error) {
		if u.Username != "aurora_1" || u.DisplayName != "Aurora" || u.Role != "user" || u.CreatedAt != testNow.UnixMilli() {
			t.Fatalf("bad user: %#v", u)
		}
		if !verifyPassword(u.PasswordHash, "correct horse") || verifyPassword(u.PasswordHash, "incorrect") {
			t.Fatal("password verification failed")
		}
		u.ID = 9
		return u, nil
	}}
	s := testService(r)
	for _, name := range []string{"aa", "Upper", "with space", strings.Repeat("a", 33), "中文用户"} {
		if _, err := s.Register(context.Background(), name, "correct horse", "Aurora"); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("name %q: %v", name, err)
		}
	}
	if _, err := s.Register(context.Background(), "aurora_1", "short", "Aurora"); !errors.Is(err, domain.ErrInvalid) {
		t.Fatal(err)
	}
	u, err := s.Register(context.Background(), "aurora_1", "correct horse", " Aurora ")
	if err != nil {
		t.Fatal(err)
	}
	if u.ID != 9 || u.PasswordHash != "" {
		t.Fatalf("credentials leaked: %#v", u)
	}
}

func TestPasswordHashesUseIndependentSaltAndBoundParser(t *testing.T) {
	a, err := hashPassword("correct horse", 100000)
	if err != nil {
		t.Fatal(err)
	}
	b, err := hashPassword("correct horse", 100000)
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Fatal("reused password salt")
	}
	for _, bad := range []string{"", a + "$extra", "pbkdf2-sha256$999999999$AA$AA", "pbkdf2-sha256$-1$AA$AA", strings.Repeat("x", 2048)} {
		if verifyPassword(bad, "correct horse") {
			t.Fatalf("accepted malformed hash %q", bad)
		}
	}
}

func TestLoginStoresOnlyHashedRandomToken(t *testing.T) {
	hash, err := hashPassword("correct horse", 100000)
	if err != nil {
		t.Fatal(err)
	}
	var saved domain.Session
	r := &stubRepo{byName: func(_ context.Context, name string) (domain.User, error) {
		return domain.User{ID: 7, Username: name, PasswordHash: hash}, nil
	}, saveSession: func(_ context.Context, s domain.Session) error { saved = s; return nil }}
	s := testService(r)
	token, u, err := s.Login(context.Background(), "aurora", "correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if len(token) != 43 || len(saved.TokenHash) != 64 || saved.TokenHash == token || saved.UserID != 7 || saved.ExpiresAt != testNow.Add(7*24*time.Hour).UnixMilli() {
		t.Fatalf("bad session %s %#v", token, saved)
	}
	if u.PasswordHash != "" {
		t.Fatal("password hash exposed")
	}
	if _, _, err := s.Login(context.Background(), "aurora", "wrong password"); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatal(err)
	}
	r.byName = func(context.Context, string) (domain.User, error) { return domain.User{}, domain.ErrNotFound }
	if _, _, err := s.Login(context.Background(), "missing", "wrong password"); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatal(err)
	}
}

func TestAuthenticateChecksExpiryAndDoesNotTrustActorInput(t *testing.T) {
	token := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	var key string
	r := &stubRepo{session: func(_ context.Context, h string) (domain.Session, error) {
		key = h
		return domain.Session{UserID: 7, ExpiresAt: testNow.Add(time.Hour).UnixMilli()}, nil
	}, user: func(_ context.Context, id int64) (domain.User, error) {
		return domain.User{ID: id, PasswordHash: "secret"}, nil
	}}
	s := testService(r)
	u, err := s.Authenticate(context.Background(), token)
	if err != nil || u.ID != 7 || u.PasswordHash != "" || len(key) != 64 {
		t.Fatalf("%#v %v", u, err)
	}
	r.session = func(context.Context, string) (domain.Session, error) {
		return domain.Session{UserID: 7, ExpiresAt: testNow.UnixMilli()}, nil
	}
	if _, err := s.Authenticate(context.Background(), token); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatal(err)
	}
	if _, err := s.Authenticate(context.Background(), "not a token"); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatal(err)
	}
}

func TestPublishUsesServerActorStateAndCanonicalMedia(t *testing.T) {
	r := &stubRepo{createVideo: func(_ context.Context, v domain.Video) (domain.Video, error) {
		if v.ID != 0 || v.AuthorID != 7 || v.Status != "published" || v.PublishedAt != testNow.UnixMilli() || v.CreatedAt != testNow.UnixMilli() || v.Title != "hello" {
			t.Fatalf("untrusted publish fields: %#v", v)
		}
		v.ID = 8
		return v, nil
	}}
	s := testService(r)
	for _, p := range []string{"https://example.com/video.mp4", "/media/8/file.mp4", "/media/7/../8/file.mp4", "/media/7/%2e%2e/file.mp4", "/media/7/file.mp4?x=1", "/media/7/a\\b.mp4", "/media/7/", "/media/7/a/b.mp4"} {
		if _, err := s.PublishVideo(context.Background(), 7, domain.Video{Title: "hello", MediaPath: p}); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("path %q: %v", p, err)
		}
	}
	v, err := s.PublishVideo(context.Background(), 7, domain.Video{ID: 55, AuthorID: 90, Status: "hidden", Title: " hello ", MediaPath: "/media/7/file.mp4", CoverPath: "/media/7/cover.jpg", PublishedAt: 1})
	if err != nil || v.ID != 8 {
		t.Fatal(v, err)
	}
	if _, err := s.PublishVideo(context.Background(), 0, domain.Video{Title: "hello"}); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatal(err)
	}
}

func TestDeleteVideoRejectsOtherOwnerAndPassesActorToRepository(t *testing.T) {
	r := &stubRepo{video: func(context.Context, int64) (domain.Video, error) {
		return domain.Video{ID: 11, AuthorID: 9, Status: "published"}, nil
	}}
	s := testService(r)
	if err := s.DeleteVideo(context.Background(), 7, 11); !errors.Is(err, domain.ErrForbidden) {
		t.Fatal(err)
	}
	r.deleteVideo = func(_ context.Context, id, actor int64) error {
		if id != 11 || actor != 9 {
			t.Fatalf("wrong args %d %d", id, actor)
		}
		return nil
	}
	if err := s.DeleteVideo(context.Background(), 9, 11); err != nil {
		t.Fatal(err)
	}
}

func TestFollowChecksTargetAndSelfFollow(t *testing.T) {
	r := &stubRepo{user: func(context.Context, int64) (domain.User, error) { return domain.User{ID: 9}, nil }, setFollow: func(_ context.Context, a, b int64, v bool) (bool, error) {
		if a != 7 || b != 9 || !v {
			t.Fatal(a, b, v)
		}
		return true, nil
	}}
	s := testService(r)
	if _, err := s.Follow(context.Background(), 7, 7, true); !errors.Is(err, domain.ErrInvalid) {
		t.Fatal(err)
	}
	if changed, err := s.Follow(context.Background(), 7, 9, true); err != nil || !changed {
		t.Fatal(changed, err)
	}
	r.user = func(context.Context, int64) (domain.User, error) { return domain.User{}, domain.ErrNotFound }
	if _, err := s.Follow(context.Background(), 7, 10, true); !errors.Is(err, domain.ErrNotFound) {
		t.Fatal(err)
	}
}

func TestReactionsAndCommentsRequirePublishedVideo(t *testing.T) {
	r := &stubRepo{video: func(context.Context, int64) (domain.Video, error) {
		return domain.Video{ID: 11, Status: "deleted"}, nil
	}}
	s := testService(r)
	if _, err := s.React(context.Background(), 7, 11, "like", true); !errors.Is(err, domain.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := s.CreateComment(context.Background(), 7, 11, "hello"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := s.React(context.Background(), 7, 11, "views", true); !errors.Is(err, domain.ErrInvalid) {
		t.Fatal(err)
	}
	r.video = func(context.Context, int64) (domain.Video, error) {
		return domain.Video{ID: 11, Status: "published"}, nil
	}
	r.setReaction = func(_ context.Context, k string, a, id int64, on bool) (bool, error) {
		if k != "favorite" || a != 7 || id != 11 || !on {
			t.Fatal(k, a, id, on)
		}
		return false, nil
	}
	if changed, err := s.React(context.Background(), 7, 11, "favorite", true); err != nil || changed {
		t.Fatal(changed, err)
	}
	r.createComment = func(_ context.Context, c domain.Comment) (domain.Comment, error) {
		if c.Body != "hello" || c.AuthorID != 7 || c.VideoID != 11 || c.CreatedAt != testNow.UnixMilli() {
			t.Fatalf("%#v", c)
		}
		c.ID = 9
		return c, nil
	}
	if c, err := s.CreateComment(context.Background(), 7, 11, " hello "); err != nil || c.ID != 9 {
		t.Fatal(c, err)
	}
	if _, err := s.CreateComment(context.Background(), 7, 11, "  "); !errors.Is(err, domain.ErrInvalid) {
		t.Fatal(err)
	}
}

func TestBehaviorValidatesClientEventsAndOverridesActor(t *testing.T) {
	r := &stubRepo{video: func(context.Context, int64) (domain.Video, error) {
		return domain.Video{ID: 11, Status: "published"}, nil
	}, recordBehavior: func(_ context.Context, b domain.Behavior) error {
		if b.ActorID != 7 || b.ID != "evt-001" || b.OccurredAt != testNow.UnixMilli() {
			t.Fatalf("%#v", b)
		}
		return nil
	}}
	s := testService(r)
	b := domain.Behavior{ID: "evt-001", VideoID: 11, ActorID: 999, Kind: "view", OccurredAt: testNow.UnixMilli()}
	if err := s.RecordBehavior(context.Background(), 7, b); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []domain.Behavior{
		{ID: "evt", VideoID: 11, Kind: "like"},
		{ID: "", VideoID: 11, Kind: "view"},
		{ID: "evt", VideoID: 11, Kind: "watch", Duration: -1},
		{ID: "evt", VideoID: 11, Kind: "view", Duration: 1000},
		{ID: "evt", VideoID: 11, Kind: "view", OccurredAt: testNow.Add(3 * time.Minute).UnixMilli()},
		{ID: "evt", VideoID: 11, Kind: "view", OccurredAt: testNow.Add(-2 * time.Hour).UnixMilli()},
	} {
		if err := s.RecordBehavior(context.Background(), 7, bad); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("%#v: %v", bad, err)
		}
	}
}

func TestBehaviorRequiresStableExplicitTimestamp(t *testing.T) {
	now := testNow
	var accepted []domain.Behavior
	r := &stubRepo{
		video: func(context.Context, int64) (domain.Video, error) {
			return domain.Video{ID: 11, Status: "published"}, nil
		},
		recordBehavior: func(_ context.Context, b domain.Behavior) error { accepted = append(accepted, b); return nil },
	}
	s := New(r, Config{Now: func() time.Time { return now }})
	b := domain.Behavior{ID: "stable-view", VideoID: 11, Kind: "view"}
	for i := 0; i < 2; i++ {
		if err := s.RecordBehavior(context.Background(), 7, b); !errors.Is(err, domain.ErrInvalid) {
			t.Fatalf("zero timestamp attempt %d: %v", i, err)
		}
		now = now.Add(time.Second)
	}
	if len(accepted) != 0 {
		t.Fatal("missing timestamp reached persistence")
	}
	b.OccurredAt = testNow.UnixMilli()
	for i := 0; i < 2; i++ {
		if err := s.RecordBehavior(context.Background(), 7, b); err != nil {
			t.Fatal(err)
		}
		now = now.Add(time.Second)
	}
	if len(accepted) != 2 || accepted[0] != accepted[1] || accepted[0].OccurredAt != b.OccurredAt {
		t.Fatalf("retry payload changed: %#v", accepted)
	}
}

func TestRepositoryErrorsAreNotHidden(t *testing.T) {
	want := errors.New("database unavailable")
	r := &stubRepo{byName: func(context.Context, string) (domain.User, error) { return domain.User{}, want }}
	if _, _, err := testService(r).Login(context.Background(), "aurora", "correct horse"); !errors.Is(err, want) {
		t.Fatal(err)
	}
}

func TestEveryMutationRequiresAuthenticatedActor(t *testing.T) {
	s := testService(&stubRepo{})
	ctx := context.Background()
	checks := []struct {
		name string
		call func() error
	}{
		{"profile", func() error { _, err := s.UpdateProfile(ctx, 0, "name", ""); return err }},
		{"publish", func() error { _, err := s.PublishVideo(ctx, 0, domain.Video{}); return err }},
		{"delete_video", func() error { return s.DeleteVideo(ctx, 0, 1) }},
		{"follow", func() error { _, err := s.Follow(ctx, 0, 1, true); return err }},
		{"react", func() error { _, err := s.React(ctx, 0, 1, "like", true); return err }},
		{"comment", func() error { _, err := s.CreateComment(ctx, 0, 1, "hello"); return err }},
		{"delete_comment", func() error { return s.DeleteComment(ctx, 0, 1) }},
		{"behavior", func() error { return s.RecordBehavior(ctx, 0, domain.Behavior{}) }},
	}
	for _, check := range checks {
		t.Run(check.name, func(t *testing.T) {
			if err := check.call(); !errors.Is(err, domain.ErrUnauthorized) {
				t.Fatal(err)
			}
		})
	}
}

func TestProfileSanitizesAndBoundsUnicodeText(t *testing.T) {
	r := &stubRepo{
		updateProfile: func(_ context.Context, actor int64, name, bio string) error {
			if actor != 7 || name != "极光" || bio != "one\ntwo" {
				t.Fatal(actor, name, bio)
			}
			return nil
		},
		user: func(context.Context, int64) (domain.User, error) {
			return domain.User{ID: 7, DisplayName: "极光", PasswordHash: "secret"}, nil
		},
	}
	s := testService(r)
	u, err := s.UpdateProfile(context.Background(), 7, " 极光 ", " one\ntwo ")
	if err != nil || u.PasswordHash != "" || u.DisplayName != "极光" {
		t.Fatal(u, err)
	}
	for _, name := range []string{"", strings.Repeat("光", 65), "name\x00", "bad\nname", string([]byte{0xff})} {
		if _, err := s.UpdateProfile(context.Background(), 7, name, ""); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("%q: %v", name, err)
		}
	}
}

func TestLogoutHashesTokenAndPropagatesDeleteFailure(t *testing.T) {
	token := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	want := errors.New("delete session failed")
	r := &stubRepo{deleteSession: func(_ context.Context, key string) error {
		if key != tokenHash(token) || key == token {
			t.Fatal("incorrect token storage lookup")
		}
		return want
	}}
	s := testService(r)
	if err := s.Logout(context.Background(), token); !errors.Is(err, want) {
		t.Fatal(err)
	}
	if err := s.Logout(context.Background(), "invalid"); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatal(err)
	}
}

func TestDeleteCommentPassesOwnerToAtomicRepository(t *testing.T) {
	r := &stubRepo{deleteComment: func(_ context.Context, id, actor int64) error {
		if id != 12 || actor != 7 {
			t.Fatal(id, actor)
		}
		return domain.ErrForbidden
	}}
	if err := testService(r).DeleteComment(context.Background(), 7, 12); !errors.Is(err, domain.ErrForbidden) {
		t.Fatal(err)
	}
}

func TestSessionFailureDoesNotReturnUsableToken(t *testing.T) {
	hash, err := hashPassword("correct horse", 100000)
	if err != nil {
		t.Fatal(err)
	}
	want := errors.New("save session failed")
	r := &stubRepo{
		byName: func(context.Context, string) (domain.User, error) {
			return domain.User{ID: 7, PasswordHash: hash}, nil
		},
		saveSession: func(context.Context, domain.Session) error { return want },
	}
	token, u, err := testService(r).Login(context.Background(), "aurora", "correct horse")
	if !errors.Is(err, want) || token != "" || u.ID != 0 {
		t.Fatal(token, u, err)
	}
}

func TestWatchDurationAndExplicitTimestampPreserved(t *testing.T) {
	stamp := testNow.Add(-10 * time.Minute).UnixMilli()
	r := &stubRepo{
		video: func(context.Context, int64) (domain.Video, error) {
			return domain.Video{ID: 11, Status: "published"}, nil
		},
		recordBehavior: func(_ context.Context, b domain.Behavior) error {
			if b.Duration != 30000 || b.OccurredAt != stamp || b.ActorID != 7 {
				t.Fatalf("%#v", b)
			}
			return nil
		},
	}
	err := testService(r).RecordBehavior(context.Background(), 7, domain.Behavior{
		ID: "watch-001", VideoID: 11, Kind: "watch", Duration: 30000, OccurredAt: stamp,
	})
	if err != nil {
		t.Fatal(err)
	}
}
