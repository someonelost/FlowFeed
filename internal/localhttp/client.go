// Package localhttp constrains development tools to explicit loopback HTTP.
package localhttp

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func loopback(host string) bool {
	return strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
}

// ValidateURL never echoes rejected input, which may contain credentials.
func ValidateURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.Host == "" || u.Opaque != "" || u.User != nil || strings.Contains(raw, "#") || !loopback(u.Hostname()) {
		return nil, errors.New("requires an HTTP loopback URL without userinfo or fragment")
	}
	if _, err := url.ParseQuery(u.RawQuery); err != nil {
		return nil, errors.New("loopback URL has an invalid query encoding")
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return nil, errors.New("loopback URL has an invalid port")
		}
	} else if strings.HasSuffix(u.Host, ":") {
		return nil, errors.New("loopback URL has an empty port")
	}
	return u, nil
}

func origin(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = "80"
	}
	return strings.ToLower(u.Scheme + "://" + net.JoinHostPort(u.Hostname(), port))
}

// CheckRedirect also blocks forwarding a Bearer token to another local service.
func CheckRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("too many local HTTP redirects")
	}
	if _, err := ValidateURL(req.URL.String()); err != nil {
		return err
	}
	if len(via) > 0 && origin(req.URL) != origin(via[0].URL) {
		return errors.New("redirect must remain on the original loopback origin")
	}
	return nil
}

type transport struct{ *http.Transport }

func (t *transport) RoundTrip(req *http.Request) (*http.Response, error) {
	if _, err := ValidateURL(req.URL.String()); err != nil {
		return nil, err
	}
	return t.Transport.RoundTrip(req)
}

func dialLoopback(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || !loopback(host) || (network != "tcp" && network != "tcp4" && network != "tcp6") {
		return nil, errors.New("HTTP transport refused a non-loopback destination")
	}
	dialer := net.Dialer{Timeout: 5 * time.Second}
	if strings.EqualFold(host, "localhost") {
		// A modified hosts entry or external resolver cannot redirect localhost.
		conn, err := dialer.DialContext(ctx, "tcp4", net.JoinHostPort("127.0.0.1", port))
		if err == nil || ctx.Err() != nil {
			return conn, err
		}
		return dialer.DialContext(ctx, "tcp6", net.JoinHostPort("::1", port))
	}
	return dialer.DialContext(ctx, network, address)
}

// NewClient validates every request, disables proxies and constrains redirects
// and dialing. It performs no requests until a tool explicitly uses it.
func NewClient(timeout time.Duration, connections int) *http.Client {
	if timeout <= 0 || timeout > 30*time.Second {
		timeout = 10 * time.Second
	}
	if connections < 1 || connections > 200 {
		connections = 8
	}
	t := &http.Transport{Proxy: nil, DialContext: dialLoopback, MaxIdleConns: connections,
		MaxIdleConnsPerHost: connections, MaxConnsPerHost: connections,
		IdleConnTimeout: 30 * time.Second, ResponseHeaderTimeout: timeout}
	return &http.Client{Transport: &transport{t}, Timeout: timeout, CheckRedirect: CheckRedirect}
}

// TestURL requires an explicit loopback port and excludes the daily API.
func TestURL(raw string) (*url.URL, error) {
	u, err := ValidateURL(raw)
	if err != nil {
		return nil, err
	}
	if port, err := strconv.Atoi(u.Port()); err != nil || port < 1024 || port == 8080 {
		return nil, errors.New("use an isolated API port >=1024; 8080 is reserved")
	}
	return u, nil
}
