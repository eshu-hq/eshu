// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"database/sql"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/observer"

	"github.com/eshu-hq/eshu/go/internal/contract/clock"
	pgaccess "github.com/eshu-hq/eshu/go/internal/runtime/postgres"
	statusstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"
	"github.com/eshu-hq/eshu/go/internal/telemetry/snapshot"
)

var postgresGaugeClosers sync.Map

// OpenReducerQueueObserver opens the reducer's Family 16 QueueObserverStore
// gauge reader against the configured read-only standby pool when
// ESHU_POSTGRES_READ_DSN names a distinct physical standby, falling back to
// primary database otherwise (#11233).
func OpenReducerQueueObserver(
	ctx context.Context,
	getenv func(string) string,
	database *sql.DB,
	logger *slog.Logger,
) (*observer.QueueObserverStore, *sql.DB, func() error, error) {
	gaugeDB, closeFn, err := pgaccess.OpenStandbyGaugeReaderOrPrimary(ctx, getenv, database, logger)
	if err != nil {
		return nil, nil, nil, err
	}
	queueObserver := observer.NewQueueObserverStore(statusstore.SQLQueryer{DB: gaugeDB})
	queueObserver.Now = clock.System().Now // explicit seam (#4121); == time.Now()
	return queueObserver, gaugeDB, closeFn, nil
}

// AttachPostgresGaugeCloser registers closeFn to be invoked when refresher
// stops or is torn down via ClosePostgresGaugeResources.
func AttachPostgresGaugeCloser(refresher *snapshot.Refresher, closeFn func() error) {
	if refresher == nil || closeFn == nil {
		return
	}
	postgresGaugeClosers.Store(refresher, closeFn)
}

// HasPostgresGaugeCloser reports whether a closer is currently registered for refresher.
func HasPostgresGaugeCloser(refresher *snapshot.Refresher) bool {
	if refresher == nil {
		return false
	}
	_, ok := postgresGaugeClosers.Load(refresher)
	return ok
}

// ClosePostgresGaugeResources runs and removes any closer attached to
// refresher.
func ClosePostgresGaugeResources(refresher *snapshot.Refresher) {
	if !HasPostgresGaugeCloser(refresher) {
		return
	}
	if val, ok := postgresGaugeClosers.LoadAndDelete(refresher); ok {
		if closeFn, ok := val.(func() error); ok && closeFn != nil {
			_ = closeFn()
		}
	}
}

func loadDurationOrDefault(getenv func(string) string, key string, defaultValue time.Duration) time.Duration {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return defaultValue
	}
	value, err := time.ParseDuration(raw)
	if err != nil || value <= 0 {
		return defaultValue
	}
	return value
}

func loadPositiveIntOrDefault(getenv func(string) string, key string, defaultValue int) int {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return defaultValue
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		return defaultValue
	}
	return value
}
