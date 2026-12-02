package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"flowfeed/internal/domain"
)

func TestRegistrationUsernameErrorHasChineseMessage(t *testing.T) {
	_, handler, repo, _ := testServer(t)
	response := request(handler, "POST", "/api/v1/auth/register", `{"username":"InvalidName","password":"correct horse","display_name":"Demo"}`, "", "", false)
	assertErrorCode(t, response, 400, "invalid_input")
	var body struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Error.Message != "用户名须为 3～32 位，只能包含小写英文字母、数字或下划线。" {
		t.Fatalf("untranslated username error: %s", body.Error.Message)
	}
	if repo.created != 0 {
		t.Fatal("invalid username created an account")
	}
}

func TestPublicErrorsAreChineseAndKeepCodes(t *testing.T) {
	tests := []struct {
		name          string
		err           error
		status        int
		code, message string
	}{
		{"invalid", domain.ErrInvalid, 400, "invalid_input", "提交的内容或参数不正确，请检查后重试。"},
		{"password", fmt.Errorf("%w: password must be 10-128 bytes", domain.ErrInvalid), 400, "invalid_input", "密码长度须为 10～128 字节，中文字符会占用多个字节。"},
		{"upload", fmt.Errorf("%w: unsupported media type: text/plain", domain.ErrInvalid), 400, "invalid_input", "不支持此文件格式：视频请使用 MP4 或 WebM，封面请使用 JPG、PNG 或 WebP。"},
		{"private detail", fmt.Errorf("%w: open /private/media: permission denied", domain.ErrInvalid), 400, "invalid_input", "提交的内容或参数不正确，请检查后重试。"},
		{"authentication", domain.ErrUnauthorized, 401, "unauthorized", "登录状态无效或已过期，请重新登录。"},
		{"authorization", domain.ErrForbidden, 403, "forbidden", "你没有权限执行此操作。"},
		{"not found", domain.ErrNotFound, 404, "not_found", "请求的内容不存在或已被删除。"},
		{"conflict", domain.ErrConflict, 409, "conflict", "内容已存在或状态已发生变化，请刷新后重试。"},
		{"expired", domain.ErrExpired, 410, "expired_cursor", "列表快照已过期，请刷新后重新浏览。"},
		{"internal", errors.New("database connection private diagnostic"), 500, "internal", internalMessage},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			fail(w, test.err)
			assertLocalized(t, w, test.status, test.code, test.message)
		})
	}
}

func TestLoginAndMiddlewareMessagesAreChinese(t *testing.T) {
	server, handler, _, _ := testServer(t)
	w := request(handler, "POST", "/api/v1/auth/login", `{"username":"invalid-name","password":"incorrect-password"}`, "", "", false)
	assertLocalized(t, w, 401, "unauthorized", "用户名或密码错误，请重新输入。")
	w = request(handler, "GET", "/api/v1/me", "", "", "", false)
	assertLocalized(t, w, 401, "unauthorized", "登录状态无效或已过期，请重新登录。")
	w = httptest.NewRecorder()
	rateLimited(w)
	assertLocalized(t, w, 429, "rate_limited", rateLimitMessage)
	if w.Header().Get("Retry-After") != "5" {
		t.Fatal("rate limit retry header changed")
	}
	w = httptest.NewRecorder()
	server.middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("private panic diagnostic") })).ServeHTTP(w, httptest.NewRequest("GET", "http://example.com/test", nil))
	assertLocalized(t, w, 500, "internal", internalMessage)
}

func assertLocalized(t *testing.T, w *httptest.ResponseRecorder, status int, code, message string) {
	t.Helper()
	assertErrorCode(t, w, status, code)
	var body struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Error.Message != message {
		t.Fatalf("message=%q want=%q", body.Error.Message, message)
	}
}
