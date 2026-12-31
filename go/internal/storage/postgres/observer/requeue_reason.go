// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observer

import (
	"context"
	"fmt"
)

// outstandingActiveFactWorkItemsCTE prefilters fact_work_items to the four
// active/outstanding queue statuses via fact_work_items_status_idx before
// probing ingestion_scopes and scope_generations (#11233). Probing only the
// distinct scope_ids and (scope_id, generation_id) pairs present in active
// work items via LATERAL LIMIT 1 avoids materializing scope state across every
// idle ingestion_scope on every queue-depth or oldest-age read while
// preserving exact activeFactWorkItemsCTE row semantics.
const outstandingActiveFactWorkItemsCTE = `
outstanding_fact_work_items AS MATERIALIZED (
  SELECT work.work_item_id,
         work.scope_id,
         work.generation_id,
         work.stage,
         work.status,
         work.reopened_at,
         work.created_at,
         work.last_requeue_reason,
         work.payload
  FROM fact_work_items AS work
  WHERE work.status IN ('pending', 'claimed', 'running', 'retrying')
),
active_fact_work_items_scope_state AS MATERIALIZED (
  SELECT scope.scope_id,
         scope.source_system,
         scope.active_generation_id,
         active_generation.generation_id AS present_active_generation_id,
         active_generation.ingested_at AS active_ingested_at
  FROM (
    SELECT DISTINCT work.scope_id
    FROM outstanding_fact_work_items AS work
  ) AS active_scope
  CROSS JOIN LATERAL (
    SELECT scope.scope_id,
           scope.source_system,
           scope.active_generation_id
    FROM ingestion_scopes AS scope
    WHERE scope.scope_id = active_scope.scope_id
    LIMIT 1
  ) AS scope
  LEFT JOIN LATERAL (
    SELECT generation.generation_id, generation.ingested_at
    FROM scope_generations AS generation
    WHERE generation.generation_id = scope.active_generation_id
      AND generation.scope_id = scope.scope_id
    LIMIT 1
  ) AS active_generation ON TRUE
),
outstanding_fact_work_item_generations AS MATERIALIZED (
  SELECT pair.scope_id,
         pair.generation_id,
         stale_generation.ingested_at,
         stale_generation.status
  FROM (
    SELECT DISTINCT work.scope_id, work.generation_id
    FROM outstanding_fact_work_items AS work
  ) AS pair
  CROSS JOIN LATERAL (
    SELECT generation.generation_id,
           generation.ingested_at,
           generation.status
    FROM scope_generations AS generation
    WHERE generation.generation_id = pair.generation_id
      AND generation.scope_id = pair.scope_id
    LIMIT 1
  ) AS stale_generation
),
active_fact_work_items AS (
  SELECT work.*
  FROM outstanding_fact_work_items AS work
  JOIN active_fact_work_items_scope_state AS scope_state
    ON scope_state.scope_id = work.scope_id
  JOIN outstanding_fact_work_item_generations AS stale_generation
    ON stale_generation.scope_id = work.scope_id
   AND stale_generation.generation_id = work.generation_id
  WHERE NOT (
    work.stage IN ('reducer', 'projector')
    AND work.status IN ('pending', 'retrying', 'failed', 'dead_letter')
    AND (
      (
        scope_state.present_active_generation_id IS NOT NULL
        AND work.generation_id <> scope_state.active_generation_id
        AND (
          stale_generation.ingested_at < scope_state.active_ingested_at
          OR (
            stale_generation.ingested_at = scope_state.active_ingested_at
            AND stale_generation.generation_id < scope_state.present_active_generation_id
          )
        )
      )
      OR (
        scope_state.active_generation_id IS NULL
        AND stale_generation.status = 'superseded'
      )
    )
  )
)
`

// requeueReasonDepthQuery breaks the live queue down by stage, status, and
// requeue reason over the active-prefiltered CTE that powers queue depth
// (#11615, #11233). NULL reasons (rows never requeued, or predating the column)
// read as legacy_unclassified: that series is the rollout-ramp proof and
// must trend to ~0 for reducer rows as the fleet rolls.
const requeueReasonDepthQuery = `
WITH ` + outstandingActiveFactWorkItemsCTE + `
SELECT stage,
       status,
       COALESCE(last_requeue_reason, 'legacy_unclassified') AS reason,
       COUNT(*) AS count
FROM active_fact_work_items
WHERE status IN ('pending', 'claimed', 'running', 'retrying')
GROUP BY stage, status, COALESCE(last_requeue_reason, 'legacy_unclassified')
ORDER BY stage, status, reason
`

// requeueReasonOldestAgeQuery reports the oldest outstanding-item age in
// seconds by requeue reason, over the same active-rows CTE (#11615). NULL
// reasons read as legacy_unclassified.
const requeueReasonOldestAgeQuery = `
WITH ` + outstandingActiveFactWorkItemsCTE + `
SELECT COALESCE(last_requeue_reason, 'legacy_unclassified') AS reason,
       COALESCE(
         EXTRACT(
           EPOCH FROM (
             $1 - MIN(COALESCE(reopened_at, created_at))
               FILTER (WHERE status IN ('pending', 'claimed', 'running', 'retrying'))
           )
         ),
         0
       ) AS oldest_age_seconds
FROM active_fact_work_items
WHERE status IN ('pending', 'claimed', 'running', 'retrying')
GROUP BY COALESCE(last_requeue_reason, 'legacy_unclassified')
`

// RequeueReasonDepths returns live queue depth by stage, status, and
// requeue reason. It implements telemetry.RequeueReasonObserver: rows whose
// reason is NULL (never requeued, or predating the #11615 column) read as
// legacy_unclassified. Status values "claimed" and "running" are merged
// into "in_flight" to match QueueDepths while keeping the reason breakdown.
func (s *QueueObserverStore) RequeueReasonDepths(ctx context.Context) (map[string]map[string]map[string]int64, error) {
	if s.queryer == nil {
		return nil, fmt.Errorf("queue observer queryer is required")
	}

	rows, err := s.queryer.QueryContext(ctx, requeueReasonDepthQuery)
	if err != nil {
		return nil, fmt.Errorf("requeue reason depths: %w", err)
	}
	defer func() { _ = rows.Close() }()

	result := make(map[string]map[string]map[string]int64)
	for rows.Next() {
		var stage, status, reason string
		var count int64
		if err := rows.Scan(&stage, &status, &reason, &count); err != nil {
			return nil, fmt.Errorf("requeue reason depths scan: %w", err)
		}
		if result[stage] == nil {
			result[stage] = make(map[string]map[string]int64)
		}
		switch status {
		case "claimed", "running":
			status = "in_flight"
		}
		if result[stage][status] == nil {
			result[stage][status] = make(map[string]int64)
		}
		result[stage][status][reason] += count
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("requeue reason depths: %w", err)
	}

	return result, nil
}

// RequeueReasonOldestAge returns the oldest outstanding-item age in seconds
// by requeue reason. It implements telemetry.RequeueReasonObserver.
func (s *QueueObserverStore) RequeueReasonOldestAge(ctx context.Context) (map[string]float64, error) {
	if s.queryer == nil {
		return nil, fmt.Errorf("queue observer queryer is required")
	}

	rows, err := s.queryer.QueryContext(ctx, requeueReasonOldestAgeQuery, s.now())
	if err != nil {
		return nil, fmt.Errorf("requeue reason oldest age: %w", err)
	}
	defer func() { _ = rows.Close() }()

	result := make(map[string]float64)
	for rows.Next() {
		var reason string
		var ageSeconds float64
		if err := rows.Scan(&reason, &ageSeconds); err != nil {
			return nil, fmt.Errorf("requeue reason oldest age scan: %w", err)
		}
		result[reason] = ageSeconds
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("requeue reason oldest age: %w", err)
	}

	return result, nil
}

// OutstandingActiveFactWorkItemsCTE is the shipped outstanding-work prefilter.
const OutstandingActiveFactWorkItemsCTE = outstandingActiveFactWorkItemsCTE

// RequeueReasonDepthQuery is the shipped requeue-reason depth SQL.
const RequeueReasonDepthQuery = requeueReasonDepthQuery

// RequeueReasonOldestAgeQuery is the shipped requeue-reason oldest-age SQL.
const RequeueReasonOldestAgeQuery = requeueReasonOldestAgeQuery
