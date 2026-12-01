package platform

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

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
func TestDebugRejectsNonLoopback(t *testing.T) {
	t.Setenv("DEBUG_ADDR", "0.0.0.0:6060")
	if err := StartDebug(context.Background()); err == nil {
		t.Fatal("public pprof accepted")
	}
}
