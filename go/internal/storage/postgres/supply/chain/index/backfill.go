// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package index

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const (
	defaultBackfillChunkSize = 50

	listActiveVulnIntelScopesSQL = `
SELECT scope_id, active_generation_id
FROM ingestion_scopes
WHERE status = 'active'
  AND active_generation_id IS NOT NULL
  AND active_generation_id <> ''
  AND LEFT(BTRIM(scope_id), 13) = 'vuln-intel://'
  AND scope_id > $1
ORDER BY scope_id ASC
LIMIT $2`

	listActiveAssetScopesSQL = `
SELECT scope_id, active_generation_id
FROM ingestion_scopes
WHERE status = 'active'
  AND active_generation_id IS NOT NULL
  AND active_generation_id <> ''
  AND LEFT(BTRIM(scope_id), 16) <> 'image://derived/'
  AND (
      LEFT(BTRIM(scope_id), 21) = 'git-repository-scope:'
      OR LEFT(BTRIM(scope_id), 7) = 'sbom://'
      OR LEFT(BTRIM(scope_id), 17) = 'sbom_attestation:'
      OR LEFT(BTRIM(scope_id), 17) = 'sbom-attestation:'
      OR LEFT(BTRIM(scope_id), 12) = 'oci_registry'
      OR LEFT(BTRIM(scope_id), 12) = 'oci-registry'
      OR LEFT(BTRIM(scope_id), 6) = 'oci://'
      OR LEFT(BTRIM(scope_id), 16) = 'package_registry'
      OR LEFT(BTRIM(scope_id), 16) = 'package-registry'
      OR LEFT(BTRIM(scope_id), 14) = 'security_alert'
      OR LEFT(BTRIM(scope_id), 14) = 'security-alert'
      OR LEFT(BTRIM(scope_id), 15) = 'scanner-worker:'
      OR LEFT(BTRIM(scope_id), 15) = 'scanner_worker:'
      OR LEFT(BTRIM(scope_id), 6) = 'image:'
  )
  AND scope_id > $1
ORDER BY scope_id ASC
LIMIT $2`

	loadScopeFactsByKindsSQL = `SELECT` + factEnvelopeColumns + `
FROM fact_records AS fact
WHERE fact.scope_id = $1
  AND fact.generation_id = $2
  AND fact.fact_kind = ANY($3::text[])
  AND fact.is_tombstone = FALSE
ORDER BY fact.fact_id`

	loadAttachedDocumentIDsByDigestSQL = `
SELECT DISTINCT BTRIM(fact.payload->>'document_id') AS document_id
FROM fact_records AS fact
JOIN ingestion_scopes AS s
  ON s.scope_id = fact.scope_id
 AND s.active_generation_id = fact.generation_id
 AND s.status = 'active'
WHERE fact.fact_kind = 'reducer_sbom_attestation_attachment'
  AND fact.is_tombstone = FALSE
  AND fact.payload->>'subject_digest' = ANY($1::text[])
  AND COALESCE(BTRIM(fact.payload->>'attachment_status'), '') NOT IN ('subject_mismatch', 'unknown_subject')
  AND COALESCE(BTRIM(fact.payload->>'document_id'), '') <> ''`

	loadActiveSBOMComponentsByDocSQL = `SELECT` + factEnvelopeColumns + `
FROM fact_records AS fact
JOIN ingestion_scopes AS s
  ON s.scope_id = fact.scope_id
 AND s.active_generation_id = fact.generation_id
 AND s.status = 'active'
WHERE fact.fact_kind = 'sbom.component'
  AND fact.is_tombstone = FALSE
  AND fact.payload->>'document_id' = ANY($1::text[])
ORDER BY fact.fact_id`
)

var (
	backfillCatalogFactKinds = []string{
		chain.VulnerabilityAffectedPackageFactKind,
		chain.VulnerabilityAffectedProductFactKind,
	}
	backfillAssetFactKinds = []string{
		chain.SBOMComponentFactKind,
		chain.VulnerabilityOSPackageFactKind,
		chain.PackageRegistryPackageFactKind,
		correlation.PackageConsumptionFactKind,
		chain.VulnerabilityGoModuleEvidenceFactKind,
		facts.SecurityAlertRepositoryAlertFactKind,
		chain.OCIImageManifestFactKind,
		chain.OCIImageIndexFactKind,
		chain.OCIImageTagObservationFactKind,
		reducercontract.ContainerImageIdentityFactKind,
	}
	backfillStaticAssetFactKinds = []string{
		chain.SBOMComponentFactKind,
		chain.PackageRegistryPackageFactKind,
		correlation.PackageConsumptionFactKind,
		chain.VulnerabilityGoModuleEvidenceFactKind,
		facts.SecurityAlertRepositoryAlertFactKind,
		chain.OCIImageManifestFactKind,
		chain.OCIImageIndexFactKind,
		chain.OCIImageTagObservationFactKind,
		reducercontract.ContainerImageIdentityFactKind,
	}
)

// BackfillStepReport summarizes one resumable bounded backfill step.
type BackfillStepReport struct {
	Marker                 string
	ScopesProcessed        int64
	RowsWritten            int64
	Complete               bool
	AwaitingAssetOwnedEval bool
}

// BackfillRunner advances the three Stage 2B-1 convergence markers
// (vuln_catalog_index_v1, asset_key_index_v1, asset_owned_eval_v1) in resumable
// keyset-paged chunks and optionally steps supply_chain_impact_owner_scope_fill_v2
// (contract_version = 1) before marking convergence complete.
type BackfillRunner struct {
	Store                       Store
	ChunkSize                   int
	OwnerScopeV2Fn              func(ctx context.Context) (complete bool, filled int64, err error)
	AssetOwnedEvaluationEnabled bool
	Logger                      *slog.Logger
}

// WithAssetOwnedEvaluationEnabled enables or disables Phase 3
// (asset_owned_eval_v1) on a copy of BackfillRunner.
func (r BackfillRunner) WithAssetOwnedEvaluationEnabled(enabled bool) BackfillRunner {
	r.AssetOwnedEvaluationEnabled = enabled
	return r
}

// WithLogger wires a structured logger onto a copy of BackfillRunner.
func (r BackfillRunner) WithLogger(logger *slog.Logger) BackfillRunner {
	r.Logger = logger
	return r
}

func (r BackfillRunner) chunk() int {
	if r.ChunkSize <= 0 {
		return defaultBackfillChunkSize
	}
	return r.ChunkSize
}

// RunStep performs one bounded step across the Stage 2B-1 backfill markers.
// Call repeatedly until report.Complete is true.
func (r BackfillRunner) RunStep(ctx context.Context) (BackfillStepReport, error) {
	if r.Store.DB == nil {
		return BackfillStepReport{}, errors.New("catalog/asset index backfill requires a database")
	}

	// Phase 0: targeted owner_scope_id v2 repair (contract_version = 1) if wired.
	if r.OwnerScopeV2Fn != nil {
		done, filled, err := r.OwnerScopeV2Fn(ctx)
		if err != nil {
			return BackfillStepReport{Marker: "supply_chain_impact_owner_scope_fill_v2"}, err
		}
		if !done {
			r.Store.Instruments.RecordSupplyChainImpactAssetIndexBackfillComplete(ctx, false)
			return BackfillStepReport{Marker: "supply_chain_impact_owner_scope_fill_v2", RowsWritten: filled}, nil
		}
	}

	// Phase 1: vuln_catalog_index_v1.
	catState, err := r.Store.ReadMarkerState(ctx, MarkerVulnCatalogIndexV1)
	if err != nil {
		return BackfillStepReport{}, err
	}
	if !catState.Completed {
		rep, err := r.stepVulnCatalog(ctx, catState.CursorScopeID)
		r.Store.Instruments.RecordSupplyChainImpactAssetIndexBackfillComplete(ctx, false)
		return rep, err
	}

	// Phase 2: asset_key_index_v1.
	assetState, err := r.Store.ReadMarkerState(ctx, MarkerAssetKeyIndexV1)
	if err != nil {
		return BackfillStepReport{}, err
	}
	if !assetState.Completed {
		rep, err := r.stepAssetKeys(ctx, assetState.CursorScopeID)
		r.Store.Instruments.RecordSupplyChainImpactAssetIndexBackfillComplete(ctx, false)
		return rep, err
	}

	// Phase 3: asset_owned_eval_v1 (only runs once AssetOwnedEvaluationEnabled=true).
	if !r.AssetOwnedEvaluationEnabled {
		r.Store.Instruments.RecordSupplyChainImpactAssetIndexBackfillComplete(ctx, false)
		return BackfillStepReport{Marker: MarkerAssetKeyIndexV1, Complete: false, AwaitingAssetOwnedEval: true}, nil
	}
	evalState, err := r.Store.ReadMarkerState(ctx, MarkerAssetOwnedEvalV1)
	if err != nil {
		return BackfillStepReport{}, err
	}
	if !evalState.Completed {
		rep, err := r.stepAssetOwnedEval(ctx, evalState.CursorScopeID)
		r.Store.Instruments.RecordSupplyChainImpactAssetIndexBackfillComplete(ctx, rep.Complete)
		return rep, err
	}

	r.Store.Instruments.RecordSupplyChainImpactAssetIndexBackfillComplete(ctx, true)
	return BackfillStepReport{Marker: MarkerAssetOwnedEvalV1, Complete: true}, nil
}

type scopeGenPair struct {
	scopeID      string
	generationID string
}

func (r BackfillRunner) stepVulnCatalog(ctx context.Context, afterScope string) (BackfillStepReport, error) {
	rep := BackfillStepReport{Marker: MarkerVulnCatalogIndexV1}
	pairs, err := queryScopeGenPairs(ctx, r.Store.DB, listActiveVulnIntelScopesSQL, afterScope, r.chunk())
	if err != nil {
		return rep, fmt.Errorf("list active vuln-intel scopes for backfill: %w", err)
	}
	if len(pairs) == 0 {
		if err := r.Store.MarkComplete(ctx, MarkerVulnCatalogIndexV1); err != nil {
			return rep, err
		}
		return rep, nil
	}
	var last scopeGenPair
	for _, p := range pairs {
		envelopes, err := queryFactEnvelopes(ctx, r.Store.DB, loadScopeFactsByKindsSQL, p.scopeID, p.generationID, array.Of(backfillCatalogFactKinds))
		if err != nil {
			return rep, fmt.Errorf("load catalog facts for %s/%s: %w", p.scopeID, p.generationID, err)
		}
		pkgKeys, cpeKeys, _ := supplychaincore.ExtractVulnCatalogKeys(envelopes)
		written, _, err := r.Store.SyncVulnCatalogIndex(ctx, p.scopeID, p.generationID, pkgKeys, cpeKeys)
		if err != nil {
			return rep, err
		}
		rep.ScopesProcessed++
		rep.RowsWritten += written
		last = p
	}
	if _, err := r.Store.DB.ExecContext(ctx, advanceStateMarkerSQL,
		MarkerVulnCatalogIndexV1, last.scopeID, last.generationID, rep.ScopesProcessed, rep.RowsWritten); err != nil {
		return rep, fmt.Errorf("advance %s cursor: %w", MarkerVulnCatalogIndexV1, err)
	}
	if len(pairs) < r.chunk() {
		if err := r.Store.MarkComplete(ctx, MarkerVulnCatalogIndexV1); err != nil {
			return rep, err
		}
	}
	return rep, nil
}

func (r BackfillRunner) stepAssetKeys(ctx context.Context, afterScope string) (BackfillStepReport, error) {
	rep := BackfillStepReport{Marker: MarkerAssetKeyIndexV1}
	protectionEngaged, err := r.Store.isProtectionEngaged(ctx)
	if err != nil {
		return rep, fmt.Errorf("check protection engagement for asset key backfill: %w", err)
	}
	factKinds := backfillAssetFactKinds
	if protectionEngaged {
		factKinds = backfillStaticAssetFactKinds
	}
	pairs, err := queryScopeGenPairs(ctx, r.Store.DB, listActiveAssetScopesSQL, afterScope, r.chunk())
	if err != nil {
		return rep, fmt.Errorf("list active asset scopes for backfill: %w", err)
	}
	if len(pairs) == 0 {
		if err := r.Store.MarkComplete(ctx, MarkerAssetKeyIndexV1); err != nil {
			return rep, err
		}
		return rep, nil
	}
	var (
		last         scopeGenPair
		hasCompleted bool
		fenced       bool
	)
	for _, p := range pairs {
		if !supplychaincore.IsAssetDirtyTriggerScope(p.scopeID) ||
			(protectionEngaged && supplychaincore.IsNonDerivedScannerWorkerScope(p.scopeID)) {
			last = p
			hasCompleted = true
			continue
		}
		var envelopes []facts.Envelope
		if strings.HasPrefix(p.scopeID, scope.GitRepositoryScopePrefix) {
			manifestEnvs, refused, err := r.Store.LoadEffectiveAssetManifestEnvelopes(ctx, p.scopeID, p.generationID)
			if err != nil {
				return rep, fmt.Errorf("load effective manifest envelopes for %s/%s: %w", p.scopeID, p.generationID, err)
			}
			if refused {
				if r.Logger != nil {
					r.Logger.WarnContext(ctx, "supply chain impact asset key backfill skipped refused manifest generation",
						"reason", "manifest_generation_refused",
						"scope_id", p.scopeID,
						"generation_id", p.generationID,
					)
				}
				last = p
				hasCompleted = true
				continue
			}
			envelopes = append(envelopes, manifestEnvs...)
		}
		otherEnvs, err := queryFactEnvelopes(ctx, r.Store.DB, loadScopeFactsByKindsSQL, p.scopeID, p.generationID, array.Of(factKinds))
		if err != nil {
			return rep, fmt.Errorf("load asset facts for %s/%s: %w", p.scopeID, p.generationID, err)
		}
		envelopes = append(envelopes, otherEnvs...)
		if isOCIBackfillScope(p.scopeID) {
			attached, err := loadOCIAttachedSBOMEnvelopes(ctx, r.Store.DB, envelopes)
			if err != nil {
				return rep, fmt.Errorf("load attached sbom components for %s/%s: %w", p.scopeID, p.generationID, err)
			}
			envelopes = append(envelopes, attached...)
		}
		depKeys, cpeKeys := supplychaincore.ExtractAssetKeys(envelopes)
		written, _, syncFenced, err := r.Store.syncAssetKeys(ctx, p.scopeID, p.generationID, depKeys, cpeKeys)
		if err != nil {
			return rep, err
		}
		if syncFenced {
			fenced = true
			break
		}
		rep.ScopesProcessed++
		rep.RowsWritten += written
		last = p
		hasCompleted = true
	}
	if hasCompleted {
		if _, err := r.Store.DB.ExecContext(ctx, advanceStateMarkerSQL,
			MarkerAssetKeyIndexV1, last.scopeID, last.generationID, rep.ScopesProcessed, rep.RowsWritten); err != nil {
			return rep, fmt.Errorf("advance %s cursor: %w", MarkerAssetKeyIndexV1, err)
		}
	}
	if !fenced && len(pairs) < r.chunk() {
		if err := r.Store.MarkComplete(ctx, MarkerAssetKeyIndexV1); err != nil {
			return rep, err
		}
	}
	return rep, nil
}

func isOCIBackfillScope(scopeID string) bool {
	s := strings.TrimSpace(scopeID)
	return strings.HasPrefix(s, "oci_registry") || strings.HasPrefix(s, "oci-registry") || strings.HasPrefix(s, "oci://")
}

func loadOCIAttachedSBOMEnvelopes(ctx context.Context, q db.Queryer, ociEnvelopes []facts.Envelope) ([]facts.Envelope, error) {
	seenDigest := make(map[string]struct{})
	var digests []string
	for _, env := range ociEnvelopes {
		for _, key := range []string{"digest", "resolved_digest", "subject_digest", "referrer_digest"} {
			if d := payloadcore.PayloadStr(env.Payload, key); d != "" {
				if _, ok := seenDigest[d]; !ok {
					seenDigest[d] = struct{}{}
					digests = append(digests, d)
				}
			}
		}
	}
	if len(digests) == 0 {
		return nil, nil
	}
	docIDs, err := queryStringColumn(ctx, q, loadAttachedDocumentIDsByDigestSQL, array.Of(digests))
	if err != nil {
		return nil, err
	}
	if len(docIDs) == 0 {
		return nil, nil
	}
	return queryFactEnvelopes(ctx, q, loadActiveSBOMComponentsByDocSQL, array.Of(docIDs))
}

func (r BackfillRunner) stepAssetOwnedEval(ctx context.Context, afterScope string) (BackfillStepReport, error) {
	rep := BackfillStepReport{Marker: MarkerAssetOwnedEvalV1}
	protectionEngaged, err := r.Store.isProtectionEngaged(ctx)
	if err != nil {
		return rep, fmt.Errorf("check protection engagement for asset eval backfill: %w", err)
	}
	pairs, err := queryScopeGenPairs(ctx, r.Store.DB, listActiveAssetScopesSQL, afterScope, r.chunk())
	if err != nil {
		return rep, fmt.Errorf("list active asset scopes for eval scheduling: %w", err)
	}
	if len(pairs) == 0 {
		pending, err := hasPendingStage2B1BackfillWork(ctx, r.Store.DB)
		if err != nil {
			return rep, err
		}
		if pending {
			return rep, nil
		}
		if err := r.Store.MarkComplete(ctx, MarkerAssetOwnedEvalV1); err != nil {
			return rep, err
		}
		rep.Complete = true
		return rep, nil
	}
	scopes := make([]string, 0, len(pairs))
	var last scopeGenPair
	for _, p := range pairs {
		if supplychaincore.IsAssetDirtyTriggerScope(p.scopeID) &&
			(!protectionEngaged || !supplychaincore.IsNonDerivedScannerWorkerScope(p.scopeID)) {
			scopes = append(scopes, p.scopeID)
		}
		last = p
	}
	if len(scopes) > 0 {
		inserted, coalesced, err := r.Store.coalesceDirtyTriggers(ctx, scopes, "stage2b1_backfill", "backfill://stage2b1")
		if err != nil {
			return rep, err
		}
		rep.ScopesProcessed = int64(len(scopes))
		rep.RowsWritten = inserted + coalesced
	}
	if _, err := r.Store.DB.ExecContext(ctx, advanceStateMarkerSQL,
		MarkerAssetOwnedEvalV1, last.scopeID, last.generationID, rep.ScopesProcessed, rep.RowsWritten); err != nil {
		return rep, fmt.Errorf("advance %s cursor: %w", MarkerAssetOwnedEvalV1, err)
	}
	if len(pairs) < r.chunk() {
		pending, err := hasPendingStage2B1BackfillWork(ctx, r.Store.DB)
		if err != nil {
			return rep, err
		}
		if pending {
			return rep, nil
		}
		if err := r.Store.MarkComplete(ctx, MarkerAssetOwnedEvalV1); err != nil {
			return rep, err
		}
		rep.Complete = true
	}
	return rep, nil
}

func hasPendingStage2B1BackfillWork(ctx context.Context, q db.Queryer) (bool, error) {
	rows, err := q.QueryContext(ctx, hasPendingStage2B1BackfillWorkSQL)
	if err != nil {
		return false, fmt.Errorf("check pending stage2b1 backfill work: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var pending bool
	if rows.Next() {
		if err := rows.Scan(&pending); err != nil {
			return false, fmt.Errorf("scan pending stage2b1 backfill work: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("check pending stage2b1 backfill work: %w", err)
	}
	return pending, nil
}

func queryScopeGenPairs(ctx context.Context, q db.Queryer, query, afterScope string, limit int) ([]scopeGenPair, error) {
	rows, err := q.QueryContext(ctx, query, afterScope, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []scopeGenPair
	for rows.Next() {
		var p scopeGenPair
		if err := rows.Scan(&p.scopeID, &p.generationID); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
