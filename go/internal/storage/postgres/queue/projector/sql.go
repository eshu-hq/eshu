// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"context"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/contract/failure"
	linksfreshnessstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness/links"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const enqueueProjectorWorkQuery = `
INSERT INTO fact_work_items (
    work_item_id,
    scope_id,
    generation_id,
    stage,
    domain,
    status,
    attempt_count,
    lease_owner,
    claim_until,
    visible_at,
    last_attempt_at,
    next_attempt_at,
    failure_class,
    failure_message,
    failure_details,
    payload,
    created_at,
    updated_at
) VALUES (
    $1, $2, $3, 'projector', $4, 'pending', 0, NULL, NULL, $5, NULL, NULL, NULL, NULL, NULL, '{}'::jsonb, $5, $5
)
ON CONFLICT (work_item_id) DO NOTHING
`

const supersedeProjectorActiveGenerationQuery = `
UPDATE scope_generations
SET status = 'superseded',
    superseded_at = $1
WHERE scope_id = $2
  AND generation_id <> $3
  AND status = 'active'
`

// ActivateProjectorGenerationQuery is Ack's last statement and the first one
// that row-locks the target generation. superseded is terminal (#7130), so the
// status predicate refuses to revive it. Because the predicate sits on the
// locked row, EvalPlanQual re-evaluates it against a supersede that committed
// after this statement's snapshot, including the claim path's stale-generation
// supersede, which locks the generation row but not the scope row. Ack treats
// zero affected rows as a superseded generation and rolls back. Acking a
// re-projection of an already-activated generation that a #7978 reconcile
// requested stamps payload.reconcile_projected_at; activated_at keeps the
// original activation, so chronology is unchanged.
const ActivateProjectorGenerationQuery = `
UPDATE scope_generations
SET status = 'active',
    activated_at = COALESCE(activated_at, $1),
    superseded_at = NULL,
    committed_lsn = pg_current_wal_lsn(),
    payload = CASE
        WHEN activated_at IS NOT NULL
         AND (payload ->> 'reconcile_requested_at') IS NOT NULL
        THEN payload || jsonb_build_object('reconcile_projected_at', $1::timestamptz)
        ELSE payload
    END
WHERE scope_id = $2
  AND generation_id = $3
  AND status <> 'superseded'
`

// supersedeProjectorActiveGenerationReturningQuery is
// supersedeProjectorActiveGenerationQuery plus the ids it superseded. Ack
// sends it instead only with ChangedSinceJournalEnabled (#7127 PR-3b), to
// name the prior of its 'ack' activation row: exactly one row is the prior,
// none (a first activation) or several give a NULL prior, as the sweeper
// writes. TestAckJournalStatementsDeriveFromShippedQueries pins the prefix.
const supersedeProjectorActiveGenerationReturningQuery = supersedeProjectorActiveGenerationQuery + `RETURNING generation_id
`

// ActivateAndJournalProjectorGenerationQuery is ActivateProjectorGenerationQuery
// folded into one statement with the 'ack' activation row of #7127 PR-3b; Ack
// sends it instead only with ChangedSinceJournalEnabled. $4 is the prior (empty is
// NULL).
//
//   - activated: the shipped activate statement, unchanged, with RETURNING.
//     Zero rows means a superseded target: no lock is tried, no row written,
//     and Ack takes its refusal path.
//   - gate: AckJournalGateSQL, the shared side of the journal pass's
//     try-only advisory key, evaluated once (MATERIALIZED) for the activated
//     row. It never waits, and the pass, which takes the key exclusively,
//     cannot run between this insert and the Ack's commit, so a pass can
//     never give an older generation of the scope a higher activation_seq
//     that commits first.
//   - journaled: the activation row, only when the gate was acquired.
//     activated_at is the generation's own activation time. The scope row
//     the Ack already holds orders Acks of one scope; ON CONFLICT keeps a
//     re-acked or already journaled generation's row unchanged.
//
// It returns one row: activated (0 or 1), journaled (0 or 1) and gated (the
// gate was acquired). A missed gate writes nothing and the sweeper journals
// the generation on a later pass. TestAckJournalStatementsDeriveFromShippedQueries
// pins the prefix and the gate.
const ActivateAndJournalProjectorGenerationQuery = `
WITH activated AS (` + ActivateProjectorGenerationQuery + `RETURNING scope_id, generation_id, activated_at
), gate AS MATERIALIZED (
    SELECT ` + linksfreshnessstore.AckJournalGateSQL + ` AS acquired
    FROM activated
), journaled AS (
    INSERT INTO changed_since_activations (scope_id, generation_id, prior_generation_id, source, activated_at)
    SELECT activated.scope_id, activated.generation_id, NULLIF($4, ''), '` + linksfreshnessstore.SourceAck + `', activated.activated_at
    FROM activated
    JOIN gate ON gate.acquired
    ON CONFLICT (scope_id, generation_id) DO NOTHING
    RETURNING 1
)
SELECT (SELECT count(*) FROM activated) AS activated,
       (SELECT count(*) FROM journaled) AS journaled,
       COALESCE((SELECT bool_and(gate.acquired) FROM gate), FALSE) AS gated
`

// UpdateProjectorScopeGenerationQuery stamps the scope's active generation pointer on projector Ack.
const UpdateProjectorScopeGenerationQuery = `
UPDATE ingestion_scopes
SET status = 'active',
    active_generation_id = $3,
    ingested_at = $1
WHERE scope_id = $2
`

const ackProjectorWorkItemQuery = `
UPDATE fact_work_items
SET status = 'succeeded',
    lease_owner = NULL,
    claim_until = NULL,
    visible_at = NULL,
    updated_at = $1,
    failure_class = NULL,
    failure_message = NULL,
    failure_details = NULL
WHERE stage = 'projector'
  AND scope_id = $2
  AND generation_id = $3
  AND lease_owner = $4
  AND attempt_count = $5
  AND work_item_id = $6
  AND status IN ('claimed', 'running')
`

const heartbeatProjectorWorkQuery = `
UPDATE fact_work_items
SET status = 'running',
    claim_until = $1,
    updated_at = $2
WHERE stage = 'projector'
  AND scope_id = $3
  AND generation_id = $4
  AND lease_owner = $5
  AND attempt_count = $6
  AND work_item_id = $7
  AND status IN ('claimed', 'running')
`

const retryProjectorWorkQuery = `
UPDATE fact_work_items
SET status = 'retrying',
    lease_owner = NULL,
    claim_until = NULL,
    visible_at = $5,
    next_attempt_at = $5,
    updated_at = $1,
    failure_class = $2,
    failure_message = $3,
    failure_details = $4
WHERE stage = 'projector'
  AND scope_id = $6
  AND generation_id = $7
  AND lease_owner = $8
  AND attempt_count = $9
  AND work_item_id = $10
  AND status IN ('claimed', 'running')
`

// FailProjectorWorkQuery dead-letters the owned projector work rows and marks
// their generation failed, clearing the scope pointer it held (the pre-#7978
// contract the #7584 and #7471 tests pin). spared_generation is the exception
// (rulings a9-130, a9-130.1): an active, activated generation whose
// dead-lettered row is canonical (projector_<scope>_<generation>; a refinalize_
// or other row is not spared) and reconcile_requested_at later than
// reconcile_projected_at, an unacknowledged #7978 re-open. It stays active with
// its pointer and gets reconcile_dead_lettered_at, so the sweep stores a full. A
// #7209 heal or a re-drive of an acknowledged re-open is not spared. owned_work
// is at most the one claimed row: the fence names work_item_id (#11185), so a
// Fail never dead-letters a sibling row another worker holds.
const FailProjectorWorkQuery = `
WITH locked_scope AS MATERIALIZED (
    SELECT scope_id
    FROM ingestion_scopes
    WHERE scope_id = $5
    FOR NO KEY UPDATE
),
owned_work AS MATERIALIZED (
    SELECT work.work_item_id, work.scope_id, work.generation_id
    FROM locked_scope AS scope
    JOIN fact_work_items AS work ON work.scope_id = scope.scope_id
    WHERE work.stage = 'projector'
      AND work.generation_id = $6
      AND work.lease_owner = $7
      AND work.attempt_count = $8
      AND work.work_item_id = $9
      AND work.status IN ('claimed', 'running')
    FOR UPDATE OF work
),
spared_generation AS (
    SELECT generation.generation_id
    FROM owned_work JOIN scope_generations AS generation
      ON generation.generation_id = owned_work.generation_id AND generation.scope_id = owned_work.scope_id
    WHERE generation.status = 'active' AND generation.activated_at IS NOT NULL
      AND NOT EXISTS (SELECT 1 FROM owned_work AS sibling WHERE sibling.work_item_id <> 'projector_' || sibling.scope_id || '_' || sibling.generation_id)
      AND (generation.payload ? 'reconcile_requested_at')
      AND (generation.payload ->> 'reconcile_requested_at')::timestamptz
          > COALESCE((generation.payload ->> 'reconcile_projected_at')::timestamptz, '-infinity'::timestamptz)
),
failed_generation AS (
    UPDATE scope_generations AS generation
    SET status = 'failed'
    FROM owned_work
    WHERE generation.generation_id = owned_work.generation_id
      AND generation.scope_id = owned_work.scope_id
      AND generation.status IN ('pending', 'active')
      AND NOT EXISTS (SELECT 1 FROM spared_generation)
    RETURNING generation.scope_id, generation.generation_id
),
dead_lettered_reprojection AS (
    UPDATE scope_generations AS generation
    SET payload = COALESCE(generation.payload, '{}'::jsonb)
        || jsonb_build_object('reconcile_dead_lettered_at', $1::timestamptz)
    FROM spared_generation WHERE generation.generation_id = spared_generation.generation_id
),
scope_update AS (
    UPDATE ingestion_scopes AS scope
    SET status = CASE
            WHEN active_generation_id = $6 OR active_generation_id IS NULL THEN 'failed'
            ELSE status
        END,
        active_generation_id = CASE
            WHEN active_generation_id = $6 THEN NULL
            ELSE active_generation_id
        END,
        ingested_at = CASE
            WHEN active_generation_id = $6 OR active_generation_id IS NULL THEN $1
            ELSE ingested_at
        END
    FROM failed_generation
    WHERE scope.scope_id = failed_generation.scope_id
)
UPDATE fact_work_items AS work
SET status = 'dead_letter',
    lease_owner = NULL,
    claim_until = NULL,
    visible_at = NULL,
    updated_at = $1,
    failure_class = $2,
    failure_message = $3,
    failure_details = $4
FROM owned_work
WHERE work.work_item_id = owned_work.work_item_id
`

// ProjectorAckGenerationSupersededClass is the failure_class Ack records when
// it refuses to activate a generation that is already superseded (#7130).
const ProjectorAckGenerationSupersededClass = "projector_ack_generation_superseded"

// ProjectorHeartbeatGenerationSupersededClass is the failure_class Heartbeat
// records when it stops running work whose own generation is already
// superseded (#7130), as opposed to work a newer pending generation replaces.
const ProjectorHeartbeatGenerationSupersededClass = "projector_heartbeat_generation_superseded"

// RecordSupersededGenerationFence counts work a superseded-generation fence
// stopped, labeled by its closed failure_class. Nil instruments are a no-op.
func RecordSupersededGenerationFence(
	ctx context.Context,
	instruments *telemetry.Instruments,
	failureClass string,
	count int,
) {
	if instruments == nil || instruments.SupersededGenerationFence == nil || count <= 0 {
		return
	}
	instruments.SupersededGenerationFence.Add(context.WithoutCancel(ctx), int64(count),
		metric.WithAttributes(telemetry.AttrFailureClass(failureClass)))
}

// ProjectorWorkSupersededError is failure.ErrWorkSuperseded carrying the
// failure_class the queue wrote on the work row. The projector service logs
// that class, so a log search for a row's class finds its refusal.
type ProjectorWorkSupersededError struct {
	failureClass string
}

// Error reports the superseded outcome and its failure class.
func (e ProjectorWorkSupersededError) Error() string {
	return fmt.Sprintf("%s (failure_class=%s)", failure.ErrWorkSuperseded, e.failureClass)
}

// Unwrap keeps errors.Is(err, failure.ErrWorkSuperseded) true for callers.
func (e ProjectorWorkSupersededError) Unwrap() error { return failure.ErrWorkSuperseded }

// FailureClass returns the bounded failure_class recorded on the work row.
func (e ProjectorWorkSupersededError) FailureClass() string { return e.failureClass }

// MarkProjectorAckSupersededQuery ends a claimed projector work item whose
// generation Ack refused to activate. It runs after the Ack transaction rolled
// back, as one statement that locks only the work row, so it cannot join a
// lock cycle. It re-checks ownership and the superseded status (terminal, so
// the read cannot go stale), which keeps a lost claim a claim rejection.
const MarkProjectorAckSupersededQuery = `
UPDATE fact_work_items AS work
SET status = 'superseded',
    lease_owner = NULL,
    claim_until = NULL,
    visible_at = NULL,
    next_attempt_at = NULL,
    updated_at = $1,
    failure_class = '` + ProjectorAckGenerationSupersededClass + `',
    failure_message = 'projector ack refused: generation already superseded',
    failure_details = jsonb_build_object(
        'scope_id', work.scope_id,
        'work_item_id', work.work_item_id,
        'generation_id', work.generation_id
    ) || ` + pgshared.PriorFailureWorkSQL + `
FROM scope_generations AS generation
WHERE work.stage = 'projector'
  AND work.scope_id = $2
  AND work.generation_id = $3
  AND work.lease_owner = $4
  AND work.attempt_count = $5
  AND work.work_item_id = $6
  AND work.status IN ('claimed', 'running')
  AND generation.scope_id = work.scope_id
  AND generation.generation_id = work.generation_id
  AND generation.status = 'superseded'
`

// SupersededProjectorGenerationFence matches a projector row whose scope
// generation is superseded (#7130). superseded is terminal, and acking such a
// row would try to re-activate the retired generation, so replay leaves these
// rows terminal. The fence is projector-only; reducer work keeps its own
// generation handling. The unqualified column resolves to the fact_work_items
// row of the innermost enclosing query in every template that uses it.
const SupersededProjectorGenerationFence = `(stage = 'projector' AND EXISTS (
          SELECT 1 FROM scope_generations AS fenced_generation
          WHERE fenced_generation.generation_id = fact_work_items.generation_id
            AND fenced_generation.status = 'superseded'))`

// goScopeActiveForFailQuery matches the exact active, owned, non-spared
// projector claim whose terminal Fail would null active_generation_id in
// FailProjectorWorkQuery (#11357). Spared #7978 reconcile re-opens and stale
// claims return false so the Go fence never retracts them.
const goScopeActiveForFailQuery = `
SELECT EXISTS (
    SELECT 1
    FROM ingestion_scopes AS scope
    JOIN scope_generations AS generation
      ON generation.scope_id = scope.scope_id
     AND generation.generation_id = scope.active_generation_id
    JOIN fact_work_items AS work
      ON work.scope_id = scope.scope_id
     AND work.generation_id = generation.generation_id
    WHERE scope.scope_id = $1
      AND scope.active_generation_id = $2
      AND generation.status = 'active'
      AND work.stage = 'projector'
      AND work.lease_owner = $3
      AND work.attempt_count = $4
      AND work.work_item_id = $5
      AND work.status IN ('claimed', 'running')
      AND NOT (
          generation.activated_at IS NOT NULL
          AND work.work_item_id = 'projector_' || work.scope_id || '_' || work.generation_id
          AND (generation.payload ? 'reconcile_requested_at')
          AND (generation.payload ->> 'reconcile_requested_at')::timestamptz
              > COALESCE((generation.payload ->> 'reconcile_projected_at')::timestamptz, '-infinity'::timestamptz)
      )
)`

const goScopeActiveForFailLockScopeQuery = `
WITH locked_scope AS MATERIALIZED (
    SELECT scope_id, active_generation_id
    FROM ingestion_scopes
    WHERE scope_id = $1
    FOR NO KEY UPDATE
)
SELECT EXISTS (
    SELECT 1
    FROM locked_scope AS scope
    JOIN scope_generations AS generation
      ON generation.scope_id = scope.scope_id
     AND generation.generation_id = scope.active_generation_id
    JOIN fact_work_items AS work
      ON work.scope_id = scope.scope_id
     AND work.generation_id = generation.generation_id
    WHERE scope.active_generation_id = $2
      AND generation.status = 'active'
      AND work.stage = 'projector'
      AND work.lease_owner = $3
      AND work.attempt_count = $4
      AND work.work_item_id = $5
      AND work.status IN ('claimed', 'running')
      AND NOT (
          generation.activated_at IS NOT NULL
          AND work.work_item_id = 'projector_' || work.scope_id || '_' || work.generation_id
          AND (generation.payload ? 'reconcile_requested_at')
          AND (generation.payload ->> 'reconcile_requested_at')::timestamptz
              > COALESCE((generation.payload ->> 'reconcile_projected_at')::timestamptz, '-infinity'::timestamptz)
      )
)`
