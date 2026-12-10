// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

const detectorArchivedPhaseName = "guardduty_detector_archived_summary"

// DetectorArchivedSummaryUpsertCypher updates detector-level archived finding
// counts on existing aws_guardduty_detector :CloudResource nodes without
// fabricating placeholder nodes. Because these properties live on the
// :CloudResource node, zero-finding :CloudSecurityFinding retractions never
// erase detector-level archived metrics.
const DetectorArchivedSummaryUpsertCypher = `UNWIND $rows AS row
MATCH (r:CloudResource {uid: row.uid})
SET r.archived_finding_count = row.archived_finding_count,
    r.archived_counts_by_type_json = row.archived_counts_by_type_json,
    r.guardduty_archived_generation_id = row.generation_id`

// WriteGuardDutyDetectorArchivedSummaries persists detector-level
// archived_finding_count and sorted archived_counts_by_type JSON onto existing
// aws_guardduty_detector :CloudResource nodes, serialized through
// cloudResourceLocker (graphowner.LockOnlyGate) when wired.
func (w *GraphWriter) WriteGuardDutyDetectorArchivedSummaries(
	ctx context.Context,
	rows []DetectorArchivedSummary,
) error {
	if len(rows) == 0 {
		return nil
	}
	if w.executor == nil && w.cloudResourceLocker == nil {
		return fmt.Errorf("cloud security finding writer executor is required")
	}

	params := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		uid := strings.TrimSpace(r.DetectorUID)
		if uid == "" {
			continue
		}
		sortedCounts := make([]DetectorArchivedCount, 0, len(r.ArchivedCountsByType))
		for _, item := range r.ArchivedCountsByType {
			ft := strings.TrimSpace(item.FindingType)
			if ft == "" {
				continue
			}
			sortedCounts = append(sortedCounts, DetectorArchivedCount{
				FindingType: ft,
				Count:       item.Count,
			})
		}
		sort.Slice(sortedCounts, func(i, j int) bool {
			return sortedCounts[i].FindingType < sortedCounts[j].FindingType
		})
		b, err := json.Marshal(sortedCounts)
		if err != nil {
			return fmt.Errorf("marshal archived_counts_by_type for %q: %w", uid, err)
		}
		params = append(params, map[string]any{
			"uid":                          uid,
			"archived_finding_count":       r.ArchivedFindingCount,
			"archived_counts_by_type_json": string(b),
			"generation_id":                strings.TrimSpace(r.GenerationID),
		})
	}
	if len(params) == 0 {
		return nil
	}
	writeChunk := func(ctx context.Context, chunk []map[string]any) error {
		if w.executor == nil {
			return fmt.Errorf("cloud security finding writer executor is required")
		}
		stmts := buildPhaseBatchStatements(
			DetectorArchivedSummaryUpsertCypher,
			chunk,
			w.batchSize,
			detectorArchivedPhaseName,
			"CloudResource",
			"node=CloudResource(guardduty_detector_archived)",
		)
		return w.dispatchWrite(ctx, stmts)
	}
	if w.cloudResourceLocker != nil {
		return w.cloudResourceLocker.WriteLockedRows(ctx, detectorArchivedPhaseName, params, writeChunk)
	}
	return writeChunk(ctx, params)
}
