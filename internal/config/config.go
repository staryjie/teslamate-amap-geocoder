package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Mode 决定程序对“已有地址”的处理方式。
type Mode string

const (
	// ModeFill 只补外键为空的记录，不动 TeslaMate 已经写入的真实 OSM 地址。
	ModeFill Mode = "fill"
	// ModeTakeover 补空，并把 osm_type='unknown' 的占位地址替换为高德地址。
	// 通常需要同时阻断 TeslaMate 访问 Nominatim，否则可能被 OSM 结果覆盖。
	ModeTakeover Mode = "takeover"
)

// Config 全部来自环境变量，不读取配置文件。
type Config struct {
	DatabaseDSN      string
	DatabaseMaxConns int32

	AMapKey     string
	AMapBaseURL string
	AMapQPS     float64
	AMapTimeout time.Duration
	AMapRadius  int

	Mode         Mode
	WaitFill     time.Duration
	WaitTakeover time.Duration

	MQTTURL      string
	MQTTTopic    string
	MQTTUsername string
	MQTTPassword string
	MQTTClientID string

	ReconcileInterval time.Duration
	FullScanAt        string
	BatchSize         int

	Schema          string
	Calibrate       bool
	CalibrateSample int
	CalibrateStrict bool

	DryRun    bool
	LogLevel  string
	LogFormat string
}

var schemaPattern = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

// Load 读取并校验环境变量。needAMap/needMQTT 由具体子命令决定，
// 避免 plan/verify 这类只读命令因为没有高德 Key 而无法运行。
func Load(needAMap, needMQTT bool) (*Config, error) {
	cfg := &Config{
		DatabaseMaxConns:  int32(envInt("DATABASE_MAX_CONNS", 5)),
		AMapKey:           os.Getenv("AMAP_KEY"),
		AMapBaseURL:       env("AMAP_BASE_URL", "https://restapi.amap.com"),
		AMapQPS:           envFloat("AMAP_QPS", 3),
		AMapTimeout:       envDuration("AMAP_TIMEOUT", 8*time.Second),
		AMapRadius:        envInt("AMAP_RADIUS", 1000),
		Mode:              Mode(strings.ToLower(env("GEOCODE_MODE", string(ModeFill)))),
		WaitFill:          envDuration("GEOCODE_WAIT_FILL", 2*time.Minute),
		WaitTakeover:      envDuration("GEOCODE_WAIT_TAKEOVER", 5*time.Second),
		MQTTURL:           env("MQTT_URL", "tcp://mosquitto:1883"),
		MQTTTopic:         env("MQTT_TOPIC", "teslamate/cars/+/state"),
		MQTTUsername:      os.Getenv("MQTT_USERNAME"),
		MQTTPassword:      os.Getenv("MQTT_PASSWORD"),
		MQTTClientID:      env("MQTT_CLIENT_ID", defaultClientID()),
		ReconcileInterval: envDuration("RECONCILE_INTERVAL", 5*time.Minute),
		FullScanAt:        env("FULL_SCAN_AT", "04:30"),
		BatchSize:         envInt("BATCH_SIZE", 50),
		Schema:            env("GEOCODE_SCHEMA", "geocode"),
		Calibrate:         envBool("AMAP_CALIBRATE", true),
		CalibrateSample:   envInt("AMAP_CALIBRATE_SAMPLES", 5),
		CalibrateStrict:   envBool("AMAP_CALIBRATE_STRICT", false),
		DryRun:            envBool("DRY_RUN", false),
		LogLevel:          env("LOG_LEVEL", "info"),
		LogFormat:         env("LOG_FORMAT", "text"),
	}

	cfg.DatabaseDSN = buildDSN()

	if err := cfg.Validate(needAMap, needMQTT); err != nil {
		return nil, err
	}
	return cfg, nil
}

// Validate 做参数级校验，不访问数据库和网络。
func (c *Config) Validate(needAMap, needMQTT bool) error {
	var errs []string

	if c.DatabaseDSN == "" {
		errs = append(errs, "数据库连接信息为空，请设置 DATABASE_DSN 或 DATABASE_HOST/DATABASE_NAME 等变量")
	}
	if c.Mode != ModeFill && c.Mode != ModeTakeover {
		errs = append(errs, fmt.Sprintf("GEOCODE_MODE 只能是 %q 或 %q，当前为 %q", ModeFill, ModeTakeover, c.Mode))
	}
	if !schemaPattern.MatchString(c.Schema) {
		errs = append(errs, fmt.Sprintf("GEOCODE_SCHEMA 不是合法标识符: %q", c.Schema))
	}
	if c.BatchSize <= 0 {
		errs = append(errs, "BATCH_SIZE 必须大于 0")
	}
	if c.AMapQPS <= 0 {
		errs = append(errs, "AMAP_QPS 必须大于 0")
	}
	if c.AMapRadius < 0 || c.AMapRadius > 3000 {
		errs = append(errs, "AMAP_RADIUS 必须在 0~3000 之间")
	}
	if _, err := time.Parse("15:04", c.FullScanAt); err != nil {
		errs = append(errs, fmt.Sprintf("FULL_SCAN_AT 必须形如 04:30，当前为 %q", c.FullScanAt))
	}
	if u, err := url.Parse(c.AMapBaseURL); err != nil || u.Scheme == "" || u.Host == "" {
		errs = append(errs, fmt.Sprintf("AMAP_BASE_URL 不合法: %q", c.AMapBaseURL))
	}
	if needAMap && strings.TrimSpace(c.AMapKey) == "" {
		errs = append(errs, "缺少 AMAP_KEY（必须是高德“Web服务”类型的 Key）")
	}
	if needMQTT && strings.TrimSpace(c.MQTTURL) == "" {
		errs = append(errs, "缺少 MQTT_URL")
	}

	if len(errs) > 0 {
		return fmt.Errorf("配置错误：%s", strings.Join(errs, "；"))
	}
	return nil
}

// IsTakeover 报告是否处于接管模式。
func (c *Config) IsTakeover() bool { return c.Mode == ModeTakeover }

// WaitDuration 返回等待 TeslaMate 写完地址的时间。
func (c *Config) WaitDuration() time.Duration {
	if c.IsTakeover() {
		return c.WaitTakeover
	}
	return c.WaitFill
}

// FullScanClock 返回每日全量扫描的本地时间点。
func (c *Config) FullScanClock() (hour, minute int) {
	t, _ := time.Parse("15:04", c.FullScanAt)
	return t.Hour(), t.Minute()
}

func buildDSN() string {
	if v := strings.TrimSpace(os.Getenv("DATABASE_DSN")); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("DATABASE_URL")); v != "" {
		return v
	}
	host := env("DATABASE_HOST", "database")
	port := env("DATABASE_PORT", "5432")
	user := env("DATABASE_USER", "teslamate")
	pass := os.Getenv("DATABASE_PASS")
	if pass == "" {
		pass = os.Getenv("DATABASE_PASSWORD")
	}
	name := env("DATABASE_NAME", "teslamate")
	sslmode := env("DATABASE_SSLMODE", "disable")

	u := &url.URL{
		Scheme: "postgres",
		Host:   net.JoinHostPort(host, port),
		Path:   name,
	}
	if pass != "" {
		u.User = url.UserPassword(user, pass)
	} else {
		u.User = url.User(user)
	}
	q := u.Query()
	q.Set("sslmode", sslmode)
	u.RawQuery = q.Encode()
	return u.String()
}

func defaultClientID() string {
	host, err := os.Hostname()
	if err != nil || host == "" {
		host = "unknown"
	}
	host = regexp.MustCompile(`[^A-Za-z0-9_-]`).ReplaceAllString(host, "-")
	return fmt.Sprintf("teslamate-amap-geocoder-%s-%d", host, os.Getpid())
}

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return def
}

func envInt(key string, def int) int {
	v := env(key, "")
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

func envFloat(key string, def float64) float64 {
	v := env(key, "")
	if v == "" {
		return def
	}
	n, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return def
	}
	return n
}

func envBool(key string, def bool) bool {
	v := strings.ToLower(env(key, ""))
	switch v {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return def
	}
}

func envDuration(key string, def time.Duration) time.Duration {
	v := env(key, "")
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return def
	}
	return d
}
