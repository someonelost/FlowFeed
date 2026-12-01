package platform

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Addr, DSN, RedisAddr, RedisPassword, RabbitURL, KafkaTopic, MediaDir string
	KafkaBrokers                                                         []string
	SessionTTL                                                           time.Duration
	SecureCookie                                                         bool
	FanoutThreshold                                                      int64
}

// LoadEnv loads a simple local KEY=value file without replacing process env.
// Shell expansion is deliberately not supported: secrets are data, not code.
func LoadEnv(path string) error {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			return fmt.Errorf("invalid env line")
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			v = v[1 : len(v)-1]
		}
		if _, exists := os.LookupEnv(k); !exists {
			if err := os.Setenv(k, v); err != nil {
				return err
			}
		}
	}
	return scanner.Err()
}

func Load() (Config, error) {
	if err := LoadEnv(".env"); err != nil {
		return Config{}, err
	}
	c := Config{Addr: env("HTTP_ADDR", ":8080"), DSN: env("MYSQL_DSN", "flowfeed:flowfeed_dev@tcp(127.0.0.1:3306)/flowfeed?charset=utf8mb4&parseTime=true"), RedisAddr: env("REDIS_ADDR", "127.0.0.1:6379"), RedisPassword: os.Getenv("REDIS_PASSWORD"), RabbitURL: env("RABBIT_URL", "amqp://flowfeed:flowfeed_dev@127.0.0.1:5672/"), KafkaBrokers: strings.Split(env("KAFKA_BROKERS", "127.0.0.1:9092"), ","), KafkaTopic: env("KAFKA_TOPIC", "flowfeed.behavior.v1"), MediaDir: env("MEDIA_DIR", "data/media"), SessionTTL: 7 * 24 * time.Hour, FanoutThreshold: 1000}
	var err error
	if raw := os.Getenv("FANOUT_THRESHOLD"); raw != "" {
		c.FanoutThreshold, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || c.FanoutThreshold < 1 {
			return c, fmt.Errorf("invalid FANOUT_THRESHOLD")
		}
	}
	if raw := os.Getenv("COOKIE_SECURE"); raw != "" {
		c.SecureCookie, err = strconv.ParseBool(raw)
		if err != nil {
			return c, fmt.Errorf("invalid COOKIE_SECURE")
		}
	}
	return c, nil
}
func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}
