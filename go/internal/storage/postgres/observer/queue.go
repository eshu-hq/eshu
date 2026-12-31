// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observer

import (
	"context"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	_ "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/evidence"

	"github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// reducerGraphWriteTimeoutDepthQuery counts reducer work items that are retrying
// specifically because a bounded graph write timed out. It scopes the count to
// failure_class = graph_write_timeout so the producer write-backpressure gate
// (#3560) reacts only to genuine graph-write pressure. Readiness-not-ready
// retrying rows (secrets_iam_endpoint_not_ready and other *_n classes) and
// generic reducer_retryable rows are deliberately excluded so a readiness
// backlog never false-throttles unrelated reducer admission. The per-row
// active-generation filter (selective, so no per-scope build per poll; #6794)
// keeps superseded stale-generation rows from inflating the signal.
const reducerGraphWriteTimeoutDepthQuery = `
WITH ` + activeFactWorkItemsPerRowCTE + `
SELECT COUNT(*) AS count
FROM active_fact_work_items
WHERE stage = 'reducer'
  AND status = 'retrying'
  AND failure_class = '` + cypher.GraphWriteTimeoutFailureClass + `'
`

const queueDepthQuery = `
WITH ` + outstandingActiveFactWorkItemsCTE + `
SELECT stage,
       status,
       COUNT(*) AS count
FROM active_fact_work_items
WHERE status IN ('pending', 'claimed', 'running', 'retrying')
GROUP BY stage, status
ORDER BY stage, status
`

const queueOldestAgeQuery = `
WITH ` + outstandingActiveFactWorkItemsCTE + `
SELECT stage,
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
GROUP BY stage
`

const sourceQueueDepthQuery = `
WITH ` + outstandingActiveFactWorkItemsCTE + `
SELECT work.stage,
       CASE
         WHEN work.stage = 'projector' THEN COALESCE(NULLIF(BTRIM(scope.source_system), ''), 'unknown')
         ELSE COALESCE(NULLIF(BTRIM(work.payload->>'source_system'), ''), NULLIF(BTRIM(scope.source_system), ''), 'unknown')
       END AS source_system,
       work.status,
       COUNT(*) AS count
FROM active_fact_work_items AS work
JOIN active_fact_work_items_scope_state AS scope
  ON scope.scope_id = work.scope_id
WHERE work.status IN ('pending', 'claimed', 'running', 'retrying')
GROUP BY 1, 2, work.status
ORDER BY work.stage, source_system, work.status
`

const sourceQueueOldestAgeQuery = `
WITH ` + outstandingActiveFactWorkItemsCTE + `
SELECT work.stage,
       CASE
         WHEN work.stage = 'projector' THEN COALESCE(NULLIF(BTRIM(scope.source_system), ''), 'unknown')
         ELSE COALESCE(NULLIF(BTRIM(work.payload->>'source_system'), ''), NULLIF(BTRIM(scope.source_system), ''), 'unknown')
       END AS source_system,
       COALESCE(
         EXTRACT(
           EPOCH FROM (
             $1 - MIN(COALESCE(work.reopened_at, work.created_at))
               FILTER (WHERE work.status IN ('pending', 'claimed', 'running', 'retrying'))
           )
         ),
         0
       ) AS oldest_age_seconds
FROM active_fact_work_items AS work
JOIN active_fact_work_items_scope_state AS scope
  ON scope.scope_id = work.scope_id
WHERE work.status IN ('pending', 'claimed', 'running', 'retrying')
GROUP BY 1, 2
ORDER BY work.stage, source_system
`

// SemanticQueueDepthQuery is the semantic-extraction queue depth SQL.
const SemanticQueueDepthQuery = semanticQueueDepthQuery

const semanticQueueDepthQuery = `
SELECT 'semantic_extraction' AS queue,
       status,
       COUNT(*)::BIGINT AS count
FROM semantic_extraction_jobs
WHERE status IN ('pending', 'claimed', 'retrying')
  AND provider_job = true
GROUP BY status
UNION ALL
SELECT 'cross_scope_completion.' || producer_domain AS queue,
       status,
       COUNT(*)::BIGINT AS count
FROM cross_scope_completion_events
WHERE status IN ('pending', 'claimed', 'running', 'retrying')
GROUP BY producer_domain, status
ORDER BY queue, status
`

// SemanticQueueOldestAgeQuery is the semantic-extraction queue oldest-age SQL.
const SemanticQueueOldestAgeQuery = semanticQueueOldestAgeQuery

const semanticQueueOldestAgeQuery = `
SELECT 'semantic_extraction' AS queue,
       GREATEST(
         COALESCE(
           EXTRACT(
             EPOCH FROM (
               $1 - MIN(created_at)
                 FILTER (WHERE status IN ('pending', 'claimed', 'retrying')
                         AND provider_job = true)
             )
           ),
           0
         ),
         0
       ) AS oldest_age_seconds
FROM semantic_extraction_jobs
WHERE status IN ('pending', 'claimed', 'retrying')
  AND provider_job = true
HAVING COUNT(*) > 0
UNION ALL
SELECT 'cross_scope_completion.' || producer_domain AS queue,
       GREATEST(
         COALESCE(EXTRACT(EPOCH FROM ($1 - MIN(created_at))), 0),
         0
       ) AS oldest_age_seconds
FROM cross_scope_completion_events
WHERE status IN ('pending', 'claimed', 'running', 'retrying')
GROUP BY producer_domain
HAVING COUNT(*) > 0
`

// projectorScopesWithMultipleLiveLeasesQuery counts projector scopes that hold
// more than one unexpired claimed or running lease at $1 (#7115). The claim's
// scope fence keeps this at zero. It reads live leases only, so an expired
// lease awaiting reclaim beside a live one does not count.
const projectorScopesWithMultipleLiveLeasesQuery = `
SELECT COUNT(*) AS count
FROM (
    SELECT scope_id
    FROM fact_work_items
    WHERE stage = 'projector'
      AND status IN ('claimed', 'running')
      AND claim_until > $1
    GROUP BY scope_id
    HAVING COUNT(*) > 1
) AS overlapping
`

// projectorScopesMissingClaimFenceQuery counts scopes with claimable projector
// work and no projector_scope_claim_fences row (#7115). The claim inner-joins
// the fence row, so such a scope can never be claimed. Measured at 200k
// projector rows (800k fact_work_items): Hash Anti Join over a bitmap scan of
// the stage/status indexes, 8.6 ms and 1,393 shared buffers.
const projectorScopesMissingClaimFenceQuery = `
SELECT COUNT(DISTINCT work.scope_id) AS count
FROM fact_work_items AS work
WHERE work.stage = 'projector'
  AND work.status IN ('pending', 'retrying', 'claimed', 'running')
  AND NOT EXISTS (
      SELECT 1
      FROM projector_scope_claim_fences AS fence
      WHERE fence.scope_id = work.scope_id
  )
`

// projectorMarkedWriteOldestAgeQuery reports the age of the oldest set
// projection_write_started_at marker on a non-terminal generation with open
// projector work (#7471). The marker is monotonic and never cleared, so the
// predicate must exclude terminal (superseded, completed, failed) generations
// or their stale markers would alarm forever; the EXISTS join on the
// fact_work_items_scope_generation_idx prefix keeps a marked generation with
// no open projector work (a completed write awaiting Ack) out of the signal.
// Measured at 200k fact_work_items (2k generations, 3 live marked): nested
// loop over a parallel scan of the live-status rows, 21.3 ms and 4,188 shared
// buffers per 60s observable-gauge collection.
const projectorMarkedWriteOldestAgeQuery = `
SELECT GREATEST(
  COALESCE(EXTRACT(EPOCH FROM ($1 - MIN(generation.projection_write_started_at))), 0),
  0
) AS oldest_age_seconds
FROM scope_generations AS generation
WHERE generation.projection_write_started_at IS NOT NULL
  AND generation.status NOT IN ('superseded', 'completed', 'failed')
  AND EXISTS (
    SELECT 1
    FROM fact_work_items AS work
    WHERE work.scope_id = generation.scope_id
      AND work.generation_id = generation.generation_id
      AND work.stage = 'projector'
      AND work.status IN ('pending', 'claimed', 'running', 'retrying')
  )
`

// QueueObserverStore implements telemetry.QueueObserver by querying the
// fact_work_items table for live queue depth and oldest-item age per stage.
type QueueObserverStore struct {
	queryer db.Queryer
	Now     func() time.Time
}

// NewQueueObserverStore returns a QueueObserver backed by Postgres.
func NewQueueObserverStore(queryer db.Queryer) *QueueObserverStore {
	return &QueueObserverStore{queryer: queryer}
}

func (s *QueueObserverStore) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// QueueDepths returns queue depth per stage and status. The returned map
// uses stage name as the outer key and status as the inner key. Status
// values "claimed" and "running" are merged into "in_flight" to match
// the operator mental model.
func (s *QueueObserverStore) QueueDepths(ctx context.Context) (map[string]map[string]int64, error) {
	if s.queryer == nil {
		return nil, fmt.Errorf("queue observer queryer is required")
	}

	result := make(map[string]map[string]int64)
	if err := s.addQueueDepthRows(ctx, result, queueDepthQuery); err != nil {
		return nil, err
	}
	if err := s.addQueueDepthRows(ctx, result, semanticQueueDepthQuery); err != nil {
		return nil, err
	}

	return result, nil
}

func (s *QueueObserverStore) addQueueDepthRows(
	ctx context.Context,
	result map[string]map[string]int64,
	query string,
) error {
	rows, err := s.queryer.QueryContext(ctx, query)
	if err != nil {
		return fmt.Errorf("queue depths: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var stage, status string
		var count int64
		if err := rows.Scan(&stage, &status, &count); err != nil {
			return fmt.Errorf("queue depths scan: %w", err)
		}
		if result[stage] == nil {
			result[stage] = make(map[string]int64)
		}
		// Merge claimed+running into in_flight for the operator gauge.
		switch status {
		case "claimed", "running":
			result[stage]["in_flight"] += count
		default:
			result[stage][status] += count
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("queue depths: %w", err)
	}

	return nil
}

// SourceQueueDepths returns queue depth per stage, source system, and status.
// Status values "claimed" and "running" are merged into "in_flight" to match
// QueueDepths while keeping source_system bounded to collector/source families.
func (s *QueueObserverStore) SourceQueueDepths(ctx context.Context) (map[string]map[string]map[string]int64, error) {
	if s.queryer == nil {
		return nil, fmt.Errorf("queue observer queryer is required")
	}

	rows, err := s.queryer.QueryContext(ctx, sourceQueueDepthQuery)
	if err != nil {
		return nil, fmt.Errorf("source queue depths: %w", err)
	}
	defer func() { _ = rows.Close() }()

	result := make(map[string]map[string]map[string]int64)
	for rows.Next() {
		var queue, sourceSystem, status string
		var count int64
		if err := rows.Scan(&queue, &sourceSystem, &status, &count); err != nil {
			return nil, fmt.Errorf("source queue depths scan: %w", err)
		}
		if result[queue] == nil {
			result[queue] = make(map[string]map[string]int64)
		}
		if result[queue][sourceSystem] == nil {
			result[queue][sourceSystem] = make(map[string]int64)
		}
		switch status {
		case "claimed", "running":
			result[queue][sourceSystem]["in_flight"] += count
		default:
			result[queue][sourceSystem][status] += count
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("source queue depths: %w", err)
	}

	return result, nil
}

// ProjectorScopesWithMultipleLiveLeases returns how many scopes hold more than
// one unexpired claimed or running projector lease. It implements
// telemetry.ProjectorClaimInvariantObserver; any nonzero value means two
// workers are projecting one scope at once (#7115).
func (s *QueueObserverStore) ProjectorScopesWithMultipleLiveLeases(ctx context.Context) (int64, error) {
	return s.countProjectorClaimInvariant(ctx, projectorScopesWithMultipleLiveLeasesQuery, "projector scopes with multiple live leases", s.now())
}

// countProjectorClaimInvariant runs one single-count invariant query.
func (s *QueueObserverStore) countProjectorClaimInvariant(ctx context.Context, query, what string, args ...any) (int64, error) {
	if s.queryer == nil {
		return 0, fmt.Errorf("queue observer queryer is required")
	}
	rows, err := s.queryer.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = rows.Close() }()
	var count int64
	if rows.Next() {
		if err := rows.Scan(&count); err != nil {
			return 0, fmt.Errorf("%s scan: %w", what, err)
		}
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("%s: %w", what, err)
	}
	return count, nil
}

// ProjectorScopesMissingClaimFence returns how many scopes have claimable
// projector work but no claim fence row. It implements
// telemetry.ProjectorClaimInvariantObserver; any nonzero value is a silent
// projection stall for those scopes (#7115).
func (s *QueueObserverStore) ProjectorScopesMissingClaimFence(ctx context.Context) (int64, error) {
	return s.countProjectorClaimInvariant(ctx, projectorScopesMissingClaimFenceQuery, "projector scopes missing claim fence")
}

// ReducerGraphWriteTimeoutDepth returns the number of reducer work items that
// are retrying because a bounded graph write timed out (failure_class =
// graph_write_timeout). The producer write-backpressure gate consumes this
// count so it defers admission only under genuine graph-write pressure, never on
// readiness-not-ready backlogs that also persist as retrying rows (#3560).
func (s *QueueObserverStore) ReducerGraphWriteTimeoutDepth(ctx context.Context) (int64, error) {
	if s.queryer == nil {
		return 0, fmt.Errorf("queue observer queryer is required")
	}

	rows, err := s.queryer.QueryContext(ctx, reducerGraphWriteTimeoutDepthQuery)
	if err != nil {
		return 0, fmt.Errorf("reducer graph-write-timeout depth: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var depth int64
	if rows.Next() {
		if err := rows.Scan(&depth); err != nil {
			return 0, fmt.Errorf("reducer graph-write-timeout depth scan: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("reducer graph-write-timeout depth: %w", err)
	}

	return depth, nil
}

// ProjectorMarkedWriteOldestAge returns the age in seconds of the oldest set
// projection_write_started_at marker on a non-terminal generation with open
// projector work (#7471). A hung graph write with a live heartbeat keeps its
// marker and its claimed row, so the age grows without bound; zero means no
// marked write is outstanding.
func (s *QueueObserverStore) ProjectorMarkedWriteOldestAge(ctx context.Context) (float64, error) {
	if s.queryer == nil {
		return 0, fmt.Errorf("queue observer queryer is required")
	}

	rows, err := s.queryer.QueryContext(ctx, projectorMarkedWriteOldestAgeQuery, s.now())
	if err != nil {
		return 0, fmt.Errorf("projector marked write oldest age: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var age float64
	if rows.Next() {
		if err := rows.Scan(&age); err != nil {
			return 0, fmt.Errorf("projector marked write oldest age scan: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("projector marked write oldest age: %w", err)
	}

	return age, nil
}

// SourceQueueOldestAge returns oldest outstanding item age by stage and source.
func (s *QueueObserverStore) SourceQueueOldestAge(ctx context.Context) (map[string]map[string]float64, error) {
	if s.queryer == nil {
		return nil, fmt.Errorf("queue observer queryer is required")
	}

	rows, err := s.queryer.QueryContext(ctx, sourceQueueOldestAgeQuery, s.now())
	if err != nil {
		return nil, fmt.Errorf("source queue oldest age: %w", err)
	}
	defer func() { _ = rows.Close() }()

	result := make(map[string]map[string]float64)
	for rows.Next() {
		var queue, sourceSystem string
		var ageSeconds float64
		if err := rows.Scan(&queue, &sourceSystem, &ageSeconds); err != nil {
			return nil, fmt.Errorf("source queue oldest age scan: %w", err)
		}
		if result[queue] == nil {
			result[queue] = make(map[string]float64)
		}
		result[queue][sourceSystem] = ageSeconds
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("source queue oldest age: %w", err)
	}

	return result, nil
}

// QueueOldestAge returns the age in seconds of the oldest outstanding item
// per stage (queue).
func (s *QueueObserverStore) QueueOldestAge(ctx context.Context) (map[string]float64, error) {
	if s.queryer == nil {
		return nil, fmt.Errorf("queue observer queryer is required")
	}

	now := s.now()
	result := make(map[string]float64)
	if err := s.addQueueOldestAgeRows(ctx, result, queueOldestAgeQuery, now); err != nil {
		return nil, err
	}
	if err := s.addQueueOldestAgeRows(ctx, result, semanticQueueOldestAgeQuery, now); err != nil {
		return nil, err
	}

	return result, nil
}

func (s *QueueObserverStore) addQueueOldestAgeRows(
	ctx context.Context,
	result map[string]float64,
	query string,
	now time.Time,
) error {
	rows, err := s.queryer.QueryContext(ctx, query, now)
	if err != nil {
		return fmt.Errorf("queue oldest age: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var stage string
		var ageSeconds float64
		if err := rows.Scan(&stage, &ageSeconds); err != nil {
			return fmt.Errorf("queue oldest age scan: %w", err)
		}
		result[stage] = ageSeconds
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("queue oldest age: %w", err)
	}

	return nil
}

// The production store provides the active-generation dead-letter readings.
var _ telemetry.SupplyChainImpactDeadLetterObserver = (*QueueObserverStore)(nil)

// SupplyChainImpactActiveDeadLetters returns the active-generation
// supply_chain_impact dead letters by failure class through supply/evidence.
func (s *QueueObserverStore) SupplyChainImpactActiveDeadLetters(ctx context.Context) ([]telemetry.SupplyChainImpactDeadLetterCount, error) {
	return evidence.SupplyChainImpactActiveDeadLetters(ctx, s.queryer)
}

// QueueDepthQuery is the shipped queue-depth SQL.
const QueueDepthQuery = queueDepthQuery

// QueueOldestAgeQuery is the shipped queue oldest-age SQL.
const QueueOldestAgeQuery = queueOldestAgeQuery

// SourceQueueDepthQuery is the shipped source-scoped queue-depth SQL.
const SourceQueueDepthQuery = sourceQueueDepthQuery

// SourceQueueOldestAgeQuery is the shipped source-scoped oldest-age SQL.
const SourceQueueOldestAgeQuery = sourceQueueOldestAgeQuery

// ReducerGraphWriteTimeoutDepthQuery is the shipped graph-write-timeout retrying depth SQL.
const ReducerGraphWriteTimeoutDepthQuery = reducerGraphWriteTimeoutDepthQuery
