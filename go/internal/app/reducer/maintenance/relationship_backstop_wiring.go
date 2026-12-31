// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenance

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/backstop"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	intentsstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
	pgrel "github.com/eshu-hq/eshu/go/internal/storage/postgres/relationship"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	relationshipBackstopEnabledEnv      = "ESHU_RELATIONSHIP_BACKSTOP_ENABLED"
	relationshipBackstopShardCountEnv   = "ESHU_RELATIONSHIP_BACKSTOP_SHARD_COUNT"
	relationshipBackstopWindowLimitEnv  = "ESHU_RELATIONSHIP_BACKSTOP_WINDOW_LIMIT"
	relationshipBackstopPollIntervalEnv = "ESHU_RELATIONSHIP_BACKSTOP_POLL_INTERVAL"
	relationshipBackstopWorkersEnv      = "ESHU_RELATIONSHIP_BACKSTOP_WORKERS"
	relationshipBackstopLeaseTTLEnv     = "ESHU_RELATIONSHIP_BACKSTOP_LEASE_TTL"
)

// LoadRelationshipBackstopConfig parses Option 2A sharded backstop bounds with
// safe defaults matching envregistry/entries.go. Unparsable or non-positive
// values fail startup with an error naming the variable.
func LoadRelationshipBackstopConfig(getenv func(string) string) (bool, backstop.Config, error) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	enabled := true
	if raw := strings.TrimSpace(getenv(relationshipBackstopEnabledEnv)); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			return false, backstop.Config{}, fmt.Errorf("%s=%q: want true or false: %w", relationshipBackstopEnabledEnv, raw, err)
		}
		enabled = parsed
	}
	cfg := backstop.Config{
		Owner:        LoadProcessUniqueProjectionLeaseOwner(getenv, "", "relationship-maintenance-backstop"),
		ShardCount:   backstop.DefaultShardCount,
		WindowLimit:  backstop.DefaultWindowLimit,
		PollInterval: backstop.DefaultPollInterval,
		Workers:      backstop.DefaultWorkers,
		LeaseTTL:     backstop.DefaultLeaseTTL,
	}
	for _, item := range []struct {
		env string
		dst *int
	}{
		{relationshipBackstopShardCountEnv, &cfg.ShardCount},
		{relationshipBackstopWindowLimitEnv, &cfg.WindowLimit},
		{relationshipBackstopWorkersEnv, &cfg.Workers},
	} {
		if raw := strings.TrimSpace(getenv(item.env)); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil {
				return false, backstop.Config{}, fmt.Errorf("%s=%q: want a positive integer: %w", item.env, raw, err)
			}
			if n <= 0 {
				return false, backstop.Config{}, fmt.Errorf("%s=%q: want a positive integer", item.env, raw)
			}
			*item.dst = n
		}
	}
	for _, item := range []struct {
		env string
		dst *time.Duration
	}{
		{relationshipBackstopPollIntervalEnv, &cfg.PollInterval},
		{relationshipBackstopLeaseTTLEnv, &cfg.LeaseTTL},
	} {
		if raw := strings.TrimSpace(getenv(item.env)); raw != "" {
			d, err := time.ParseDuration(raw)
			if err != nil {
				return false, backstop.Config{}, fmt.Errorf("%s=%q: want a positive duration: %w", item.env, raw, err)
			}
			if d <= 0 {
				return false, backstop.Config{}, fmt.Errorf("%s=%q: want a positive duration", item.env, raw)
			}
			*item.dst = d
		}
	}
	if !enabled {
		return false, backstop.Config{}, nil
	}
	return true, cfg, nil
}

// StartRelationshipMaintenanceBackstop starts the stateless sharded Option 2A
// drift backstop loop and returns a wait func for shutdown before db.Close().
func StartRelationshipMaintenanceBackstop(
	ctx context.Context,
	enabled bool,
	cfg backstop.Config,
	database *sql.DB,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
	gate backstop.MaintenanceGate,
) func() {
	if !enabled || database == nil {
		return func() {}
	}
	sqlDB := postgres.SQLDB{DB: database}
	runner := &backstop.Runner{
		Store:       pgrel.NewRelationshipBackstopStore(sqlDB, nil, instruments),
		LeaseStore:  intentsstore.NewSharedIntentStore(sqlDB),
		Config:      cfg,
		Instruments: instruments,
		Logger:      logger,
		Gate:        gate,
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := runner.Run(ctx); err != nil && ctx.Err() == nil && logger != nil {
			logger.Error("relationship maintenance backstop stopped", slog.String("error", err.Error()))
		}
	}()
	return func() { <-done }
}
