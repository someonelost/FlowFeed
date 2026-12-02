package platform

import (
	"strings"
	"testing"
)

func TestMigrationCommentSemicolonDoesNotBecomeSQL(t *testing.T) {
	statements := migrationStatements([]byte("-- Record intent; only worker changes facts.\nCREATE TABLE example (id INT);\n-- Another comment; still not SQL.\nINSERT INTO example VALUES (1);\n"))
	if len(statements) != 2 || !strings.HasPrefix(statements[0], "CREATE TABLE") || !strings.HasPrefix(statements[1], "INSERT INTO") {
		t.Fatalf("comment text leaked into SQL: %#v", statements)
	}
}
