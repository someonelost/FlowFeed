package localhttp

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestValidateURLRejectsAuthorityAndEncodingBypasses(t *testing.T) {
	for _, raw := range []string{"http://localhost:8080/x?q=%E4%B8%AD", "http://127.0.0.1/", "http://127.0.0.2:9090/", "http://[::1]:8080/"} {
		if _, err := ValidateURL(raw); err != nil {
			t.Fatalf("valid loopback rejected: %v", err)
		}
	}
	for _, raw := range []string{
		"http://localhost:8080@evil.example/", "http://localhost:secret@127.0.0.1:8080/",
		"http://localhost.evil.example:8080/", "http://127.0.0.1.example:8080/",
		"http://2130706433:8080/", "http://0.0.0.0:8080/", "http://10.0.0.1:8080/",
		"https://localhost:8080/", "//localhost:8080/", "http:localhost", "file:///etc/passwd",
		"http://localhost:0/", "http://localhost:65536/", "http://localhost:/",
		"http://localhost:8080/#fragment", "http://localhost:8080/#", "http://localhost:8080/?q=%zz",
	} {
		if _, err := ValidateURL(raw); err == nil {
			t.Errorf("unsafe URL accepted: %q", raw)
		}
	}
}

func TestClientAllowsSameOriginRedirectAndPinsLocalhostDialing(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/ok", http.StatusFound)
			return
		}
		if r.Header.Get("Authorization") != "Bearer test-only" {
			t.Error("authorization was lost on same-origin redirect")
		}
		_, _ = io.WriteString(w, "ok")
	}))
	defer server.Close()
	u, _ := url.Parse(server.URL + "/redirect")
	u.Host = net.JoinHostPort("localhost", u.Port())
	client := NewClient(time.Second, 2)
	defer client.CloseIdleConnections()
	request, _ := http.NewRequest("GET", u.String(), nil)
	request.Header.Set("Authorization", "Bearer test-only")
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		t.Fatalf("status %d", response.StatusCode)
	}
	if client.Transport.(*transport).Proxy != nil {
		t.Fatal("local client must not use an environment proxy")
	}
}

func TestClientBlocksCrossOriginRedirectBeforeForwardingToken(t *testing.T) {
	var reached atomic.Int64
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached.Add(1) }))
	defer target.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target.URL, 302) }))
	defer server.Close()
	client := NewClient(time.Second, 1)
	defer client.CloseIdleConnections()
	request, _ := http.NewRequest("GET", server.URL, nil)
	request.Header.Set("Authorization", "Bearer test-only")
	if _, err := client.Do(request); err == nil {
		t.Fatal("different-origin loopback redirect accepted")
	}
	if reached.Load() != 0 {
		t.Fatal("redirect target was contacted")
	}
	for _, raw := range []string{"http://example.invalid/", "http://localhost:8080@evil.example/"} {
		if _, err := client.Get(raw); err == nil {
			t.Fatal("unsafe direct request accepted")
		}
	}
	if _, err := dialLoopback(context.Background(), "tcp", "10.0.0.1:12345"); err == nil {
		t.Fatal("non-loopback dial accepted")
	}
}

func TestClientRejectsRedirectLoopsAndDoesNotEchoRejectedUserinfo(t *testing.T) {
	request, _ := http.NewRequest("GET", "http://localhost:8080/", nil)
	if err := CheckRedirect(request, make([]*http.Request, 10)); err == nil {
		t.Fatal("unbounded redirect chain")
	}
	_, err := ValidateURL("http://username:do-not-echo@evil.example/")
	if err == nil || strings.Contains(err.Error(), "do-not-echo") {
		t.Fatal("validation leaked rejected credentials")
	}
}
