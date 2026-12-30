// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenance

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	maintgate "github.com/eshu-hq/eshu/go/internal/reducer/maintenance/gate"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/contentsearch"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/trace"
)

// ContentSearchIndexFinalizeConfig is the reducer's content search index
// finalizer configuration (#9964). It is deliberately independent of
// ESHU_DEFER_CONTENT_SEARCH_INDEXES: the finalizer reads the durable lifecycle
// state, so it is a no-op wherever the indexes are already ready.
type ContentSearchIndexFinalizeConfig struct {
	// Enabled starts the finalizer loop. On by default; with it off, a
	// deployment that never runs bootstrap-index keeps content substring
	// search failing closed.
	Enabled bool
	// PollInterval is the wait between polls of the lifecycle state.
	PollInterval time.Duration
}

// LoadContentSearchIndexFinalizeConfig reads
// ESHU_CONTENT_SEARCH_INDEX_FINALIZE_ENABLED (default true) and
// ESHU_CONTENT_SEARCH_INDEX_FINALIZE_POLL_INTERVAL (default 30s, at least 1s).
// A value that does not parse stops startup with an error naming the variable.
func LoadContentSearchIndexFinalizeConfig(getenv func(string) string) (ContentSearchIndexFinalizeConfig, error) {
	config := ContentSearchIndexFinalizeConfig{Enabled: true, PollInterval: 30 * time.Second}
	if raw := getenv("ESHU_CONTENT_SEARCH_INDEX_FINALIZE_ENABLED"); raw != "" {
		enabled, err := strconv.ParseBool(raw)
		if err != nil {
			return ContentSearchIndexFinalizeConfig{}, fmt.Errorf("ESHU_CONTENT_SEARCH_INDEX_FINALIZE_ENABLED=%q: want true or false", raw)
		}
		config.Enabled = enabled
	}
	if raw := getenv("ESHU_CONTENT_SEARCH_INDEX_FINALIZE_POLL_INTERVAL"); raw != "" {
		interval, err := time.ParseDuration(raw)
		if err != nil || interval < time.Second {
			return ContentSearchIndexFinalizeConfig{}, fmt.Errorf("ESHU_CONTENT_SEARCH_INDEX_FINALIZE_POLL_INTERVAL=%q: want a duration of at least 1s", raw)
		}
		config.PollInterval = interval
	}
	return config, nil
}

// NewContentSearchIndexFinalizer builds the finalizer on the shared pool. It
// pins no connection between statements, so unlike the secret-lines repair it
// needs no dedicated lock pool.
func NewContentSearchIndexFinalizer(
	db *sql.DB,
	config ContentSearchIndexFinalizeConfig,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
	gate *maintgate.Gate,
) *contentsearch.Finalizer {
	options := contentsearch.Options{
		PollInterval: config.PollInterval,
		Logger:       logger,
		Instruments:  instruments,
		Tracer:       tracer,
	}
	if gate != nil {
		options.Gate = gate
	}
	return contentsearch.NewFinalizer(postgres.SQLDB{DB: db}, options)
}

// contentSearchIndexFinalizeRunner is the loop StartContentSearchIndexFinalize
// runs; *contentsearch.Finalizer satisfies it.
type contentSearchIndexFinalizeRunner interface {
	Run(context.Context) error
}

// StartContentSearchIndexFinalize starts the finalizer loop under ctx when
// enabled and returns a wait function for shutdown, which run calls before the
// database closes. When disabled it logs once and the returned function is a
// no-op.
func StartContentSearchIndexFinalize(ctx context.Context, config ContentSearchIndexFinalizeConfig, runner contentSearchIndexFinalizeRunner, logger *slog.Logger) func() {
	if !config.Enabled {
		logger.Warn("content search index finalize disabled; without a bootstrap-index run, content substring search stays unavailable until the indexes are built",
			telemetry.EventAttr("content_search_index_finalize.disabled"))
		return func() {}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := runner.Run(ctx); err != nil && ctx.Err() == nil {
			logger.Error("content search index finalize stopped",
				telemetry.EventAttr("content_search_index_finalize.stopped"), "error", err.Error())
		}
	}()
	return func() { <-done }
}
