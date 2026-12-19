// Command dbbench measures one specific deep-pagination query on synthetic data.
// It is restricted to explicitly disposable local test databases.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"strata/internal/platform"
	"strata/internal/testdb"
)

func main() {
	rows := flag.Int("rows", 100000, "synthetic rows 1000..1000000")
	dsn := flag.String("dsn", "", "required local test database DSN")
	out := flag.String("out", "data/dbbench.json", "report path")
	flag.Parse()
	if flag.NArg() != 0 || *rows < 1000 || *rows > 1000000 || *out == "" {
		die(fmt.Errorf("invalid arguments"))
	}
	cfg, err := testdb.Parse(*dsn, "storage")
	check(err)
	if !strings.HasPrefix(cfg.Addr, "127.0.0.1:") {
		die(fmt.Errorf("requires explicit local test database"))
	}
	check(os.MkdirAll(filepath.Dir(*out), 0700))
	if info, err := os.Stat(*out); err == nil && !info.Mode().IsRegular() {
		die(fmt.Errorf("output must be a regular file"))
	} else if err != nil && !os.IsNotExist(err) {
		die(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	db, err := sql.Open("mysql", cfg.FormatDSN())
	check(err)
	defer db.Close()
	check(platform.Migrate(ctx, db))
	name := "bench_" + fmt.Sprint(time.Now().UnixNano())
	r, err := db.ExecContext(ctx, "INSERT INTO users(username,display_name,password_hash,created_at) VALUES (?,?,?,?)", name, "Benchmark fixture", "not-a-login-hash", time.Now().UnixMilli())
	check(err)
	author, err := r.LastInsertId()
	check(err)
	at := time.Now().UnixMilli()
	for start := 0; start < *rows; start += 500 {
		n := min(500, *rows-start)
		values := make([]string, 0, n)
		args := make([]any, 0, n*7)
		for j := 0; j < n; j++ {
			values = append(values, "(?,?,?,'/media/fixture.mp4','','published',?,?)")
			args = append(args, author, "Synthetic fixture", "", at+int64(start+j), at)
		}
		_, err = db.ExecContext(ctx, "INSERT INTO videos(author_id,title,description,media_path,cover_path,status,published_at,created_at) VALUES "+strings.Join(values, ","), args...)
		check(err)
	}
	var rowCount int
	check(db.QueryRowContext(ctx, "SELECT COUNT(*) FROM videos WHERE author_id=?", author).Scan(&rowCount))
	offset := rowCount - 20
	// Isolate this run's author so prior fixture runs do not change query size.
	offsetSQL := "SELECT id,published_at FROM videos WHERE author_id=? AND status='published' ORDER BY published_at DESC,id DESC LIMIT 20 OFFSET ?"
	cursorSQL := "SELECT id,published_at FROM videos WHERE author_id=? AND status='published' AND (published_at<? OR (published_at=? AND id<?)) ORDER BY published_at DESC,id DESC LIMIT 20"
	var anchorID, anchorAt int64
	check(db.QueryRowContext(ctx, "SELECT id,published_at FROM videos WHERE author_id=? AND status='published' ORDER BY published_at DESC,id DESC LIMIT 1 OFFSET ?", author, offset-1).Scan(&anchorID, &anchorAt))
	run := func(q string, args ...any) float64 {
		start := time.Now()
		result, err := db.QueryContext(ctx, q, args...)
		check(err)
		count := 0
		for result.Next() {
			var id, at int64
			check(result.Scan(&id, &at))
			count++
		}
		check(result.Err())
		check(result.Close())
		if count != 20 {
			die(fmt.Errorf("unexpected row count %d", count))
		}
		return float64(time.Since(start).Microseconds()) / 1000
	}
	off := make([]float64, 21)
	cur := make([]float64, 21)
	for i := range off {
		off[i] = run(offsetSQL, author, offset)
		cur[i] = run(cursorSQL, author, anchorAt, anchorAt, anchorID)
	}
	sort.Float64s(off)
	sort.Float64s(cur)
	explain := func(q string, args ...any) []string {
		res, err := db.QueryContext(ctx, "EXPLAIN ANALYZE "+q, args...)
		check(err)
		defer res.Close()
		var lines []string
		for res.Next() {
			var line string
			check(res.Scan(&line))
			lines = append(lines, line)
		}
		check(res.Err())
		return lines
	}
	var version string
	check(db.QueryRowContext(ctx, "SELECT VERSION()").Scan(&version))
	report := map[string]any{"time": time.Now().UTC().Format(time.RFC3339), "mysql_version": version, "rows_this_author": rowCount, "deep_offset": offset, "page_size": 20, "samples": 21, "offset_p50_ms": off[10], "cursor_p50_ms": cur[10], "offset_explain_analyze": explain(offsetSQL, author, offset), "cursor_explain_analyze": explain(cursorSQL, author, anchorAt, anchorAt, anchorID), "note": "synthetic single author, warm local DB, alternating queries; not service throughput or production capacity"}
	b, _ := json.MarshalIndent(report, "", "  ")
	fmt.Println(string(b))
	check(os.WriteFile(*out, b, 0600))
}
func check(err error) {
	if err != nil {
		die(err)
	}
}
func die(err error) { fmt.Fprintln(os.Stderr, err); os.Exit(1) }
