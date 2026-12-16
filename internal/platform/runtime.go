package platform

import (
	"context"
	"database/sql"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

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
	if c.SQLMaxOpen == 0 {
		c.SQLMaxOpen, c.SQLMaxIdle = 30, 10
	}
	db.SetMaxOpenConns(c.SQLMaxOpen)
	db.SetMaxIdleConns(c.SQLMaxIdle)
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
