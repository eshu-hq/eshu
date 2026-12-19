// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const scopeRetirementColumns = `retirement_id, scope_id, scope_id_hash, collector_kind, state, phase,
	captured_generation_ids, rows_deleted, graph_nodes_deleted, graph_relationships_deleted,
	graph_step_cursor, attempt_count, last_error_class, requested_at, retired_at, updated_at`

const (
	scopeRetirementLookupScopeSQL = `SELECT scope_id, scope_kind, collector_kind
		FROM ingestion_scopes WHERE scope_id = $1`
	scopeRetirementLockScopeSQL = `SELECT scope_id, scope_kind, collector_kind
		FROM ingestion_scopes WHERE scope_id = $1 FOR NO KEY UPDATE`
	scopeRetirementLiveWorkStatusesSQL = `('pending', 'retrying', 'claimed', 'running')`
	scopeRetirementHasChildrenSQL      = `SELECT EXISTS(
		SELECT 1 FROM ingestion_scopes WHERE parent_scope_id = $1
	)`
	scopeRetirementHasLiveFactWorkSQL = `SELECT EXISTS(
		SELECT 1 FROM fact_work_items
		WHERE scope_id = $1 AND status IN ` + scopeRetirementLiveWorkStatusesSQL + `
	)`
	scopeRetirementHasLiveWorkflowWorkSQL = `SELECT EXISTS(
		SELECT 1 FROM workflow_work_items
		WHERE scope_id = $1 AND status IN ` + scopeRetirementLiveWorkStatusesSQL + `
	)`
	scopeRetirementHasPendingGenerationSQL = `SELECT EXISTS(
		SELECT 1 FROM scope_generations
		WHERE scope_id = $1 AND status = 'pending'
	)`
	scopeRetirementHasPendingOrActiveGenerationSQL = `SELECT EXISTS(
		SELECT 1 FROM scope_generations
		WHERE scope_id = $1 AND status IN ('pending', 'active')
	)`
	scopeRetirementListGenerationsSQL = `SELECT generation_id
		FROM scope_generations WHERE scope_id = $1 ORDER BY generation_id ASC`
	scopeRetirementSupersedeActiveGenSQL = `UPDATE scope_generations
		SET status = 'superseded', superseded_at = NOW()
		WHERE scope_id = $1 AND status = 'active'`
	scopeRetirementNullActiveGenSQL = `UPDATE ingestion_scopes
		SET active_generation_id = NULL WHERE scope_id = $1`
	scopeRetirementOpenRowSQL = `SELECT ` + scopeRetirementColumns + `, idempotency_key_hash
		FROM scope_retirements WHERE scope_id = $1 AND state <> 'complete' LIMIT 1`
	scopeRetirementInsertSQL = `INSERT INTO scope_retirements
		(retirement_id, scope_id, scope_id_hash, collector_kind, state, phase,
		 reason_code, reason_hash, actor_class, actor_id_hash, idempotency_key_hash,
		 generation_ids_hash, captured_generation_ids, next_attempt_at, requested_at, updated_at)
		VALUES ($1, $2, $3, $4, 'pending', 'fenced', $5, $6, $7, $8, $9, $10, $11::jsonb, NOW(), NOW(), NOW())
		ON CONFLICT DO NOTHING
		RETURNING ` + scopeRetirementColumns
	scopeRetirementGetByIDSQL = `SELECT ` + scopeRetirementColumns + `
		FROM scope_retirements WHERE retirement_id = $1`
	scopeRetirementPreviewCountsSQL = `SELECT
		(SELECT count(*) FROM scope_generations WHERE scope_id = $1),
		(SELECT count(*) FROM fact_records WHERE scope_id = $1),
		(SELECT count(*) FROM fact_work_items WHERE scope_id = $1),
		(SELECT count(*) FROM workflow_work_items WHERE scope_id = $1),
		(SELECT count(*) FROM shared_projection_intents WHERE scope_id = $1),
		(SELECT count(*) FROM shared_projection_unroutable_intents WHERE scope_id = $1),
		(SELECT count(*) FROM collector_generation_dead_letters WHERE scope_id = $1)`
	scopeRetirementClaimNextSQL = `WITH candidate AS (
		SELECT retirement_id
		FROM scope_retirements
		WHERE state = 'pending'
		  AND (claim_until IS NULL OR claim_until <= NOW())
		  AND (next_attempt_at IS NULL OR next_attempt_at <= NOW())
		ORDER BY COALESCE(next_attempt_at, requested_at) ASC, requested_at ASC
		LIMIT 1
		FOR UPDATE SKIP LOCKED
	)
	UPDATE scope_retirements AS r
	SET lease_owner = $1,
	    claim_until = NOW() + ($2::double precision * INTERVAL '1 second'),
	    attempt_count = r.attempt_count + 1,
	    updated_at = NOW()
	FROM candidate
	WHERE r.retirement_id = candidate.retirement_id
	RETURNING r.retirement_id, r.scope_id, r.scope_id_hash, r.collector_kind, r.state, r.phase,
		r.captured_generation_ids, r.rows_deleted, r.graph_nodes_deleted, r.graph_relationships_deleted,
		r.graph_step_cursor, r.attempt_count, r.last_error_class, r.requested_at, r.retired_at, r.updated_at`
	scopeRetirementUpdateGraphSQL = `UPDATE scope_retirements
		SET phase = 'graph_retract',
		    graph_nodes_deleted = graph_nodes_deleted + $3,
		    graph_relationships_deleted = graph_relationships_deleted + $4,
		    graph_step_cursor = $5,
		    updated_at = NOW()
		WHERE retirement_id = $1 AND lease_owner = $2 AND state = 'pending'`
	scopeRetirementScheduleRetrySQL = `UPDATE scope_retirements
		SET lease_owner = NULL,
		    claim_until = NULL,
		    next_attempt_at = NOW() + ($4::double precision * INTERVAL '1 second'),
		    last_error_class = $3,
		    updated_at = NOW()
		WHERE retirement_id = $1 AND lease_owner = $2 AND state = 'pending'`
)

func checkStandaloneScopePreconditions(ctx context.Context, q db.Queryer, scopeID string, lock bool) (string, error) {
	scopeKind, collectorKind, found, err := readScopeRow(ctx, q, scopeID, lock)
	if err != nil {
		return "", err
	}
	if !found {
		return "", &ScopeRetirementRefusalError{
			ScopeID: scopeID,
			Detail:  "not found in ingestion_scopes",
			Err:     ErrScopeRetirementNotFound,
		}
	}
	if err := checkScopeEligibilityAndLiveness(ctx, q, scopeID, scopeKind, collectorKind); err != nil {
		return "", err
	}
	return collectorKind, nil
}

func checkScopeEligibilityAndLiveness(ctx context.Context, q db.Queryer, scopeID, scopeKind, collectorKind string) error {
	if IsRepositoryScope(scopeID, scopeKind, collectorKind) {
		return &ScopeRetirementRefusalError{
			ScopeID: scopeID,
			Detail:  fmt.Sprintf("repository scope (scope_kind=%q, collector_kind=%q)", scopeKind, collectorKind),
			Err:     ErrScopeRetirementRepositoryScope,
		}
	}
	if !IsSupportedStandaloneCollectorKind(collectorKind) {
		return &ScopeRetirementRefusalError{
			ScopeID: scopeID,
			Detail:  fmt.Sprintf("unsupported_collector_kind (collector_kind=%q)", collectorKind),
			Err:     ErrScopeRetirementUnsupportedCollectorKind,
		}
	}
	if hasChildren, err := queryBoolExists(ctx, q, scopeRetirementHasChildrenSQL, scopeID); err != nil {
		return fmt.Errorf("scope retirement check children: %w", err)
	} else if hasChildren {
		return &ScopeRetirementRefusalError{
			ScopeID: scopeID,
			Detail:  "child scopes exist",
			Err:     ErrScopeRetirementHasChildren,
		}
	}
	if hasFactWork, err := queryBoolExists(ctx, q, scopeRetirementHasLiveFactWorkSQL, scopeID); err != nil {
		return fmt.Errorf("scope retirement check fact_work_items: %w", err)
	} else if hasFactWork {
		return &ScopeRetirementRefusalError{
			ScopeID: scopeID,
			Detail:  "non-terminal fact_work_items exist",
			Err:     ErrScopeRetirementLiveWork,
		}
	}
	if hasWorkflowWork, err := queryBoolExists(ctx, q, scopeRetirementHasLiveWorkflowWorkSQL, scopeID); err != nil {
		return fmt.Errorf("scope retirement check workflow_work_items: %w", err)
	} else if hasWorkflowWork {
		return &ScopeRetirementRefusalError{
			ScopeID: scopeID,
			Detail:  "non-terminal workflow_work_items exist",
			Err:     ErrScopeRetirementLiveWork,
		}
	}
	if hasPendingGen, err := queryBoolExists(ctx, q, scopeRetirementHasPendingGenerationSQL, scopeID); err != nil {
		return fmt.Errorf("scope retirement check pending scope_generations: %w", err)
	} else if hasPendingGen {
		return &ScopeRetirementRefusalError{
			ScopeID: scopeID,
			Detail:  "pending scope_generations exist",
			Err:     ErrScopeRetirementLiveWork,
		}
	}
	return nil
}

// checkPurgeLiveness re-validates orphan preconditions inside PurgeStandaloneScope
// after locking the tombstone and ingestion_scopes row so live work or a new
// pending/active generation admitted between fencing and purge is never deleted.
func checkPurgeLiveness(ctx context.Context, q db.Queryer, scopeID string) error {
	if hasChildren, err := queryBoolExists(ctx, q, scopeRetirementHasChildrenSQL, scopeID); err != nil {
		return fmt.Errorf("scope retirement purge check children: %w", err)
	} else if hasChildren {
		return &ScopeRetirementRefusalError{
			ScopeID: scopeID,
			Detail:  "child scopes admitted before purge",
			Err:     ErrScopeRetirementLiveWorkAdmitted,
		}
	}
	if hasFactWork, err := queryBoolExists(ctx, q, scopeRetirementHasLiveFactWorkSQL, scopeID); err != nil {
		return fmt.Errorf("scope retirement purge check fact_work_items: %w", err)
	} else if hasFactWork {
		return &ScopeRetirementRefusalError{
			ScopeID: scopeID,
			Detail:  "non-terminal fact_work_items admitted before purge",
			Err:     ErrScopeRetirementLiveWorkAdmitted,
		}
	}
	if hasWorkflowWork, err := queryBoolExists(ctx, q, scopeRetirementHasLiveWorkflowWorkSQL, scopeID); err != nil {
		return fmt.Errorf("scope retirement purge check workflow_work_items: %w", err)
	} else if hasWorkflowWork {
		return &ScopeRetirementRefusalError{
			ScopeID: scopeID,
			Detail:  "non-terminal workflow_work_items admitted before purge",
			Err:     ErrScopeRetirementLiveWorkAdmitted,
		}
	}
	if hasLiveGen, err := queryBoolExists(ctx, q, scopeRetirementHasPendingOrActiveGenerationSQL, scopeID); err != nil {
		return fmt.Errorf("scope retirement purge check pending/active scope_generations: %w", err)
	} else if hasLiveGen {
		return &ScopeRetirementRefusalError{
			ScopeID: scopeID,
			Detail:  "pending or active scope_generations admitted before purge",
			Err:     ErrScopeRetirementLiveWorkAdmitted,
		}
	}
	return nil
}

func readScopeRow(ctx context.Context, q db.Queryer, scopeID string, lock bool) (scopeKind, collectorKind string, found bool, err error) {
	query := scopeRetirementLookupScopeSQL
	if lock {
		query = scopeRetirementLockScopeSQL
	}
	rows, err := q.QueryContext(ctx, query, scopeID)
	if err != nil {
		return "", "", false, fmt.Errorf("scope retirement read scope: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return "", "", false, rows.Err()
	}
	var id string
	if err := rows.Scan(&id, &scopeKind, &collectorKind); err != nil {
		return "", "", false, fmt.Errorf("scope retirement scan scope: %w", err)
	}
	return scopeKind, collectorKind, true, rows.Err()
}

func readOpenScopeRetirement(ctx context.Context, q db.Queryer, scopeID string) (ScopeRetirementRecord, string, bool, error) {
	rows, err := q.QueryContext(ctx, scopeRetirementOpenRowSQL, scopeID)
	if err != nil {
		return ScopeRetirementRecord{}, "", false, fmt.Errorf("scope retirement open lookup: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return ScopeRetirementRecord{}, "", false, rows.Err()
	}
	rec, keyHash, err := scanScopeRetirementRowWithKey(rows)
	if err != nil {
		return ScopeRetirementRecord{}, "", false, fmt.Errorf("scope retirement open scan: %w", err)
	}
	return rec, keyHash, true, rows.Err()
}

func queryBoolExists(ctx context.Context, q db.Queryer, query, scopeID string) (bool, error) {
	rows, err := q.QueryContext(ctx, query, scopeID)
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return false, rows.Err()
	}
	var exists bool
	if err := rows.Scan(&exists); err != nil {
		return false, err
	}
	return exists, rows.Err()
}

func listScopeGenerations(ctx context.Context, q db.Queryer, scopeID string) ([]string, error) {
	rows, err := q.QueryContext(ctx, scopeRetirementListGenerationsSQL, scopeID)
	if err != nil {
		return nil, fmt.Errorf("scope retirement list generations: %w", err)
	}
	defer func() { _ = rows.Close() }()
	genIDs := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scope retirement scan generation: %w", err)
		}
		genIDs = append(genIDs, id)
	}
	return genIDs, rows.Err()
}

func queryScopePreviewCounts(ctx context.Context, q db.Queryer, scopeID, collectorKind string) (ScopeRetirementPreview, error) {
	rows, err := q.QueryContext(ctx, scopeRetirementPreviewCountsSQL, scopeID)
	if err != nil {
		return ScopeRetirementPreview{}, fmt.Errorf("scope retirement preview counts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return ScopeRetirementPreview{}, err
		}
		return ScopeRetirementPreview{}, fmt.Errorf("scope retirement preview counts: no row returned")
	}
	p := ScopeRetirementPreview{ScopeID: scopeID, CollectorKind: collectorKind}
	if err := rows.Scan(
		&p.Generations, &p.FactRecords, &p.FactWorkItems, &p.WorkflowWorkItems,
		&p.SharedIntents, &p.UnroutableIntents, &p.DeadLetters,
	); err != nil {
		return ScopeRetirementPreview{}, fmt.Errorf("scope retirement preview scan: %w", err)
	}
	return p, rows.Err()
}

func scanScopeRetirementRow(rows db.Rows) (ScopeRetirementRecord, error) {
	var rec ScopeRetirementRecord
	var capturedRaw, deletedRaw []byte
	var retiredAt sql.NullTime
	if err := rows.Scan(
		&rec.RetirementID, &rec.ScopeID, &rec.ScopeIDHash, &rec.CollectorKind, &rec.State, &rec.Phase,
		&capturedRaw, &deletedRaw, &rec.GraphNodesDeleted, &rec.GraphRelationshipsDeleted,
		&rec.GraphStepCursor, &rec.AttemptCount, &rec.LastErrorClass,
		&rec.RequestedAt, &retiredAt, &rec.UpdatedAt,
	); err != nil {
		return ScopeRetirementRecord{}, err
	}
	return finishScopeRetirementScan(rec, capturedRaw, deletedRaw, retiredAt)
}

func scanScopeRetirementRowWithKey(rows db.Rows) (ScopeRetirementRecord, string, error) {
	var rec ScopeRetirementRecord
	var capturedRaw, deletedRaw []byte
	var retiredAt sql.NullTime
	var keyHash string
	if err := rows.Scan(
		&rec.RetirementID, &rec.ScopeID, &rec.ScopeIDHash, &rec.CollectorKind, &rec.State, &rec.Phase,
		&capturedRaw, &deletedRaw, &rec.GraphNodesDeleted, &rec.GraphRelationshipsDeleted,
		&rec.GraphStepCursor, &rec.AttemptCount, &rec.LastErrorClass,
		&rec.RequestedAt, &retiredAt, &rec.UpdatedAt, &keyHash,
	); err != nil {
		return ScopeRetirementRecord{}, "", err
	}
	done, err := finishScopeRetirementScan(rec, capturedRaw, deletedRaw, retiredAt)
	return done, keyHash, err
}

func finishScopeRetirementScan(
	rec ScopeRetirementRecord,
	capturedRaw, deletedRaw []byte,
	retiredAt sql.NullTime,
) (ScopeRetirementRecord, error) {
	if retiredAt.Valid {
		ts := retiredAt.Time
		rec.RetiredAt = &ts
	}
	rec.CapturedGenerationIDs = []string{}
	if len(capturedRaw) > 0 {
		if err := json.Unmarshal(capturedRaw, &rec.CapturedGenerationIDs); err != nil {
			return ScopeRetirementRecord{}, fmt.Errorf("unmarshal captured_generation_ids: %w", err)
		}
	}
	rec.RowsDeleted = map[string]int64{}
	if len(deletedRaw) > 0 {
		if err := json.Unmarshal(deletedRaw, &rec.RowsDeleted); err != nil {
			return ScopeRetirementRecord{}, fmt.Errorf("unmarshal rows_deleted: %w", err)
		}
	}
	return rec, nil
}

func sha256HexString(raw string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(raw)))
	return hex.EncodeToString(sum[:])
}

// supportedStandaloneCollectorKindLabels is the closed allowlist of
// non-repository standalone collector kinds permitted by standalone scope
// retirement (#12770), mapped to every Neo4j node label their Cypher writers
// stamp with scope_id. Every listed label MUST exist in
// storage/cypher.ScopeRetirementRetractLabels() and carry a Neo4j scope_id
// index (enforced by TestSupportedStandaloneCollectorKindsCoveredByGraphRetractLabels).
//
// Excluded non-repository kinds (refused with ErrScopeRetirementUnsupportedCollectorKind):
//   - aws, azure, gcp, cloudflare: write :CloudResource (lacks a scope_id index)
//   - pagerduty: writes :PagerDutyService, :EscalationPolicy, :OnCallSchedule,
//     :Incident, :IncidentRoutingEvidence (lack scope_id indexes)
//   - terraform_state: writes :TerraformStateResource (not in standalone retract set)
//   - kubernetes_live: writes :KubernetesWorkload/:KubernetesNamespace/topology labels
//     (lack scope_id indexes)
//   - documentation, webhook, ci_cd_run, scanner_worker, semantic_extraction,
//     prometheus_mimir, tempo, grafana, loki: outside standalone allowlist
var supportedStandaloneCollectorKindLabels = map[scope.CollectorKind][]string{
	scope.CollectorPackageRegistry: {
		"Package", "PackageVersion", "PackageDependency", "PackageArtifact", "RegistryEvent", "SourceLocalRecord",
	},
	scope.CollectorOCIRegistry: {
		"ContainerImage", "ContainerImageIndex", "ContainerImageDescriptor", "ContainerImageTagObservation",
		"OciRegistryRepository", "OciImageReferrer", "SourceLocalRecord",
	},
	scope.CollectorSBOMAttestation: {
		"SBOMDocument", "Attestation", "SourceLocalRecord",
	},
	scope.CollectorSecurityAlert: {
		"SecurityAlert", "SourceLocalRecord",
	},
	scope.CollectorVulnerabilityIntelligence: {
		"SourceLocalRecord",
	},
	scope.CollectorVaultLive: {
		"SecretsIAMServiceAccount", "SecretsIAMVaultAuthRole", "SecretsIAMVaultPolicy",
		"SecretsIAMSecretMetadataPath", "SourceLocalRecord",
	},
	scope.CollectorJira: {
		"WorkItem", "SourceLocalRecord",
	},
}

// IsSupportedStandaloneCollectorKind reports whether collectorKind is in the
// allowlist of standalone collector kinds whose Neo4j writes are fully covered
// by indexed standalone graph retraction (#12770).
func IsSupportedStandaloneCollectorKind(collectorKind string) bool {
	kind := scope.CollectorKind(strings.ToLower(strings.TrimSpace(collectorKind)))
	_, ok := supportedStandaloneCollectorKindLabels[kind]
	return ok
}

// SupportedStandaloneCollectorKinds returns the sorted allowlist of supported
// standalone collector kinds (#12770).
func SupportedStandaloneCollectorKinds() []scope.CollectorKind {
	out := make([]scope.CollectorKind, 0, len(supportedStandaloneCollectorKindLabels))
	for kind := range supportedStandaloneCollectorKindLabels {
		out = append(out, kind)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// SupportedStandaloneCollectorKindLabels returns a copy of the allowlisted
// collector kinds and the Neo4j node labels each stamps with scope_id.
func SupportedStandaloneCollectorKindLabels() map[scope.CollectorKind][]string {
	out := make(map[scope.CollectorKind][]string, len(supportedStandaloneCollectorKindLabels))
	for kind, labels := range supportedStandaloneCollectorKindLabels {
		cp := make([]string, len(labels))
		copy(cp, labels)
		out[kind] = cp
	}
	return out
}
