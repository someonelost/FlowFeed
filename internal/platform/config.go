package platform

import (
	"bufio"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"flowfeed/internal/domain"

	amqp "github.com/rabbitmq/amqp091-go"
)

type Config struct {
	SQLMaxOpen, SQLMaxIdle                                               int
	Addr, DSN, RedisAddr, RedisPassword, RabbitURL, KafkaTopic, MediaDir string
	KafkaBrokers                                                         []string
	SessionTTL                                                           time.Duration
	SecureCookie                                                         bool
	PublicOrigin                                                         string
	TrustedProxies                                                       []netip.Prefix
	FanoutThreshold                                                      int64
	HeadIndexTTL, PageIndexTTL, CardTTL, CountTTL                        time.Duration
	HotResultTTL, HotSnapshotTTL                                         time.Duration
	RabbitManagementURL                                                  string
	DispatchRabbitWorkers, DispatchKafkaWorkers                          int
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
	c := Config{Addr: env("HTTP_ADDR", "127.0.0.1:8080"), DSN: env("MYSQL_DSN", "flowfeed:flowfeed_dev@tcp(127.0.0.1:3306)/flowfeed?charset=utf8mb4&parseTime=true"), RedisAddr: env("REDIS_ADDR", "127.0.0.1:6379"), RedisPassword: os.Getenv("REDIS_PASSWORD"), RabbitURL: env("RABBIT_URL", "amqp://flowfeed:flowfeed_dev@127.0.0.1:5672/"), KafkaBrokers: strings.Split(env("KAFKA_BROKERS", "127.0.0.1:9092"), ","), KafkaTopic: env("KAFKA_TOPIC", "flowfeed.behavior.v1"), MediaDir: env("MEDIA_DIR", "data/media"), SessionTTL: 7 * 24 * time.Hour, FanoutThreshold: domain.DefaultFanoutThreshold}
	var err error
	if err = ValidateRabbitURL(c.RabbitURL); err != nil {
		return c, err
	}
	c.RabbitManagementURL = env("RABBIT_MANAGEMENT_URL", "http://127.0.0.1:15672")
	for _, setting := range []struct {
		name  string
		value *int
	}{
		{"DISPATCH_RABBIT_WORKERS", &c.DispatchRabbitWorkers},
		{"DISPATCH_KAFKA_WORKERS", &c.DispatchKafkaWorkers},
	} {
		*setting.value = 1
		if raw := os.Getenv(setting.name); raw != "" {
			value, parseErr := strconv.Atoi(raw)
			if parseErr != nil || value < 1 || value > 8 {
				return c, fmt.Errorf("invalid %s: expected 1..8", setting.name)
			}
			*setting.value = value
		}
	}
	c.SQLMaxOpen, c.SQLMaxIdle = 30, 10
	if raw := os.Getenv("SQL_MAX_OPEN"); raw != "" {
		c.SQLMaxOpen, err = strconv.Atoi(raw)
		if err != nil || c.SQLMaxOpen < 1 || c.SQLMaxOpen > 1000 {
			return c, fmt.Errorf("invalid SQL_MAX_OPEN")
		}
		c.SQLMaxIdle = min(10, c.SQLMaxOpen)
	}
	if raw := os.Getenv("SQL_MAX_IDLE"); raw != "" {
		c.SQLMaxIdle, err = strconv.Atoi(raw)
		if err != nil || c.SQLMaxIdle < 0 || c.SQLMaxIdle > c.SQLMaxOpen {
			return c, fmt.Errorf("invalid SQL_MAX_IDLE")
		}
	}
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
	if raw := os.Getenv("PUBLIC_ORIGIN"); raw != "" {
		u, parseErr := url.Parse(raw)
		if parseErr != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || raw != "https://"+u.Host || strings.HasSuffix(u.Host, ":") {
			return c, fmt.Errorf("PUBLIC_ORIGIN must be an exact HTTPS origin without a trailing slash")
		}
		if (strings.Contains(u.Hostname(), ":") && net.ParseIP(u.Hostname()) == nil) || (u.Port() != "" && !validOriginPort(u.Port())) {
			return c, fmt.Errorf("invalid PUBLIC_ORIGIN host or port")
		}
		c.PublicOrigin, c.SecureCookie = raw, true
	}
	if raw := strings.TrimSpace(os.Getenv("TRUSTED_PROXY_CIDRS")); raw != "" {
		if c.PublicOrigin == "" {
			return c, fmt.Errorf("TRUSTED_PROXY_CIDRS requires PUBLIC_ORIGIN")
		}
		parts := strings.Split(raw, ",")
		if len(parts) > 16 {
			return c, fmt.Errorf("too many TRUSTED_PROXY_CIDRS")
		}
		for _, part := range parts {
			prefix, err := netip.ParsePrefix(strings.TrimSpace(part))
			if err != nil || prefix.Bits() == 0 || prefix.Addr().Is4In6() {
				return c, fmt.Errorf("invalid TRUSTED_PROXY_CIDRS")
			}
			c.TrustedProxies = append(c.TrustedProxies, prefix.Masked())
		}
	}
	for _, setting := range []struct {
		name              string
		value             *time.Duration
		fallback, maximum time.Duration
	}{
		{"CACHE_HEAD_INDEX_TTL", &c.HeadIndexTTL, 5 * time.Second, time.Minute},
		{"CACHE_PAGE_INDEX_TTL", &c.PageIndexTTL, 30 * time.Second, 10 * time.Minute},
		{"CACHE_CARD_TTL", &c.CardTTL, 2 * time.Minute, time.Hour},
		{"CACHE_COUNT_TTL", &c.CountTTL, 5 * time.Second, time.Minute},
		{"HOT_RESULT_TTL", &c.HotResultTTL, 15 * time.Second, time.Minute},
		{"HOT_SNAPSHOT_TTL", &c.HotSnapshotTTL, time.Minute, 5 * time.Minute},
	} {
		*setting.value = setting.fallback
		if raw, present := os.LookupEnv(setting.name); present {
			value, err := time.ParseDuration(raw)
			if err != nil || value < 100*time.Millisecond || value > setting.maximum {
				return c, fmt.Errorf("invalid %s: expected duration between 100ms and %s", setting.name, setting.maximum)
			}
			*setting.value = value
		}
	}
	if c.HotResultTTL >= c.HotSnapshotTTL {
		return c, fmt.Errorf("HOT_RESULT_TTL must be shorter than HOT_SNAPSHOT_TTL")
	}
	return c, nil
}

func ValidateRabbitURL(raw string) error {
	u, err := amqp.ParseURI(raw)
	if err != nil || u.Host == "" || u.Port < 1 || u.Port > 65535 {
		return fmt.Errorf("invalid RABBIT_URL: expected a valid AMQP endpoint")
	}
	for _, method := range u.AuthMechanism {
		switch strings.ToUpper(method) {
		case "PLAIN", "AMQPLAIN", "EXTERNAL":
		default:
			return fmt.Errorf("invalid RABBIT_URL: unsupported authentication mechanism")
		}
	}
	return nil
}
func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func validOriginPort(raw string) bool {
	n, err := strconv.Atoi(raw)
	return err == nil && n > 0 && n <= 65535 && n != 443 && strconv.Itoa(n) == raw
}
