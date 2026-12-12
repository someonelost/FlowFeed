package platform

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"flowfeed/migrations"
)

var (
	ErrMigrationChecksum = errors.New("migration checksum or identity changed")
	ErrMigrationMissing  = errors.New("recorded migration file is missing")
	ErrMigrationDirty    = errors.New("migration requires recovery")
	ErrMigrationOrder    = errors.New("migration version precedes recorded history")
	ErrMigrationLocked   = errors.New("migration lock is held by another connection")
	ErrMigrationReplay   = errors.New("unfinished statement is not safe to replay automatically")
)

// MigrationOptions only permits an explicit recovery of the named dirty version.
// Normal startup of the migration command never silently retries uncertain DDL.
type MigrationOptions struct {
	ResumeVersion int64
}

type migrationFile struct {
	Version    int64
	Name       string
	Checksum   string
	Statements []string
}

type migrationRecord struct {
	Version, StartedAt int64
	Name, Checksum     string
	Total, Completed   int
	Dirty              bool
	AppliedAt          sql.NullInt64
}

var migrationName = regexp.MustCompile(`^([0-9]+)_[A-Za-z0-9_]+\.sql$`)
var replayableCreate = regexp.MustCompile(`(?is)^CREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+[A-Za-z0-9_]+\s*\(.*\)\s+ENGINE\s*=\s*InnoDB\s*$`)

const migrationLedgerDDL = `CREATE TABLE IF NOT EXISTS schema_migrations (
 version BIGINT NOT NULL PRIMARY KEY,
 file_name VARCHAR(255) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
 checksum_sha256 CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
 statement_count INT NOT NULL,
 completed_statements INT NOT NULL DEFAULT 0,
 dirty BOOLEAN NOT NULL,
 started_at BIGINT NOT NULL,
 applied_at BIGINT NULL,
 last_error VARCHAR(1000) NOT NULL DEFAULT '',
 CONSTRAINT ck_schema_migrations_progress CHECK (completed_statements>=0 AND completed_statements<=statement_count)
) ENGINE=InnoDB`

// Migrate remains an explicit command; API/Worker startup does not change schema.
func Migrate(ctx context.Context, db *sql.DB) error {
	return MigrateWithOptions(ctx, db, MigrationOptions{})
}

func MigrateWithOptions(ctx context.Context, db *sql.DB, options MigrationOptions) error {
	return migrateFS(ctx, db, migrations.FS, options)
}

func loadMigrationFiles(source fs.FS) ([]migrationFile, error) {
	entries, err := fs.ReadDir(source, ".")
	if err != nil {
		return nil, err
	}
	var result []migrationFile
	versions := make(map[int64]bool)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		match := migrationName.FindStringSubmatch(entry.Name())
		if match == nil || len(entry.Name()) > 255 {
			return nil, fmt.Errorf("invalid migration filename %q", entry.Name())
		}
		version, err := strconv.ParseInt(match[1], 10, 64)
		if err != nil || version <= 0 || versions[version] {
			return nil, fmt.Errorf("invalid or duplicate migration version in %q", entry.Name())
		}
		versions[version] = true
		raw, err := fs.ReadFile(source, entry.Name())
		if err != nil {
			return nil, err
		}
		if !utf8.Valid(raw) {
			return nil, fmt.Errorf("migration %s is not UTF-8", entry.Name())
		}
		// Git may use CRLF on Windows and LF in Linux. Their source identity is
		// the same; all other edits, including comments, change the checksum.
		canonical := strings.ReplaceAll(strings.TrimPrefix(string(raw), "\ufeff"), "\r\n", "\n")
		sum := sha256.Sum256([]byte(canonical))
		statements := migrationStatements([]byte(canonical))
		if len(statements) == 0 {
			return nil, fmt.Errorf("migration %s contains no statements", entry.Name())
		}
		result = append(result, migrationFile{version, entry.Name(), hex.EncodeToString(sum[:]), statements})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Version < result[j].Version })
	if len(result) == 0 {
		return nil, errors.New("migration bundle contains no SQL files")
	}
	return result, nil
}

func migrationLockName(database string) string {
	sum := sha256.Sum256([]byte(database))
	return "flowfeed:migrate:" + hex.EncodeToString(sum[:20])
}

func migrateFS(ctx context.Context, db *sql.DB, source fs.FS, options MigrationOptions) (result error) {
	if options.ResumeVersion < 0 {
		return errors.New("resume migration version must be positive")
	}
	files, err := loadMigrationFiles(source)
	if err != nil {
		return err
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	var database sql.NullString
	if err = conn.QueryRowContext(ctx, `SELECT DATABASE()`).Scan(&database); err != nil {
		return err
	}
	if !database.Valid || database.String == "" {
		return errors.New("migration requires an explicitly selected database")
	}
	name := migrationLockName(database.String)
	var locked sql.NullInt64
	if err = conn.QueryRowContext(ctx, `SELECT GET_LOCK(?,30)`, name).Scan(&locked); err != nil {
		// The response may have been lost after the server acquired the lock.
		// Discard the physical connection rather than returning it to the pool.
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		return fmt.Errorf("acquire migration lock: %w", err)
	}
	if !locked.Valid || locked.Int64 != 1 {
		return ErrMigrationLocked
	}
	defer func() {
		release, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		var released sql.NullInt64
		err := conn.QueryRowContext(release, `SELECT RELEASE_LOCK(?)`, name).Scan(&released)
		if err != nil || !released.Valid || released.Int64 != 1 {
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			if result == nil {
				if err == nil {
					err = errors.New("connection no longer owns the migration lock")
				}
				result = fmt.Errorf("release migration lock: %w", err)
			}
		}
	}()
	if _, err = conn.ExecContext(ctx, migrationLedgerDDL); err != nil {
		return err
	}
	records, err := readMigrationRecords(ctx, conn)
	if err != nil {
		return err
	}
	if err = validateMigrationHistory(files, records, options); err != nil {
		return err
	}
	for _, file := range files {
		record, found := records[file.Version]
		if found && !record.Dirty {
			continue
		}
		completed := record.Completed
		if !found {
			if _, err = conn.ExecContext(ctx, `INSERT INTO schema_migrations (version,file_name,checksum_sha256,statement_count,completed_statements,dirty,started_at) VALUES (?,?,?,?,0,TRUE,?)`, file.Version, file.Name, file.Checksum, len(file.Statements), time.Now().UnixMilli()); err != nil {
				return err
			}
		}
		for index := completed; index < len(file.Statements); index++ {
			if _, err = conn.ExecContext(ctx, file.Statements[index]); err != nil {
				noteMigrationFailure(conn, file.Version, err)
				return fmt.Errorf("migration %s statement %d is dirty: %w", file.Name, index+1, err)
			}
			if err = migrationUpdateOne(ctx, conn, `UPDATE schema_migrations SET completed_statements=?,last_error='' WHERE version=? AND checksum_sha256=? AND dirty=TRUE AND completed_statements=?`, index+1, file.Version, file.Checksum, index); err != nil {
				return fmt.Errorf("migration %s statement %d executed but checkpoint uncertain; inspect before recovery: %w", file.Name, index+1, err)
			}
		}
		if err = migrationUpdateOne(ctx, conn, `UPDATE schema_migrations SET dirty=FALSE,applied_at=?,last_error='' WHERE version=? AND checksum_sha256=? AND dirty=TRUE AND completed_statements=statement_count`, time.Now().UnixMilli(), file.Version, file.Checksum); err != nil {
			return fmt.Errorf("migration %s completion uncertain: %w", file.Name, err)
		}
	}
	return nil
}

// CheckSchema is a read-only startup gate for the exact embedded migration set.
func CheckSchema(ctx context.Context, db *sql.DB) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	files, err := loadMigrationFiles(migrations.FS)
	if err != nil {
		return err
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	records, err := readMigrationRecords(ctx, conn)
	if err != nil {
		return fmt.Errorf("read schema ledger (run migrate before API): %w", err)
	}
	if err = validateMigrationHistory(files, records, MigrationOptions{}); err != nil {
		return err
	}
	for _, file := range files {
		if _, ok := records[file.Version]; !ok {
			return fmt.Errorf("migration %s not applied; run migrate before API", file.Name)
		}
	}
	return nil
}

func readMigrationRecords(ctx context.Context, conn *sql.Conn) (map[int64]migrationRecord, error) {
	rows, err := conn.QueryContext(ctx, `SELECT version,file_name,checksum_sha256,statement_count,completed_statements,dirty,started_at,applied_at FROM schema_migrations ORDER BY version`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[int64]migrationRecord)
	for rows.Next() {
		var record migrationRecord
		if err := rows.Scan(&record.Version, &record.Name, &record.Checksum, &record.Total, &record.Completed, &record.Dirty, &record.StartedAt, &record.AppliedAt); err != nil {
			return nil, err
		}
		result[record.Version] = record
	}
	return result, rows.Err()
}

func validateMigrationHistory(files []migrationFile, records map[int64]migrationRecord, options MigrationOptions) error {
	byVersion := make(map[int64]migrationFile, len(files))
	for _, file := range files {
		byVersion[file.Version] = file
	}
	var highest, dirtyVersion int64
	for version, record := range records {
		file, ok := byVersion[version]
		if !ok {
			return fmt.Errorf("%w: %s (version %d)", ErrMigrationMissing, record.Name, version)
		}
		if record.Name != file.Name || record.Checksum != file.Checksum || record.Total != len(file.Statements) {
			return fmt.Errorf("%w: %s", ErrMigrationChecksum, file.Name)
		}
		if record.Completed < 0 || record.Completed > record.Total || record.StartedAt <= 0 || (!record.Dirty && (record.Completed != record.Total || !record.AppliedAt.Valid || record.AppliedAt.Int64 <= 0)) || (record.Dirty && record.AppliedAt.Valid) {
			return fmt.Errorf("%w: inconsistent ledger for %s", ErrMigrationDirty, file.Name)
		}
		highest = max(highest, version)
		if record.Dirty {
			if dirtyVersion != 0 {
				return fmt.Errorf("%w: more than one unfinished version", ErrMigrationDirty)
			}
			dirtyVersion = version
		}
	}
	if dirtyVersion != 0 {
		if dirtyVersion != highest || options.ResumeVersion != dirtyVersion {
			return fmt.Errorf("%w: version %d; inspect schema_migrations, then use migrate -resume %d only for replay-safe recovery", ErrMigrationDirty, dirtyVersion, dirtyVersion)
		}
		record, file := records[dirtyVersion], byVersion[dirtyVersion]
		if record.Completed < record.Total && !migrationStatementReplaySafe(file.Statements[record.Completed]) {
			return fmt.Errorf("%w: %s statement %d; manual schema reconciliation is required", ErrMigrationReplay, file.Name, record.Completed+1)
		}
	} else if options.ResumeVersion != 0 {
		return fmt.Errorf("resume version %d is not dirty", options.ResumeVersion)
	}
	for _, file := range files {
		if _, found := records[file.Version]; !found && file.Version < highest {
			return fmt.Errorf("%w: %s", ErrMigrationOrder, file.Name)
		}
	}
	return nil
}

func migrationStatementReplaySafe(statement string) bool {
	if replayableCreate.MatchString(statement) {
		return true
	}
	// Only these bootstrap inserts have known singleton primary keys. INSERT
	// IGNORE in general is not proof that repeating a statement is idempotent.
	compact := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return unicode.ToLower(r)
	}, statement)
	return compact == "insertignoreintoheat_projection(singleton,version)values(1,0)" || compact == "insertignoreintomedia_budget(singleton)values(1)"
}

func migrationUpdateOne(ctx context.Context, conn *sql.Conn, query string, args ...any) error {
	result, err := conn.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return errors.New("migration ledger checkpoint was not updated exactly once")
	}
	return nil
}

func noteMigrationFailure(conn *sql.Conn, version int64, failure error) {
	message := []rune(strings.ToValidUTF8(failure.Error(), "?"))
	if len(message) > 1000 {
		message = message[:1000]
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	// The original execution error remains the result if the connection itself
	// failed. The already-committed dirty marker still prevents silent success.
	_, _ = conn.ExecContext(ctx, `UPDATE schema_migrations SET last_error=? WHERE version=? AND dirty=TRUE`, string(message), version)
}

// Migration SQL deliberately excludes procedures and semicolons in literals.
// Strip whole-line comments before splitting, including comment semicolons.
func migrationStatements(raw []byte) []string {
	var clean []string
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "--") {
			clean = append(clean, line)
		}
	}
	var statements []string
	for _, statement := range strings.Split(strings.Join(clean, "\n"), ";") {
		if statement = strings.TrimSpace(statement); statement != "" {
			statements = append(statements, statement)
		}
	}
	return statements
}
