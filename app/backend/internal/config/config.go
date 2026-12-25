package config

import (
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	defaultPort            = 8080
	defaultLogLevel        = "info"
	defaultShutdownTimeout = 10 * time.Second
	defaultMockLatency     = 0
	defaultMockErrorStatus = 0
)

// Config holds validated runtime configuration for the gateway.
type Config struct {
	Port             int
	LogLevel         slog.Level
	ShutdownTimeout  time.Duration
	DatabaseURL      string
	RedisURL         string
	MockLatency      time.Duration
	MockErrorStatus  int
	MockResponseText string
}

// Load reads and validates configuration from process environment variables.
func Load() (Config, error) {
	return LoadFrom(os.LookupEnv)
}

// LoadFrom reads and validates configuration using the provided lookup function.
// Accepting lookup keeps tests isolated from global process state.
func LoadFrom(lookup func(string) (string, bool)) (Config, error) {
	port, err := parsePort(lookup)
	if err != nil {
		return Config{}, err
	}

	logLevel, err := parseLogLevel(lookup)
	if err != nil {
		return Config{}, err
	}

	shutdownTimeout, err := parseDuration(lookup, "SHUTDOWN_TIMEOUT", defaultShutdownTimeout, false)
	if err != nil {
		return Config{}, err
	}

	dbURL, err := parseRequiredURL(lookup, "DATABASE_URL", "postgres://", "postgresql://")
	if err != nil {
		return Config{}, err
	}

	redisURL, err := parseRequiredURL(lookup, "REDIS_URL", "redis://", "rediss://")
	if err != nil {
		return Config{}, err
	}

	mockLatency, err := parseDuration(lookup, "MOCK_LATENCY", defaultMockLatency, true)
	if err != nil {
		return Config{}, err
	}

	mockErrorStatus, err := parseMockErrorStatus(lookup)
	if err != nil {
		return Config{}, err
	}

	mockResponseText, _ := lookup("MOCK_RESPONSE_TEXT")

	return Config{
		Port:             port,
		LogLevel:         logLevel,
		ShutdownTimeout:  shutdownTimeout,
		DatabaseURL:      dbURL,
		RedisURL:         redisURL,
		MockLatency:      mockLatency,
		MockErrorStatus:  mockErrorStatus,
		MockResponseText: strings.TrimSpace(mockResponseText),
	}, nil
}

func parsePort(lookup func(string) (string, bool)) (int, error) {
	raw, ok := lookup("PORT")
	if !ok || strings.TrimSpace(raw) == "" {
		return defaultPort, nil
	}

	port, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || port < 1 || port > 65535 {
		return 0, fmt.Errorf("invalid PORT %q: must be an integer between 1 and 65535", raw)
	}
	return port, nil
}

func parseLogLevel(lookup func(string) (string, bool)) (slog.Level, error) {
	raw, ok := lookup("LOG_LEVEL")
	if !ok || strings.TrimSpace(raw) == "" {
		raw = defaultLogLevel
	}

	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return 0, fmt.Errorf("invalid LOG_LEVEL %q: must be one of debug, info, warn, error", raw)
	}
}

func parseDuration(lookup func(string) (string, bool), key string, fallback time.Duration, allowZero bool) (time.Duration, error) {
	raw, ok := lookup(key)
	if !ok || strings.TrimSpace(raw) == "" {
		return fallback, nil
	}

	d, err := time.ParseDuration(strings.TrimSpace(raw))
	if err != nil || d < 0 || (!allowZero && d == 0) {
		if allowZero {
			return 0, fmt.Errorf("invalid %s %q: must be a non-negative duration (e.g. 0s, 250ms)", key, raw)
		}
		return 0, fmt.Errorf("invalid %s %q: must be a positive duration (e.g. 10s)", key, raw)
	}
	return d, nil
}

func parseMockErrorStatus(lookup func(string) (string, bool)) (int, error) {
	raw, ok := lookup("MOCK_ERROR_STATUS")
	if !ok || strings.TrimSpace(raw) == "" {
		return defaultMockErrorStatus, nil
	}

	status, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || (status != 0 && (status < 400 || status > 599)) {
		return 0, fmt.Errorf("invalid MOCK_ERROR_STATUS %q: must be 0 or an HTTP error status between 400 and 599", raw)
	}
	return status, nil
}

func parseRequiredURL(lookup func(string) (string, bool), key string, allowedSchemes ...string) (string, error) {
	raw, ok := lookup(key)
	val := strings.TrimSpace(raw)
	if !ok || val == "" {
		return "", fmt.Errorf("missing required environment variable %s", key)
	}

	for _, scheme := range allowedSchemes {
		if strings.HasPrefix(val, scheme) {
			return val, nil
		}
	}
	return "", fmt.Errorf("invalid %s %q: must start with one of %s", key, val, strings.Join(allowedSchemes, ", "))
}
