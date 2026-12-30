// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package control

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/fnv"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/contract/schedule"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/vulnconfig"
)

// proveScannerPlanSources validates every distinct source binding of each
// admission plan and records its binding identity for the closed-target
// check. A repeated byte-identical binding is an idempotent retry; a
// repeated observation with different claims is a forgery and drops the
// whole plan for this cycle. A binding the current authority refuses to
// prove skips in isolation: it is pruned from its plan while clean siblings
// admit, so one bad binding cannot wedge its page. Only the classified
// authorization sentinel is skippable; any other proof error aborts the
// whole admission with no cursor advance.
//
// It returns the plans to drop whole and the per-reason skip counts for the
// operator signal. A plan that keeps at least one proved binding stays; a
// plan with none is dropped and earns no target row, attempt, or work item.
// A skip is re-proof, not a blacklist: the next cycle re-reads the
// observation and admits it if it then proves in full.
func proveScannerPlanSources(ctx context.Context, tx db.Queryer, ordered []*scannerAdmissionPlan,
	request vulnconfig.RunningImageDiscoveryRequest,
) (map[*scannerAdmissionPlan]bool, map[string]map[string]int, error) {
	drop := make(map[*scannerAdmissionPlan]bool)
	skipped := make(map[string]map[string]int)
	record := func(plan *scannerAdmissionPlan, reason string) {
		if skipped[reason] == nil {
			skipped[reason] = make(map[string]int)
		}
		skipped[reason][plan.target.AuthorizationDomain]++
	}
	for _, plan := range ordered {
		plan.proofs = make(map[int64]scannerSourceProof, len(plan.target.Sources))
		plan.bindingIDs = nil
		seen := make(map[int64]vulnconfig.ScannerImageSourceBinding, len(plan.target.Sources))
		sources := append([]vulnconfig.ScannerImageSourceBinding(nil), plan.target.Sources...)
		sort.Slice(sources, func(i, j int) bool { return sources[i].SourceObservationID < sources[j].SourceObservationID })
		// Conflict is detected before any binding proves, so a conflicted
		// plan records exactly one conflicting_duplicate skip regardless of
		// source order: the plan-level verdict subsumes the binding-level
		// refusal.
		conflicted := false
		for _, source := range sources {
			if prior, exists := seen[source.SourceObservationID]; exists {
				if prior != source {
					conflicted = true
					break
				}
				continue
			}
			seen[source.SourceObservationID] = source
		}
		if conflicted {
			record(plan, schedule.DerivedTargetSkipReasonConflictingDuplicate)
			drop[plan] = true
			plan.proofs = make(map[int64]scannerSourceProof)
			plan.bindingIDs = nil
			plan.target.Sources = nil
			continue
		}
		proved := make([]vulnconfig.ScannerImageSourceBinding, 0, len(sources))
		provedIDs := make(map[int64]bool, len(sources))
		for _, source := range sources {
			if provedIDs[source.SourceObservationID] {
				continue
			}
			provedIDs[source.SourceObservationID] = true
			proof, err := proveScannerSource(ctx, tx, plan.item, plan.target, source, request)
			if err != nil {
				if !errors.Is(err, ErrScannerTargetNotAuthorized) {
					return nil, nil, err
				}
				record(plan, schedule.DerivedTargetSkipReasonAdmissionUnauthorized)
				continue
			}
			plan.proofs[source.SourceObservationID] = proof
			plan.bindingIDs = append(plan.bindingIDs,
				scannerBindingID(plan.target, plan.item, source, proof))
			proved = append(proved, source)
		}
		plan.target.Sources = proved
		if len(proved) == 0 && len(sources) > 0 {
			drop[plan] = true
		}
	}
	return drop, skipped, nil
}

// orNilAdmissionSkips keeps the admission signal nil when every planned
// binding admitted, so callers can distinguish a clean page from a page
// with counted skips without inspecting map length.
func orNilAdmissionSkips(skipped map[string]map[string]int) map[string]map[string]int {
	if len(skipped) == 0 {
		return nil
	}
	return skipped
}

func admitScannerBindings(ctx context.Context, tx db.ExecQueryer, plan *scannerAdmissionPlan) error {
	target := plan.target
	accepted := 0
	seenSource := make(map[int64]struct{}, len(target.Sources))
	sources := append([]vulnconfig.ScannerImageSourceBinding(nil), target.Sources...)
	sort.Slice(sources, func(i, j int) bool { return sources[i].SourceObservationID < sources[j].SourceObservationID })
	for _, source := range sources {
		if _, duplicate := seenSource[source.SourceObservationID]; duplicate {
			continue
		}
		seenSource[source.SourceObservationID] = struct{}{}
		proof, exists := plan.proofs[source.SourceObservationID]
		if !exists {
			return ErrScannerTargetNotAuthorized
		}
		if accepted == 0 {
			if _, err := tx.ExecContext(ctx, scannerTargetInsertQuery,
				target.ScanTargetID, string(target.AuthorizationNamespace), target.TenantID,
				target.WorkspaceID, target.SubjectClass, target.AuthorizationDomain,
				target.ManifestDigest); err != nil {
				return fmt.Errorf("scanner target admission insert target: %w", err)
			}
			plan.bindingID = scannerBindingID(target, plan.item, source, proof)
			plan.sourceScopeID = source.SourceScopeID
		}
		accepted++
		bindingID := scannerBindingID(target, plan.item, source, proof)
		var verificationID, verificationEpoch any
		if source.RuntimeDigestKind == vulnconfig.ScannerRuntimeDigestConfig {
			verificationID = source.ManifestVerificationID
			verificationEpoch = proof.manifestVerificationEpoch
		}
		if _, err := tx.ExecContext(ctx, scannerBindingInsertQuery,
			bindingID, target.ScanTargetID,
			fmt.Sprintf("typed-observation:%d", source.SourceObservationID),
			source.SourceCollectorInstanceID,
			source.SourceScopeID, source.SourceGenerationID, proof.sourcePayloadHash,
			plan.item.CollectorInstanceID, target.PolicyRevisionHash, source.Registry,
			source.Repository, source.RuntimeDigest, string(source.RuntimeDigestKind),
			source.RuntimeImageReference, "", "", "", "",
			proof.domainConfigHash, source.SourceObservationID,
			proof.producerPrincipalOID, proof.sourceActivationEpoch,
			proof.producerGrantEpoch, proof.sourceInstanceEpoch,
			proof.tenantEpoch, proof.workspaceEpoch, proof.scopeGrantEpoch,
			proof.registryEpoch, proof.rolePolicyRevision, proof.databaseIdentity,
			verificationID, verificationEpoch); err != nil {
			return fmt.Errorf("scanner target admission insert binding: %w", err)
		}
	}
	if accepted == 0 {
		return fmt.Errorf("scanner target admission has no distinct source: %w", ErrScannerTargetNotAuthorized)
	}
	return nil
}

func scannerTargetState(ctx context.Context, tx db.Queryer,
	scanScopeID, bindingID string,
) (bool, bool, error) {
	rows, err := tx.QueryContext(ctx, scannerTargetStateQuery,
		scanScopeID, bindingID)
	if err != nil {
		return false, false, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return false, false, fmt.Errorf("scanner target admission missing target")
	}
	var completed, open bool
	if err := rows.Scan(&completed, &open); err != nil {
		return false, false, err
	}
	return completed, open, rows.Err()
}

func lockScannerTargets(ctx context.Context, tx db.Executor, plans []*scannerAdmissionPlan) error {
	keys := make([]int64, 0, len(plans))
	seen := make(map[int64]struct{}, len(plans))
	for _, plan := range plans {
		h := fnv.New64a()
		_, _ = h.Write([]byte("scanner-image\x00" + plan.target.ScanTargetID))
		key := int64(h.Sum64()) // #nosec G115 -- advisory-lock bit reinterpretation
		if _, duplicate := seen[key]; duplicate {
			continue
		}
		seen[key] = struct{}{}
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	for _, key := range keys {
		if _, err := tx.ExecContext(ctx, workflowAdvisoryTargetLockQuery, key); err != nil {
			return fmt.Errorf("scanner target admission lock: %w", err)
		}
	}
	return nil
}

// Folded from control_scanner_source.go (Wave 1A file-count consolidation).
// scannerSourceProof is returned by the fixed-capability protected DB API.
// The admitted binding pins these non-reusable epochs; no generic fact row is
// accepted as source authority.
type scannerSourceProof struct {
	sourceInstanceID          string
	sourceScopeID             string
	sourceGenerationID        string
	registry                  string
	repository                string
	runtimeImageReference     string
	runtimeDigest             string
	runtimeDigestKind         string
	sourcePayloadHash         string
	domainConfigHash          string
	domainConfigRaw           []byte
	producerPrincipalOID      int64
	sourceActivationEpoch     int64
	producerGrantEpoch        int64
	sourceInstanceEpoch       int64
	tenantEpoch               int64
	workspaceEpoch            int64
	scopeGrantEpoch           int64
	registryEpoch             int64
	rolePolicyRevision        int64
	databaseIdentity          string
	manifestVerificationEpoch int64
}

const scannerCanonicalSourceProofQuery = `
SELECT source_instance_id,source_scope_id,source_generation_id,
       source_registry,source_repository,source_runtime_ref,
       source_runtime_digest,source_runtime_digest_kind,
       source_payload_sha256,domain_config_sha256,domain_config,
       producer_principal_oid,source_activation_epoch,producer_grant_epoch,
       source_instance_epoch,tenant_epoch,workspace_epoch,scope_grant_epoch,
       registry_epoch,role_policy_revision,database_identity,
       manifest_verification_epoch
FROM eshu_security.validate_scanner_source_admission_v1(
    $1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11::text[],$12,$13::uuid)`

func proveScannerSource(ctx context.Context, tx db.Queryer,
	item workflow.WorkItem, target vulnconfig.ScannerImageTarget,
	source vulnconfig.ScannerImageSourceBinding,
	request vulnconfig.RunningImageDiscoveryRequest,
) (scannerSourceProof, error) {
	if source.SourceObservationID <= 0 || source.SourceFactID != "" ||
		request.ScannerCollectorInstanceID != item.CollectorInstanceID ||
		request.AuthorizationNamespace != target.AuthorizationNamespace ||
		request.TenantID != target.TenantID ||
		request.WorkspaceID != target.WorkspaceID ||
		request.SubjectClass != target.SubjectClass ||
		request.PolicyRevisionHash != target.PolicyRevisionHash {
		return scannerSourceProof{}, ErrScannerTargetNotAuthorized
	}
	rows, err := tx.QueryContext(ctx, scannerCanonicalSourceProofQuery,
		source.SourceObservationID, item.CollectorInstanceID,
		string(target.AuthorizationNamespace), target.TenantID,
		target.WorkspaceID, target.SubjectClass, target.PolicyRevisionHash,
		target.AuthorizationDomain, target.ManifestDigest,
		source.ManifestVerificationID, request.LocalSourceScopeIDs,
		request.ExpectedRolePolicyRevision, request.ExpectedDatabaseIdentity)
	if err != nil {
		return scannerSourceProof{}, fmt.Errorf("scanner canonical source admission: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return scannerSourceProof{}, fmt.Errorf("scanner canonical source admission: %w", err)
		}
		return scannerSourceProof{}, ErrScannerTargetNotAuthorized
	}
	var proof scannerSourceProof
	if err := rows.Scan(&proof.sourceInstanceID, &proof.sourceScopeID,
		&proof.sourceGenerationID, &proof.registry, &proof.repository,
		&proof.runtimeImageReference, &proof.runtimeDigest,
		&proof.runtimeDigestKind, &proof.sourcePayloadHash,
		&proof.domainConfigHash, &proof.domainConfigRaw,
		&proof.producerPrincipalOID, &proof.sourceActivationEpoch,
		&proof.producerGrantEpoch, &proof.sourceInstanceEpoch,
		&proof.tenantEpoch, &proof.workspaceEpoch,
		&proof.scopeGrantEpoch, &proof.registryEpoch,
		&proof.rolePolicyRevision, &proof.databaseIdentity,
		&proof.manifestVerificationEpoch); err != nil {
		return scannerSourceProof{}, fmt.Errorf("scan canonical source proof: %w", err)
	}
	if err := rows.Err(); err != nil {
		return scannerSourceProof{}, fmt.Errorf("scanner canonical source admission: %w", err)
	}
	if proof.sourceInstanceID != source.SourceCollectorInstanceID ||
		proof.sourceScopeID != source.SourceScopeID ||
		proof.sourceGenerationID != source.SourceGenerationID ||
		proof.registry != source.Registry ||
		proof.repository != source.Repository ||
		proof.runtimeImageReference != source.RuntimeImageReference ||
		proof.runtimeDigest != source.RuntimeDigest ||
		proof.runtimeDigestKind != string(source.RuntimeDigestKind) ||
		proof.sourcePayloadHash == "" || proof.domainConfigHash == "" ||
		proof.producerPrincipalOID <= 0 || proof.sourceActivationEpoch <= 0 ||
		proof.producerGrantEpoch <= 0 || proof.sourceInstanceEpoch <= 0 ||
		proof.registryEpoch <= 0 ||
		proof.rolePolicyRevision != request.ExpectedRolePolicyRevision ||
		proof.databaseIdentity != request.ExpectedDatabaseIdentity {
		return scannerSourceProof{}, ErrScannerTargetNotAuthorized
	}
	if source.RuntimeDigestKind == vulnconfig.ScannerRuntimeDigestConfig &&
		(proof.manifestVerificationEpoch <= 0 || source.ManifestVerificationID == "") {
		return scannerSourceProof{}, ErrScannerTargetNotAuthorized
	}
	return proof, nil
}

func scannerBindingID(target vulnconfig.ScannerImageTarget, item workflow.WorkItem,
	source vulnconfig.ScannerImageSourceBinding, proof scannerSourceProof,
) string {
	// Binding identity covers the scan content and its generation-scoped
	// authority, not the volatile collector-instance epochs. Instance rows
	// flap on ordinary ops traffic (enable toggles, config edits) and their
	// epochs only move forward, so pinning them here would fork identity on
	// every flap and defeat completed-target suppression. The instance
	// epochs stay pinned in the binding columns and every use rechecks them
	// against current authority before the worker acts.
	var key strings.Builder
	for _, value := range [...]string{
		target.ScanTargetID, item.CollectorInstanceID,
		target.PolicyRevisionHash, fmt.Sprint(source.SourceObservationID),
		source.SourceScopeID, source.SourceGenerationID, source.Registry,
		source.Repository, source.RuntimeDigest, string(source.RuntimeDigestKind),
		source.RuntimeImageReference, source.ManifestVerificationID,
		proof.domainConfigHash, proof.sourcePayloadHash,
		fmt.Sprint(proof.sourceActivationEpoch),
		fmt.Sprint(proof.producerGrantEpoch),
		fmt.Sprint(proof.tenantEpoch), fmt.Sprint(proof.workspaceEpoch),
		fmt.Sprint(proof.scopeGrantEpoch),
		fmt.Sprint(proof.rolePolicyRevision), proof.databaseIdentity,
		fmt.Sprint(proof.manifestVerificationEpoch),
	} {
		fmt.Fprintf(&key, "%d:%s", len(value), value)
	}
	sum := sha256.Sum256([]byte(key.String()))
	return "scanner-binding:" + hex.EncodeToString(sum[:])
}
