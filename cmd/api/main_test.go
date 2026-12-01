package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
