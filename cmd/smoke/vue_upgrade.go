package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"flowfeed/internal/domain"
)

func smokeDigest(data []byte) string { sum := sha256.Sum256(data); return hex.EncodeToString(sum[:]) }

func checkVueUpgrade(author, viewer *client, users []domain.User, suffix string) {
	video := verifyResumable(author, viewer, suffix)
	var first, second, search domain.Page
	must(viewer.call("GET", "/recommendations?limit=1", nil, &first))
	if len(first.Items) != 1 || !first.HasMore || first.NextCursor == "" {
		must(fmt.Errorf("recommendation did not expose a usable private snapshot"))
	}
	requireStatus(author.call("GET", "/recommendations?limit=1&cursor="+url.QueryEscape(first.NextCursor), nil, nil), http.StatusForbidden)
	must(viewer.call("GET", "/recommendations?limit=1&cursor="+url.QueryEscape(first.NextCursor), nil, &second))
	if len(second.Items) != 1 || second.Items[0].Video.ID == first.Items[0].Video.ID {
		must(fmt.Errorf("recommendation pagination repeated a video"))
	}
	must(viewer.call("GET", "/search?q="+url.QueryEscape(video.Title)+"&limit=12", nil, &search))
	if len(search.Items) != 1 || search.Items[0].Video.ID != video.ID {
		must(fmt.Errorf("literal video search did not return the uploaded fixture"))
	}
	must(author.call("DELETE", "/videos/"+strconv.FormatInt(video.ID, 10), nil, nil))
	fmt.Println("PASS persistent chunk resume, part replay/conflict/owner isolation, completion replay, private recommendation cursor, literal search")
	verifyRealtimeMessages(author, viewer, users, suffix)
	verifyQoS(author)
}

func verifyResumable(author, viewer *client, suffix string) domain.Video {
	// This is a bounded ISO BMFF MIME fixture, not a decodable movie. Browser
	// playback is verified with a separately generated valid WebM in UI checks.
	data := make([]byte, int(domain.UploadChunkSize)+128)
	copy(data, []byte{0, 0, 0, 24, 'f', 't', 'y', 'p', 'm', 'p', '4', '2', 0, 0, 0, 0, 'm', 'p', '4', '2', 'i', 's', 'o', 'm'})
	copy(data[len(data)-len(suffix):], suffix)
	var session domain.Upload
	input := domain.UploadInput{Filename: "smoke-resume-" + suffix + ".mp4", Kind: "video", MIME: "video/mp4", Size: int64(len(data)), SHA256: smokeDigest(data)}
	must(author.call("POST", "/uploads", input, &session))
	if session.Status != "receiving" || session.ChunkSize != domain.UploadChunkSize || session.PartCount != 2 {
		must(fmt.Errorf("invalid resumable upload metadata"))
	}
	path := "/uploads/" + session.ID
	first := data[:int(domain.UploadChunkSize)]
	headers := map[string]string{"Content-Type": "application/octet-stream", "X-Chunk-SHA256": smokeDigest(first)}
	var part, replay domain.UploadPart
	must(author.callRaw("PUT", path+"/parts/0", first, headers, &part))
	var resumed domain.Upload
	must(author.call("GET", path, nil, &resumed))
	if len(resumed.Parts) != 1 || resumed.Parts[0].Number != 0 || resumed.Parts[0].SHA256 != headers["X-Chunk-SHA256"] {
		must(fmt.Errorf("persisted first part was not available for resume"))
	}
	must(author.callRaw("PUT", path+"/parts/0", first, headers, &replay))
	if replay.Number != part.Number || replay.SHA256 != part.SHA256 {
		must(fmt.Errorf("same-part retry was not idempotent"))
	}
	// A foreign owner receives 404, intentionally hiding session existence.
	requireStatus(viewer.call("GET", path, nil, nil), http.StatusNotFound)
	requireStatus(viewer.callRaw("PUT", path+"/parts/0", []byte{1}, headers, nil), http.StatusNotFound)
	changed := append([]byte(nil), first...)
	changed[len(changed)-1] ^= 1
	requireStatus(author.callRaw("PUT", path+"/parts/0", changed, map[string]string{"Content-Type": "application/octet-stream", "X-Chunk-SHA256": smokeDigest(changed)}, nil), http.StatusConflict)
	last := data[int(domain.UploadChunkSize):]
	must(author.callRaw("PUT", path+"/parts/1", last, map[string]string{"Content-Type": "application/octet-stream", "X-Chunk-SHA256": smokeDigest(last)}, nil))
	var completed, completedAgain struct {
		MediaPath string `json:"media_path"`
		Status    string `json:"status"`
	}
	must(author.call("POST", path+"/complete", nil, &completed))
	must(author.call("POST", path+"/complete", nil, &completedAgain))
	if completed.MediaPath == "" || completed.Status != "completed" || completedAgain.MediaPath != completed.MediaPath {
		must(fmt.Errorf("completion retry produced different media"))
	}
	publication := map[string]string{"title": "Vue smoke " + suffix + " %_!", "description": "Bounded MIME and resume fixture, not a codec playback test.", "media_path": completed.MediaPath, "request_id": "vue-smoke-publish-" + suffix}
	var video, again domain.Video
	must(author.call("POST", "/videos", publication, &video))
	must(author.call("POST", "/videos", publication, &again))
	if video.ID <= 0 || again.ID != video.ID {
		must(fmt.Errorf("resumed publication replay duplicated the video"))
	}
	return video
}

func readSSEEvent(scanner *bufio.Scanner) (string, error) {
	kind := ""
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" && kind != "" {
			return kind, nil
		}
		if strings.HasPrefix(line, "event: ") {
			kind = strings.TrimPrefix(line, "event: ")
		}
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	return "", io.EOF
}

func verifyRealtimeMessages(author, viewer *client, users []domain.User, suffix string) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	response, err := viewer.request(ctx, "GET", "/api/v1/events", nil, map[string]string{"Accept": "text/event-stream"})
	must(err)
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || !strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
		must(fmt.Errorf("SSE did not return an authenticated stream: status=%d", response.StatusCode))
	}
	scanner := bufio.NewScanner(response.Body)
	kind, err := readSSEEvent(scanner)
	must(err)
	if kind != "snapshot" {
		must(fmt.Errorf("SSE initial snapshot missing"))
	}
	peer := "/users/" + strconv.FormatInt(users[1].ID, 10)
	// This relationship creates a Worker-owned notification after the stream
	// snapshot. Requiring that notification within 8s also exercises the
	// cross-process Redis wakeup, rather than the stream's 15s SQL fallback.
	must(author.call("PUT", peer+"/follow", map[string]bool{"active": true}, nil))
	messageInput := map[string]string{"body": "Synthetic smoke message " + suffix, "request_id": "vue-message-" + suffix}
	var first, replay domain.DirectMessage
	must(author.call("POST", peer+"/messages", messageInput, &first))
	seenMessage, seenNotification := false, false
	for !seenMessage || !seenNotification {
		kind, err = readSSEEvent(scanner)
		must(err)
		seenMessage = seenMessage || kind == "message"
		seenNotification = seenNotification || kind == "notification"
	}
	response.Body.Close()
	cancel()
	must(author.call("POST", peer+"/messages", messageInput, &replay))
	if first.ID <= 0 || replay.ID != first.ID || first.SenderID != users[0].ID || first.RecipientID != users[1].ID {
		must(fmt.Errorf("private message replay or participant scope failed"))
	}
	requireStatus(author.call("POST", peer+"/messages", map[string]string{"body": "Conflicting body", "request_id": messageInput["request_id"]}, nil), http.StatusConflict)
	var later domain.DirectMessage
	must(author.call("POST", peer+"/messages", map[string]string{"body": "Later synthetic smoke message", "request_id": "vue-message-later-" + suffix}, &later))
	var conversations struct {
		Items       []domain.Conversation `json:"items"`
		TotalUnread int64                 `json:"total_unread"`
	}
	must(viewer.call("GET", "/me/conversations?limit=12", nil, &conversations))
	if len(conversations.Items) != 1 || conversations.Items[0].Peer.ID != users[0].ID || conversations.Items[0].LastMessage.ID != later.ID || conversations.TotalUnread != 2 {
		must(fmt.Errorf("private conversation or unread state incorrect"))
	}
	thread := "/users/" + strconv.FormatInt(users[0].ID, 10) + "/messages"
	var messages struct {
		Items []domain.DirectMessage `json:"items"`
	}
	must(viewer.call("GET", thread+"?before_id="+strconv.FormatInt(later.ID, 10)+"&limit=12", nil, &messages))
	if len(messages.Items) != 1 || messages.Items[0].ID != first.ID {
		must(fmt.Errorf("private message cursor did not return prior message"))
	}
	var summary struct {
		Unread int64 `json:"unread_count"`
	}
	must(author.call("POST", peer+"/messages/read", map[string]int64{"through_id": later.ID}, nil))
	must(viewer.call("GET", "/me/message-summary", nil, &summary))
	if summary.Unread != 2 {
		must(fmt.Errorf("sender incorrectly acknowledged recipient unread state"))
	}
	must(viewer.call("POST", thread+"/read", map[string]int64{"through_id": first.ID}, nil))
	must(viewer.call("GET", "/me/message-summary", nil, &summary))
	if summary.Unread != 1 {
		must(fmt.Errorf("message read fence consumed later message"))
	}
	must(viewer.call("POST", thread+"/read", map[string]int64{"through_id": later.ID}, nil))
	must(viewer.call("GET", "/me/message-summary", nil, &summary))
	if summary.Unread != 0 {
		must(fmt.Errorf("message acknowledgement did not persist"))
	}
	must(author.call("PUT", peer+"/follow", map[string]bool{"active": false}, nil))
	fmt.Println("PASS durable private messages, replay/conflict, read-direction/fence, SSE snapshot/message and cross-process notification wakeup")
}

func metricNumber(body, name string) (float64, error) {
	for _, line := range strings.Split(body, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == name {
			return strconv.ParseFloat(fields[1], 64)
		}
	}
	return 0, fmt.Errorf("required metric missing: %s", name)
}
func metrics(c *client) (string, error) {
	response, err := c.request(context.Background(), "GET", "/metrics", nil, nil)
	if err != nil {
		return "", err
	}
	body, err := readResponse("GET", "/metrics", response)
	return string(body), err
}
func verifyQoS(c *client) {
	before, err := metrics(c)
	must(err)
	count, err := metricNumber(before, "flowfeed_playback_startup_seconds_count")
	must(err)
	must(c.call("POST", "/playback/qos", map[string]any{"kind": "startup", "duration_ms": 125}, nil))
	after, err := metrics(c)
	must(err)
	next, err := metricNumber(after, "flowfeed_playback_startup_seconds_count")
	must(err)
	if next < count+1 {
		must(fmt.Errorf("accepted QoS sample was not present in metrics"))
	}
	fmt.Println("PASS bounded playback QoS accepted and reflected in real metrics")
}
