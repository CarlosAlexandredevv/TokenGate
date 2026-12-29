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
	"github.com/CarlosAlexandredevv/TokenGate/internal/pii"
	"github.com/CarlosAlexandredevv/TokenGate/internal/provider"
	"github.com/CarlosAlexandredevv/TokenGate/internal/telemetry"
)

const (
	defaultPort                     = 8080
	defaultLogLevel                 = "info"
	defaultShutdownTimeout          = 10 * time.Second
	defaultMockLatency              = 0
	defaultMockErrorStatus          = 0
	defaultAttemptTimeout           = 10 * time.Second
	defaultCBFailureThreshold       = 5
	defaultCBCooldown               = 30 * time.Second
	defaultCBHalfOpenMaxProbes      = 1
	minDefaultCBProbeLease          = 10 * time.Second
	defaultRPMLimit                 = 60
	defaultTPMLimit                 = 100000
	defaultMonthlyBudgetMicroUSD    = int64(0)
	maxMonthlyBudgetMicroUSD        = int64(9_000_000_000_000)
	defaultInputPriceMicroUSDPer1M  = int64(1_000_000)
	defaultOutputPriceMicroUSDPer1M = int64(3_000_000)
	maxPriceMicroUSDPer1M           = int64(1_000_000_000)
)

// MockTargetConfig holds per-target overrides for a named mock provider in FallbackChain.
type MockTargetConfig struct {
	Latency      time.Duration
	ErrorStatus  int
	ResponseText string
}

// TargetConfig holds per-target provider configuration for a named entry in FallbackChain.
type TargetConfig struct {
	Type         string
	BaseURL      string
	APIKey       string
	Model        string
	Latency      time.Duration
	ErrorStatus  int
	ResponseText string
}

// Config holds validated runtime configuration for the gateway.
type Config struct {
	Port                            int
	LogLevel                        slog.Level
	ShutdownTimeout                 time.Duration
	DatabaseURL                     string
	RedisURL                        string
	AdminAPIKey                     string
	MockLatency                     time.Duration
	MockErrorStatus                 int
	MockResponseText                string
	FallbackChain                   []string
	AttemptTimeout                  time.Duration
	CBFailureThreshold              int
	CBCooldown                      time.Duration
	CBHalfOpenMaxProbes             int
	CBProbeLease                    time.Duration
	DefaultRPMLimit                 int
	DefaultTPMLimit                 int
	DefaultMonthlyBudgetMicroUSD    int64
	DefaultInputPriceMicroUSDPer1M  int64
	DefaultOutputPriceMicroUSDPer1M int64
	DefaultPIIPolicy                string
	TelemetryEnabled                bool
	TelemetryStreamKey              string
	TelemetryStreamMaxLen           int64
	TelemetryBufferSize             int
	TelemetryPublishTimeout         time.Duration
	OTel                            observability.Config
	CORSAllowedOrigins              []string
	SandboxEnabled                  bool
	SandboxRateLimitIPRPM           int
	SandboxRateLimitGlobalRPM       int
	SandboxMaxInjectedLatency       time.Duration
	MockTargets                     map[string]MockTargetConfig
	Targets                         map[string]TargetConfig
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

	adminAPIKey, err := parseRequiredSecret(lookup, "ADMIN_API_KEY")
	if err != nil {
		return Config{}, err
	}

	mockLatency, err := parseDuration(lookup, "MOCK_LATENCY", defaultMockLatency, true)
	if err != nil {
		return Config{}, err
	}

	mockErrorStatus, err := parseErrorStatus(lookup, "MOCK_ERROR_STATUS", defaultMockErrorStatus)
	if err != nil {
		return Config{}, err
	}

	mockResponseText, _ := lookup("MOCK_RESPONSE_TEXT")
	trimmedMockResponseText := strings.TrimSpace(mockResponseText)

	fallbackChain, err := parseFallbackChain(lookup)
	if err != nil {
		return Config{}, err
	}

	attemptTimeout, err := parseDuration(lookup, "ATTEMPT_TIMEOUT", defaultAttemptTimeout, false)
	if err != nil {
		return Config{}, err
	}

	cbFailureThreshold, err := parsePositiveInt(lookup, "CB_FAILURE_THRESHOLD", defaultCBFailureThreshold)
	if err != nil {
		return Config{}, err
	}

	cbCooldown, err := parseDuration(lookup, "CB_COOLDOWN", defaultCBCooldown, false)
	if err != nil {
		return Config{}, err
	}

	cbHalfOpenMaxProbes, err := parsePositiveInt(lookup, "CB_HALF_OPEN_MAX_PROBES", defaultCBHalfOpenMaxProbes)
	if err != nil {
		return Config{}, err
	}
	if cbHalfOpenMaxProbes != 1 {
		return Config{}, fmt.Errorf("invalid CB_HALF_OPEN_MAX_PROBES %d: must equal 1", cbHalfOpenMaxProbes)
	}

	defaultProbeLease := max(attemptTimeout*2, minDefaultCBProbeLease)
	cbProbeLease, err := parseDuration(lookup, "CB_PROBE_LEASE", defaultProbeLease, false)
	if err != nil {
		return Config{}, err
	}
	if cbProbeLease <= attemptTimeout {
		return Config{}, fmt.Errorf("invalid CB_PROBE_LEASE %s: must be greater than ATTEMPT_TIMEOUT %s", cbProbeLease, attemptTimeout)
	}

	defaultRPMLimitVal, err := parseBoundedPositiveInt(lookup, "DEFAULT_RPM_LIMIT", defaultRPMLimit, math.MaxInt32)
	if err != nil {
		return Config{}, err
	}

	defaultTPMLimitVal, err := parseBoundedPositiveInt(lookup, "DEFAULT_TPM_LIMIT", defaultTPMLimit, math.MaxInt32)
	if err != nil {
		return Config{}, err
	}

	defaultBudgetVal, err := parseBoundedNonNegativeInt64(lookup, "DEFAULT_MONTHLY_BUDGET_MICRO_USD", defaultMonthlyBudgetMicroUSD, maxMonthlyBudgetMicroUSD)
	if err != nil {
		return Config{}, err
	}

	defaultInputPriceVal, err := parseBoundedNonNegativeInt64(lookup, "DEFAULT_INPUT_PRICE_MICRO_USD_PER_1M", defaultInputPriceMicroUSDPer1M, maxPriceMicroUSDPer1M)
	if err != nil {
		return Config{}, err
	}

	defaultOutputPriceVal, err := parseBoundedNonNegativeInt64(lookup, "DEFAULT_OUTPUT_PRICE_MICRO_USD_PER_1M", defaultOutputPriceMicroUSDPer1M, maxPriceMicroUSDPer1M)
	if err != nil {
		return Config{}, err
	}

	defaultPIIPolicy, err := parsePIIPolicy(lookup)
	if err != nil {
		return Config{}, err
	}

	telemetryEnabled, err := parseBool(lookup, "TELEMETRY_ENABLED", defaultTelemetryEnabled)
	if err != nil {
		return Config{}, err
	}

	telemetryStreamKey := parseStringOrDefault(lookup, "TELEMETRY_STREAM_KEY", telemetry.DefaultStreamKey)

	telemetryStreamMaxLen, err := parseBoundedPositiveInt64(lookup, "TELEMETRY_STREAM_MAX_LEN", telemetry.DefaultStreamMaxLen, maxTelemetryStreamLen)
	if err != nil {
		return Config{}, err
	}

	telemetryBufferSize, err := parseBoundedPositiveInt(lookup, "TELEMETRY_BUFFER_SIZE", telemetry.DefaultBufferSize, maxTelemetryBufferSize)
	if err != nil {
		return Config{}, err
	}

	telemetryPublishTimeout, err := parseDuration(lookup, "TELEMETRY_PUBLISH_TIMEOUT", telemetry.DefaultPublishTimeout, false)
	if err != nil {
		return Config{}, err
	}

	otelCfg, err := parseOTelConfig(lookup, observability.DefaultGatewayServiceName)
	if err != nil {
		return Config{}, err
	}

	corsOrigins, err := parseCORSAllowedOrigins(lookup)
	if err != nil {
		return Config{}, err
	}

	sandboxEnabled, err := parseBool(lookup, "SANDBOX_ENABLED", defaultSandboxEnabled)
	if err != nil {
		return Config{}, err
	}

	sandboxIPRPM, err := parseBoundedPositiveInt(lookup, "SANDBOX_RATE_LIMIT_IP_RPM", defaultSandboxRateLimitIPRPM, maxSandboxRateLimitRPM)
	if err != nil {
		return Config{}, err
	}

	sandboxGlobalRPM, err := parseBoundedPositiveInt(lookup, "SANDBOX_RATE_LIMIT_GLOBAL_RPM", defaultSandboxRateLimitGlobalRPM, maxSandboxRateLimitRPM)
	if err != nil {
		return Config{}, err
	}

	sandboxMaxLatency, err := parseSandboxMaxInjectedLatency(lookup)
	if err != nil {
		return Config{}, err
	}

	targets, mockTargets, err := parseTargets(lookup, fallbackChain, mockLatency, mockErrorStatus, trimmedMockResponseText)
	if err != nil {
		return Config{}, err
	}

	return Config{
		Port:                            port,
		LogLevel:                        logLevel,
		ShutdownTimeout:                 shutdownTimeout,
		DatabaseURL:                     dbURL,
		RedisURL:                        redisURL,
		AdminAPIKey:                     adminAPIKey,
		MockLatency:                     mockLatency,
		MockErrorStatus:                 mockErrorStatus,
		MockResponseText:                trimmedMockResponseText,
		FallbackChain:                   fallbackChain,
		AttemptTimeout:                  attemptTimeout,
		CBFailureThreshold:              cbFailureThreshold,
		CBCooldown:                      cbCooldown,
		CBHalfOpenMaxProbes:             cbHalfOpenMaxProbes,
		CBProbeLease:                    cbProbeLease,
		DefaultRPMLimit:                 defaultRPMLimitVal,
		DefaultTPMLimit:                 defaultTPMLimitVal,
		DefaultMonthlyBudgetMicroUSD:    defaultBudgetVal,
		DefaultInputPriceMicroUSDPer1M:  defaultInputPriceVal,
		DefaultOutputPriceMicroUSDPer1M: defaultOutputPriceVal,
		DefaultPIIPolicy:                defaultPIIPolicy,
		TelemetryEnabled:                telemetryEnabled,
		TelemetryStreamKey:              telemetryStreamKey,
		TelemetryStreamMaxLen:           telemetryStreamMaxLen,
		TelemetryBufferSize:             telemetryBufferSize,
		TelemetryPublishTimeout:         telemetryPublishTimeout,
		OTel:                            otelCfg,
		CORSAllowedOrigins:              corsOrigins,
		SandboxEnabled:                  sandboxEnabled,
		SandboxRateLimitIPRPM:           sandboxIPRPM,
		SandboxRateLimitGlobalRPM:       sandboxGlobalRPM,
		SandboxMaxInjectedLatency:       sandboxMaxLatency,
		MockTargets:                     mockTargets,
		Targets:                         targets,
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

func parseErrorStatus(lookup func(string) (string, bool), key string, fallback int) (int, error) {
	raw, ok := lookup(key)
	if !ok || strings.TrimSpace(raw) == "" {
		return fallback, nil
	}

	status, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || (status != 0 && (status < 400 || status > 599)) {
		return 0, fmt.Errorf("invalid %s %q: must be 0 or an HTTP error status between 400 and 599", key, raw)
	}
	return status, nil
}

func parsePositiveInt(lookup func(string) (string, bool), key string, fallback int) (int, error) {
	raw, ok := lookup(key)
	if !ok || strings.TrimSpace(raw) == "" {
		return fallback, nil
	}

	val, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || val <= 0 {
		return 0, fmt.Errorf("invalid %s %q: must be a positive integer", key, raw)
	}
	return val, nil
}

func parseBoundedPositiveInt(lookup func(string) (string, bool), key string, fallback, maxVal int) (int, error) {
	raw, ok := lookup(key)
	if !ok || strings.TrimSpace(raw) == "" {
		return fallback, nil
	}

	val, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || val <= 0 || val > maxVal {
		return 0, fmt.Errorf("invalid %s %q: must be an integer between 1 and %d", key, raw, maxVal)
	}
	return val, nil
}

func parseBoundedNonNegativeInt64(lookup func(string) (string, bool), key string, fallback, maxVal int64) (int64, error) {
	raw, ok := lookup(key)
	if !ok || strings.TrimSpace(raw) == "" {
		return fallback, nil
	}

	val, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || val < 0 || val > maxVal {
		return 0, fmt.Errorf("invalid %s %q: must be an integer between 0 and %d", key, raw, maxVal)
	}
	return val, nil
}

func parseFallbackChain(lookup func(string) (string, bool)) ([]string, error) {
	raw, ok := lookup("FALLBACK_CHAIN")
	if !ok || strings.TrimSpace(raw) == "" {
		return []string{"mock"}, nil
	}

	parts := strings.Split(raw, ",")
	chain := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, part := range parts {
		name := strings.TrimSpace(part)
		if name == "" {
			return nil, fmt.Errorf("invalid FALLBACK_CHAIN %q: contains an empty target name", raw)
		}
		if !isValidTargetName(name) {
			return nil, fmt.Errorf("invalid FALLBACK_CHAIN target %q: must match [a-zA-Z0-9_-]+", name)
		}
		if _, dup := seen[name]; dup {
			return nil, fmt.Errorf("invalid FALLBACK_CHAIN %q: duplicate target %q", raw, name)
		}
		seen[name] = struct{}{}
		chain = append(chain, name)
	}
	return chain, nil
}

func isValidTargetName(name string) bool {
	for i := 0; i < len(name); i++ {
		c := name[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if !isAlpha && !isDigit && c != '_' && c != '-' {
			return false
		}
	}
	return len(name) > 0
}

func parseTargets(lookup func(string) (string, bool), chain []string, defaultLatency time.Duration, defaultStatus int, defaultText string) (map[string]TargetConfig, map[string]MockTargetConfig, error) {
	targets := make(map[string]TargetConfig, len(chain))
	mockTargets := make(map[string]MockTargetConfig, len(chain))
	for _, name := range chain {
		prefix := "FALLBACK_TARGET_" + strings.ToUpper(strings.ReplaceAll(name, "-", "_")) + "_"

		targetType := "mock"
		if rawType, ok := lookup(prefix + "TYPE"); ok && strings.TrimSpace(rawType) != "" {
			targetType = strings.ToLower(strings.TrimSpace(rawType))
		}

		switch targetType {
		case "mock":
			lat, err := parseDuration(lookup, prefix+"LATENCY", defaultLatency, true)
			if err != nil {
				return nil, nil, err
			}
			status, err := parseErrorStatus(lookup, prefix+"ERROR_STATUS", defaultStatus)
			if err != nil {
				return nil, nil, err
			}
			text := defaultText
			if raw, ok := lookup(prefix + "RESPONSE_TEXT"); ok && strings.TrimSpace(raw) != "" {
				text = strings.TrimSpace(raw)
			}
			mockTargets[name] = MockTargetConfig{
				Latency:      lat,
				ErrorStatus:  status,
				ResponseText: text,
			}
			targets[name] = TargetConfig{
				Type:         "mock",
				Latency:      lat,
				ErrorStatus:  status,
				ResponseText: text,
			}

		case "openai":
			apiKey, err := parseRequiredSecret(lookup, prefix+"API_KEY")
			if err != nil {
				return nil, nil, err
			}
			rawBaseURL, _ := lookup(prefix + "BASE_URL")
			baseURL, err := provider.NormalizeOpenAIBaseURL(rawBaseURL)
			if err != nil {
				return nil, nil, fmt.Errorf("invalid %s: %w", prefix+"BASE_URL", err)
			}
			model, _ := lookup(prefix + "MODEL")
			targets[name] = TargetConfig{
				Type:    "openai",
				BaseURL: baseURL,
				APIKey:  apiKey,
				Model:   strings.TrimSpace(model),
			}

		default:
			return nil, nil, fmt.Errorf("invalid %s: must be mock or openai", prefix+"TYPE")
		}
	}
	return targets, mockTargets, nil
}

func parsePIIPolicy(lookup func(string) (string, bool)) (string, error) {
	raw, ok := lookup("DEFAULT_PII_POLICY")
	if !ok || strings.TrimSpace(raw) == "" {
		return pii.PolicyOff, nil
	}
	policy, err := pii.ParsePolicy(raw)
	if err != nil {
		return "", fmt.Errorf("invalid DEFAULT_PII_POLICY %q: must be one of off, block, redact", raw)
	}
	return policy, nil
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
	return "", fmt.Errorf("invalid %s: must start with one of %s", key, strings.Join(allowedSchemes, ", "))
}

func parseRequiredSecret(lookup func(string) (string, bool), key string) (string, error) {
	raw, ok := lookup(key)
	val := strings.TrimSpace(raw)
	if !ok || val == "" {
		return "", fmt.Errorf("missing required environment variable %s", key)
	}
	return val, nil
}
