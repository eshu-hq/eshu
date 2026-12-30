// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"

	cicdcontract "github.com/eshu-hq/eshu/go/internal/contract/cicd"
	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	factwrite "github.com/eshu-hq/eshu/go/internal/contract/fact/write"
	ociidentity "github.com/eshu-hq/eshu/go/internal/contract/oci/identity"
)

// markCICDCompletionOwedQuery sets the completion-owed marker and earliest
// unacknowledged attempt timestamp inside the writer's transaction (#10972,
// #11966). $1 work item id, $2 lease owner, $3 last attempt. Zero rows means
// the lease is gone so the writer rolls back.
const markCICDCompletionOwedQuery = `
UPDATE fact_work_items
SET payload = jsonb_set(
    jsonb_set(payload, '{` + cicdcontract.PayloadKeyCompletionOwed + `}', 'true'::jsonb, TRUE),
    '{` + cicdcontract.PayloadKeyCompletionOwedAttempt + `}',
    CASE
        WHEN COALESCE(payload->>'` + cicdcontract.PayloadKeyCompletionOwed + `', '') = 'true'
            THEN COALESCE(payload->'` + cicdcontract.PayloadKeyCompletionOwedAttempt + `', '""'::jsonb)
        ELSE to_jsonb(to_char($3::timestamptz AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"'))
    END,
    TRUE
)
WHERE work_item_id = $1
  AND stage = 'reducer'
  AND domain = 'ci_cd_run_correlation'
  AND lease_owner = $2
  AND status IN ('claimed', 'running')
  AND claim_until > clock_timestamp()
  AND last_attempt_at = $3
`

// CICDCompletionOwedMarker builds the per-pass completion-owed recorders for
// the ci_cd_run_correlation handler. LeaseOwner is the reducer work queue's
// lease owner, so the marker is fenced like the acknowledgement.
type CICDCompletionOwedMarker struct {
	LeaseOwner string
}

// Recorder returns the recorder for one claimed ci_cd pass: its work item id
// and claim identity (last_attempt_at).
func (m CICDCompletionOwedMarker) Recorder(workItemID string, claimedAt time.Time) cicdcontract.CompletionOwedRecorder {
	return cicdCompletionOwedRecorder{workItemID: workItemID, leaseOwner: m.LeaseOwner, claimedAt: claimedAt.UTC()}
}

type cicdCompletionOwedRecorder struct {
	workItemID string
	leaseOwner string
	claimedAt  time.Time
}

// RecordCompletionOwed marks the item inside the writer's transaction. A lost
// lease fails the write so its rows roll back with it.
func (r cicdCompletionOwedRecorder) RecordCompletionOwed(ctx context.Context, exec factwrite.Execer) error {
	result, err := exec.ExecContext(ctx, markCICDCompletionOwedQuery, r.workItemID, r.leaseOwner, r.claimedAt)
	if err != nil {
		return fmt.Errorf("mark ci/cd completion owed: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("mark ci/cd completion owed rows affected: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("mark ci/cd completion owed: lease on %q is no longer held", r.workItemID)
	}
	return nil
}

// changedKeysFromResult extracts normalized changed keys from a producer result,
// failing open to unbounded with empty arrays whenever the producer did not
// compute bounded keys (#11920).
func changedKeysFromResult(result reducercontract.Result) reducercontract.CrossScopeChangedKeys {
	if result.CrossScopeChangedKeys == nil {
		return reducercontract.CrossScopeChangedKeys{
			Digests:       []string{},
			ImageRefs:     []string{},
			RepositoryIDs: []string{},
			Unbounded:     true,
		}
	}
	return *reducercontract.BuildCrossScopeChangedKeys(
		result.CrossScopeChangedKeys.Digests,
		result.CrossScopeChangedKeys.ImageRefs,
		result.CrossScopeChangedKeys.RepositoryIDs,
		result.CrossScopeChangedKeys.Unbounded,
	)
}

func mergeEmittingChangedKeys(
	emitIDs []string,
	resultByID map[string]reducercontract.Result,
) reducercontract.CrossScopeChangedKeys {
	if len(emitIDs) == 0 {
		return reducercontract.CrossScopeChangedKeys{
			Digests:       []string{},
			ImageRefs:     []string{},
			RepositoryIDs: []string{},
			Unbounded:     false,
		}
	}
	items := make([]*reducercontract.CrossScopeChangedKeys, 0, len(emitIDs))
	for _, id := range emitIDs {
		result, paired := resultByID[id]
		if !paired || result.CrossScopeChangedKeys == nil {
			items = append(items, nil)
			continue
		}
		items = append(items, result.CrossScopeChangedKeys)
	}
	return reducercontract.MergeCrossScopeChangedKeys(items)
}

// identityCompletionEmitIDs returns the target ack ids whose paired run
// earned a completion event (#8284). Every target item still ACKs to
// succeeded; only the returned ids contribute to the event INSERT.
func identityCompletionEmitIDs(
	target []reducercontract.Intent,
	resultByID map[string]reducercontract.Result,
) []string {
	emitIDs := make([]string, 0, len(target))
	for _, intent := range target {
		result, paired := resultByID[intent.IntentID]
		if !paired || ociidentity.ShouldEmitIdentityCompletion(result.Status == reducercontract.ResultStatusSuperseded, result.SubSignals) {
			emitIDs = append(emitIDs, intent.IntentID)
		}
	}
	return emitIDs
}

// completionEmitArgs returns the single-ack emit flag and changed keys of a
// gated completion producer, appended after the claim identity (#8284, #10972,
// #11920). An unwired (zero) result fails open to emit + unbounded.
func completionEmitArgs(intent reducercontract.Intent, result reducercontract.Result) []any {
	switch intent.Domain {
	case reducercontract.DomainContainerImageIdentity:
		keys := changedKeysFromResult(result)
		return []any{
			ociidentity.ShouldEmitIdentityCompletion(result.Status == reducercontract.ResultStatusSuperseded, result.SubSignals),
			keys.Digests,
			keys.ImageRefs,
			keys.RepositoryIDs,
			keys.Unbounded,
		}
	case reducercontract.DomainCICDRunCorrelation:
		keys := changedKeysFromResult(result)
		return []any{
			cicdcontract.ShouldEmitCompletion(result.Status == reducercontract.ResultStatusSuperseded, result.SubSignals),
			keys.Digests,
			keys.ImageRefs,
			keys.RepositoryIDs,
			keys.Unbounded,
		}
	default:
		return nil
	}
}

// cicdCompletionEmitIDs returns the ci_cd batch ack ids whose paired result
// earned a completion event (#10972 PR-4).
func cicdCompletionEmitIDs(
	target []reducercontract.Intent,
	resultByID map[string]reducercontract.Result,
) []string {
	emitIDs := make([]string, 0, len(target))
	for _, intent := range target {
		result, paired := resultByID[intent.IntentID]
		if !paired || cicdcontract.ShouldEmitCompletion(result.Status == reducercontract.ResultStatusSuperseded, result.SubSignals) {
			emitIDs = append(emitIDs, intent.IntentID)
		}
	}
	return emitIDs
}

const supplyChainInterestKeyCapSQL = "1024"

var _ = [1]struct{}{}[reducercontract.MaxCrossScopeTargetingKeys-1024]

// AckSupplyChainImpactReducerWorkQuery ACKs one supply_chain_impact work item
// and atomically persists its cross-scope interest keys inside the same
// statement (#11920): full complete passes replace stored keys, #9779 scoped
// passes union into existing keys, and any unbounded or >1024 union fails open.
const AckSupplyChainImpactReducerWorkQuery = `
WITH locked_work AS MATERIALIZED (
    SELECT work_item_id,
           cross_scope_interest_unbounded,
           cross_scope_producer_relevant,
           interested_digests,
           interested_image_refs,
           interested_repository_ids
    FROM fact_work_items
    WHERE work_item_id = $2
      AND stage = 'reducer'
      AND domain = 'supply_chain_impact'
      AND lease_owner = $3
      AND status IN ('claimed', 'running')
      AND claim_until > clock_timestamp()
      AND last_attempt_at = $4
    FOR NO KEY UPDATE
), merged AS MATERIALIZED (
    SELECT lw.work_item_id,
           CASE
               WHEN $5::text = 'replace' THEN $6::boolean
               ELSE lw.cross_scope_interest_unbounded OR $6::boolean
           END AS base_unbounded,
           CASE
               WHEN $5::text = 'replace' THEN CASE WHEN $6::boolean THEN '{}'::text[] ELSE $8::text[] END
               WHEN lw.cross_scope_interest_unbounded OR $6::boolean THEN '{}'::text[]
               ELSE ARRAY(SELECT DISTINCT k FROM unnest(lw.interested_digests || $8::text[]) AS k ORDER BY k)
           END AS u_digests,
           CASE
               WHEN $5::text = 'replace' THEN CASE WHEN $6::boolean THEN '{}'::text[] ELSE $9::text[] END
               WHEN lw.cross_scope_interest_unbounded OR $6::boolean THEN '{}'::text[]
               ELSE ARRAY(SELECT DISTINCT k FROM unnest(lw.interested_image_refs || $9::text[]) AS k ORDER BY k)
           END AS u_image_refs,
           CASE
               WHEN $5::text = 'replace' THEN CASE WHEN $6::boolean THEN '{}'::text[] ELSE $10::text[] END
               WHEN lw.cross_scope_interest_unbounded OR $6::boolean THEN '{}'::text[]
               ELSE ARRAY(SELECT DISTINCT k FROM unnest(lw.interested_repository_ids || $10::text[]) AS k ORDER BY k)
           END AS u_repo_ids,
           CASE
               WHEN $5::text = 'replace' THEN $7::boolean
               ELSE lw.cross_scope_producer_relevant OR $7::boolean
           END AS base_relevant
    FROM locked_work AS lw
), resolved AS MATERIALIZED (
    SELECT work_item_id,
           (base_unbounded
            OR COALESCE(cardinality(u_digests), 0) > ` + supplyChainInterestKeyCapSQL + `
            OR COALESCE(cardinality(u_image_refs), 0) > ` + supplyChainInterestKeyCapSQL + `
            OR COALESCE(cardinality(u_repo_ids), 0) > ` + supplyChainInterestKeyCapSQL + `) AS final_unbounded,
           u_digests,
           u_image_refs,
           u_repo_ids,
           base_relevant
    FROM merged
), done AS (
    UPDATE fact_work_items AS work
    SET status = 'succeeded',
        lease_owner = NULL,
        claim_until = NULL,
        provenance_edge_identity_upgrade_required = FALSE,
        payload = CASE WHEN work.cross_scope_replay_required OR COALESCE(work.payload->>'` + contractsupply.PayloadKeyStage2B1Backfill + `', '') <> 'true' THEN work.payload ELSE work.payload - '` + contractsupply.PayloadKeyStage2B1Backfill + `' END,
        visible_at = NULL,
        updated_at = $1,
        failure_class = NULL,
        failure_message = NULL,
        failure_details = NULL,
        cross_scope_interest_ack_epoch = work.cross_scope_interest_ack_epoch + 1,
        cross_scope_interest_unbounded = resolved.final_unbounded,
        cross_scope_producer_relevant = CASE
            WHEN resolved.final_unbounded THEN TRUE
            ELSE (resolved.base_relevant
                  OR COALESCE(cardinality(resolved.u_digests), 0) > 0
                  OR COALESCE(cardinality(resolved.u_image_refs), 0) > 0
                  OR COALESCE(cardinality(resolved.u_repo_ids), 0) > 0)
        END,
        interested_digests = CASE WHEN resolved.final_unbounded THEN '{}'::text[] ELSE resolved.u_digests END,
        interested_image_refs = CASE WHEN resolved.final_unbounded THEN '{}'::text[] ELSE resolved.u_image_refs END,
        interested_repository_ids = CASE WHEN resolved.final_unbounded THEN '{}'::text[] ELSE resolved.u_repo_ids END
    FROM resolved
    WHERE work.work_item_id = resolved.work_item_id
    RETURNING work.work_item_id
)
SELECT (SELECT count(*) FROM done) AS matched
`

// AckSupplyChainImpactReducerWorkBatchQuery is the supply-chain impact domain's batched Ack statement.
const AckSupplyChainImpactReducerWorkBatchQuery = `
WITH requested AS MATERIALIZED (
    SELECT input.id,
           input.claimed_at,
           input.mode,
           input.unbounded,
           input.relevant,
           ARRAY(SELECT jsonb_array_elements_text(input.digests)) AS digests,
           ARRAY(SELECT jsonb_array_elements_text(input.image_refs)) AS image_refs,
           ARRAY(SELECT jsonb_array_elements_text(input.repo_ids)) AS repo_ids
    FROM jsonb_to_recordset($3::jsonb) AS input(
        id TEXT,
        claimed_at TIMESTAMPTZ,
        mode TEXT,
        unbounded BOOLEAN,
        relevant BOOLEAN,
        digests JSONB,
        image_refs JSONB,
        repo_ids JSONB
    )
), locked_work AS MATERIALIZED (
    SELECT work.work_item_id,
           work.cross_scope_interest_unbounded,
           work.cross_scope_producer_relevant,
           work.interested_digests,
           work.interested_image_refs,
           work.interested_repository_ids,
           requested.mode,
           requested.unbounded,
           requested.relevant,
           requested.digests,
           requested.image_refs,
           requested.repo_ids
    FROM fact_work_items AS work
    JOIN requested ON requested.id = work.work_item_id
    WHERE work.last_attempt_at = requested.claimed_at
      AND work.stage = 'reducer'
      AND work.domain = 'supply_chain_impact'
      AND work.lease_owner = $2
      AND work.status IN ('claimed', 'running')
      AND work.claim_until > clock_timestamp()
    ORDER BY work.work_item_id COLLATE "C"
    FOR NO KEY UPDATE OF work
), merged AS MATERIALIZED (
    SELECT lw.work_item_id,
           CASE
               WHEN lw.mode = 'replace' THEN lw.unbounded
               ELSE lw.cross_scope_interest_unbounded OR lw.unbounded
           END AS base_unbounded,
           CASE
               WHEN lw.mode = 'replace' THEN CASE WHEN lw.unbounded THEN '{}'::text[] ELSE lw.digests END
               WHEN lw.cross_scope_interest_unbounded OR lw.unbounded THEN '{}'::text[]
               ELSE ARRAY(SELECT DISTINCT k FROM unnest(lw.interested_digests || lw.digests) AS k ORDER BY k)
           END AS u_digests,
           CASE
               WHEN lw.mode = 'replace' THEN CASE WHEN lw.unbounded THEN '{}'::text[] ELSE lw.image_refs END
               WHEN lw.cross_scope_interest_unbounded OR lw.unbounded THEN '{}'::text[]
               ELSE ARRAY(SELECT DISTINCT k FROM unnest(lw.interested_image_refs || lw.image_refs) AS k ORDER BY k)
           END AS u_image_refs,
           CASE
               WHEN lw.mode = 'replace' THEN CASE WHEN lw.unbounded THEN '{}'::text[] ELSE lw.repo_ids END
               WHEN lw.cross_scope_interest_unbounded OR lw.unbounded THEN '{}'::text[]
               ELSE ARRAY(SELECT DISTINCT k FROM unnest(lw.interested_repository_ids || lw.repo_ids) AS k ORDER BY k)
           END AS u_repo_ids,
           CASE
               WHEN lw.mode = 'replace' THEN lw.relevant
               ELSE lw.cross_scope_producer_relevant OR lw.relevant
           END AS base_relevant
    FROM locked_work AS lw
), resolved AS MATERIALIZED (
    SELECT work_item_id,
           (base_unbounded
            OR COALESCE(cardinality(u_digests), 0) > ` + supplyChainInterestKeyCapSQL + `
            OR COALESCE(cardinality(u_image_refs), 0) > ` + supplyChainInterestKeyCapSQL + `
            OR COALESCE(cardinality(u_repo_ids), 0) > ` + supplyChainInterestKeyCapSQL + `) AS final_unbounded,
           u_digests,
           u_image_refs,
           u_repo_ids,
           base_relevant
    FROM merged
), done AS (
    UPDATE fact_work_items AS work
    SET status = 'succeeded',
        lease_owner = NULL,
        claim_until = NULL,
        provenance_edge_identity_upgrade_required = FALSE,
        payload = CASE WHEN work.cross_scope_replay_required OR COALESCE(work.payload->>'` + contractsupply.PayloadKeyStage2B1Backfill + `', '') <> 'true' THEN work.payload ELSE work.payload - '` + contractsupply.PayloadKeyStage2B1Backfill + `' END,
        visible_at = NULL,
        updated_at = $1,
        failure_class = NULL,
        failure_message = NULL,
        failure_details = NULL,
        cross_scope_interest_ack_epoch = work.cross_scope_interest_ack_epoch + 1,
        cross_scope_interest_unbounded = resolved.final_unbounded,
        cross_scope_producer_relevant = CASE
            WHEN resolved.final_unbounded THEN TRUE
            ELSE (resolved.base_relevant
                  OR COALESCE(cardinality(resolved.u_digests), 0) > 0
                  OR COALESCE(cardinality(resolved.u_image_refs), 0) > 0
                  OR COALESCE(cardinality(resolved.u_repo_ids), 0) > 0)
        END,
        interested_digests = CASE WHEN resolved.final_unbounded THEN '{}'::text[] ELSE resolved.u_digests END,
        interested_image_refs = CASE WHEN resolved.final_unbounded THEN '{}'::text[] ELSE resolved.u_image_refs END,
        interested_repository_ids = CASE WHEN resolved.final_unbounded THEN '{}'::text[] ELSE resolved.u_repo_ids END
    FROM resolved
    WHERE work.work_item_id = resolved.work_item_id
    RETURNING work.work_item_id
)
SELECT (SELECT count(*) FROM done) AS matched
`

type supplyChainImpactBatchAckRow struct {
	ID        string    `json:"id"`
	ClaimedAt time.Time `json:"claimed_at"`
	Mode      string    `json:"mode"`
	Unbounded bool      `json:"unbounded"`
	Relevant  bool      `json:"relevant"`
	Digests   []string  `json:"digests"`
	ImageRefs []string  `json:"image_refs"`
	RepoIDs   []string  `json:"repo_ids"`
}

func normalizedInterestForAck(interest *reducercontract.CrossScopeInterest) reducercontract.CrossScopeInterest {
	return *reducercontract.BuildCrossScopeInterest(
		interest.Mode,
		interest.Digests,
		interest.ImageRefs,
		interest.RepositoryIDs,
		interest.Unbounded,
	)
}

func (q ReducerQueue) ackSupplyChainImpactSingle(
	ctx context.Context,
	intent reducercontract.Intent,
	interest *reducercontract.CrossScopeInterest,
) error {
	norm := normalizedInterestForAck(interest)
	matched, err := QueryTerminalMatchCount(
		ctx,
		q.database,
		"ack supply chain impact reducer work",
		AckSupplyChainImpactReducerWorkQuery,
		q.now(),
		intent.IntentID,
		q.LeaseOwner,
		ClaimedAtValue(intent),
		string(norm.Mode),
		norm.Unbounded,
		norm.ProducerRelevant,
		norm.Digests,
		norm.ImageRefs,
		norm.RepositoryIDs,
	)
	if err != nil {
		return err
	}
	if matched != 1 {
		return ErrReducerClaimRejected
	}
	return nil
}

func splitSupplyChainImpactInterestIntents(
	intents []reducercontract.Intent,
	resultByID map[string]reducercontract.Result,
) (sciIntents []reducercontract.Intent, remaining []reducercontract.Intent) {
	for _, intent := range intents {
		if intent.Domain == reducercontract.DomainSupplyChainImpact {
			if result, ok := resultByID[intent.IntentID]; ok && result.CrossScopeInterest != nil {
				sciIntents = append(sciIntents, intent)
				continue
			}
		}
		remaining = append(remaining, intent)
	}
	return sciIntents, remaining
}

func (q ReducerQueue) ackSupplyChainImpactBatch(
	ctx context.Context,
	now time.Time,
	intents []reducercontract.Intent,
	resultByID map[string]reducercontract.Result,
) (int64, error) {
	rows := make([]supplyChainImpactBatchAckRow, 0, len(intents))
	for _, intent := range intents {
		norm := normalizedInterestForAck(resultByID[intent.IntentID].CrossScopeInterest)
		rows = append(rows, supplyChainImpactBatchAckRow{
			ID:        intent.IntentID,
			ClaimedAt: ClaimedAtValue(intent),
			Mode:      string(norm.Mode),
			Unbounded: norm.Unbounded,
			Relevant:  norm.ProducerRelevant,
			Digests:   norm.Digests,
			ImageRefs: norm.ImageRefs,
			RepoIDs:   norm.RepositoryIDs,
		})
	}
	payload, err := json.Marshal(rows)
	if err != nil {
		return 0, fmt.Errorf("marshal supply chain impact batch ack interest: %w", err)
	}
	return QueryTerminalMatchCount(
		ctx,
		q.database,
		fmt.Sprintf("batch ack supply chain impact reducer work (%d items)", len(intents)),
		AckSupplyChainImpactReducerWorkBatchQuery,
		now,
		q.LeaseOwner,
		string(payload),
	)
}
