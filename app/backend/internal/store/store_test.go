package store

import (
	"context"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

func TestCFG01StoreOpenRedactsURLAndFailsOnUnreachableDB(t *testing.T) {
	t.Run("CFG-01 invalid DATABASE_URL error never leaks secret", func(t *testing.T) {
		secret := "SUPERSECRET_PG_PASS"
		rawURL := "not-a-valid-url://" + secret + "@db.local:5432/app"
		_, err := Open(context.Background(), rawURL)
		if err == nil {
			t.Fatal("expected error for invalid DATABASE_URL, got nil")
		}
		if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), rawURL) {
			t.Errorf("error leaked credentials: %q", err.Error())
		}
	})

	t.Run("CFG-01 unreachable PostgreSQL fails Open cleanly without leaking URL", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		addr := ln.Addr().String()
		_ = ln.Close()

		secret := "UNREACHABLE_SECRET"
		rawURL := "postgres://user:" + secret + "@" + addr + "/tokengate?sslmode=disable"
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()

		_, err = Open(ctx, rawURL)
		if err == nil {
			t.Fatal("expected error for unreachable database, got nil")
		}
		if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), rawURL) {
			t.Errorf("error leaked credentials: %q", err.Error())
		}
	})

	t.Run("CFG-01 embedded migrations load sorted sql files", func(t *testing.T) {
		files, err := loadMigrations()
		if err != nil {
			t.Fatalf("loadMigrations: %v", err)
		}
		if len(files) == 0 {
			t.Fatal("expected at least one embedded migration")
		}
		if files[0].version != "001_create_api_keys.sql" {
			t.Errorf("first migration = %q, want 001_create_api_keys.sql", files[0].version)
		}
		if !strings.Contains(files[0].sql, "key_hash       TEXT NOT NULL UNIQUE") {
			t.Errorf("migration missing UNIQUE constraint on key_hash:\n%s", files[0].sql)
		}
	})

	if dsn := os.Getenv("TEST_DATABASE_URL"); dsn != "" {
		t.Run("CFG-01 Migrate is idempotent against live PostgreSQL", func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			pool, err := Open(ctx, dsn)
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			defer pool.Close()

			if err := Migrate(ctx, pool); err != nil {
				t.Fatalf("first Migrate: %v", err)
			}
			if err := Migrate(ctx, pool); err != nil {
				t.Fatalf("second Migrate: %v", err)
			}
		})
	}
}

func TestRL02RateLimitMigration(t *testing.T) {
	t.Run("RL-02 embeds 002_add_api_key_rate_limits.sql adding nullable positive integer columns", func(t *testing.T) {
		files, err := loadMigrations()
		if err != nil {
			t.Fatalf("loadMigrations: %v", err)
		}
		if len(files) < 2 {
			t.Fatalf("expected at least 2 migrations, got %d", len(files))
		}
		m := files[1]
		if m.version != "002_add_api_key_rate_limits.sql" {
			t.Fatalf("second migration = %q, want 002_add_api_key_rate_limits.sql", m.version)
		}
		for _, want := range []string{
			"ALTER TABLE api_keys",
			"ADD COLUMN IF NOT EXISTS rpm_limit INTEGER CHECK (rpm_limit IS NULL OR rpm_limit > 0)",
			"ADD COLUMN IF NOT EXISTS tpm_limit INTEGER CHECK (tpm_limit IS NULL OR tpm_limit > 0)",
		} {
			if !strings.Contains(m.sql, want) {
				t.Errorf("migration SQL missing %q:\n%s", want, m.sql)
			}
		}
	})
}

func TestBUD02AtomicBudgetMigration(t *testing.T) {
	t.Run("BUD-02 embeds 003_add_atomic_budget.sql with budget column, seeded model_pricing, and budget_usage", func(t *testing.T) {
		files, err := loadMigrations()
		if err != nil {
			t.Fatalf("loadMigrations: %v", err)
		}
		if len(files) < 3 {
			t.Fatalf("expected at least 3 migrations, got %d", len(files))
		}
		m := files[2]
		if m.version != "003_add_atomic_budget.sql" {
			t.Fatalf("third migration = %q, want 003_add_atomic_budget.sql", m.version)
		}
		for _, want := range []string{
			"ADD COLUMN IF NOT EXISTS monthly_budget_micro_usd BIGINT",
			"CHECK (monthly_budget_micro_usd IS NULL OR monthly_budget_micro_usd > 0)",
			"CREATE TABLE IF NOT EXISTS model_pricing",
			"PRIMARY KEY (model, effective_from)",
			"('mock', 0, 0,",
			"('gpt-4o-mini', 150000, 600000,",
			"('gpt-4o', 2500000, 10000000,",
			"('gpt-4.1-mini', 400000, 1600000,",
			"CREATE TABLE IF NOT EXISTS budget_usage",
			"PRIMARY KEY (key_id, billing_month)",
			"spent_micro_usd       BIGINT NOT NULL DEFAULT 0 CHECK (spent_micro_usd >= 0)",
			"soft_limit_alerted_at TIMESTAMPTZ",
		} {
			if !strings.Contains(m.sql, want) {
				t.Errorf("migration SQL missing %q:\n%s", want, m.sql)
			}
		}
	})
}

func TestPII02PIIPolicyMigration(t *testing.T) {
	t.Run("PII-02 embeds 004_add_api_key_pii_policy.sql adding nullable pii_policy check column", func(t *testing.T) {
		files, err := loadMigrations()
		if err != nil {
			t.Fatalf("loadMigrations: %v", err)
		}
		if len(files) < 4 {
			t.Fatalf("expected at least 4 migrations, got %d", len(files))
		}
		m := files[3]
		if m.version != "004_add_api_key_pii_policy.sql" {
			t.Fatalf("fourth migration = %q, want 004_add_api_key_pii_policy.sql", m.version)
		}
		for _, want := range []string{
			"ALTER TABLE api_keys",
			"ADD COLUMN IF NOT EXISTS pii_policy TEXT",
			"CHECK (pii_policy IS NULL OR pii_policy IN ('off', 'block', 'redact'))",
		} {
			if !strings.Contains(m.sql, want) {
				t.Errorf("migration SQL missing %q:\n%s", want, m.sql)
			}
		}
	})
}

func TestTEL10TelemetryEventsMigration(t *testing.T) {
	t.Run("TEL-10 embeds 005_create_telemetry_events.sql with idempotent PK, checks, and indexes", func(t *testing.T) {
		files, err := loadMigrations()
		if err != nil {
			t.Fatalf("loadMigrations: %v", err)
		}
		if len(files) < 5 {
			t.Fatalf("expected at least 5 migrations, got %d", len(files))
		}
		m := files[4]
		if m.version != "005_create_telemetry_events.sql" {
			t.Fatalf("fifth migration = %q, want 005_create_telemetry_events.sql", m.version)
		}
		for _, want := range []string{
			"CREATE TABLE IF NOT EXISTS telemetry_events",
			"event_id           TEXT PRIMARY KEY",
			"ttft_ms            BIGINT CHECK (ttft_ms IS NULL OR ttft_ms >= 0)",
			"cost_micro_usd     BIGINT NOT NULL DEFAULT 0 CHECK (cost_micro_usd >= 0)",
			"CREATE INDEX IF NOT EXISTS telemetry_events_created_at_idx",
			"CREATE INDEX IF NOT EXISTS telemetry_events_api_key_id_created_at_idx",
			"CREATE INDEX IF NOT EXISTS telemetry_events_tenant_id_created_at_idx",
			"CREATE INDEX IF NOT EXISTS telemetry_events_model_created_at_idx",
		} {
			if !strings.Contains(m.sql, want) {
				t.Errorf("migration SQL missing %q:\n%s", want, m.sql)
			}
		}
	})
}

func TestOBS01ObservabilityIndexesMigration(t *testing.T) {
	t.Run("OBS-01 embeds 006_add_observability_indexes.sql for telemetry_events read paths", func(t *testing.T) {
		files, err := loadMigrations()
		if err != nil {
			t.Fatalf("loadMigrations: %v", err)
		}
		var found *migrationFile
		for i := range files {
			if files[i].version == "006_add_observability_indexes.sql" {
				found = &files[i]
				break
			}
		}
		if found == nil {
			t.Fatal("missing embedded 006_add_observability_indexes.sql migration")
		}
		for _, want := range []string{
			"telemetry_events_provider_created_at_idx",
			"telemetry_events_status_code_created_at_idx",
			"telemetry_events_request_id_idx",
			"telemetry_events_pii_action_created_at_idx",
		} {
			if !strings.Contains(found.sql, want) {
				t.Errorf("migration 006 missing index %q", want)
			}
		}
	})
}
