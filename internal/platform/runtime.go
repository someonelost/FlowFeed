package platform

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"flowfeed/migrations"
	_ "github.com/go-sql-driver/mysql"
	"github.com/redis/go-redis/v9"
)

func Context() (context.Context, context.CancelFunc) {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}
func OpenDB(ctx context.Context, c Config) (*sql.DB, error) {
	db, err := sql.Open("mysql", c.DSN)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(30)
	db.SetMaxIdleConns(10)
	db.SetConnMaxLifetime(5 * time.Minute)
	pingctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err = db.PingContext(pingctx); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}
func Redis(c Config) *redis.Client {
	return redis.NewClient(&redis.Options{Addr: c.RedisAddr, Password: c.RedisPassword, DialTimeout: 500 * time.Millisecond, ReadTimeout: 500 * time.Millisecond, WriteTimeout: 500 * time.Millisecond, MaxRetries: 0, ContextTimeoutEnabled: true})
}
func Migrate(ctx context.Context, db *sql.DB) error {
	// Explicit command only; application startup never races schema changes.
	files, err := migrations.FS.ReadDir(".")
	if err != nil {
		return err
	}
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), ".sql") {
			continue
		}
		b, err := migrations.FS.ReadFile(f.Name())
		if err != nil {
			return err
		}
		for _, statement := range strings.Split(string(b), ";") {
			lines := strings.Split(statement, "\n")
			var clean []string
			for _, line := range lines {
				if !strings.HasPrefix(strings.TrimSpace(line), "--") {
					clean = append(clean, line)
				}
			}
			statement = strings.TrimSpace(strings.Join(clean, "\n"))
			if statement == "" {
				continue
			}
			if _, err = db.ExecContext(ctx, statement); err != nil {
				return fmt.Errorf("migration %s: %w", f.Name(), err)
			}
		}
	}
	return nil
}
