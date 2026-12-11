// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
)

const detectorArchivedPhaseName = "guardduty_detector_archived_summary"

// DetectorArchivedSummaryUpsertCypher updates detector-level archived finding
// counts on existing aws_guardduty_detector :CloudResource nodes without
// fabricating placeholder nodes. A monotonic (fencing_token, observed_at_unix,
// generation_id) guard prevents stale concurrent or retried writes from
// regressing newer detector archived metrics. Because these properties live on
// the :CloudResource node, zero-finding :CloudSecurityFinding retractions never
// erase detector-level archived metrics.
const DetectorArchivedSummaryUpsertCypher = `UNWIND $rows AS row
MATCH (r:CloudResource {uid: row.uid})
WHERE (r.guardduty_archived_fencing_token IS NULL
       AND r.guardduty_archived_observed_at_unix IS NULL
       AND r.guardduty_archived_generation_id IS NULL)
   OR row.fencing_token > coalesce(r.guardduty_archived_fencing_token, 0)
   OR (row.fencing_token = coalesce(r.guardduty_archived_fencing_token, 0)
       AND row.observed_at_unix > coalesce(r.guardduty_archived_observed_at_unix, 0))
   OR (row.fencing_token = coalesce(r.guardduty_archived_fencing_token, 0)
       AND row.observed_at_unix = coalesce(r.guardduty_archived_observed_at_unix, 0)
       AND row.generation_id >= coalesce(r.guardduty_archived_generation_id, ''))
SET r.archived_finding_count = row.archived_finding_count,
    r.archived_counts_by_type_json = row.archived_counts_by_type_json,
    r.guardduty_archived_generation_id = row.generation_id,
    r.guardduty_archived_fencing_token = row.fencing_token,
    r.guardduty_archived_observed_at_unix = row.observed_at_unix`

// WriteGuardDutyDetectorArchivedSummaries persists detector-level
// archived_finding_count and sorted archived_counts_by_type JSON onto existing
// aws_guardduty_detector :CloudResource nodes. Duplicate rows sharing a UID are
// deterministically collapsed to the newest (fencing_token, observed_at,
// generation_id) summary before dispatch. Production wiring wraps this writer
// in graphowner.CloudSecurityFindingLockedWriter to serialize :CloudResource
// property mutations under LockOnlyGate.
func (w *GraphWriter) WriteGuardDutyDetectorArchivedSummaries(
	ctx context.Context,
	rows []DetectorArchivedSummary,
) error {
	if len(rows) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("cloud security finding writer executor is required")
	}

	deduped := secfinding.DeduplicateDetectorArchivedSummaries(rows)
	if len(deduped) == 0 {
		return nil
	}

	params := make([]map[string]any, 0, len(deduped))
	for _, r := range deduped {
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
			return fmt.Errorf("marshal archived_counts_by_type for %q: %w", r.DetectorUID, err)
		}
		params = append(params, map[string]any{
			"uid":                          r.DetectorUID,
			"archived_finding_count":       r.ArchivedFindingCount,
			"archived_counts_by_type_json": string(b),
			"generation_id":                strings.TrimSpace(r.GenerationID),
			"fencing_token":                r.FencingToken,
			"observed_at_unix":             secfinding.DetectorArchivedSummaryObservedAtUnix(r.ObservedAt),
		})
	}
	stmts := buildPhaseBatchStatements(
		DetectorArchivedSummaryUpsertCypher,
		params,
		w.batchSize,
		detectorArchivedPhaseName,
		"CloudResource",
		"node=CloudResource(guardduty_detector_archived)",
	)
	return w.dispatchWrite(ctx, stmts)
}
