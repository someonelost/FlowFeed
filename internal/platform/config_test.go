package platform

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRabbitInvalidConfigDoesNotExposeCredentials(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("RABBIT_URL", "amqp://user:synthetic-marker@localhost:nope/")
	if _, err := Load(); err == nil || strings.Contains(err.Error(), "synthetic-marker") {
		t.Fatalf("unsafe config error: %v", err)
	}
	t.Setenv("RABBIT_URL", "amqp://guest:guest@localhost:5672/")
	t.Setenv("HTTP_ADDR", "")
	c, err := Load()
	if err != nil || c.Addr != "127.0.0.1:8080" {
		t.Fatalf("loopback default: %q %v", c.Addr, err)
	}
}

func TestEnvLiteralAndExistingPrecedence(t *testing.T) {
	t.Setenv("FLOWFEED_TEST_EXISTING", "keep")
	t.Setenv("FLOWFEED_TEST_LITERAL", "")
	os.Unsetenv("FLOWFEED_TEST_LITERAL")
	p := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(p, []byte("# comment\nFLOWFEED_TEST_EXISTING=override\nFLOWFEED_TEST_LITERAL='$(echo unsafe)`literal'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := LoadEnv(p); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("FLOWFEED_TEST_EXISTING") != "keep" || os.Getenv("FLOWFEED_TEST_LITERAL") != "$(echo unsafe)`literal" {
		t.Fatal("env was replaced or expanded")
	}
}

func TestCacheDurationConfig(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, name := range []string{"CACHE_HEAD_INDEX_TTL", "CACHE_PAGE_INDEX_TTL", "CACHE_CARD_TTL", "CACHE_COUNT_TTL", "HOT_RESULT_TTL", "HOT_SNAPSHOT_TTL"} {
		// Keep this test independent of the caller's environment and local .env.
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.HeadIndexTTL != 5*time.Second || c.PageIndexTTL != 30*time.Second || c.CardTTL != 2*time.Minute || c.CountTTL != 5*time.Second || c.HotResultTTL != 15*time.Second || c.HotSnapshotTTL != time.Minute {
		t.Fatalf("wrong defaults: %+v", c)
	}
	t.Setenv("CACHE_HEAD_INDEX_TTL", "800ms")
	t.Setenv("CACHE_PAGE_INDEX_TTL", "8s")
	t.Setenv("CACHE_CARD_TTL", "3m")
	t.Setenv("CACHE_COUNT_TTL", "2s")
	t.Setenv("HOT_RESULT_TTL", "4s")
	t.Setenv("HOT_SNAPSHOT_TTL", "30s")
	c, err = Load()
	if err != nil || c.HeadIndexTTL != 800*time.Millisecond || c.PageIndexTTL != 8*time.Second || c.CardTTL != 3*time.Minute || c.CountTTL != 2*time.Second || c.HotResultTTL != 4*time.Second || c.HotSnapshotTTL != 30*time.Second {
		t.Fatalf("overrides: %+v %v", c, err)
	}
	for _, name := range []string{"CACHE_HEAD_INDEX_TTL", "CACHE_PAGE_INDEX_TTL", "CACHE_CARD_TTL", "CACHE_COUNT_TTL", "HOT_RESULT_TTL", "HOT_SNAPSHOT_TTL"} {
		t.Run(name, func(t *testing.T) {
			for _, bad := range []string{"", "-1s", "0", "1ns", "24h", "abc"} {
				t.Setenv(name, bad)
				if _, err := Load(); err == nil || !strings.Contains(err.Error(), name) {
					t.Fatalf("accepted %s=%q: %v", name, bad, err)
				}
			}
		})
	}
	t.Setenv("HOT_RESULT_TTL", "30s")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "HOT_RESULT_TTL") {
		t.Fatal("snapshot expires before active result")
	}
}
func TestDebugRejectsNonLoopback(t *testing.T) {
	t.Setenv("DEBUG_ADDR", "0.0.0.0:6060")
	if err := StartDebug(context.Background()); err == nil {
		t.Fatal("public pprof accepted")
	}
}

func TestDispatcherWorkerConfigHasBoundedDefaults(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, name := range []string{"DISPATCH_RABBIT_WORKERS", "DISPATCH_KAFKA_WORKERS"} {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	c, err := Load()
	if err != nil || c.DispatchRabbitWorkers != 1 || c.DispatchKafkaWorkers != 1 || c.RabbitManagementURL == "" {
		t.Fatalf("worker defaults: %+v %v", c, err)
	}
	t.Setenv("DISPATCH_RABBIT_WORKERS", "3")
	t.Setenv("DISPATCH_KAFKA_WORKERS", "2")
	c, err = Load()
	if err != nil || c.DispatchRabbitWorkers != 3 || c.DispatchKafkaWorkers != 2 {
		t.Fatalf("worker overrides: %+v %v", c, err)
	}
	for _, name := range []string{"DISPATCH_RABBIT_WORKERS", "DISPATCH_KAFKA_WORKERS"} {
		for _, bad := range []string{"0", "-1", "9", "many"} {
			t.Setenv(name, bad)
			if _, err = Load(); err == nil || !strings.Contains(err.Error(), name) {
				t.Fatalf("accepted %s=%q: %v", name, bad, err)
			}
		}
		t.Setenv(name, "1")
	}
}

func TestSQLPoolLimits(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("SQL_MAX_OPEN", "4")
	t.Setenv("SQL_MAX_IDLE", "")
	cfg, err := Load()
	if err != nil || cfg.SQLMaxOpen != 4 || cfg.SQLMaxIdle != 4 {
		t.Fatalf("pool=%d/%d err=%v", cfg.SQLMaxOpen, cfg.SQLMaxIdle, err)
	}
	t.Setenv("SQL_MAX_IDLE", "0")
	if cfg, err = Load(); err != nil || cfg.SQLMaxIdle != 0 {
		t.Fatalf("idle=%d err=%v", cfg.SQLMaxIdle, err)
	}
	t.Setenv("SQL_MAX_IDLE", "5")
	if _, err = Load(); err == nil {
		t.Fatal("idle > open accepted")
	}
	t.Setenv("SQL_MAX_OPEN", "0")
	if _, err = Load(); err == nil {
		t.Fatal("unbounded pool accepted")
	}
}
