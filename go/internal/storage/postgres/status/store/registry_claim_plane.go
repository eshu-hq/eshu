// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"time"

	workflowv1 "github.com/eshu-hq/eshu-sdk/workflowv1"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	statuspkg "github.com/eshu-hq/eshu/go/internal/status"
	"github.com/eshu-hq/eshu/go/internal/status/shared"
)

// RegistryWarningSkippedCountsQuery is the warning_counts half of
// RegistryMetadataTargetStatusQuery, kept in core because fact_records
// lives there (#13558).
const (
	RegistryWarningSkippedCountsQuery = `
SELECT
    NULLIF(LOWER((BTRIM(fact.payload->>'ecosystem')) COLLATE "C") COLLATE "default", '') AS ecosystem,
    COUNT(*) AS skipped
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
WHERE fact.fact_kind = 'package_registry.warning'
  AND (fact.domain_family = 'supply_chain' OR fact.domain_family IS NULL)
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'
  AND fact.payload->>'warning_code' IN (
    'unsupported_metadata_source',
    'registry_not_found',
    'metadata_too_large',
    'malformed_metadata',
    'credentials_missing'
  )
GROUP BY ecosystem
ORDER BY ecosystem ASC
`
)

// RegistryCollectorSnapshotsFromClaimPlane is ReadRegistryCollectorSnapshots
// for a split-DB deployment: work counts come from the plane, the
// package_registry.warning skipped counts stay in core fact_records. Both
// registry kinds always appear, as the core query's VALUES list guarantees.
func RegistryCollectorSnapshotsFromClaimPlane(
	ctx context.Context, queryer db.Queryer, snap workflowv1.CoordinatorStatusSnapshot, _ time.Time,
) ([]statuspkg.RegistryCollectorSnapshot, error) {
	skipped, err := registryWarningSkippedCounts(ctx, queryer)
	if err != nil {
		return nil, err
	}
	byKind := map[string]int{}
	snapshots := make([]statuspkg.RegistryCollectorSnapshot, 0, 2)
	for _, kind := range []string{"oci_registry", "package_registry"} {
		byKind[kind] = len(snapshots)
		snapshots = append(snapshots, statuspkg.RegistryCollectorSnapshot{CollectorKind: kind})
	}
	for _, w := range snap.RegistryCollectors {
		kind := string(w.CollectorKind)
		idx, ok := byKind[kind]
		if !ok {
			idx = len(snapshots)
			byKind[kind] = idx
			snapshots = append(snapshots, statuspkg.RegistryCollectorSnapshot{CollectorKind: kind})
		}
		row := &snapshots[idx]
		row.ConfiguredInstances = int(w.ConfiguredInstances)
		row.ActiveScopes = int(w.ActiveScopes)
		row.RecentCompletedGenerations = int(w.RecentCompletedGenerations)
		row.LastCompletedAt = utcOrZero(w.LastCompletedAt)
		row.RetryableFailures = int(w.RetryableFailures)
		row.TerminalFailures = int(w.TerminalFailures)
		row.FailureClassCounts = claimPlaneFailureClasses(w.FailureClassCounts)
		slices.SortFunc(row.FailureClassCounts, func(a, b shared.NamedCount) int {
			return strings.Compare(a.Name, b.Name)
		})
	}
	var targets []statuspkg.RegistryMetadataTargetCount
	seen := map[string]bool{}
	for _, w := range snap.RegistryMetadataTargets {
		ecosystem := strings.TrimSpace(w.Ecosystem)
		if ecosystem == "" {
			continue
		}
		seen[ecosystem] = true
		targets = append(targets, statuspkg.RegistryMetadataTargetCount{
			Ecosystem: ecosystem, Planned: int(w.Planned), Completed: int(w.Completed),
			Skipped: skipped[ecosystem], Stale: int(w.Stale), Failed: int(w.Failed),
			RateLimited: int(w.RateLimited),
		})
	}
	for ecosystem, count := range skipped {
		if !seen[ecosystem] {
			targets = append(targets, statuspkg.RegistryMetadataTargetCount{Ecosystem: ecosystem, Skipped: count})
		}
	}
	slices.SortFunc(targets, func(a, b statuspkg.RegistryMetadataTargetCount) int {
		return strings.Compare(a.Ecosystem, b.Ecosystem)
	})
	snapshots[byKind["package_registry"]].MetadataTargetCounts = targets
	slices.SortFunc(snapshots, func(a, b statuspkg.RegistryCollectorSnapshot) int {
		return strings.Compare(a.CollectorKind, b.CollectorKind)
	})
	return snapshots, nil
}

// registryWarningSkippedCounts reads the core-owned warning skipped counts
// by ecosystem: the warning_counts half of registryMetadataTargetStatusQuery.
func registryWarningSkippedCounts(ctx context.Context, queryer db.Queryer) (map[string]int, error) {
	rows, err := queryer.QueryContext(ctx, RegistryWarningSkippedCountsQuery)
	if err != nil {
		return nil, fmt.Errorf("read registry warning skipped counts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	skipped := map[string]int{}
	for rows.Next() {
		var ecosystem sql.NullString
		var count int64
		if err := rows.Scan(&ecosystem, &count); err != nil {
			return nil, fmt.Errorf("read registry warning skipped counts: %w", err)
		}
		if !ecosystem.Valid || strings.TrimSpace(ecosystem.String) == "" {
			continue
		}
		skipped[strings.TrimSpace(ecosystem.String)] = int(count)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read registry warning skipped counts: %w", err)
	}
	return skipped, nil
}
