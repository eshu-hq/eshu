// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package active

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/overlay"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Env carries the read-only execution dependencies that active-fact loaders
// require without importing the root storage/postgres package.
type Env struct {
	// DB is the Postgres query handle for the active-fact read.
	DB db.ExecQueryer
	// Instruments holds optional OpenTelemetry metrics recorded by loaders.
	Instruments *telemetry.Instruments
	// Logger holds an optional structured logger for loader diagnostics.
	Logger *slog.Logger
	// LSN is the optional LSN-fenced standby reader used for bounded heavy reads.
	LSN db.LSNFencedReader
	// StaticSnapshot freezes static-evidence reads to exclude derived scopes
	// and bypass standby routing while pinned inside an outer snapshot.
	StaticSnapshot bool
}

// Epoch holds the (count, max observed_at, active fingerprint) triple returned
// by active-set epoch probes.
type Epoch struct {
	// Count is the number of rows matching the epoch predicate.
	Count int
	// MaxObservedAt is the newest observed_at timestamp, or zero on an empty set.
	MaxObservedAt time.Time
	// ActiveFingerprint is the SHA-256 hex digest of ordered distinct active pairs.
	ActiveFingerprint string
}

func (e Env) activeLSNReader() db.LSNFencedReader {
	if e.StaticSnapshot {
		return nil
	}
	return e.LSN
}

func (e Env) overlayEnv() overlay.Env {
	return overlay.Env{
		DB:          e.DB,
		Instruments: e.Instruments,
		Logger:      e.Logger,
	}
}

// ProtectedImpactStaticFactSQL places the derived-scope exclusion in each
// fact_records branch before its LIMIT when staticSnapshot is true. A changed
// query shape fails closed.
func ProtectedImpactStaticFactSQL(staticSnapshot bool, statement string) (string, error) {
	if !staticSnapshot {
		return statement, nil
	}
	const source = "WHERE fact."
	branches := strings.Count(statement, "FROM fact_records AS fact")
	if branches == 0 || strings.Count(statement, source) != branches {
		return "", fmt.Errorf("protected impact static fact query shape is unsupported")
	}
	return strings.ReplaceAll(statement, source,
		"WHERE fact.scope_id NOT LIKE 'image://derived/%'\n  AND fact."), nil
}

// ListActiveStreamingFactRows streams a parameter-free fact query that returns
// its full set in (observed_at, fact_id) order in one statement. Callers bind
// queryer to a single read snapshot when one is available, so the streamed set
// cannot tear across generation commits.
func ListActiveStreamingFactRows(
	ctx context.Context,
	queryer db.Queryer,
	query string,
	label string,
) ([]facts.Envelope, error) {
	rows, err := queryer.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", label, err)
	}
	defer func() { _ = rows.Close() }()

	var loaded []facts.Envelope
	for rows.Next() {
		envelope, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("%s: %w", label, scanErr)
		}
		loaded = append(loaded, envelope)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", label, err)
	}
	return loaded, nil
}

// ListActiveKeysetFactPages pages a fact query whose $1/$2 bind an
// (observed_at, fact_id) keyset cursor and $3 the page size.
func ListActiveKeysetFactPages(
	ctx context.Context,
	queryer db.Queryer,
	query string,
	label string,
) ([]facts.Envelope, error) {
	var loaded []facts.Envelope
	var cursor any
	var cursorFactID string
	for {
		page, err := listActiveKeysetFactPage(ctx, queryer, query, label, cursor, cursorFactID)
		if err != nil {
			return nil, err
		}
		loaded = append(loaded, page...)
		if len(page) < pgshared.ListFactsByKindPageSize {
			return loaded, nil
		}
		last := page[len(page)-1]
		cursor = last.ObservedAt.UTC()
		cursorFactID = last.FactID
	}
}

func listActiveKeysetFactPage(
	ctx context.Context,
	queryer db.Queryer,
	query string,
	label string,
	cursor any,
	cursorFactID string,
) ([]facts.Envelope, error) {
	rows, err := queryer.QueryContext(ctx, query, cursor, cursorFactID, pgshared.ListFactsByKindPageSize)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", label, err)
	}
	defer func() { _ = rows.Close() }()

	loaded := make([]facts.Envelope, 0, pgshared.ListFactsByKindPageSize)
	for rows.Next() {
		envelope, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("%s: %w", label, scanErr)
		}
		loaded = append(loaded, envelope)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", label, err)
	}
	return loaded, nil
}

// QueryEpochWithQuery runs one (count, max(observed_at), fingerprint) epoch
// probe; the 7-arm identity probe, the OCI-only kubernetes correlation probe,
// and the kubernetes topology bridge probe share it.
func QueryEpochWithQuery(ctx context.Context, queryer db.Queryer, query string) (Epoch, error) {
	rows, err := queryer.QueryContext(ctx, query)
	if err != nil {
		return Epoch{}, fmt.Errorf("probe identity epoch: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return Epoch{}, fmt.Errorf("probe identity epoch: no rows returned")
	}
	var count int64
	var maxObservedAt sql.NullTime
	var fingerprint string
	if err := rows.Scan(&count, &maxObservedAt, &fingerprint); err != nil {
		return Epoch{}, fmt.Errorf("probe identity epoch scan: %w", err)
	}
	if err := rows.Err(); err != nil {
		return Epoch{}, fmt.Errorf("probe identity epoch rows: %w", err)
	}
	return Epoch{
		Count:             int(count),
		MaxObservedAt:     maxObservedAt.Time,
		ActiveFingerprint: fingerprint,
	}, nil
}

func scanFactRows(rows db.Rows, operation string) ([]facts.Envelope, error) {
	defer func() { _ = rows.Close() }()
	loaded := make([]facts.Envelope, 0)
	for rows.Next() {
		envelope, err := backfill.ScanFactEnvelope(rows)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", operation, err)
		}
		loaded = append(loaded, envelope)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", operation, err)
	}
	return loaded, nil
}
