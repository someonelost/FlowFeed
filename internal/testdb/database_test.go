package testdb

import "testing"

func TestResetRequiresDisposableDatabase(t *testing.T) {
	t.Setenv("MYSQL_DSN", "/app_test")
	t.Setenv("STRATA_TEST_RESET", "")
	if _, err := ResetDSN("/strata_test", "storage"); err == nil {
		t.Fatal("reset allowed without explicit opt-in")
	}
	t.Setenv("STRATA_TEST_RESET", "1")
	for _, tc := range []struct {
		name, suite string
		ok          bool
	}{
		{"strata_latest", "storage", false}, {"contest", "storage", false}, {"APP_test", "storage", false},
		{"strata_test", "storage", true}, {"strata_test", "migration", false},
		{"strata_migration_ci_test", "migration", true}, {"strata_retention_ci_test", "retention", true},
		{"strata_retention_ci_test", "storage", false}, {"strata_migration_ci_test", "retention", false},
		{"strata_migration_retention_test", "migration", false},
	} {
		_, err := ResetDSN("/"+tc.name, tc.suite)
		if (err == nil) != tc.ok {
			t.Errorf("%s %s: %v", tc.name, tc.suite, err)
		}
	}
}
