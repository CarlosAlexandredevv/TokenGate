package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/CarlosAlexandredevv/TokenGate/internal/config"
	"github.com/CarlosAlexandredevv/TokenGate/internal/observability"
	"github.com/CarlosAlexandredevv/TokenGate/internal/store"
	"github.com/CarlosAlexandredevv/TokenGate/internal/telemetry"
	"github.com/redis/go-redis/v9"
)

func main() {
	if err := run(); err != nil {
		slog.New(slog.NewJSONHandler(os.Stderr, nil)).Error("telemetry worker stopped with error", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.LoadWorker()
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

	redisOpts, err := redis.ParseURL(cfg.RedisURL)
	if err != nil {
		return errors.New("invalid REDIS_URL format")
	}
	redisOpts.DialTimeout = 2 * time.Second
	redisOpts.ReadTimeout = cfg.BlockTimeout + 2*time.Second
	redisOpts.WriteTimeout = 2 * time.Second
	rdb := redis.NewClient(redisOpts)
	defer func() { _ = rdb.Close() }()

	if err := rdb.Ping(startupCtx).Err(); err != nil {
		return errors.New("redis ping failed")
	}

	worker, err := telemetry.NewWorker(rdb, telemetry.NewPostgresStore(pool), telemetry.WorkerConfig{
		StreamKey:     cfg.StreamKey,
		DLQStreamKey:  cfg.DLQStreamKey,
		DLQMaxLen:     cfg.DLQMaxLen,
		GroupName:     cfg.GroupName,
		ConsumerName:  cfg.ConsumerName,
		BatchSize:     cfg.BatchSize,
		FlushInterval: cfg.FlushInterval,
		BlockTimeout:  cfg.BlockTimeout,
		MaxRetries:    cfg.MaxRetries,
		ClaimMinIdle:  cfg.ClaimMinIdle,
		ClaimInterval: cfg.ClaimInterval,
		WriteTimeout:  cfg.WriteTimeout,
		Logger:        logger,
		Observability: obs,
	})
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	logger.Info("telemetry worker started",
		"stream", cfg.StreamKey,
		"dlq_stream", cfg.DLQStreamKey,
		"group", cfg.GroupName,
		"batch_size", cfg.BatchSize,
		"flush_interval", cfg.FlushInterval.String(),
	)

	if err := worker.Run(ctx); err != nil {
		return err
	}

	stats := worker.Stats()
	logger.Info("telemetry worker stopped cleanly",
		"persisted", stats.Persisted,
		"acked", stats.Acked,
		"dlqed", stats.DLQed,
		"reclaimed", stats.Reclaimed,
		"batch_errors", stats.BatchErrors,
	)
	return nil
}
