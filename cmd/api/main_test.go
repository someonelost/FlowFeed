package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestDotEnvLoadedBeforeDebugServer(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("DEBUG_ADDR", "")
	if err := os.Unsetenv("DEBUG_ADDR"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MYSQL_DSN", "invalid-dsn")
	if err := os.WriteFile(filepath.Join(".", ".env"), []byte("DEBUG_ADDR=0.0.0.0:6060\n"), 0600); err != nil {
		t.Fatal(err)
	}
	err := run()
	if err == nil || !strings.Contains(err.Error(), "DEBUG_ADDR must use literal loopback IP") {
		t.Fatalf("debug configuration was not loaded before DB startup: %v", err)
	}
}

func TestShutdownWaitsForInFlightWrite(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	released := false
	defer func() {
		if !released {
			close(release)
		}
	}()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /write", func(w http.ResponseWriter, _ *http.Request) {
		close(entered)
		<-release
		w.WriteHeader(201)
	})
	serverDone := make(chan error, 1)
	go func() { serverDone <- serve(ctx, &http.Server{Handler: mux}, listener, 3*time.Second) }()
	client := &http.Client{Timeout: 4 * time.Second}
	result := make(chan error, 1)
	go func() {
		res, err := client.Post("http://"+listener.Addr().String()+"/write", "text/plain", nil)
		if err == nil {
			_, err = io.Copy(io.Discard, res.Body)
			res.Body.Close()
			if res.StatusCode != 201 {
				err = io.ErrUnexpectedEOF
			}
		}
		result <- err
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("write not requested")
	}
	cancel()
	wait := time.After(time.Second)
	for {
		c, err := net.DialTimeout("tcp", listener.Addr().String(), 50*time.Millisecond)
		if err != nil {
			break
		}
		c.Close()
		select {
		case <-wait:
			t.Fatal("new connections still accepted")
		case <-time.After(5 * time.Millisecond):
		}
	}
	select {
	case err := <-serverDone:
		t.Fatalf("server returned before write completed: %v", err)
	default:
	}
	close(release)
	released = true
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if err := <-serverDone; err != nil {
		t.Fatal(err)
	}
}

func TestStopBackgroundDrainsWithinGrace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, delay := range []time.Duration{time.Millisecond, 2 * time.Second} {
			ctx, cancel := context.WithCancel(t.Context())
			var tasks sync.WaitGroup
			tasks.Go(func() { <-ctx.Done(); time.Sleep(delay) })
			start := time.Now()
			stopBackground(cancel, &tasks, time.Second)
			if elapsed := time.Since(start); elapsed != min(delay, time.Second) {
				t.Fatal(elapsed)
			}
			tasks.Wait()
		}
	})
}
