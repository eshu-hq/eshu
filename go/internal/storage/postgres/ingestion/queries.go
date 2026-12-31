// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/deltachain"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	retirementstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement/store"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/scalars"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/scope"
)

const listLatestRelationshipFactRecordsQuery = backfill.LatestGenerationCTE + `
SELECT
    fact.fact_id,
    fact.scope_id,
    fact.generation_id,
    fact.fact_kind,
    fact.stable_fact_key,
    fact.schema_version,
    fact.collector_kind,
    fact.fencing_token,
    fact.source_confidence,
    fact.source_system,
    fact.source_fact_key,
    COALESCE(fact.source_uri, ''),
    COALESCE(fact.source_record_id, ''),
    fact.observed_at,
    fact.is_tombstone,
    fact.payload
FROM fact_records AS fact
JOIN latest_generations AS latest
  ON latest.scope_id = fact.scope_id
 AND latest.generation_id = fact.generation_id
WHERE latest.generation_id IS NOT NULL
  AND fact.fact_kind IN ('content', 'file', 'gcp_cloud_relationship')
ORDER BY fact.observed_at ASC, fact.fact_id ASC
`

// ListLatestRelationshipFactRecordsQuery is exported for parity tests across storage packages.
const ListLatestRelationshipFactRecordsQuery = listLatestRelationshipFactRecordsQuery

// ScopeGateOutcome is the folded retirement marker gate's answer (#7766).
// The gate and the scope write share one statement snapshot under the
// commit's shared advisory lock, so there is no check-then-write window:
// phase 1 holds that key exclusively until its commit, so a marker either
// committed before the gate reads or phase 1 is still waiting.
type ScopeGateOutcome int

const (
	// ScopeGateAdmitted commits the scope: no tombstone row is open.
	ScopeGateAdmitted ScopeGateOutcome = iota
	// ScopeGateRefusedRetiring fences the commit out: an open
	// non-complete tombstone row exists. The caller rolls back, drains
	// the stream, and returns nil on the finalized-skip path.
	ScopeGateRefusedRetiring
	// ScopeGateRefusedRetired fences the commit out: an open complete
	// tombstone row exists over a derived scope's parent. Only the
	// repository's own commit may readmit it. The caller rolls back,
	// drains the stream, and returns nil on the finalized-skip path,
	// and the WARN names the retired outcome.
	ScopeGateRefusedRetired
	// ScopeGateReadmitted commits the scope as a fresh first generation:
	// the open tombstone row is complete. The caller stamps
	// readmitted_at on the returned retirement id.
	ScopeGateReadmitted
)

// upsertIngestionScopeQuery folds the retirement marker gate into the scope
// upsert (#7766). The gate CTE reads the repository's open tombstone row
// through the partial open-repo index (LIMIT 1 over the repo_id-leading
// partial unique index); the scope write proceeds unless a non-complete
// row is open; RETURNING reports the gate state so the caller can
// distinguish admission from re-admission. The ON CONFLICT arm is
// byte-identical to the pre-gate shape: the gate changes admission, never
// merge semantics.
const upsertIngestionScopeQuery = `
WITH gate AS (
    SELECT state, retirement_id FROM repository_retirements
    WHERE repo_id = $7 AND readmitted_at IS NULL LIMIT 1
)
INSERT INTO ingestion_scopes (
    scope_id,
    scope_kind,
    source_system,
    source_key,
    parent_scope_id,
    collector_kind,
    partition_key,
    observed_at,
    ingested_at,
    status,
    active_generation_id,
    payload
)
SELECT
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12::jsonb
WHERE NOT EXISTS (SELECT 1 FROM gate WHERE state <> 'complete')
ON CONFLICT (scope_id) DO UPDATE SET
    scope_kind = EXCLUDED.scope_kind,
    source_system = EXCLUDED.source_system,
    source_key = EXCLUDED.source_key,
    parent_scope_id = EXCLUDED.parent_scope_id,
    collector_kind = EXCLUDED.collector_kind,
    partition_key = EXCLUDED.partition_key,
    observed_at = EXCLUDED.observed_at,
    ingested_at = EXCLUDED.ingested_at,
    status = CASE
        WHEN ingestion_scopes.active_generation_id IS NOT NULL
            AND EXCLUDED.active_generation_id IS NULL
            AND EXCLUDED.status = 'pending'
        THEN ingestion_scopes.status
        ELSE EXCLUDED.status
    END,
    active_generation_id = CASE
        WHEN EXCLUDED.active_generation_id IS NOT NULL THEN EXCLUDED.active_generation_id
        ELSE ingestion_scopes.active_generation_id
    END,
    payload = EXCLUDED.payload
RETURNING (SELECT state FROM gate), (SELECT retirement_id FROM gate)
`

const upsertScopeGenerationQuery = `
INSERT INTO scope_generations (
    generation_id,
    scope_id,
    trigger_kind,
    freshness_hint,
    source_commit_sha,
    is_delta,
    observed_at,
    ingested_at,
    status,
    activated_at,
    superseded_at,
    payload,
    delta_baseline_commit_sha,
    delta_union_base_commit_sha
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, NULL, $12::jsonb, $11, $13
)
ON CONFLICT (generation_id) DO UPDATE SET
    scope_id = EXCLUDED.scope_id,
    trigger_kind = EXCLUDED.trigger_kind,
    freshness_hint = EXCLUDED.freshness_hint,
    source_commit_sha = EXCLUDED.source_commit_sha,
    is_delta = EXCLUDED.is_delta,
    delta_baseline_commit_sha = EXCLUDED.delta_baseline_commit_sha,
    delta_union_base_commit_sha = EXCLUDED.delta_union_base_commit_sha,
    -- A generation ID fixes its original chronology. A retry may refresh a
    -- pending generation's metadata and facts, but must not make it newer
    -- than a successor or reopen a published/terminal generation.
    status = EXCLUDED.status,
    activated_at = EXCLUDED.activated_at,
    payload = EXCLUDED.payload
WHERE scope_generations.status = 'pending'
`

const activeGenerationFreshnessQuery = `
SELECT generation.generation_id, COALESCE(generation.freshness_hint, '')
FROM scope_generations AS generation
WHERE generation.scope_id = $1
  AND generation.status IN ('pending', 'active')
  AND COALESCE(generation.freshness_hint, '') <> ''
ORDER BY generation.ingested_at DESC, generation.generation_id DESC
LIMIT 1
`

// Backfill-owned generation queries live in the backfill package:
// backfill.ActiveRepositoryGenerationsQuery and
// backfill.ActiveScopeGenerationPartitionsQuery (issue #7794).

// Whole-pass reopen SQL is owned with the deferred-backfill engine.
const (
	listSucceededDeploymentMappingWorkItemsQuery  = backfill.ListSucceededDeploymentMappingWorkItemsQuery
	listSucceededCodeImportRepoEdgeWorkItemsQuery = backfill.ListSucceededCodeImportRepoEdgeWorkItemsQuery
)

// UpsertIngestionScope writes the scope row unless the folded retirement
// gate refuses it. Zero result rows is the repository_retiring refusal: an
// open non-complete tombstone fenced the write out. A NULL gate state
// admits; a complete gate state admits as re-admission and reports the
// tombstone row the caller must stamp.
func UpsertIngestionScope(
	ctx context.Context,
	database db.ExecQueryer,
	scopeValue scope.IngestionScope,
	generation scope.ScopeGeneration,
) (ScopeGateOutcome, string, error) {
	payloadJSON, err := payloadstore.MarshalPayload(scalars.StringMapToAny(scopeValue.MetadataCopy()))
	if err != nil {
		return ScopeGateRefusedRetiring, "", fmt.Errorf("marshal scope payload: %w", err)
	}

	rows, err := database.QueryContext(
		ctx,
		upsertIngestionScopeQuery,
		scopeValue.ScopeID,
		string(scopeValue.ScopeKind),
		scopeValue.SourceSystem,
		scopestore.SourceKey(scopeValue),
		payloadstore.EmptyToNil(scopeValue.ParentScopeID),
		string(scopeValue.CollectorKind),
		scopeValue.PartitionKey,
		generation.ObservedAt.UTC(),
		generation.IngestedAt.UTC(),
		string(generation.Status),
		activeGenerationID(generation),
		payloadJSON,
	)
	if err != nil {
		return ScopeGateRefusedRetiring, "", err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return ScopeGateRefusedRetiring, "", fmt.Errorf("scope gate read: %w", err)
		}
		return ScopeGateRefusedRetiring, "", nil
	}
	var gateState sql.NullString
	var retirementID sql.NullString
	if err := rows.Scan(&gateState, &retirementID); err != nil {
		return ScopeGateRefusedRetiring, "", fmt.Errorf("scope gate scan: %w", err)
	}
	if err := rows.Err(); err != nil {
		return ScopeGateRefusedRetiring, "", fmt.Errorf("scope gate rows: %w", err)
	}
	if gateState.Valid && gateState.String == retirementstore.RetirementStateComplete {
		return ScopeGateReadmitted, retirementID.String, nil
	}
	return ScopeGateAdmitted, "", nil
}

// UpsertIngestionScopeQuery is the gated ingestion_scopes upsert statement.
const UpsertIngestionScopeQuery = upsertIngestionScopeQuery

// UpsertScopeGenerationQuery is the scope_generations upsert statement.
const UpsertScopeGenerationQuery = upsertScopeGenerationQuery

var errGenerationAlreadyFinalized = errors.New("generation already published or terminal")

// UpsertScopeGeneration inserts or updates the scope_generations row unless
// the target generation is already published or terminal.
func UpsertScopeGeneration(
	ctx context.Context,
	database db.ExecQueryer,
	generation scope.ScopeGeneration,
) error {
	result, err := database.ExecContext(
		ctx,
		upsertScopeGenerationQuery,
		generation.GenerationID,
		generation.ScopeID,
		string(generation.TriggerKind),
		payloadstore.EmptyToNil(generation.FreshnessHint),
		payloadstore.EmptyToNil(generation.SourceCommitSHA),
		generation.IsDelta,
		generation.ObservedAt.UTC(),
		generation.IngestedAt.UTC(),
		string(generation.Status),
		activeTimestamp(generation),
		payloadstore.EmptyToNil(strings.TrimSpace(generation.DeltaBaselineCommitSHA)),
		scopeGenerationPayload(generation),
		payloadstore.EmptyToNil(strings.TrimSpace(generation.DeltaUnionBaseCommitSHA)),
	)
	if err != nil {
		return err
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("generation upsert rows affected: %w", err)
	}
	if rowsAffected == 0 {
		return errGenerationAlreadyFinalized
	}
	if rowsAffected != 1 {
		return fmt.Errorf("generation upsert affected %d rows, want 1", rowsAffected)
	}

	return nil
}

func shouldDiscoverStreamingRelationshipEvidence(scopeValue scope.IngestionScope) bool {
	return scopeValue.ScopeKind == scope.KindRepository
}

func activeGenerationID(generation scope.ScopeGeneration) any {
	if generation.Status == scope.GenerationStatusActive {
		return generation.GenerationID
	}

	return nil
}

func activeTimestamp(generation scope.ScopeGeneration) any {
	if generation.Status == scope.GenerationStatusActive {
		return generation.IngestedAt.UTC()
	}

	return nil
}

// scopeGenerationPayload returns the scope_generations.payload JSON a stored
// generation carries (#7978): reconcile_reason for a forced reconciliation
// snapshot and default_branch_changed for a #7678 default-branch observation,
// so an operator can tell why a generation was stored; and, for a
// security-alert generation (#8838), security_alert_target_set (the sorted
// repository slugs it collected) with security_alert_target_set_hash, which the
// security-alert collection-state read checks a requested repository against;
// "{}" otherwise.
func scopeGenerationPayload(generation scope.ScopeGeneration) string {
	payload := make(map[string]any, 2)
	if reason := strings.TrimSpace(generation.ReconcileReason); reason != "" {
		payload["reconcile_reason"] = reason
	}
	if generation.DefaultBranchChanged {
		payload["default_branch_changed"] = true
	}
	if identity := strings.TrimSpace(generation.PreparseIdentity); identity != "" {
		payload["preparse_identity"] = identity
	}
	if set := generation.SecurityAlertTargetSet; !set.IsZero() {
		payload[scope.SecurityAlertTargetSetPayloadKey] = json.RawMessage(set.JSON())
		payload[scope.SecurityAlertTargetSetHashPayloadKey] = set.Hash()
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return "{}"
	}
	return string(encoded)
}

const markScopeGenerationDeltaIncrementalQuery = `
UPDATE scope_generations
SET payload = COALESCE(payload, '{}'::jsonb) || '{"delta_incremental": true}'::jsonb
WHERE scope_id = $1
  AND generation_id = $2
`

// markScopeGenerationDeltaIncremental records delta_incremental: true in
// scope_generations.payload JSONB inside the commit transaction so
// scope_generations-only readers can distinguish incremental v2 delta chains
// without scanning fact_records or adding a DDL column.
func markScopeGenerationDeltaIncremental(
	ctx context.Context,
	database db.ExecQueryer,
	scopeID string,
	generationID string,
) error {
	res, err := database.ExecContext(ctx, markScopeGenerationDeltaIncrementalQuery, scopeID, generationID)
	if err != nil {
		return fmt.Errorf("mark scope generation delta incremental: %w", err)
	}
	rowsAffected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("mark scope generation delta incremental rows affected: %w", err)
	}
	if rowsAffected == 0 {
		return fmt.Errorf("mark scope generation delta incremental: generation %q for scope %q not found (0 rows affected)", generationID, scopeID)
	}
	return nil
}

// PersistArgoCDManifestScopeIndex transactionally records the committed
// generation's ArgoCD manifest and generator-config flags (#11942). For delta
// generations it inherits monotonically from the immediate prior active
// generation D(k-1) (or base full F when k=1 or no prior active generation was
// observed by the successor guard) so unchanged manifests and generator configs
// introduced in F or intermediate deltas D1..D(k-1) carry forward atomically.
func (s IngestionStore) PersistArgoCDManifestScopeIndex(
	ctx context.Context,
	tx db.ExecQueryer,
	scopeValue scope.IngestionScope,
	generation scope.ScopeGeneration,
	prior SuccessorPrior,
	observer *backfill.ArgoCDManifestScopeObserver,
) error {
	baseGenerationID := ""
	if generation.IsDelta {
		switch {
		case prior.candidate.Status == scope.GenerationStatusActive &&
			strings.TrimSpace(prior.candidate.GenerationID) != "" &&
			strings.TrimSpace(prior.candidate.GenerationID) != generation.GenerationID:
			baseGenerationID = strings.TrimSpace(prior.candidate.GenerationID)
		case prior.HasActive &&
			strings.TrimSpace(prior.ActiveID) != "" &&
			strings.TrimSpace(prior.ActiveID) != generation.GenerationID:
			baseGenerationID = strings.TrimSpace(prior.ActiveID)
		case strings.TrimSpace(prior.AnchorID) != "":
			baseGenerationID = prior.AnchorID
		case !prior.AnchorMissing && (strings.TrimSpace(generation.DeltaUnionBaseCommitSHA) != "" || strings.TrimSpace(generation.DeltaBaselineCommitSHA) != ""):
			resolvedBase, err := pgshared.ResolveDeltaBaseAtCommit(
				ctx,
				tx,
				s.Logger,
				scopeValue.ScopeID,
				generation.GenerationID,
				deltachain.CommitsFor(generation.DeltaBaselineCommitSHA, generation.DeltaUnionBaseCommitSHA),
			)
			if err != nil && !isDeltaBaseMissing(err) {
				return fmt.Errorf("resolve delta base for argocd manifest scope index: %w", err)
			}
			baseGenerationID = resolvedBase
		}
	}
	return backfill.UpsertArgoCDManifestScopeIndex(
		ctx,
		tx,
		observer.Entry(scopeValue.ScopeID, generation.GenerationID),
		baseGenerationID,
		s.now(),
	)
}
