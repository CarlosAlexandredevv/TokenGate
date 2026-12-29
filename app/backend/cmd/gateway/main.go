package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/CarlosAlexandredevv/TokenGate/internal/analytics"
	"github.com/CarlosAlexandredevv/TokenGate/internal/apikey"
	"github.com/CarlosAlexandredevv/TokenGate/internal/breaker"
	"github.com/CarlosAlexandredevv/TokenGate/internal/budget"
	"github.com/CarlosAlexandredevv/TokenGate/internal/config"
	"github.com/CarlosAlexandredevv/TokenGate/internal/fallback"
	"github.com/CarlosAlexandredevv/TokenGate/internal/handler"
	"github.com/CarlosAlexandredevv/TokenGate/internal/observability"
	"github.com/CarlosAlexandredevv/TokenGate/internal/provider"
	"github.com/CarlosAlexandredevv/TokenGate/internal/ratelimit"
	"github.com/CarlosAlexandredevv/TokenGate/internal/store"
	"github.com/CarlosAlexandredevv/TokenGate/internal/telemetry"
	"github.com/redis/go-redis/v9"
)

func main() {
	if err := run(); err != nil {
		slog.New(slog.NewJSONHandler(os.Stderr, nil)).Error("gateway stopped with error", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: cfg.LogLevel,
	}))
	slog.SetDefault(logger)

	startupCtx, startupCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer startupCancel()

	obs, err := observability.Setup(startupCtx, cfg.OTel)
	if err != nil {
		return err
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := obs.Shutdown(ctx); err != nil {
			logger.Warn("observability shutdown incomplete", "error", err)
		}
	}()

	pool, err := store.Open(startupCtx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	if err := store.Migrate(startupCtx, pool); err != nil {
		return err
	}

	keyStore := apikey.NewPostgresStore(pool)

	redisOpts, err := redis.ParseURL(cfg.RedisURL)
	if err != nil {
		return errors.New("invalid REDIS_URL format")
	}
	redisOpts.DialTimeout = 1 * time.Second
	redisOpts.ReadTimeout = 500 * time.Millisecond
	redisOpts.WriteTimeout = 500 * time.Millisecond
	redisOpts.MaxRetries = 0
	rdb := redis.NewClient(redisOpts)
	defer func() { _ = rdb.Close() }()

	br, err := breaker.NewRedisBreaker(rdb, breaker.Config{
		FailureThreshold:  cfg.CBFailureThreshold,
		Cooldown:          cfg.CBCooldown,
		HalfOpenMaxProbes: cfg.CBHalfOpenMaxProbes,
		ProbeLease:        cfg.CBProbeLease,
		Observability:     obs,
	})
	if err != nil {
		return err
	}

	providers, err := buildProviders(cfg)
	if err != nil {
		return err
	}

	exec, err := fallback.New(fallback.Config{
		AttemptTimeout: cfg.AttemptTimeout,
		Observability:  obs,
	}, providers, br)
	if err != nil {
		return err
	}

	rl, err := ratelimit.NewRedisLimiter(rdb, ratelimit.Config{})
	if err != nil {
		return err
	}

	budgetStore := budget.NewPostgresStore(pool)
	pricingCache := budget.NewPricingCache(budgetStore, budget.PricingConfig{
		Fallback: budget.Price{
			InputMicroUSDPer1M:  cfg.DefaultInputPriceMicroUSDPer1M,
			OutputMicroUSDPer1M: cfg.DefaultOutputPriceMicroUSDPer1M,
		},
	})
	budgetEnforcer, err := budget.NewRedisEnforcer(rdb, budgetStore, pricingCache, budget.Config{})
	if err != nil {
		return err
	}

	var (
		telemetryEmitter  telemetry.Emitter = telemetry.NoopEmitter{}
		telemetryProducer *telemetry.RedisProducer
	)
	if cfg.TelemetryEnabled {
		telemetryProducer, err = telemetry.NewRedisProducer(rdb, telemetry.ProducerConfig{
			StreamKey:      cfg.TelemetryStreamKey,
			MaxLen:         cfg.TelemetryStreamMaxLen,
			BufferSize:     cfg.TelemetryBufferSize,
			PublishTimeout: cfg.TelemetryPublishTimeout,
			Logger:         logger,
		})
		if err != nil {
			return err
		}
		telemetryEmitter = telemetryProducer
	}

	analyticsReader := analytics.NewPostgresReader(pool)
	routeCatalog := buildRouteCatalog(cfg)
	sandboxLimiter := handler.NewSandboxLimiter(rdb, cfg.SandboxRateLimitIPRPM, cfg.SandboxRateLimitGlobalRPM, nil)

	writeTimeout := max(15*time.Second, cfg.AttemptTimeout*time.Duration(len(cfg.FallbackChain))+5*time.Second)

	srv := &http.Server{
		Addr: fmt.Sprintf(":%d", cfg.Port),
		Handler: handler.NewHandler(
			exec,
			keyStore,
			cfg.AdminAPIKey,
			handler.WithRateLimiter(rl, ratelimit.Limits{
				RPM: cfg.DefaultRPMLimit,
				TPM: cfg.DefaultTPMLimit,
			}),
			handler.WithBudgetEnforcer(budgetEnforcer, budget.Defaults{
				MonthlyBudgetMicroUSD: cfg.DefaultMonthlyBudgetMicroUSD,
			}),
			handler.WithDefaultPIIPolicy(cfg.DefaultPIIPolicy),
			handler.WithTelemetry(telemetryEmitter),
			handler.WithObservability(obs),
			handler.WithAnalyticsReader(analyticsReader),
			handler.WithRouteInspection(routeCatalog, br),
			handler.WithSandbox(handler.SandboxConfig{
				Enabled:            cfg.SandboxEnabled,
				IPRPM:              cfg.SandboxRateLimitIPRPM,
				GlobalRPM:          cfg.SandboxRateLimitGlobalRPM,
				MaxInjectedLatency: cfg.SandboxMaxInjectedLatency,
				Limiter:            sandboxLimiter,
			}),
			handler.WithCORSAllowedOrigins(cfg.CORSAllowedOrigins),
		),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       60 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		logger.Info("gateway listening", "addr", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		logger.Info("shutdown signal received", "timeout", cfg.ShutdownTimeout.String())
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		if telemetryProducer != nil {
			_ = telemetryProducer.Close(shutdownCtx)
		}
		return fmt.Errorf("graceful shutdown failed: %w", err)
	}
	if telemetryProducer != nil {
		if err := telemetryProducer.Close(shutdownCtx); err != nil {
			logger.Warn("telemetry producer drain incomplete on shutdown", "error", err)
		}
	}
	logger.Info("gateway stopped cleanly")
	return nil
}

func buildProviders(cfg config.Config) ([]provider.Provider, error) {
	providers := make([]provider.Provider, 0, len(cfg.FallbackChain))
	for _, name := range cfg.FallbackChain {
		target := cfg.Targets[name]
		switch target.Type {
		case "", "mock":
			providers = append(providers, provider.NewMock(provider.MockConfig{
				Name:         name,
				Latency:      target.Latency,
				ErrorStatus:  target.ErrorStatus,
				ResponseText: target.ResponseText,
			}))
		case "openai":
			p, err := provider.NewOpenAICompatible(provider.OpenAIConfig{
				Name:    name,
				BaseURL: target.BaseURL,
				APIKey:  target.APIKey,
				Model:   target.Model,
			})
			if err != nil {
				return nil, err
			}
			providers = append(providers, p)
		default:
			return nil, fmt.Errorf("unsupported provider type %q for target %q", target.Type, name)
		}
	}
	return providers, nil
}

func buildRouteCatalog(cfg config.Config) *handler.RouteCatalog {
	targets := make([]handler.RouteTarget, 0, len(cfg.FallbackChain))
	for i, name := range cfg.FallbackChain {
		t := cfg.Targets[name]
		tType := t.Type
		if tType == "" {
			tType = "mock"
		}
		targets = append(targets, handler.RouteTarget{
			Name:      name,
			Type:      tType,
			Model:     t.Model,
			BaseURL:   handler.SanitizeBaseURL(t.BaseURL),
			Priority:  i + 1,
			HasAPIKey: t.APIKey != "",
		})
	}
	return &handler.RouteCatalog{
		AttemptTimeoutMs: cfg.AttemptTimeout.Milliseconds(),
		CircuitBreakerConfig: handler.CircuitBreakerSummary{
			FailureThreshold:  cfg.CBFailureThreshold,
			CooldownMs:        cfg.CBCooldown.Milliseconds(),
			HalfOpenMaxProbes: cfg.CBHalfOpenMaxProbes,
			ProbeLeaseMs:      cfg.CBProbeLease.Milliseconds(),
		},
		Targets: targets,
	}
}
