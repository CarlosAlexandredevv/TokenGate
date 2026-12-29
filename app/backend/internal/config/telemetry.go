package config

import (
	"fmt"
	"log/slog"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/CarlosAlexandredevv/TokenGate/internal/observability"
	"github.com/CarlosAlexandredevv/TokenGate/internal/telemetry"
)

const (
	defaultTelemetryEnabled = true
	maxTelemetryStreamLen   = int64(10_000_000)
	maxTelemetryBufferSize  = 1_000_000
	maxTelemetryBatchSize   = 5_000
	maxTelemetryRetries     = 20
)

// WorkerConfig holds validated runtime configuration for cmd/worker.
type WorkerConfig struct {
	LogLevel        slog.Level
	ShutdownTimeout time.Duration
	DatabaseURL     string
	RedisURL        string

	StreamKey     string
	DLQStreamKey  string
	DLQMaxLen     int64
	GroupName     string
	ConsumerName  string
	BatchSize     int
	FlushInterval time.Duration
	BlockTimeout  time.Duration
	MaxRetries    int
	ClaimMinIdle  time.Duration
	ClaimInterval time.Duration
	WriteTimeout  time.Duration
	OTel          observability.Config
}

// LoadWorker reads and validates worker configuration from process env vars.
func LoadWorker() (WorkerConfig, error) {
	return LoadWorkerFrom(os.LookupEnv)
}

// LoadWorkerFrom reads and validates worker configuration using lookup.
func LoadWorkerFrom(lookup func(string) (string, bool)) (WorkerConfig, error) {
	logLevel, err := parseLogLevel(lookup)
	if err != nil {
		return WorkerConfig{}, err
	}

	shutdownTimeout, err := parseDuration(lookup, "SHUTDOWN_TIMEOUT", defaultShutdownTimeout, false)
	if err != nil {
		return WorkerConfig{}, err
	}

	dbURL, err := parseRequiredURL(lookup, "DATABASE_URL", "postgres://", "postgresql://")
	if err != nil {
		return WorkerConfig{}, err
	}

	redisURL, err := parseRequiredURL(lookup, "REDIS_URL", "redis://", "rediss://")
	if err != nil {
		return WorkerConfig{}, err
	}

	streamKey := parseStringOrDefault(lookup, "TELEMETRY_STREAM_KEY", telemetry.DefaultStreamKey)
	dlqStreamKey := parseStringOrDefault(lookup, "TELEMETRY_DLQ_STREAM_KEY", telemetry.DefaultDLQStreamKey)

	dlqMaxLen, err := parseBoundedPositiveInt64(lookup, "TELEMETRY_DLQ_MAX_LEN", telemetry.DefaultDLQMaxLen, maxTelemetryStreamLen)
	if err != nil {
		return WorkerConfig{}, err
	}

	groupName := parseStringOrDefault(lookup, "TELEMETRY_CONSUMER_GROUP", telemetry.DefaultConsumerGroup)
	consumerName := parseStringOrDefault(lookup, "TELEMETRY_CONSUMER_NAME", "")

	batchSize, err := parseBoundedPositiveInt(lookup, "TELEMETRY_BATCH_SIZE", telemetry.DefaultBatchSize, maxTelemetryBatchSize)
	if err != nil {
		return WorkerConfig{}, err
	}

	flushInterval, err := parseDuration(lookup, "TELEMETRY_FLUSH_INTERVAL", telemetry.DefaultFlushInterval, false)
	if err != nil {
		return WorkerConfig{}, err
	}

	blockTimeout, err := parseDuration(lookup, "TELEMETRY_BLOCK_TIMEOUT", telemetry.DefaultBlockTimeout, false)
	if err != nil {
		return WorkerConfig{}, err
	}

	maxRetries, err := parseBoundedPositiveInt(lookup, "TELEMETRY_MAX_RETRIES", telemetry.DefaultMaxRetries, maxTelemetryRetries)
	if err != nil {
		return WorkerConfig{}, err
	}

	claimMinIdle, err := parseDuration(lookup, "TELEMETRY_CLAIM_MIN_IDLE", telemetry.DefaultClaimMinIdle, false)
	if err != nil {
		return WorkerConfig{}, err
	}

	claimInterval, err := parseDuration(lookup, "TELEMETRY_CLAIM_INTERVAL", telemetry.DefaultClaimInterval, false)
	if err != nil {
		return WorkerConfig{}, err
	}

	writeTimeout, err := parseDuration(lookup, "TELEMETRY_WRITE_TIMEOUT", telemetry.DefaultWriteTimeout, false)
	if err != nil {
		return WorkerConfig{}, err
	}

	otelCfg, err := parseOTelConfig(lookup, observability.DefaultWorkerServiceName)
	if err != nil {
		return WorkerConfig{}, err
	}

	return WorkerConfig{
		LogLevel:        logLevel,
		ShutdownTimeout: shutdownTimeout,
		DatabaseURL:     dbURL,
		RedisURL:        redisURL,
		StreamKey:       streamKey,
		DLQStreamKey:    dlqStreamKey,
		DLQMaxLen:       dlqMaxLen,
		GroupName:       groupName,
		ConsumerName:    consumerName,
		BatchSize:       batchSize,
		FlushInterval:   flushInterval,
		BlockTimeout:    blockTimeout,
		MaxRetries:      maxRetries,
		ClaimMinIdle:    claimMinIdle,
		ClaimInterval:   claimInterval,
		WriteTimeout:    writeTimeout,
		OTel:            otelCfg,
	}, nil
}

func parseBool(lookup func(string) (string, bool), key string, fallback bool) (bool, error) {
	raw, ok := lookup(key)
	if !ok || strings.TrimSpace(raw) == "" {
		return fallback, nil
	}
	val, err := strconv.ParseBool(strings.TrimSpace(raw))
	if err != nil {
		return false, fmt.Errorf("invalid %s %q: must be a boolean (true or false)", key, raw)
	}
	return val, nil
}

func parseStringOrDefault(lookup func(string) (string, bool), key, fallback string) string {
	raw, ok := lookup(key)
	if !ok || strings.TrimSpace(raw) == "" {
		return fallback
	}
	return strings.TrimSpace(raw)
}

func parseBoundedPositiveInt64(lookup func(string) (string, bool), key string, fallback, maxVal int64) (int64, error) {
	raw, ok := lookup(key)
	if !ok || strings.TrimSpace(raw) == "" {
		return fallback, nil
	}
	val, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || val <= 0 || val > maxVal {
		return 0, fmt.Errorf("invalid %s %q: must be an integer between 1 and %d", key, raw, maxVal)
	}
	return val, nil
}

var _ = math.MaxInt32
