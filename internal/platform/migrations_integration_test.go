package platform

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"flowfeed/migrations"
	mysqlDriver "github.com/go-sql-driver/mysql"
)

// This suite has its own explicitly supplied database. It never shares the
// business or storage-integration database; its fixture reset drops its tables.
func migrationIntegrationDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("FLOWFEED_MIGRATION_TEST_DSN")
	if dsn == "" {
		t.Skip("set FLOWFEED_MIGRATION_TEST_DSN for the separately owned migration test database")
	}
	cfg, err := mysqlDriver.ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	name := strings.ToLower(cfg.DBName)
	if !strings.Contains(name, "migrat") || !strings.Contains(name, "test") || name == "flowfeed_test" {
		t.Fatal("refusing migration tests without a separately named migration/test database")
	}
	cfg.MultiStatements = false
	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(12)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	rows, err := conn.QueryContext(ctx, `SELECT table_name FROM information_schema.tables WHERE table_schema=DATABASE() AND table_type='BASE TABLE'`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var table string
		if err = rows.Scan(&table); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, table)
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	if _, err = conn.ExecContext(ctx, `SET FOREIGN_KEY_CHECKS=0`); err != nil {
		t.Fatal(err)
	}
	defer conn.ExecContext(context.Background(), `SET FOREIGN_KEY_CHECKS=1`)
	for _, table := range tables {
		if _, err = conn.ExecContext(ctx, "DROP TABLE `"+strings.ReplaceAll(table, "`", "``")+"`"); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func migrationCount(t *testing.T, db *sql.DB, query string, args ...any) int64 {
	t.Helper()
	var count int64
	if err := db.QueryRow(query, args...).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestMigrationLedgerIntegrationAdoptsExistingBootstrap(t *testing.T) {
	db := migrationIntegrationDB(t)
	ctx := context.Background()
	files, err := loadMigrationFiles(migrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	// Reproduce the legacy command, then retain real business data while the
	// new ledger adopts the existing idempotent bootstrap in place.
	for _, file := range files {
		if file.Version > 7 {
			continue
		}
		for _, statement := range file.Statements {
			if _, err := db.ExecContext(ctx, statement); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := db.Exec(`INSERT INTO users (username,display_name,password_hash,created_at) VALUES ('migration_owner','Migration owner','fixture',1)`); err != nil {
		t.Fatal(err)
	}
	for attempt := 0; attempt < 2; attempt++ {
		if err := Migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
		if migrationCount(t, db, `SELECT COUNT(*) FROM users WHERE username='migration_owner'`) != 1 || migrationCount(t, db, `SELECT COUNT(*) FROM schema_migrations WHERE dirty=FALSE AND applied_at>0 AND completed_statements=statement_count`) != int64(len(files)) {
			t.Fatal("baseline lost data, reapplied business effects or left unconfirmed versions")
		}
	}
}

func TestMigrationLedgerIntegrationFreshEmbeddedBootstrap(t *testing.T) {
	db := migrationIntegrationDB(t)
	if err := CheckSchema(t.Context(), db); err == nil {
		t.Fatal("unmigrated DB passed startup gate")
	}
	files, err := loadMigrationFiles(migrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	if err := Migrate(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	if err := CheckSchema(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if migrationCount(t, db, `SELECT COUNT(*) FROM schema_migrations WHERE dirty=FALSE AND completed_statements=statement_count`) != int64(len(files)) || migrationCount(t, db, `SELECT COUNT(*) FROM media_budget WHERE singleton=1`) != 1 || migrationCount(t, db, `SELECT COUNT(*) FROM heat_projection WHERE singleton=1`) != 1 {
		t.Fatal("fresh bootstrap failed to create ledger or required singleton rows")
	}
	if _, err := db.ExecContext(t.Context(), "DELETE FROM schema_migrations WHERE version=11"); err != nil {
		t.Fatal(err)
	}
	if err := CheckSchema(t.Context(), db); err == nil {
		t.Fatal("startup gate accepted missing newest migration")
	}
}

func TestMigrationLedgerIntegrationFreshHistoryAndDrift(t *testing.T) {
	db := migrationIntegrationDB(t)
	ctx := context.Background()
	first := "CREATE TABLE IF NOT EXISTS migration_fixture (id INT NOT NULL PRIMARY KEY) ENGINE=InnoDB;"
	source := fstest.MapFS{
		"001_first.sql": {Data: []byte(first)},
		"003_third.sql": {Data: []byte("INSERT INTO migration_fixture VALUES (1);")},
	}
	if err := migrateFS(ctx, db, source, MigrationOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := migrateFS(ctx, db, source, MigrationOptions{}); err != nil || migrationCount(t, db, `SELECT COUNT(*) FROM migration_fixture`) != 1 {
		t.Fatalf("already applied non-idempotent SQL was repeated: %v", err)
	}
	for _, test := range []struct {
		name   string
		source fstest.MapFS
		want   error
	}{
		{"checksum", fstest.MapFS{"001_first.sql": {Data: []byte(first + "\n-- changed")}, "003_third.sql": source["003_third.sql"]}, ErrMigrationChecksum},
		{"missing", fstest.MapFS{"003_third.sql": source["003_third.sql"]}, ErrMigrationMissing},
		{"retroactive", fstest.MapFS{"001_first.sql": source["001_first.sql"], "002_late.sql": {Data: []byte("CREATE TABLE IF NOT EXISTS retroactive (id INT) ENGINE=InnoDB;")}, "003_third.sql": source["003_third.sql"]}, ErrMigrationOrder},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := migrateFS(ctx, db, test.source, MigrationOptions{}); !errors.Is(err, test.want) {
				t.Fatalf("got %v, want %v", err, test.want)
			}
			if migrationCount(t, db, `SELECT COUNT(*) FROM schema_migrations`) != 2 {
				t.Fatal("rejected history changed the ledger")
			}
		})
	}
}

func TestMigrationLedgerIntegrationDirtyBootstrapRecovery(t *testing.T) {
	db := migrationIntegrationDB(t)
	ctx := context.Background()
	source := fstest.MapFS{
		"001_first.sql": {Data: []byte("CREATE TABLE IF NOT EXISTS migration_fixture (id INT PRIMARY KEY) ENGINE=InnoDB; INSERT INTO migration_fixture VALUES (7);")},
		"002_child.sql": {Data: []byte("CREATE TABLE IF NOT EXISTS migration_child (id INT PRIMARY KEY, parent_id INT, CONSTRAINT fk_migration_parent FOREIGN KEY (parent_id) REFERENCES migration_parent(id)) ENGINE=InnoDB;")},
	}
	if err := migrateFS(ctx, db, source, MigrationOptions{}); err == nil {
		t.Fatal("missing referenced table should fail DDL")
	}
	if migrationCount(t, db, `SELECT COUNT(*) FROM schema_migrations WHERE version=2 AND dirty=TRUE AND completed_statements=0 AND last_error<>''`) != 1 {
		t.Fatal("failed statement did not retain dirty diagnostic")
	}
	if _, err := db.Exec(`CREATE TABLE migration_parent (id INT PRIMARY KEY) ENGINE=InnoDB`); err != nil {
		t.Fatal(err)
	}
	if err := migrateFS(ctx, db, source, MigrationOptions{}); !errors.Is(err, ErrMigrationDirty) {
		t.Fatalf("failure silently resumed: %v", err)
	}
	if err := migrateFS(ctx, db, source, MigrationOptions{ResumeVersion: 2}); err != nil {
		t.Fatal(err)
	}
	if migrationCount(t, db, `SELECT COUNT(*) FROM migration_fixture WHERE id=7`) != 1 || migrationCount(t, db, `SELECT COUNT(*) FROM schema_migrations WHERE dirty=FALSE`) != 2 {
		t.Fatal("resume repeated prior DML or failed to close the dirty version")
	}
}

func TestMigrationLedgerIntegrationRejectsUncertainDMLReplay(t *testing.T) {
	db := migrationIntegrationDB(t)
	source := fstest.MapFS{
		"001_first.sql":  {Data: []byte("CREATE TABLE IF NOT EXISTS migration_fixture (id INT PRIMARY KEY) ENGINE=InnoDB;")},
		"002_insert.sql": {Data: []byte("INSERT INTO migration_fixture VALUES (1); INSERT INTO migration_fixture VALUES (1);")},
	}
	ctx := context.Background()
	if err := migrateFS(ctx, db, source, MigrationOptions{}); err == nil {
		t.Fatal("duplicate DML should fail")
	}
	if migrationCount(t, db, `SELECT completed_statements FROM schema_migrations WHERE version=2 AND dirty=TRUE`) != 1 {
		t.Fatal("confirmed statement progress missing")
	}
	if err := migrateFS(ctx, db, source, MigrationOptions{ResumeVersion: 2}); !errors.Is(err, ErrMigrationReplay) {
		t.Fatalf("unsafe replay was not refused: %v", err)
	}
	if migrationCount(t, db, `SELECT COUNT(*) FROM migration_fixture`) != 1 {
		t.Fatal("recovery changed business data without a safe replay")
	}
}

func TestMigrationLedgerIntegrationSerializesConcurrentRuns(t *testing.T) {
	db := migrationIntegrationDB(t)
	// A one-connection pool would deadlock if the migrator acquired a lock on
	// one connection but issued migration SQL through db instead of that conn.
	db.SetMaxOpenConns(1)
	source := fstest.MapFS{"001_once.sql": {Data: []byte("CREATE TABLE IF NOT EXISTS migration_fixture (id INT PRIMARY KEY) ENGINE=InnoDB; INSERT INTO migration_fixture VALUES (1);")}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := migrateFS(ctx, db, source, MigrationOptions{}); err != nil {
		t.Fatalf("dedicated connection must work with a one-connection pool: %v", err)
	}
	source["002_once.sql"] = &fstest.MapFile{Data: []byte("INSERT INTO migration_fixture VALUES (2);")}
	start := make(chan struct{})
	errorsFound := make(chan error, 8)
	var group sync.WaitGroup
	for i := 0; i < 8; i++ {
		// Independent pools model distinct migration processes; serialization
		// cannot be supplied accidentally by a shared one-connection pool.
		other, err := sql.Open("mysql", os.Getenv("FLOWFEED_MIGRATION_TEST_DSN"))
		if err != nil {
			t.Fatal(err)
		}
		other.SetMaxOpenConns(1)
		t.Cleanup(func() { _ = other.Close() })
		if err := other.PingContext(ctx); err != nil {
			t.Fatal(err)
		}
		group.Add(1)
		go func() {
			defer group.Done()
			<-start
			errorsFound <- migrateFS(ctx, other, source, MigrationOptions{})
		}()
	}
	close(start)
	group.Wait()
	close(errorsFound)
	for err := range errorsFound {
		if err != nil {
			t.Fatal(err)
		}
	}
	if migrationCount(t, db, `SELECT COUNT(*) FROM migration_fixture`) != 2 || migrationCount(t, db, `SELECT COUNT(*) FROM schema_migrations WHERE dirty=FALSE`) != 2 {
		t.Fatal("concurrent runners applied migration more than once")
	}
}

func TestMigrationLedgerIntegrationCancellationDoesNotLeakLock(t *testing.T) {
	db := migrationIntegrationDB(t)
	ctx := context.Background()
	holder, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	var database string
	if err := holder.QueryRowContext(ctx, `SELECT DATABASE()`).Scan(&database); err != nil {
		t.Fatal(err)
	}
	name := migrationLockName(database)
	var acquired int
	if err := holder.QueryRowContext(ctx, `SELECT GET_LOCK(?,0)`, name).Scan(&acquired); err != nil || acquired != 1 {
		t.Fatalf("could not hold fixture lock: %v", err)
	}
	source := fstest.MapFS{"001_once.sql": {Data: []byte("CREATE TABLE IF NOT EXISTS migration_fixture (id INT) ENGINE=InnoDB;")}}
	wait, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	err = migrateFS(wait, db, source, MigrationOptions{})
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("blocked runner ignored cancellation: %v", err)
	}
	if err := holder.QueryRowContext(ctx, `SELECT RELEASE_LOCK(?)`, name).Scan(&acquired); err != nil || acquired != 1 {
		t.Fatal(fmt.Errorf("fixture release: %v", err))
	}
	retry, retryCancel := context.WithTimeout(ctx, 5*time.Second)
	defer retryCancel()
	if err := migrateFS(retry, db, source, MigrationOptions{}); err != nil {
		t.Fatalf("canceled waiter leaked a lock or pool connection: %v", err)
	}
}
