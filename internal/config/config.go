package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

const (
	EnvDevelopment = "development"
	EnvProduction  = "production"

	LogFormatJSON = "json"
	LogFormatText = "text"

	DefaultEnvironment                   = EnvDevelopment
	DefaultLogLevel                      = "info"
	DefaultLogFormat                     = LogFormatJSON
	DefaultHTTPAddr                      = ":8080"
	DefaultReadHeaderTimeout             = 5 * time.Second
	DefaultReadTimeout                   = 15 * time.Second
	DefaultWriteTimeout                  = 15 * time.Second
	DefaultIdleTimeout                   = 60 * time.Second
	DefaultShutdownTimeout               = 15 * time.Second
	DefaultReadinessTimeout              = 2 * time.Second
	DefaultDatabaseMaxConns              = 8
	DefaultDatabaseMinConns              = 0
	DefaultDatabasePingTimeout           = 3 * time.Second
	DefaultMaxEventBodyBytes       int64 = 256 * 1024
	DefaultMaxResponseExcerptBytes int64 = 4 * 1024
	DefaultOutboundTimeout               = 10 * time.Second
	DefaultMaxAttempts                   = 12
	DefaultWorkerConcurrency             = 16
	DefaultMaxEndpointsPerTenant         = 100
	DefaultWorkerLeaseDuration           = 30 * time.Second
	DefaultWorkerPollInterval            = 250 * time.Millisecond
	DefaultRetryBaseDelay                = time.Second
	DefaultRetryMaxDelay                 = 60 * time.Second
	DefaultEventsPerMinute               = 60
	DefaultReplaysPerMinute              = 10
	DefaultWorkerHTTPAddr                = ":8081"

	maxEventBodyBytes       int64 = 16 << 20
	maxResponseExcerptBytes int64 = 1 << 20
	maxWorkerConcurrency          = 1024
	maxEndpointsPerTenant         = 10000
	maxDatabaseConns              = 1024
	maxAttempts                   = 100
	maxEventsPerMinute            = 1_000_000
	maxReplaysPerMinute           = 100_000
	maxOutboundTimeout            = 5 * time.Minute
	maxLeaseDuration              = time.Hour
	minPollInterval               = 10 * time.Millisecond
)

type Config struct {
	Environment        string
	AllowHTTPEndpoints bool
	MetricsEnabled     bool
	TracingEnabled     bool
	MetricsToken       string
	Log                LogConfig
	HTTP               HTTPConfig
	Database           DatabaseConfig
	Limits             Limits
	Worker             WorkerConfig
	Secrets            SecretsConfig
	BootstrapToken     string
}

type LogConfig struct {
	Level  string
	Format string
}

type HTTPConfig struct {
	Addr              string
	ReadHeaderTimeout time.Duration
	ReadTimeout       time.Duration
	WriteTimeout      time.Duration
	IdleTimeout       time.Duration
	ShutdownTimeout   time.Duration
	ReadinessTimeout  time.Duration
}

type DatabaseConfig struct {
	URL         string
	MaxConns    int32
	MinConns    int32
	PingTimeout time.Duration
}

type Limits struct {
	MaxEventBodyBytes       int64
	MaxResponseExcerptBytes int64
	OutboundTimeout         time.Duration
	MaxAttempts             int
	WorkerConcurrency       int
	MaxEndpointsPerTenant   int
	RetryBaseDelay          time.Duration
	RetryMaxDelay           time.Duration
	EventsPerMinute         int
	ReplaysPerMinute        int
}

type WorkerConfig struct {
	LeaseDuration time.Duration
	PollInterval  time.Duration
	HTTPAddr      string
}

type SecretsConfig struct {
	EncryptionKey []byte
}

const defaultEnvFile = ".env"

func Load() (Config, error) {
	return load(os.Environ(), defaultEnvFile)
}

func load(environ []string, envFile string) (Config, error) {
	fileValues, err := readEnvFile(environ, envFile)
	if err != nil {
		return Config{}, err
	}
	merged := make([]string, 0, len(fileValues)+len(environ))
	merged = append(merged, fileValues...)
	merged = append(merged, environ...)
	return LoadFrom(merged)
}

func readEnvFile(environ []string, path string) ([]string, error) {
	if value, ok := lookupEnv(environ, "RELAYFORGE_ENV"); ok && value == EnvProduction {
		return nil, nil
	}

	values, err := godotenv.Read(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New("load .env: invalid syntax")
	}

	keys := make([]string, 0, len(values))
	for key := range values {
		if strings.HasPrefix(key, "RELAYFORGE_") {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)

	result := make([]string, 0, len(keys))
	for _, key := range keys {
		result = append(result, key+"="+values[key])
	}
	return result, nil
}

func lookupEnv(environ []string, key string) (string, bool) {
	for i := len(environ) - 1; i >= 0; i-- {
		name, value, ok := strings.Cut(environ[i], "=")
		if ok && name == key {
			return value, true
		}
	}
	return "", false
}

func LoadFrom(environ []string) (Config, error) {
	values := make(map[string]string)
	for _, entry := range environ {
		key, value, ok := strings.Cut(entry, "=")
		if !ok || !strings.HasPrefix(key, "RELAYFORGE_") {
			continue
		}
		values[key] = value
	}

	cfg := Config{
		Environment: stringValue(values, "RELAYFORGE_ENV", DefaultEnvironment),
		Log: LogConfig{
			Level:  stringValue(values, "RELAYFORGE_LOG_LEVEL", DefaultLogLevel),
			Format: stringValue(values, "RELAYFORGE_LOG_FORMAT", DefaultLogFormat),
		},
		HTTP: HTTPConfig{
			Addr:              stringValue(values, "RELAYFORGE_HTTP_ADDR", DefaultHTTPAddr),
			ReadHeaderTimeout: DefaultReadHeaderTimeout,
			ReadTimeout:       DefaultReadTimeout,
			WriteTimeout:      DefaultWriteTimeout,
			IdleTimeout:       DefaultIdleTimeout,
			ShutdownTimeout:   DefaultShutdownTimeout,
			ReadinessTimeout:  DefaultReadinessTimeout,
		},
		Database: DatabaseConfig{
			URL:         stringValue(values, "RELAYFORGE_DATABASE_URL", ""),
			PingTimeout: DefaultDatabasePingTimeout,
		},
		Limits: Limits{
			MaxEventBodyBytes:       DefaultMaxEventBodyBytes,
			MaxResponseExcerptBytes: DefaultMaxResponseExcerptBytes,
			OutboundTimeout:         DefaultOutboundTimeout,
			MaxAttempts:             DefaultMaxAttempts,
			WorkerConcurrency:       DefaultWorkerConcurrency,
			MaxEndpointsPerTenant:   DefaultMaxEndpointsPerTenant,
			RetryBaseDelay:          DefaultRetryBaseDelay,
			RetryMaxDelay:           DefaultRetryMaxDelay,
			EventsPerMinute:         DefaultEventsPerMinute,
			ReplaysPerMinute:        DefaultReplaysPerMinute,
		},
		Worker: WorkerConfig{
			LeaseDuration: DefaultWorkerLeaseDuration,
			PollInterval:  DefaultWorkerPollInterval,
			HTTPAddr:      DefaultWorkerHTTPAddr,
		},
		MetricsEnabled: true,
	}

	var err error
	cfg.BootstrapToken = stringValue(values, "RELAYFORGE_BOOTSTRAP_TOKEN", "")
	cfg.MetricsToken = stringValue(values, "RELAYFORGE_METRICS_TOKEN", "")
	if cfg.AllowHTTPEndpoints, err = boolValue(values, "RELAYFORGE_ALLOW_HTTP_ENDPOINTS", cfg.AllowHTTPEndpoints); err != nil {
		return Config{}, err
	}
	if cfg.MetricsEnabled, err = boolValue(values, "RELAYFORGE_METRICS_ENABLED", cfg.MetricsEnabled); err != nil {
		return Config{}, err
	}
	if cfg.TracingEnabled, err = boolValue(values, "RELAYFORGE_TRACING_ENABLED", cfg.TracingEnabled); err != nil {
		return Config{}, err
	}
	if raw, ok := values["RELAYFORGE_SECRET_ENCRYPTION_KEY"]; ok && strings.TrimSpace(raw) != "" {
		decoded, err := base64.StdEncoding.DecodeString(raw)
		if err != nil {
			return Config{}, errors.New("RELAYFORGE_SECRET_ENCRYPTION_KEY: invalid base64")
		}
		cfg.Secrets.EncryptionKey = decoded
	}

	if cfg.HTTP.ReadHeaderTimeout, err = durationValue(values, "RELAYFORGE_HTTP_READ_HEADER_TIMEOUT", cfg.HTTP.ReadHeaderTimeout); err != nil {
		return Config{}, err
	}
	if cfg.HTTP.ReadTimeout, err = durationValue(values, "RELAYFORGE_HTTP_READ_TIMEOUT", cfg.HTTP.ReadTimeout); err != nil {
		return Config{}, err
	}
	if cfg.HTTP.WriteTimeout, err = durationValue(values, "RELAYFORGE_HTTP_WRITE_TIMEOUT", cfg.HTTP.WriteTimeout); err != nil {
		return Config{}, err
	}
	if cfg.HTTP.IdleTimeout, err = durationValue(values, "RELAYFORGE_HTTP_IDLE_TIMEOUT", cfg.HTTP.IdleTimeout); err != nil {
		return Config{}, err
	}
	if cfg.HTTP.ShutdownTimeout, err = durationValue(values, "RELAYFORGE_SHUTDOWN_TIMEOUT", cfg.HTTP.ShutdownTimeout); err != nil {
		return Config{}, err
	}
	if cfg.HTTP.ReadinessTimeout, err = durationValue(values, "RELAYFORGE_READINESS_TIMEOUT", cfg.HTTP.ReadinessTimeout); err != nil {
		return Config{}, err
	}
	if cfg.Database.MaxConns, err = int32Value(values, "RELAYFORGE_DATABASE_MAX_CONNS", DefaultDatabaseMaxConns); err != nil {
		return Config{}, err
	}
	if cfg.Database.MinConns, err = int32Value(values, "RELAYFORGE_DATABASE_MIN_CONNS", DefaultDatabaseMinConns); err != nil {
		return Config{}, err
	}
	if cfg.Database.PingTimeout, err = durationValue(values, "RELAYFORGE_DATABASE_PING_TIMEOUT", cfg.Database.PingTimeout); err != nil {
		return Config{}, err
	}
	if cfg.Limits.MaxEventBodyBytes, err = int64Value(values, "RELAYFORGE_MAX_EVENT_BODY_BYTES", cfg.Limits.MaxEventBodyBytes); err != nil {
		return Config{}, err
	}
	if cfg.Limits.MaxResponseExcerptBytes, err = int64Value(values, "RELAYFORGE_MAX_RESPONSE_EXCERPT_BYTES", cfg.Limits.MaxResponseExcerptBytes); err != nil {
		return Config{}, err
	}
	if cfg.Limits.OutboundTimeout, err = durationValue(values, "RELAYFORGE_OUTBOUND_TIMEOUT", cfg.Limits.OutboundTimeout); err != nil {
		return Config{}, err
	}
	if cfg.Limits.MaxAttempts, err = intValue(values, "RELAYFORGE_MAX_ATTEMPTS", cfg.Limits.MaxAttempts); err != nil {
		return Config{}, err
	}
	if cfg.Limits.WorkerConcurrency, err = intValue(values, "RELAYFORGE_WORKER_CONCURRENCY", cfg.Limits.WorkerConcurrency); err != nil {
		return Config{}, err
	}
	if cfg.Limits.MaxEndpointsPerTenant, err = intValue(values, "RELAYFORGE_MAX_ENDPOINTS_PER_TENANT", cfg.Limits.MaxEndpointsPerTenant); err != nil {
		return Config{}, err
	}
	if cfg.Limits.RetryBaseDelay, err = durationValue(values, "RELAYFORGE_RETRY_BASE_DELAY", cfg.Limits.RetryBaseDelay); err != nil {
		return Config{}, err
	}
	if cfg.Limits.RetryMaxDelay, err = durationValue(values, "RELAYFORGE_RETRY_MAX_DELAY", cfg.Limits.RetryMaxDelay); err != nil {
		return Config{}, err
	}
	if cfg.Limits.EventsPerMinute, err = intValue(values, "RELAYFORGE_EVENTS_PER_MINUTE", cfg.Limits.EventsPerMinute); err != nil {
		return Config{}, err
	}
	if cfg.Limits.ReplaysPerMinute, err = intValue(values, "RELAYFORGE_REPLAYS_PER_MINUTE", cfg.Limits.ReplaysPerMinute); err != nil {
		return Config{}, err
	}
	if cfg.Worker.LeaseDuration, err = durationValue(values, "RELAYFORGE_WORKER_LEASE_DURATION", cfg.Worker.LeaseDuration); err != nil {
		return Config{}, err
	}
	if cfg.Worker.PollInterval, err = durationValue(values, "RELAYFORGE_WORKER_POLL_INTERVAL", cfg.Worker.PollInterval); err != nil {
		return Config{}, err
	}
	cfg.Worker.HTTPAddr = stringValue(values, "RELAYFORGE_WORKER_HTTP_ADDR", cfg.Worker.HTTPAddr)

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (c Config) Validate() error {
	switch c.Environment {
	case EnvDevelopment, EnvProduction:
	default:
		return fmt.Errorf("RELAYFORGE_ENV: unsupported value %q", c.Environment)
	}

	switch c.Log.Level {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("RELAYFORGE_LOG_LEVEL: unsupported value %q", c.Log.Level)
	}
	switch c.Log.Format {
	case LogFormatJSON, LogFormatText:
	default:
		return fmt.Errorf("RELAYFORGE_LOG_FORMAT: unsupported value %q", c.Log.Format)
	}

	_, port, err := net.SplitHostPort(c.HTTP.Addr)
	if err != nil {
		return fmt.Errorf("RELAYFORGE_HTTP_ADDR: invalid address %q: %w", c.HTTP.Addr, err)
	}
	portNumber, err := strconv.Atoi(port)
	if err != nil || portNumber < 1 || portNumber > 65535 {
		return fmt.Errorf("RELAYFORGE_HTTP_ADDR: invalid port %q", port)
	}
	_, workerPort, err := net.SplitHostPort(c.Worker.HTTPAddr)
	if err != nil {
		return fmt.Errorf("RELAYFORGE_WORKER_HTTP_ADDR: invalid address %q: %w", c.Worker.HTTPAddr, err)
	}
	workerPortNumber, err := strconv.Atoi(workerPort)
	if err != nil || workerPortNumber < 1 || workerPortNumber > 65535 {
		return fmt.Errorf("RELAYFORGE_WORKER_HTTP_ADDR: invalid port %q", workerPort)
	}

	positive := []struct {
		name  string
		value time.Duration
	}{
		{"RELAYFORGE_HTTP_READ_HEADER_TIMEOUT", c.HTTP.ReadHeaderTimeout},
		{"RELAYFORGE_HTTP_READ_TIMEOUT", c.HTTP.ReadTimeout},
		{"RELAYFORGE_HTTP_WRITE_TIMEOUT", c.HTTP.WriteTimeout},
		{"RELAYFORGE_HTTP_IDLE_TIMEOUT", c.HTTP.IdleTimeout},
		{"RELAYFORGE_SHUTDOWN_TIMEOUT", c.HTTP.ShutdownTimeout},
		{"RELAYFORGE_READINESS_TIMEOUT", c.HTTP.ReadinessTimeout},
		{"RELAYFORGE_DATABASE_PING_TIMEOUT", c.Database.PingTimeout},
		{"RELAYFORGE_OUTBOUND_TIMEOUT", c.Limits.OutboundTimeout},
		{"RELAYFORGE_WORKER_LEASE_DURATION", c.Worker.LeaseDuration},
		{"RELAYFORGE_WORKER_POLL_INTERVAL", c.Worker.PollInterval},
		{"RELAYFORGE_RETRY_BASE_DELAY", c.Limits.RetryBaseDelay},
		{"RELAYFORGE_RETRY_MAX_DELAY", c.Limits.RetryMaxDelay},
	}
	for _, field := range positive {
		if field.value <= 0 {
			return fmt.Errorf("%s: must be positive", field.name)
		}
	}

	if strings.TrimSpace(c.Database.URL) == "" {
		return fmt.Errorf("RELAYFORGE_DATABASE_URL: required")
	}
	if c.Database.MaxConns < 1 {
		return fmt.Errorf("RELAYFORGE_DATABASE_MAX_CONNS: must be at least 1")
	}
	if c.Database.MinConns < 0 || c.Database.MinConns > c.Database.MaxConns {
		return fmt.Errorf("RELAYFORGE_DATABASE_MIN_CONNS: must be between 0 and RELAYFORGE_DATABASE_MAX_CONNS")
	}

	counts := []struct {
		name  string
		value int64
	}{
		{"RELAYFORGE_MAX_EVENT_BODY_BYTES", c.Limits.MaxEventBodyBytes},
		{"RELAYFORGE_MAX_RESPONSE_EXCERPT_BYTES", c.Limits.MaxResponseExcerptBytes},
	}
	for _, field := range counts {
		if field.value <= 0 {
			return fmt.Errorf("%s: must be positive", field.name)
		}
	}

	if c.Limits.MaxAttempts < 1 {
		return fmt.Errorf("RELAYFORGE_MAX_ATTEMPTS: must be at least 1")
	}
	if c.Limits.WorkerConcurrency < 1 {
		return fmt.Errorf("RELAYFORGE_WORKER_CONCURRENCY: must be at least 1")
	}
	if c.Limits.MaxEndpointsPerTenant < 1 {
		return fmt.Errorf("RELAYFORGE_MAX_ENDPOINTS_PER_TENANT: must be at least 1")
	}
	if c.Worker.LeaseDuration <= c.Limits.OutboundTimeout {
		return errors.New("RELAYFORGE_WORKER_LEASE_DURATION: must exceed RELAYFORGE_OUTBOUND_TIMEOUT")
	}
	if c.Limits.RetryMaxDelay < c.Limits.RetryBaseDelay {
		return errors.New("RELAYFORGE_RETRY_MAX_DELAY: must be at least RELAYFORGE_RETRY_BASE_DELAY")
	}
	if c.Limits.EventsPerMinute < 1 {
		return errors.New("RELAYFORGE_EVENTS_PER_MINUTE: must be at least 1")
	}
	if c.Limits.ReplaysPerMinute < 1 {
		return errors.New("RELAYFORGE_REPLAYS_PER_MINUTE: must be at least 1")
	}

	upper := []struct {
		name  string
		value int64
		max   int64
	}{
		{"RELAYFORGE_MAX_EVENT_BODY_BYTES", c.Limits.MaxEventBodyBytes, maxEventBodyBytes},
		{"RELAYFORGE_MAX_RESPONSE_EXCERPT_BYTES", c.Limits.MaxResponseExcerptBytes, maxResponseExcerptBytes},
		{"RELAYFORGE_WORKER_CONCURRENCY", int64(c.Limits.WorkerConcurrency), maxWorkerConcurrency},
		{"RELAYFORGE_MAX_ENDPOINTS_PER_TENANT", int64(c.Limits.MaxEndpointsPerTenant), maxEndpointsPerTenant},
		{"RELAYFORGE_DATABASE_MAX_CONNS", int64(c.Database.MaxConns), maxDatabaseConns},
		{"RELAYFORGE_MAX_ATTEMPTS", int64(c.Limits.MaxAttempts), maxAttempts},
		{"RELAYFORGE_EVENTS_PER_MINUTE", int64(c.Limits.EventsPerMinute), maxEventsPerMinute},
		{"RELAYFORGE_REPLAYS_PER_MINUTE", int64(c.Limits.ReplaysPerMinute), maxReplaysPerMinute},
	}
	for _, field := range upper {
		if field.value > field.max {
			return fmt.Errorf("%s: exceeds maximum %d", field.name, field.max)
		}
	}
	if c.Limits.OutboundTimeout > maxOutboundTimeout {
		return fmt.Errorf("RELAYFORGE_OUTBOUND_TIMEOUT: exceeds maximum %s", maxOutboundTimeout)
	}
	if c.Worker.LeaseDuration > maxLeaseDuration {
		return fmt.Errorf("RELAYFORGE_WORKER_LEASE_DURATION: exceeds maximum %s", maxLeaseDuration)
	}
	if c.Worker.PollInterval < minPollInterval {
		return fmt.Errorf("RELAYFORGE_WORKER_POLL_INTERVAL: must be at least %s", minPollInterval)
	}

	if len(c.Secrets.EncryptionKey) != 0 && len(c.Secrets.EncryptionKey) != 32 {
		return errors.New("RELAYFORGE_SECRET_ENCRYPTION_KEY: must decode to 32 bytes")
	}
	if c.Environment == EnvProduction && strings.TrimSpace(c.BootstrapToken) == "" {
		return errors.New("RELAYFORGE_BOOTSTRAP_TOKEN: required in production")
	}
	if c.Environment == EnvProduction && c.MetricsEnabled && strings.TrimSpace(c.MetricsToken) == "" {
		return errors.New("RELAYFORGE_METRICS_TOKEN: required in production when metrics are enabled")
	}
	if c.Environment == EnvProduction && c.AllowHTTPEndpoints {
		return errors.New("RELAYFORGE_ALLOW_HTTP_ENDPOINTS: must be false in production")
	}
	return nil
}

func stringValue(values map[string]string, key, fallback string) string {
	if value, ok := values[key]; ok {
		return value
	}
	return fallback
}

func boolValue(values map[string]string, key string, fallback bool) (bool, error) {
	raw, ok := values[key]
	if !ok {
		return fallback, nil
	}
	parsed, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%s: invalid boolean: %w", key, err)
	}
	return parsed, nil
}

func durationValue(values map[string]string, key string, fallback time.Duration) (time.Duration, error) {
	raw, ok := values[key]
	if !ok {
		return fallback, nil
	}
	value, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("%s: invalid duration %q: %w", key, raw, err)
	}
	return value, nil
}

func intValue(values map[string]string, key string, fallback int) (int, error) {
	raw, ok := values[key]
	if !ok {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%s: invalid integer %q: %w", key, raw, err)
	}
	return value, nil
}

func int32Value(values map[string]string, key string, fallback int32) (int32, error) {
	value, err := intValue(values, key, int(fallback))
	if err != nil {
		return 0, err
	}
	if value < 0 || value > int(^uint32(0)>>1) {
		return 0, fmt.Errorf("%s: value out of range", key)
	}
	return int32(value), nil
}

func int64Value(values map[string]string, key string, fallback int64) (int64, error) {
	raw, ok := values[key]
	if !ok {
		return fallback, nil
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s: invalid integer %q: %w", key, raw, err)
	}
	return value, nil
}
