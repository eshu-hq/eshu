// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/backstop"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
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

// loadRelationshipBackstopConfig parses Option 2A sharded backstop bounds with
// safe defaults matching envregistry/entries.go.
func loadRelationshipBackstopConfig(getenv func(string) string) (enabled bool, cfg backstop.Config) {
	if !loadBoolOrDefault(getenv, relationshipBackstopEnabledEnv, true) {
		return false, backstop.Config{}
	}
	return true, backstop.Config{
		Owner:        loadProcessUniqueProjectionLeaseOwner(getenv, "", "relationship-maintenance-backstop"),
		ShardCount:   loadPositiveIntOrDefault(getenv, relationshipBackstopShardCountEnv, backstop.DefaultShardCount),
		WindowLimit:  loadPositiveIntOrDefault(getenv, relationshipBackstopWindowLimitEnv, backstop.DefaultWindowLimit),
		PollInterval: loadDurationOrDefault(getenv, relationshipBackstopPollIntervalEnv, backstop.DefaultPollInterval),
		Workers:      loadPositiveIntOrDefault(getenv, relationshipBackstopWorkersEnv, backstop.DefaultWorkers),
		LeaseTTL:     loadDurationOrDefault(getenv, relationshipBackstopLeaseTTLEnv, backstop.DefaultLeaseTTL),
	}
}

// startRelationshipMaintenanceBackstop starts the stateless sharded Option 2A
// drift backstop loop and returns a wait func for shutdown before db.Close().
func startRelationshipMaintenanceBackstop(
	ctx context.Context,
	getenv func(string) string,
	database *sql.DB,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) func() {
	enabled, cfg := loadRelationshipBackstopConfig(getenv)
	if !enabled || database == nil {
		return func() {}
	}
	sqlDB := postgres.SQLDB{DB: database}
	runner := &backstop.Runner{
		Store:       postgres.NewRelationshipBackstopStore(sqlDB, nil, instruments),
		LeaseStore:  postgres.NewSharedIntentStore(sqlDB),
		Config:      cfg,
		Instruments: instruments,
		Logger:      logger,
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
