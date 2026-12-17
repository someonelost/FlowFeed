// Command smoke checks real HTTP and asynchronous projections with isolated
// names in a running development application. It never resets database data.
package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"strata/internal/domain"
	"strata/internal/localhttp"
)

// A one-second H.264 black frame sequence, generated locally using FFmpeg.
//
//go:embed testdata/clip.mp4
var sampleMP4 []byte

func checkMedia(c *client, path string, want int) {
	resp, err := c.request(context.Background(), "GET", path, nil, map[string]string{"Range": "bytes=0-15"})
	must(err)
	defer resp.Body.Close()
	if resp.StatusCode != want || !strings.Contains(resp.Header.Get("Cache-Control"), "no-store") {
		must(fmt.Errorf("media visibility: got %d want %d, cache=%q", resp.StatusCode, want, resp.Header.Get("Cache-Control")))
	}
}

type client struct {
	base, token string
	http        *http.Client
}

// HTTP failures deliberately omit response bodies: authentication responses may
// contain credentials, and smoke output must remain safe to retain as evidence.
type statusError struct {
	method, path string
	status       int
}

func (e *statusError) Error() string {
	return fmt.Sprintf("%s %s status %d", e.method, e.path, e.status)
}

func requireStatus(err error, expected int) {
	var response *statusError
	if !errors.As(err, &response) || response.status != expected {
		must(fmt.Errorf("expected HTTP %d, received %v", expected, err))
	}
}

func (c *client) call(method, path string, in, out any) error {
	var body []byte
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = b
	}
	headers := map[string]string{}
	if in != nil {
		headers["Content-Type"] = "application/json"
	}
	return c.callRaw(method, path, body, headers, out)
}

func (c *client) request(ctx context.Context, method, path string, body io.Reader, headers map[string]string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return nil, err
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	return c.http.Do(req)
}

func readResponse(method, path string, res *http.Response) ([]byte, error) {
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, &statusError{method: method, path: path, status: res.StatusCode}
	}
	return body, nil
}

func (c *client) callRaw(method, path string, body []byte, headers map[string]string, out any) error {
	res, err := c.request(context.Background(), method, "/api/v1"+path, bytes.NewReader(body), headers)
	if err != nil {
		return err
	}
	b, err := readResponse(method, path, res)
	if err != nil {
		return err
	}
	if out != nil {
		return json.Unmarshal(b, out)
	}
	return nil
}
func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func main() {
	base := flag.String("base", "", "required isolated loopback API origin (not port 8080)")
	flag.Parse()
	endpoint, err := localhttp.TestURL(*base)
	must(err)
	if endpoint.Path != "" && endpoint.Path != "/" || endpoint.RawQuery != "" {
		must(fmt.Errorf("smoke base must be a loopback origin without a path or query"))
	}
	*base = strings.TrimRight(endpoint.String(), "/")
	suffix := strconv.FormatInt(time.Now().UnixMilli(), 36)
	transport := localhttp.NewClient(10*time.Second, 8)
	defer transport.CloseIdleConnections()
	author := &client{base: *base, http: transport}
	viewer := &client{base: *base, http: transport}
	must(checkOperations(author))
	users := make([]domain.User, 2)
	for i, c := range []*client{author, viewer} {
		name := "smoke_" + suffix + strconv.Itoa(i)
		must(c.call("POST", "/auth/register", map[string]string{"username": name, "password": "SmokeTestOnly2026!", "display_name": "Smoke " + strconv.Itoa(i)}, &users[i]))
		var login struct {
			Token string `json:"token"`
		}
		must(c.call("POST", "/auth/login", map[string]string{"username": name, "password": "SmokeTestOnly2026!"}, &login))
		c.token = login.Token
	}
	must(viewer.call("PUT", "/users/"+strconv.FormatInt(users[0].ID, 10)+"/follow", map[string]bool{"active": true}, nil))
	var upload bytes.Buffer
	mw := multipart.NewWriter(&upload)
	part, _ := mw.CreateFormFile("video", "fixture.mp4")
	_, _ = part.Write(sampleMP4)
	must(mw.Close())
	req, _ := http.NewRequest("POST", *base+"/api/v1/media", &upload)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+author.token)
	res, err := author.http.Do(req)
	must(err)
	var paths map[string]string
	must(json.NewDecoder(res.Body).Decode(&paths))
	res.Body.Close()
	if res.StatusCode != 201 {
		must(fmt.Errorf("media upload: %v", paths))
	}
	anonymous := &client{base: *base, http: transport}
	checkMedia(anonymous, paths["media_path"], 404)
	var v, publicationRetry domain.Video
	publication := map[string]string{"title": "Smoke " + suffix, "description": "HTTP and async verification", "media_path": paths["media_path"], "cover_path": paths["cover_path"], "request_id": "smoke-publish-" + suffix}
	must(author.call("POST", "/videos", publication, &v))
	must(author.call("POST", "/videos", publication, &publicationRetry))
	checkMedia(anonymous, v.MediaPath, 206)
	if publicationRetry.ID != v.ID || publicationRetry.PublishedAt != v.PublishedAt {
		must(fmt.Errorf("publication retry created a second video"))
	}
	vid := strconv.FormatInt(v.ID, 10)
	var like, retry, favorite struct {
		Accepted bool                   `json:"accepted"`
		Command  domain.ReactionCommand `json:"command"`
	}
	likeRequest := map[string]any{"active": true, "request_id": "smoke-like-" + suffix}
	must(viewer.call("PUT", "/videos/"+vid+"/reactions/like", likeRequest, &like))
	must(viewer.call("PUT", "/videos/"+vid+"/reactions/like", likeRequest, &retry))
	must(viewer.call("PUT", "/videos/"+vid+"/reactions/favorite", map[string]any{"active": true, "request_id": "smoke-favorite-" + suffix}, &favorite))
	if !like.Accepted || !favorite.Accepted || like.Command.ID == "" || retry.Command.ID != like.Command.ID || retry.Command.Version != like.Command.Version {
		must(fmt.Errorf("invalid durable reaction receipt or retry identity"))
	}
	var ownFavorites domain.Page
	must(viewer.call("GET", "/me/favorites?limit=50", nil, &ownFavorites))
	intentFound := false
	for _, card := range ownFavorites.Items {
		if card.Video.ID == v.ID && card.Reaction.Favorited {
			intentFound = true
		}
	}
	if !intentFound {
		must(fmt.Errorf("accepted favorite not visible to its owner"))
	}
	var comment domain.Comment
	must(viewer.call("POST", "/videos/"+vid+"/comments", map[string]string{"body": "Smoke comment"}, &comment))
	event := map[string]any{"id": "smoke-" + suffix, "video_id": v.ID, "kind": "view", "duration_ms": 0, "occurred_at": time.Now().UnixMilli()}
	must(viewer.call("POST", "/behaviors", event, nil))
	must(viewer.call("POST", "/behaviors", event, nil))
	deadline := time.Now().Add(40 * time.Second)
	found := false
	for time.Now().Before(deadline) {
		var page domain.Page
		must(viewer.call("GET", "/feed?mode=following&limit=50", nil, &page))
		for _, card := range page.Items {
			if card.Video.ID == v.ID && card.Counts.Likes == 1 && card.Counts.Favorites == 1 && card.Counts.Comments == 1 && card.Counts.Views == 1 {
				found = true
			}
		}
		if found {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if !found {
		must(fmt.Errorf("asynchronous following/count/view projection did not converge for video %d", v.ID))
	}
	for _, accepted := range []domain.ReactionCommand{like.Command, favorite.Command} {
		var status domain.ReactionCommand
		must(viewer.call("GET", "/reaction-commands/"+accepted.ID, nil, &status))
		if status.Status != "applied" {
			must(fmt.Errorf("reaction fact not completed: %+v", status))
		}
	}
	verifyCommunity(author, viewer, users, v, comment)
	verifyNotifications(author, viewer, users, v)
	checkVueUpgrade(author, viewer, users, suffix)
	fmt.Printf("PASS register/login, owned media, publish, follow fanout, duplicate-like idempotency, favorite, comment, Kafka duplicate view: video=%d\n", v.ID)
	deadline = time.Now().Add(25 * time.Second)
	found = false
	for time.Now().Before(deadline) {
		var page domain.Page
		must(viewer.call("GET", "/hot?limit=50", nil, &page))
		for _, card := range page.Items {
			if card.Video.ID == v.ID {
				found = true
			}
		}
		if found {
			break
		}
		time.Sleep(time.Second)
	}
	if !found {
		must(fmt.Errorf("hot rank did not converge"))
	}
	fmt.Println("PASS durable heat and hot rank")
	requireStatus(viewer.call("DELETE", "/videos/"+vid, nil, nil), http.StatusForbidden)
	must(viewer.call("DELETE", "/comments/"+strconv.FormatInt(comment.ID, 10), nil, nil))
	must(viewer.call("PUT", "/users/"+strconv.FormatInt(users[0].ID, 10)+"/follow", map[string]bool{"active": false}, nil))
	var page domain.Page
	must(viewer.call("GET", "/feed?mode=following&limit=50", nil, &page))
	for _, card := range page.Items {
		if card.Video.ID == v.ID {
			must(fmt.Errorf("unfollow still visible"))
		}
	}
	must(author.call("DELETE", "/videos/"+vid, nil, nil))
	checkMedia(anonymous, v.MediaPath, 404)
	requireStatus(viewer.call("GET", "/videos/"+vid, nil, nil), http.StatusNotFound)
	var deletedRetry domain.Video
	must(author.call("POST", "/videos", publication, &deletedRetry))
	if deletedRetry.ID != v.ID || deletedRetry.Status != "deleted" {
		must(fmt.Errorf("deleted publication replay created new content"))
	}
	fmt.Println("PASS ownership, delete comment, unfollow filtering, soft-delete exclusion")
	verifyAccountLifecycle(viewer, users[1])
}

func verifyCommunity(author, viewer *client, users []domain.User, video domain.Video, comment domain.Comment) {
	authorID := strconv.FormatInt(users[0].ID, 10)
	viewerID := strconv.FormatInt(users[1].ID, 10)
	var profile domain.UserProfile
	must(viewer.call("GET", "/users/"+authorID+"/profile", nil, &profile))
	if profile.User.ID != users[0].ID || profile.PublishedCount != 1 || profile.FollowerCount != 1 || !profile.IsFollowing {
		must(fmt.Errorf("author profile counts or viewer relationship incorrect"))
	}
	var following, followers domain.ConnectionPage
	must(viewer.call("GET", "/users/"+viewerID+"/following?limit=50", nil, &following))
	must(viewer.call("GET", "/users/"+authorID+"/followers?limit=50", nil, &followers))
	if len(following.Items) != 1 || following.Items[0].User.ID != users[0].ID || !following.Items[0].IsFollowing || following.HasMore ||
		len(followers.Items) != 1 || followers.Items[0].User.ID != users[1].ID || followers.HasMore {
		must(fmt.Errorf("following/follower pages do not match committed relationship"))
	}
	vid := strconv.FormatInt(video.ID, 10)
	var ownCard, publicCard domain.Card
	must(viewer.call("GET", "/videos/"+vid+"/card", nil, &ownCard))
	must(author.call("GET", "/videos/"+vid+"/card", nil, &publicCard))
	if ownCard.Video.ID != video.ID || ownCard.Author.ID != users[0].ID || !ownCard.Reaction.Liked || !ownCard.Reaction.Favorited ||
		publicCard.Reaction.Liked || publicCard.Reaction.Favorited {
		must(fmt.Errorf("card hydration lost viewer state or shared private reactions"))
	}
	var comments struct {
		Items   []domain.Comment      `json:"items"`
		Authors map[int64]domain.User `json:"authors"`
	}
	must(viewer.call("GET", "/videos/"+vid+"/comments?limit=50", nil, &comments))
	if len(comments.Items) != 1 || comments.Items[0].ID != comment.ID || comments.Authors[users[1].ID].Username != users[1].Username {
		must(fmt.Errorf("comments omitted the public author lookup"))
	}
	fmt.Println("PASS stable publication replay, profiles, following/followers, viewer-specific card, comment authors")
}

func verifyNotifications(author, viewer *client, users []domain.User, video domain.Video) {
	var page struct {
		Items       []domain.NotificationEntry `json:"items"`
		UnreadCount int64                      `json:"unread_count"`
		ThroughID   int64                      `json:"through_id"`
	}
	deadline := time.Now().Add(25 * time.Second)
	for {
		must(author.call("GET", "/me/notification-center?limit=50", nil, &page))
		kinds := map[string]bool{}
		for _, entry := range page.Items {
			if entry.UserID != users[0].ID || entry.Actor.ID != users[1].ID || entry.Actor.Username != users[1].Username {
				must(fmt.Errorf("notification owner or actor hydration mismatch"))
			}
			if entry.Kind == "follow" || entry.VideoID == video.ID {
				kinds[entry.Kind] = true
			}
		}
		if kinds["follow"] && kinds["like"] && kinds["favorite"] && kinds["comment"] {
			break
		}
		if time.Now().After(deadline) {
			must(fmt.Errorf("notification projections did not converge"))
		}
		time.Sleep(500 * time.Millisecond)
	}
	var before, after domain.NotificationSummary
	must(author.call("GET", "/me/notification-summary", nil, &before))
	if before.UnreadCount != int64(len(page.Items)) || before.UnreadCount < 4 || before.ThroughID != page.ThroughID {
		must(fmt.Errorf("notification summary does not match inbox"))
	}
	firstID := page.Items[0].ID
	// A different account can submit the ID, but must not modify the owner row.
	must(viewer.call("POST", "/me/notification-center/read", map[string]any{"ids": []int64{firstID}}, nil))
	must(author.call("GET", "/me/notification-summary", nil, &after))
	if after.UnreadCount != before.UnreadCount {
		must(fmt.Errorf("cross-owner notification acknowledgement changed owner state"))
	}
	must(author.call("POST", "/me/notification-center/read", map[string]any{"ids": []int64{firstID}}, nil))
	must(author.call("GET", "/me/notification-summary", nil, &after))
	if after.UnreadCount != before.UnreadCount-1 {
		must(fmt.Errorf("single notification acknowledgement did not persist"))
	}
	must(author.call("POST", "/me/notification-center/read", map[string]int64{"through_id": before.ThroughID}, nil))
	must(author.call("GET", "/me/notification-summary", nil, &after))
	if after.UnreadCount != 0 {
		must(fmt.Errorf("fenced notification acknowledgement left prior unread entries"))
	}
	must(author.call("GET", "/me/notification-center?limit=50", nil, &page))
	for _, entry := range page.Items {
		if entry.ID <= before.ThroughID && !entry.Read {
			must(fmt.Errorf("inbox read state disagrees with summary"))
		}
	}
	fmt.Println("PASS notification projection, actor names, owner isolation, individual and fenced read state")
}

func verifyAccountLifecycle(current *client, user domain.User) {
	const oldPassword = "SmokeTestOnly2026!"
	const newPassword = "中文密码" // Four characters, twelve UTF-8 bytes.
	second := &client{base: current.base, http: current.http}
	var login struct {
		Token string `json:"token"`
	}
	must(second.call("POST", "/auth/login", map[string]string{"username": user.Username, "password": oldPassword}, &login))
	second.token = login.Token
	var sessions struct {
		Items []domain.AccountSession `json:"items"`
	}
	must(current.call("GET", "/me/sessions", nil, &sessions))
	currentCount := 0
	for _, session := range sessions.Items {
		if session.Current {
			currentCount++
		}
	}
	if len(sessions.Items) != 2 || currentCount != 1 {
		must(fmt.Errorf("expected two account sessions and one current session"))
	}
	must(current.call("POST", "/me/sessions/revoke-others", nil, nil))
	must(current.call("GET", "/me", nil, nil))
	requireStatus(second.call("GET", "/me", nil, nil), http.StatusUnauthorized)
	requireStatus(current.call("POST", "/me/password", map[string]string{"old_password": "incorrect password", "new_password": newPassword}, nil), http.StatusBadRequest)
	must(current.call("GET", "/me", nil, nil))
	// Create a second active token again to prove password rotation revokes all.
	login.Token = ""
	must(second.call("POST", "/auth/login", map[string]string{"username": user.Username, "password": oldPassword}, &login))
	second.token = login.Token
	must(current.call("POST", "/me/password", map[string]string{"old_password": oldPassword, "new_password": newPassword}, nil))
	requireStatus(current.call("GET", "/me", nil, nil), http.StatusUnauthorized)
	requireStatus(second.call("GET", "/me", nil, nil), http.StatusUnauthorized)
	newLogin := &client{base: current.base, http: current.http}
	requireStatus(newLogin.call("POST", "/auth/login", map[string]string{"username": user.Username, "password": oldPassword}, nil), http.StatusUnauthorized)
	login.Token = ""
	must(newLogin.call("POST", "/auth/login", map[string]string{"username": user.Username, "password": newPassword}, &login))
	newLogin.token = login.Token
	must(newLogin.call("GET", "/me", nil, nil))
	must(newLogin.call("POST", "/me/sessions/revoke-all", nil, nil))
	requireStatus(newLogin.call("GET", "/me", nil, nil), http.StatusUnauthorized)
	fmt.Println("PASS session owner scope, revoke others, wrong current password 400, all-session rotation, UTF-8 password login, revoke all")
}
