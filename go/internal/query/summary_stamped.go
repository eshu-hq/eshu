// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"fmt"
	"log/slog"

	ownerstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/graph/owner"
)

// cloudResourceSummaryStamped reports whether the #12438 stamp backfill
// marker is recorded. The marker gates the stamped summary query per
// request (one primary-key probe, mirroring the infra read model's
// backfill-complete check): before it exists the summary keeps the legacy
// fact-join query; after it exists every CloudResource owner row either
// carries builder/backfill stamps or fails closed in the stamped join. A
// probe error is returned, never a silent path choice, so a degraded reader
// cannot quietly serve the slow legacy query or undercount.
func (s *PostgresCloudResourceListStore) cloudResourceSummaryStamped(ctx context.Context) (bool, error) {
	stamped, err := ownerstore.CloudResourceStampBackfillComplete(ctx, s.db)
	if err != nil {
		return false, fmt.Errorf("cloud resource summary stamp gate: %w", err)
	}
	return stamped, nil
}

// cloudResourceStampedPaths probes both #12438 and #12444 markers. The
// origin-inputs path requires BOTH markers: stamped liveness without
// materialized origin inputs (or the reverse) keeps the legacy origin
// legs. A probe error is returned, never a silent path choice.
func (s *PostgresCloudResourceListStore) cloudResourceStampedPaths(ctx context.Context) (stamped bool, originStamped bool, err error) {
	stamped, err = s.cloudResourceSummaryStamped(ctx)
	if err != nil || !stamped {
		return stamped, false, err
	}
	originComplete, err := ownerstore.CloudResourceOriginInputsComplete(ctx, s.db)
	if err != nil {
		return false, false, fmt.Errorf("cloud resource origin inputs gate: %w", err)
	}
	return true, originComplete, nil
}

// buildCloudResourceSummaryForRequest picks the stamped or legacy summary
// builder for one request by the stamp backfill marker and logs the choice
// at debug level, so an operator can confirm which path serves
// count_cloud_resources without a per-request info log.
func (s *PostgresCloudResourceListStore) buildCloudResourceSummaryForRequest(
	ctx context.Context,
	filter CloudResourceSummaryFilter,
	matches cloudResourceFactMatches,
) (string, []any, error) {
	stamped, originStamped, err := s.cloudResourceStampedPaths(ctx)
	if err != nil {
		return "", nil, err
	}
	path := "legacy_fact_join"
	if stamped {
		path = "stamped_owner_liveness"
	}
	originPath := "legacy_fact_origin"
	if originStamped {
		originPath = "stamped_origin_inputs"
	}
	slog.DebugContext(ctx, "cloud resource summary query path",
		"event_name", "cloud_resource_summary.query_path",
		"query_path", path,
		"origin_path", originPath,
	)
	if originStamped {
		query, args := buildCloudResourceSummaryOriginStampedQueryWithMatches(filter, matches)
		return query, args, nil
	}
	if stamped {
		query, args := buildCloudResourceSummaryStampedQueryWithMatches(filter, matches)
		return query, args, nil
	}
	query, args := buildCloudResourceSummaryQueryWithMatches(filter, matches)
	return query, args, nil
}

// buildOwningRepoSummaryBatchForPath picks the stamped or legacy owning-repo
// candidate batch builder for a path chosen once per summary request.
func buildOwningRepoSummaryBatchForPath(
	stamped bool,
	filter CloudResourceSummaryFilter,
	matches cloudResourceFactMatches,
	afterResourceType, afterID string,
	batchLimit int,
) (string, []any) {
	if stamped {
		return buildCloudResourceOwningRepoSummaryStampedBatchQuery(filter, matches, afterResourceType, afterID, batchLimit)
	}
	return buildCloudResourceOwningRepoSummaryBatchQuery(filter, matches, afterResourceType, afterID, batchLimit)
}
