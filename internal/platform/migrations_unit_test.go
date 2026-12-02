package platform

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
	"testing/fstest"

	"flowfeed/migrations"
)

func migrationTestFile(version int64, statement string) migrationFile {
	return migrationFile{Version: version, Name: "fixture.sql", Checksum: strings.Repeat("a", 64), Statements: []string{statement}}
}

func migrationApplied(file migrationFile) migrationRecord {
	return migrationRecord{Version: file.Version, Name: file.Name, Checksum: file.Checksum, Total: len(file.Statements), Completed: len(file.Statements), StartedAt: 1, AppliedAt: sql.NullInt64{Int64: 2, Valid: true}}
}

func TestMigrationFilesCanonicalIdentityAndNumericOrder(t *testing.T) {
	lf := "-- source identity\nCREATE TABLE IF NOT EXISTS sample (id INT) ENGINE=InnoDB;\n"
	left, err := loadMigrationFiles(fstest.MapFS{"001_sample.sql": {Data: []byte(lf)}})
	if err != nil {
		t.Fatal(err)
	}
	right, err := loadMigrationFiles(fstest.MapFS{"001_sample.sql": {Data: []byte("\ufeff" + strings.ReplaceAll(lf, "\n", "\r\n"))}})
	if err != nil || left[0].Checksum != right[0].Checksum {
		t.Fatalf("checkout line endings changed source identity: %v", err)
	}
	changed, err := loadMigrationFiles(fstest.MapFS{"001_sample.sql": {Data: []byte(strings.ReplaceAll(lf, "source identity", "edited source"))}})
	if err != nil || left[0].Checksum == changed[0].Checksum {
		t.Fatal("editing an applied source comment must change its checksum")
	}
	ordered, err := loadMigrationFiles(fstest.MapFS{
		"10_later.sql": {Data: []byte("SELECT 10;")},
		"2_early.sql":  {Data: []byte("SELECT 2;")},
	})
	if err != nil || ordered[0].Version != 2 || ordered[1].Version != 10 {
		t.Fatalf("not numeric order: %+v, %v", ordered, err)
	}
}

func TestMigrationFilesRejectAmbiguousAndEmptySources(t *testing.T) {
	for name, source := range map[string]fstest.MapFS{
		"empty bundle":  {},
		"zero version":  {"000_zero.sql": {Data: []byte("SELECT 1;")}},
		"bad name":      {"init.sql": {Data: []byte("SELECT 1;")}},
		"comments only": {"001_empty.sql": {Data: []byte("-- nothing to run;\n")}},
		"duplicate numeric": {
			"01_first.sql": {Data: []byte("SELECT 1;")},
			"1_second.sql": {Data: []byte("SELECT 2;")},
		},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := loadMigrationFiles(source); err == nil {
				t.Fatal("invalid source accepted")
			}
		})
	}
}

func TestMigrationHistoryValidatesBeforePendingExecution(t *testing.T) {
	first, third := migrationTestFile(1, "SELECT 1"), migrationTestFile(3, "SELECT 3")
	for _, test := range []struct {
		name    string
		files   []migrationFile
		records map[int64]migrationRecord
		want    error
	}{
		{"missing recorded source", []migrationFile{third}, map[int64]migrationRecord{1: migrationApplied(first)}, ErrMigrationMissing},
		{"changed checksum", []migrationFile{first, third}, map[int64]migrationRecord{1: func() migrationRecord { r := migrationApplied(first); r.Checksum = "changed"; return r }()}, ErrMigrationChecksum},
		{"renamed source", []migrationFile{first}, map[int64]migrationRecord{1: func() migrationRecord { r := migrationApplied(first); r.Name = "renamed.sql"; return r }()}, ErrMigrationChecksum},
		{"truncated progress", []migrationFile{first}, map[int64]migrationRecord{1: func() migrationRecord { r := migrationApplied(first); r.Completed = 0; return r }()}, ErrMigrationDirty},
		{"missing applied timestamp", []migrationFile{first}, map[int64]migrationRecord{1: func() migrationRecord { r := migrationApplied(first); r.AppliedAt.Valid = false; return r }()}, ErrMigrationDirty},
		{"insert older version", []migrationFile{first, migrationTestFile(2, "SELECT 2"), third}, map[int64]migrationRecord{1: migrationApplied(first), 3: migrationApplied(third)}, ErrMigrationOrder},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := validateMigrationHistory(test.files, test.records, MigrationOptions{}); !errors.Is(err, test.want) {
				t.Fatalf("got %v, want %v", err, test.want)
			}
		})
	}
	if err := validateMigrationHistory([]migrationFile{first, third}, map[int64]migrationRecord{1: migrationApplied(first)}, MigrationOptions{}); err != nil {
		t.Fatalf("a version gap is allowed: %v", err)
	}
}

func TestMigrationRecoveryRequiresExplicitSafeCurrentStatement(t *testing.T) {
	file := migrationTestFile(1, "CREATE TABLE IF NOT EXISTS fixture (id INT) ENGINE=InnoDB")
	record := migrationApplied(file)
	record.Dirty, record.Completed, record.AppliedAt = true, 0, sql.NullInt64{}
	records := map[int64]migrationRecord{1: record}
	if err := validateMigrationHistory([]migrationFile{file}, records, MigrationOptions{}); !errors.Is(err, ErrMigrationDirty) {
		t.Fatalf("dirty migration silently resumed: %v", err)
	}
	if err := validateMigrationHistory([]migrationFile{file}, records, MigrationOptions{ResumeVersion: 1}); err != nil {
		t.Fatalf("safe explicit recovery rejected: %v", err)
	}
	file.Statements[0] = "ALTER TABLE fixture ADD COLUMN label INT"
	if err := validateMigrationHistory([]migrationFile{file}, records, MigrationOptions{ResumeVersion: 1}); !errors.Is(err, ErrMigrationReplay) {
		t.Fatalf("uncertain non-idempotent DDL automatically retried: %v", err)
	}
	record.Completed = 1
	records[1] = record
	if err := validateMigrationHistory([]migrationFile{file}, records, MigrationOptions{ResumeVersion: 1}); err != nil {
		t.Fatalf("confirmed complete migration could not finish ledger: %v", err)
	}
	if err := validateMigrationHistory([]migrationFile{file}, map[int64]migrationRecord{1: migrationApplied(file)}, MigrationOptions{ResumeVersion: 1}); err == nil {
		t.Fatal("resume should not silently apply a different pending migration")
	}
}

func TestMigrationReplayWhitelistAndLockNamespace(t *testing.T) {
	for _, statement := range []string{
		"DROP TABLE fixture", "ALTER TABLE fixture ADD COLUMN value INT", "INSERT IGNORE INTO fixture VALUES (1)",
		"CREATE TABLE IF NOT EXISTS fixture (id INT) ENGINE=InnoDB SELECT id FROM source",
	} {
		if migrationStatementReplaySafe(statement) {
			t.Fatalf("unsafe automatic replay: %s", statement)
		}
	}
	files, err := loadMigrationFiles(migrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if file.Version > 7 {
			continue
		}
		for _, statement := range file.Statements {
			if !migrationStatementReplaySafe(statement) {
				t.Fatalf("legacy bootstrap cannot recover safely: %s", file.Name)
			}
		}
	}
	if migrationLockName("flowfeed") == migrationLockName("flowfeed_test") || len(migrationLockName("flowfeed")) > 64 {
		t.Fatal("migration lock must be database-scoped and fit MySQL's name limit")
	}
}
