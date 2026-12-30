// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"

	cicdcontract "github.com/eshu-hq/eshu/go/internal/contract/cicd"
	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	projectorcontract "github.com/eshu-hq/eshu/go/internal/contract/projector"
	reducerroot "github.com/eshu-hq/eshu/go/internal/contract/reducer"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/wake"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// AckReducerWorkQuery marks one claimed reducer work item as succeeded and
// reports the main-table match count.
const AckReducerWorkQuery = `
WITH done AS (
    UPDATE fact_work_items
    SET status = 'succeeded', lease_owner = NULL, claim_until = NULL,
        provenance_edge_identity_upgrade_required = FALSE,
        payload = CASE WHEN cross_scope_replay_required OR COALESCE(payload->>'` + contractsupply.PayloadKeyStage2B1Backfill + `', '') <> 'true' THEN payload ELSE payload - '` + contractsupply.PayloadKeyStage2B1Backfill + `' END,
        visible_at = NULL, updated_at = $1,
        failure_class = NULL, failure_message = NULL, failure_details = NULL
    WHERE work_item_id = $2
      AND stage = 'reducer'
      AND lease_owner = $3
      AND status IN ('claimed', 'running')
      AND claim_until > clock_timestamp()
      AND last_attempt_at = $4
    RETURNING work_item_id
)
SELECT (SELECT count(*) FROM done) AS matched
`

// AckContainerImageIdentityReducerWorkQuery is the container-image identity domain's leased Ack statement.
const AckContainerImageIdentityReducerWorkQuery = `
WITH acknowledged AS MATERIALIZED (
    UPDATE fact_work_items AS work
    SET status = 'succeeded',
        provenance_edge_identity_upgrade_required = FALSE,
        cross_scope_completion_ack_epoch = cross_scope_completion_ack_epoch + 1,
        container_image_identity_v2_authorized_status = CASE
            WHEN container_image_identity_v2_required THEN 'succeeded' ELSE '' END,
        container_image_identity_v3_authorized_status = CASE
            WHEN container_image_identity_v3_required THEN 'succeeded' ELSE '' END,
        lease_owner = NULL, claim_until = NULL, visible_at = NULL,
        updated_at = $1, failure_class = NULL,
        failure_message = NULL, failure_details = NULL
    WHERE work.work_item_id = $2
      AND stage = 'reducer'
      AND domain = 'container_image_identity'
      AND lease_owner = $3
      AND status IN ('claimed', 'running')
      AND container_image_identity_claim_epoch = $4
      AND claim_until > clock_timestamp()
      AND last_attempt_at = $5
    RETURNING work.work_item_id, work.status
), emission_clock AS MATERIALIZED (
    SELECT clock_timestamp() AS emitted_at
), emitted AS (
    INSERT INTO cross_scope_completion_events (
        producer_domain, producer_item_count, status,
        visible_at, created_at, updated_at,
        changed_digests, changed_image_refs, changed_repository_ids, changed_keys_unbounded
    )
    SELECT 'container_image_identity', count(*)::BIGINT, 'pending',
           emission_clock.emitted_at + INTERVAL '250 milliseconds',
           emission_clock.emitted_at, emission_clock.emitted_at,
           CASE WHEN $10::boolean THEN '{}'::text[] ELSE $7::text[] END,
           CASE WHEN $10::boolean THEN '{}'::text[] ELSE $8::text[] END,
           CASE WHEN $10::boolean THEN '{}'::text[] ELSE $9::text[] END,
           $10::boolean
    FROM acknowledged CROSS JOIN emission_clock
    WHERE acknowledged.status = 'succeeded'
      -- #8284/#11920: the caller binds the paired run's semantic support-changed verdict;
      -- an unchanged replay still ACKs, it just selects no event rows.
      AND $6
    GROUP BY emission_clock.emitted_at
    ON CONFLICT (producer_domain) WHERE status IN ('pending', 'retrying') DO UPDATE SET
        producer_item_count = cross_scope_completion_events.producer_item_count + EXCLUDED.producer_item_count,
        visible_at = CASE
            WHEN cross_scope_completion_events.status = 'retrying'
                THEN cross_scope_completion_events.visible_at
            ELSE LEAST(cross_scope_completion_events.created_at + INTERVAL '2 seconds', EXCLUDED.visible_at)
        END,
        ` + reducercontract.CrossScopeCompletionMergeKeysSQL + `,
        updated_at = EXCLUDED.updated_at
    RETURNING 1
)
SELECT 1 FROM acknowledged
`

// AckContainerImageIdentityReducerWorkBatchQuery ACKs one batch of identity
// work items with fail-open unbounded changed keys (compatibility wrapper for
// callers that do not pair per-item changed keys).
func AckContainerImageIdentityReducerWorkBatchQuery(
	now time.Time,
	leaseOwner string,
	intents []reducercontract.Intent,
	emitIDs []string,
) (string, []any) {
	return ackContainerImageIdentityReducerWorkBatchQueryWithKeys(
		now,
		leaseOwner,
		intents,
		emitIDs,
		reducercontract.CrossScopeChangedKeys{
			Digests:       []string{},
			ImageRefs:     []string{},
			RepositoryIDs: []string{},
			Unbounded:     true,
		},
	)
}

func ackContainerImageIdentityReducerWorkBatchQueryWithKeys(
	now time.Time,
	leaseOwner string,
	intents []reducercontract.Intent,
	emitIDs []string,
	changedKeys reducercontract.CrossScopeChangedKeys,
) (string, []any) {
	type claimKey struct {
		epoch     int64
		claimedAt time.Time
	}
	idsByClaim := make(map[claimKey][]string)
	for _, intent := range intents {
		key := claimKey{epoch: intent.ClaimEpoch, claimedAt: ClaimedAtValue(intent)}
		idsByClaim[key] = append(
			idsByClaim[key],
			intent.IntentID,
		)
	}
	keys := make([]claimKey, 0, len(idsByClaim))
	for key := range idsByClaim {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].epoch != keys[j].epoch {
			return keys[i].epoch < keys[j].epoch
		}
		return keys[i].claimedAt.Before(keys[j].claimedAt)
	})

	args := []any{now, leaseOwner}
	predicates := make([]string, 0, len(keys))
	for _, key := range keys {
		idsPlaceholder := len(args) + 1
		args = append(args, idsByClaim[key])
		epochPlaceholder := len(args) + 1
		args = append(args, key.epoch)
		claimedAtPlaceholder := len(args) + 1
		args = append(args, key.claimedAt)
		predicates = append(predicates, fmt.Sprintf(
			"(work_item_id = ANY($%d::text[]) AND container_image_identity_claim_epoch = $%d AND last_attempt_at = $%d)",
			idsPlaceholder,
			epochPlaceholder,
			claimedAtPlaceholder,
		))
	}
	emitPlaceholder := len(args) + 1
	args = append(args, emitIDs)
	digestsPlaceholder := len(args) + 1
	args = append(args, changedKeys.Digests)
	imageRefsPlaceholder := len(args) + 1
	args = append(args, changedKeys.ImageRefs)
	repoIDsPlaceholder := len(args) + 1
	args = append(args, changedKeys.RepositoryIDs)
	unboundedPlaceholder := len(args) + 1
	args = append(args, changedKeys.Unbounded)

	return fmt.Sprintf(`
WITH locked_work AS MATERIALIZED (
    SELECT work_item_id
    FROM fact_work_items
    WHERE (`+strings.Join(predicates, " OR ")+`)
      AND stage = 'reducer'
      AND domain = 'container_image_identity'
      AND lease_owner = $2
      AND status IN ('claimed', 'running')
	  AND claim_until > clock_timestamp()
    ORDER BY work_item_id COLLATE "C"
    FOR NO KEY UPDATE
), acknowledged AS MATERIALIZED (
UPDATE fact_work_items AS work
SET status = 'succeeded',
    provenance_edge_identity_upgrade_required = FALSE,
    cross_scope_completion_ack_epoch = cross_scope_completion_ack_epoch + 1,
    container_image_identity_v2_authorized_status = CASE
        WHEN container_image_identity_v2_required
            THEN 'succeeded'
        ELSE ''
    END,
    container_image_identity_v3_authorized_status = CASE
        WHEN container_image_identity_v3_required
            THEN 'succeeded'
        ELSE ''
    END,
    lease_owner = NULL,
    claim_until = NULL,
    visible_at = NULL,
    updated_at = $1,
    failure_class = NULL,
    failure_message = NULL,
    failure_details = NULL
WHERE work.work_item_id IN (SELECT work_item_id FROM locked_work)
  AND (SELECT count(*) FROM locked_work) > 0
RETURNING work.work_item_id, work.status
), emission_clock AS MATERIALIZED (
    SELECT clock_timestamp() AS emitted_at
), emitted AS (
INSERT INTO cross_scope_completion_events (
    producer_domain, producer_item_count, status,
    visible_at, created_at, updated_at,
    changed_digests, changed_image_refs, changed_repository_ids, changed_keys_unbounded
)
SELECT 'container_image_identity', count(*)::BIGINT, 'pending',
       emission_clock.emitted_at + INTERVAL '250 milliseconds',
       emission_clock.emitted_at, emission_clock.emitted_at,
       CASE WHEN $%d::boolean THEN '{}'::text[] ELSE $%d::text[] END,
       CASE WHEN $%d::boolean THEN '{}'::text[] ELSE $%d::text[] END,
       CASE WHEN $%d::boolean THEN '{}'::text[] ELSE $%d::text[] END,
       $%d::boolean
FROM acknowledged
CROSS JOIN emission_clock
WHERE acknowledged.status = 'succeeded'
  AND acknowledged.work_item_id = ANY($%d::text[])
GROUP BY emission_clock.emitted_at
ON CONFLICT (producer_domain) WHERE status IN ('pending', 'retrying') DO UPDATE SET
    producer_item_count = cross_scope_completion_events.producer_item_count + EXCLUDED.producer_item_count,
    visible_at = CASE
        WHEN cross_scope_completion_events.status = 'retrying'
            THEN cross_scope_completion_events.visible_at
        ELSE LEAST(cross_scope_completion_events.created_at + INTERVAL '2 seconds', EXCLUDED.visible_at)
    END,
    `+reducercontract.CrossScopeCompletionMergeKeysSQL+`,
    updated_at = EXCLUDED.updated_at
RETURNING 1
)
SELECT 1 FROM acknowledged
`, unboundedPlaceholder, digestsPlaceholder,
		unboundedPlaceholder, imageRefsPlaceholder,
		unboundedPlaceholder, repoIDsPlaceholder,
		unboundedPlaceholder, emitPlaceholder), args
}

// AckCICDRunCorrelationReducerWorkQuery acknowledges one ci_cd pass and emits
// the completion event when earned (#10972, #11920, #11966): $5 is the changed
// verdict, $6-$9 carry changed keys/unbounded; same-attempt owed preserves
// bounded keys while prior-attempt or non-emitting owed fails open to unbounded.
const AckCICDRunCorrelationReducerWorkQuery = `
WITH owed AS MATERIALIZED (
    SELECT work_item_id,
           COALESCE(payload->>'` + cicdcontract.PayloadKeyCompletionOwedAttempt + `', '') <> to_char($4::timestamptz AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"') AS owed_prior
    FROM fact_work_items
    WHERE work_item_id = $2
      AND COALESCE(payload->>'` + cicdcontract.PayloadKeyCompletionOwed + `', '') = 'true'
), acknowledged AS MATERIALIZED (
    UPDATE fact_work_items AS work
    SET status = 'succeeded',
        cross_scope_completion_ack_epoch = cross_scope_completion_ack_epoch + 1,
        payload = CASE
            WHEN work.cross_scope_replay_required AND ($5::boolean OR COALESCE(work.payload->>'` + cicdcontract.PayloadKeyCompletionOwed + `', '') = 'true')
                THEN jsonb_set(work.payload, '{` + cicdcontract.PayloadKeyCompletionOwed + `}', 'true'::jsonb, TRUE)
            WHEN work.cross_scope_replay_required THEN work.payload
            ELSE work.payload - '` + cicdcontract.PayloadKeyCompletionOwed + `' - '` + cicdcontract.PayloadKeyCompletionOwedAttempt + `'
        END,
        lease_owner = NULL, claim_until = NULL, visible_at = NULL,
        updated_at = $1, failure_class = NULL,
        failure_message = NULL, failure_details = NULL
    WHERE work.work_item_id = $2
      AND stage = 'reducer'
      AND domain = 'ci_cd_run_correlation'
      AND lease_owner = $3
      AND status IN ('claimed', 'running')
      AND claim_until > clock_timestamp()
      AND last_attempt_at = $4
    RETURNING work.work_item_id, work.status
), emission_clock AS MATERIALIZED (
    SELECT clock_timestamp() AS emitted_at
), emitted AS (
    INSERT INTO cross_scope_completion_events (
        producer_domain, producer_item_count, status,
        visible_at, created_at, updated_at,
        changed_digests, changed_image_refs, changed_repository_ids, changed_keys_unbounded
    )
    SELECT 'ci_cd_run_correlation', count(*)::BIGINT, 'pending',
           emission_clock.emitted_at + INTERVAL '250 milliseconds',
           emission_clock.emitted_at, emission_clock.emitted_at,
           CASE WHEN ($9::boolean OR EXISTS (SELECT 1 FROM owed WHERE owed_prior OR NOT $5::boolean)) THEN '{}'::text[] ELSE $6::text[] END,
           CASE WHEN ($9::boolean OR EXISTS (SELECT 1 FROM owed WHERE owed_prior OR NOT $5::boolean)) THEN '{}'::text[] ELSE $7::text[] END,
           CASE WHEN ($9::boolean OR EXISTS (SELECT 1 FROM owed WHERE owed_prior OR NOT $5::boolean)) THEN '{}'::text[] ELSE $8::text[] END,
           ($9::boolean OR EXISTS (SELECT 1 FROM owed WHERE owed_prior OR NOT $5::boolean))
    FROM acknowledged CROSS JOIN emission_clock
    WHERE acknowledged.status = 'succeeded'
      AND ($5::boolean OR acknowledged.work_item_id IN (SELECT work_item_id FROM owed))
    GROUP BY emission_clock.emitted_at
    ON CONFLICT (producer_domain) WHERE status IN ('pending', 'retrying') DO UPDATE SET
        producer_item_count = cross_scope_completion_events.producer_item_count + EXCLUDED.producer_item_count,
        visible_at = CASE
            WHEN cross_scope_completion_events.status = 'retrying'
                THEN cross_scope_completion_events.visible_at
            ELSE LEAST(cross_scope_completion_events.created_at + INTERVAL '2 seconds', EXCLUDED.visible_at)
        END,
        ` + reducercontract.CrossScopeCompletionMergeKeysSQL + `,
        updated_at = EXCLUDED.updated_at
    RETURNING 1
)
SELECT 1 FROM acknowledged
`

// ScheduleWorkloadMaterializationFencedReplayQuery records replay debt with
// the new repo-dependency input-set fence ($3) without stealing an active
// claim. A succeeded row reopens only when the new fence differs from the
// stored one: an identical fence means an identical repo-dependency input
// set, so the published verdict already covers them and a no-change
// repo-dependency cycle must not ping-pong the row (#10972). An absent
// stored fence still reopens (fail open). The payload always carries the
// latest fence so the next comparison is against it. Every arm evaluates one
// CASE on the locked row version: no new lock, no ordering change, no lease
// touch.
const ScheduleWorkloadMaterializationFencedReplayQuery = `
WITH target AS (
    SELECT work_item_id,
           status AS prior_status,
           cross_scope_replay_required AS prior_flag,
           COALESCE(payload->>'repo_dependency_readiness_fence', '') AS prior_fence
    FROM fact_work_items
    WHERE work_item_id = $2
      AND stage = 'reducer'
      AND status IN ('pending', 'claimed', 'running', 'retrying', 'succeeded')
    FOR NO KEY UPDATE
)
UPDATE fact_work_items AS work
SET status = CASE
        WHEN status = 'succeeded' AND COALESCE(payload->>'repo_dependency_readiness_fence', '') <> $3 THEN 'pending'
        ELSE status
    END,
    attempt_count = CASE WHEN status = 'succeeded' AND COALESCE(payload->>'repo_dependency_readiness_fence', '') <> $3 THEN 0 ELSE attempt_count END,
    replay_attempt_baseline = CASE WHEN status = 'succeeded' AND COALESCE(payload->>'repo_dependency_readiness_fence', '') <> $3 THEN 0 ELSE replay_attempt_baseline END,
    payload = jsonb_set(
        jsonb_set(payload, '{repo_dependency_readiness_fence}', to_jsonb($3::text), TRUE),
        '{repo_dependency_readiness_repo_id}', to_jsonb($4::text), TRUE
    ),
    lease_owner = CASE WHEN status = 'succeeded' AND COALESCE(payload->>'repo_dependency_readiness_fence', '') <> $3 THEN NULL ELSE lease_owner END,
    claim_until = CASE WHEN status = 'succeeded' AND COALESCE(payload->>'repo_dependency_readiness_fence', '') <> $3 THEN NULL ELSE claim_until END,
    visible_at = CASE WHEN status = 'succeeded' AND COALESCE(payload->>'repo_dependency_readiness_fence', '') <> $3 THEN $1 ELSE visible_at END,
    next_attempt_at = CASE WHEN status = 'succeeded' AND COALESCE(payload->>'repo_dependency_readiness_fence', '') <> $3 THEN NULL ELSE next_attempt_at END,
    updated_at = CASE
        WHEN COALESCE(payload->>'repo_dependency_readiness_fence', '') <> $3 THEN $1
        ELSE updated_at
    END,
    reopened_at = CASE WHEN status = 'succeeded' AND COALESCE(payload->>'repo_dependency_readiness_fence', '') <> $3 THEN $1 ELSE reopened_at END,
    last_requeue_reason = CASE
        WHEN status = 'succeeded' AND COALESCE(payload->>'repo_dependency_readiness_fence', '') <> $3 THEN 'cross_scope_replay'
        WHEN status IN ('claimed', 'running')
          AND NOT cross_scope_replay_required
          AND COALESCE(payload->>'repo_dependency_readiness_fence', '') <> $3
            THEN 'cross_scope_replay'
        ELSE last_requeue_reason
    END,
    cross_scope_replay_required = CASE
        WHEN status IN ('claimed', 'running')
          AND COALESCE(payload->>'repo_dependency_readiness_fence', '') <> $3
            THEN TRUE
        ELSE cross_scope_replay_required
    END,
    failure_class = CASE WHEN status = 'succeeded' AND COALESCE(payload->>'repo_dependency_readiness_fence', '') <> $3 THEN NULL ELSE failure_class END,
    failure_message = CASE WHEN status = 'succeeded' AND COALESCE(payload->>'repo_dependency_readiness_fence', '') <> $3 THEN NULL ELSE failure_message END,
    failure_details = CASE WHEN status = 'succeeded' AND COALESCE(payload->>'repo_dependency_readiness_fence', '') <> $3 THEN NULL ELSE failure_details END
FROM target
WHERE work.work_item_id = target.work_item_id
RETURNING ((target.prior_status = 'succeeded' AND target.prior_fence <> $3)
    OR (target.prior_status IN ('claimed', 'running')
        AND NOT target.prior_flag
        AND target.prior_fence <> $3)) AS requeued
`

// ReplayWorkloadMaterializationForFence schedules workload materialization
// carrying the deterministic repo-dependency input-set fence that its successful handler
// pass must publish. A concurrent first insert is followed by one update retry
// so the winning row cannot retain an older token. It reports only whether
// the replay was scheduled; use
// [ReducerQueue.ReplayWorkloadMaterializationForFenceOutcome] to tell a
// superseded stable item from every other unscheduled replay.
func (q ReducerQueue) ReplayWorkloadMaterializationForFence(
	ctx context.Context,
	scopeID string,
	generationID string,
	entityKey string,
	repoID string,
	fence string,
) (bool, error) {
	outcome, err := q.ReplayWorkloadMaterializationForFenceOutcome(ctx, scopeID, generationID, entityKey, repoID, fence)
	return outcome == reducerroot.WorkloadMaterializationReplayScheduled, err
}

// ReplayWorkloadMaterializationForFenceOutcome schedules the same fenced
// replay as ReplayWorkloadMaterializationForFence and reports the closed
// outcome the repo-dependency runner uses to tell a superseded stable item
// (nothing to replay, #7670) from every other unscheduled replay, which
// must keep failing. It mirrors
// [ReducerQueue.ReplayWorkloadMaterializationOutcome]; the one extra step is
// this path's single update retry after an enqueue conflict, which stays so
// a concurrent first insert cannot retain an older fence token.
func (q ReducerQueue) ReplayWorkloadMaterializationForFenceOutcome(ctx context.Context, scopeID, generationID, entityKey, repoID, fence string) (reducerroot.WorkloadMaterializationReplayOutcome, error) {
	if err := q.validateEnqueue(); err != nil {
		return reducerroot.WorkloadMaterializationReplayNotScheduled, err
	}
	if strings.TrimSpace(entityKey) == "" {
		return reducerroot.WorkloadMaterializationReplayNotScheduled, errors.New("workload materialization fenced replay entity key is required")
	}
	if strings.TrimSpace(repoID) == "" {
		return reducerroot.WorkloadMaterializationReplayNotScheduled, errors.New("workload materialization fenced replay repository id is required")
	}
	if strings.TrimSpace(fence) == "" {
		return reducerroot.WorkloadMaterializationReplayNotScheduled, errors.New("workload materialization fenced replay token is required")
	}
	intent := projectorcontract.ReducerIntent[reducercontract.Domain]{
		ScopeID:      scopeID,
		GenerationID: generationID,
		Domain:       reducercontract.DomainWorkloadMaterialization,
		EntityKey:    entityKey,
		Reason:       WorkloadMaterializationReplayReason,
		SourceSystem: "reducer",
		Payload: map[string]any{
			reducerroot.RepoDependencyReadinessFencePayloadKey:  fence,
			reducerroot.RepoDependencyReadinessRepoIDPayloadKey: repoID,
		},
	}
	workItemID := ReducerWorkItemID(intent)
	scheduled, err := q.scheduleWorkloadMaterializationFencedReplay(ctx, workItemID, fence, repoID)
	if err != nil {
		return reducerroot.WorkloadMaterializationReplayNotScheduled, err
	}
	if scheduled.matched {
		telemetry.RecordReducerRequeue(ctx, q.Instruments, telemetry.RequeueReasonCrossScopeReplay, scheduled.requeues)
		if scheduled.requeues > 0 {
			_ = wake.NotifyReducerDomains(ctx, q.database, string(reducercontract.DomainWorkloadMaterialization))
		}
		return reducerroot.WorkloadMaterializationReplayScheduled, nil
	}
	inserted, err := q.EnqueueReducerBatch(ctx, []projectorcontract.ReducerIntent[reducercontract.Domain]{intent}, q.now())
	if err != nil {
		return reducerroot.WorkloadMaterializationReplayNotScheduled, fmt.Errorf("schedule fenced workload materialization replay: %w", err)
	}
	if inserted > 0 {
		_ = wake.NotifyReducerDomains(ctx, q.database, string(reducercontract.DomainWorkloadMaterialization))
		return reducerroot.WorkloadMaterializationReplayScheduled, nil
	}
	if retryScheduled, retryErr := q.scheduleWorkloadMaterializationFencedReplay(ctx, workItemID, fence, repoID); retryErr != nil || retryScheduled.matched {
		if retryErr != nil {
			return reducerroot.WorkloadMaterializationReplayNotScheduled, retryErr
		}
		telemetry.RecordReducerRequeue(ctx, q.Instruments, telemetry.RequeueReasonCrossScopeReplay, retryScheduled.requeues)
		if retryScheduled.requeues > 0 {
			_ = wake.NotifyReducerDomains(ctx, q.database, string(reducercontract.DomainWorkloadMaterialization))
		}
		return reducerroot.WorkloadMaterializationReplayScheduled, nil
	}
	return q.workloadMaterializationReplayOutcome(ctx, workItemID)
}

func (q ReducerQueue) scheduleWorkloadMaterializationFencedReplay(ctx context.Context, workItemID, fence, repoID string) (scheduledReplayCount, error) {
	rows, err := q.database.QueryContext(ctx, ScheduleWorkloadMaterializationFencedReplayQuery, q.now(), workItemID, fence, repoID)
	if err != nil {
		return scheduledReplayCount{}, fmt.Errorf("schedule fenced workload materialization replay: %w", err)
	}
	return countScheduledReplay(rows, "schedule fenced workload materialization replay")
}
