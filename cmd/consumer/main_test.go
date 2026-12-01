package main

import (
	"os"
	"strings"
	"testing"
)

func TestDotEnvLoadedBeforeTelemetryServer(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("METRICS_ADDR", "")
	if err := os.Unsetenv("METRICS_ADDR"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MYSQL_DSN", "invalid-dsn")
	if err := os.WriteFile(".env", []byte("METRICS_ADDR=invalid-metrics-target\n"), 0600); err != nil {
		t.Fatal(err)
	}
	err := run()
	if err == nil || !strings.Contains(err.Error(), "invalid-metrics-target") {
		t.Fatalf("metrics configuration was not loaded before DB startup: %v", err)
	}
}
