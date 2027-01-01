// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build perf9991_manifest_delta

package store

import (
	"context"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	factoverlay "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/overlay"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

func (s FactStore) listPackageManifestDependencyFactPages(
	ctx context.Context,
	query string,
	packageManagers []string,
	packageNames []string,
) ([]facts.Envelope, error) {
	var loaded []facts.Envelope
	var cursorObservedAt *time.Time
	var cursorFactID string
	for {
		var cursor any
		if cursorObservedAt != nil {
			cursor = cursorObservedAt.UTC()
		}
		rows, err := s.database.QueryContext(
			ctx,
			query,
			factoverlay.ManifestDependencyQueryExecMode,
			packageManagers,
			packageNames,
			cursor,
			cursorFactID,
			pgshared.ListFactsByKindPageSize,
		)
		if err != nil {
			return nil, fmt.Errorf("list active package manifest dependency facts: %w", err)
		}
		page := make([]facts.Envelope, 0, pgshared.ListFactsByKindPageSize)
		for rows.Next() {
			envelope, scanErr := backfill.ScanFactEnvelope(rows)
			if scanErr != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("list active package manifest dependency facts: %w", scanErr)
			}
			page = append(page, envelope)
		}
		iterErr := rows.Err()
		_ = rows.Close()
		if iterErr != nil {
			return nil, fmt.Errorf("list active package manifest dependency facts: %w", iterErr)
		}
		loaded = append(loaded, page...)
		if len(page) < pgshared.ListFactsByKindPageSize {
			return loaded, nil
		}
		last := page[len(page)-1]
		observedAt := last.ObservedAt.UTC()
		cursorObservedAt = &observedAt
		cursorFactID = last.FactID
	}
}
