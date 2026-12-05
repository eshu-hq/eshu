// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package containerimageretention

import (
	"context"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// Census summarizes unreferenced container-image support sets older than the
// configured grace window.
type Census struct {
	// Sets holds lowercase hex set_ids listed by the census, ordered oldest
	// first, capped at CensusListLimit.
	Sets []string
	// UnreferencedSets is len(Sets), saturating at CensusListLimit.
	UnreferencedSets int64
	// Saturated reports that more than CensusListLimit eligible sets existed.
	Saturated bool
	// Duration is the census wall time.
	Duration time.Duration
}

// TakeCensus lists unreferenced container-image support sets older than grace
// (default DefaultGraceWindow when not positive) in one read-only transaction
// under a local statement_timeout. It writes nothing and takes no row locks.
func TakeCensus(ctx context.Context, database db.Beginner, grace time.Duration) (Census, error) {
	started := time.Now()
	effectiveGrace := normalizeGraceWindow(grace)
	tx, err := database.Begin(ctx)
	if err != nil {
		return Census{}, fmt.Errorf("container image support retention census: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, setStatementTimeoutQuery, censusStatementTimeoutSetting); err != nil {
		return Census{}, fmt.Errorf("container image support retention census: set statement_timeout: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return Census{}, fmt.Errorf("container image support retention census: %w", err)
	}
	rows, err := tx.QueryContext(ctx, censusSetsQuery, effectiveGrace.Microseconds(), CensusListLimit+1)
	if err != nil {
		return Census{}, fmt.Errorf("container image support retention census: query: %w", err)
	}
	defer func() { _ = rows.Close() }()
	listed := make([]string, 0)
	for rows.Next() {
		var setIDHex string
		if err := rows.Scan(&setIDHex); err != nil {
			return Census{}, fmt.Errorf("container image support retention census: scan: %w", err)
		}
		listed = append(listed, setIDHex)
	}
	if err := rows.Err(); err != nil {
		return Census{}, fmt.Errorf("container image support retention census: rows: %w", err)
	}
	census := Census{Duration: time.Since(started)}
	if len(listed) > CensusListLimit {
		census.Saturated = true
		listed = listed[:CensusListLimit]
	}
	census.Sets = listed
	census.UnreferencedSets = int64(len(listed))
	return census, nil
}

func normalizeGraceWindow(grace time.Duration) time.Duration {
	if grace <= 0 {
		return DefaultGraceWindow
	}
	return grace
}
