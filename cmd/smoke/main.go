// Command smoke checks real HTTP and asynchronous projections with isolated
// names in a running development application. It never resets database data.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"flowfeed/internal/domain"
)

type client struct {
	base, token string
	http        *http.Client
}

func (c *client) call(method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, c.base+"/api/v1"+path, body)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode >= 300 {
		return fmt.Errorf("%s %s status %d: %s", method, path, res.StatusCode, b)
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
	base := flag.String("base", "http://localhost:8080", "local running API")
	flag.Parse()
	if !strings.HasPrefix(*base, "http://localhost:") && !strings.HasPrefix(*base, "http://127.0.0.1:") {
		must(fmt.Errorf("localhost only"))
	}
	suffix := strconv.FormatInt(time.Now().UnixMilli(), 36)
	author := &client{base: *base, http: &http.Client{Timeout: 10 * time.Second}}
	viewer := &client{base: *base, http: &http.Client{Timeout: 10 * time.Second}}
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
	// Tiny ISO BMFF fixture exercises MIME/ownership, not media codec playback.
	// Browser-generated WebM is separately verified in the UI.
	mp4 := []byte{0, 0, 0, 24, 'f', 't', 'y', 'p', 'm', 'p', '4', '2', 0, 0, 0, 0, 'm', 'p', '4', '2', 'i', 's', 'o', 'm'}
	var upload bytes.Buffer
	mw := multipart.NewWriter(&upload)
	part, _ := mw.CreateFormFile("video", "fixture.mp4")
	_, _ = part.Write(mp4)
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
	var v domain.Video
	must(author.call("POST", "/videos", map[string]string{"title": "Smoke " + suffix, "description": "HTTP and async verification", "media_path": paths["media_path"], "cover_path": paths["cover_path"]}, &v))
	vid := strconv.FormatInt(v.ID, 10)
	must(viewer.call("PUT", "/videos/"+vid+"/reactions/like", map[string]bool{"active": true}, nil))
	must(viewer.call("PUT", "/videos/"+vid+"/reactions/like", map[string]bool{"active": true}, nil))
	must(viewer.call("PUT", "/videos/"+vid+"/reactions/favorite", map[string]bool{"active": true}, nil))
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
	if err = viewer.call("DELETE", "/videos/"+vid, nil, nil); err == nil {
		must(fmt.Errorf("cross-owner delete succeeded"))
	}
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
	if err = viewer.call("GET", "/videos/"+vid, nil, nil); err == nil {
		must(fmt.Errorf("deleted video still accessible"))
	}
	fmt.Println("PASS ownership, delete comment, unfollow filtering, soft-delete exclusion")
}
