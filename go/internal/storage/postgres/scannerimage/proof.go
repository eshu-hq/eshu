// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scannerimage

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

type sourceProof struct {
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

type admissionPlan struct {
	item       workflow.WorkItem
	target     vulnconfig.ScannerImageTarget
	bindingID  string
	proofs     map[int64]sourceProof
	bindingIDs []string
}

func buildAdmissionPlans(
	run workflow.Run,
	items []workflow.WorkItem,
	targets []vulnconfig.ScannerImageTarget,
	scannerInstanceID string,
) (map[string]*admissionPlan, error) {
	if len(items) != len(targets) {
		return nil, fmt.Errorf("scanner target preparation requires one target per work item")
	}
	plans := make(map[string]*admissionPlan, len(targets))
	seenWork := make(map[string]struct{}, len(items))
	for i, item := range items {
		target := targets[i]
		if err := item.Validate(); err != nil {
			return nil, err
		}
		if err := target.Validate(); err != nil {
			return nil, err
		}
		if item.CollectorInstanceID != scannerInstanceID {
			return nil, fmt.Errorf("scanner discovery instance mismatch")
		}
		if item.RunID != run.RunID || item.CollectorKind != "scanner_worker" ||
			item.WorkItemID != target.WorkItemID || item.ScopeID != target.ScanTargetID ||
			item.TenantID != target.TenantID || item.WorkspaceID != target.WorkspaceID ||
			item.SubjectClass != target.SubjectClass || item.PolicyRevisionHash != target.PolicyRevisionHash {
			return nil, fmt.Errorf("scanner target preparation work item boundary mismatch")
		}
		if _, dup := seenWork[item.WorkItemID]; dup {
			return nil, fmt.Errorf("scanner target preparation duplicate work item")
		}
		seenWork[item.WorkItemID] = struct{}{}
		if existing := plans[target.ScanTargetID]; existing != nil {
			existing.target.Sources = append(existing.target.Sources, target.Sources...)
			continue
		}
		cp := target
		cp.Sources = append([]vulnconfig.ScannerImageSourceBinding(nil), target.Sources...)
		plans[target.ScanTargetID] = &admissionPlan{item: item, target: cp}
	}
	return plans, nil
}

func sortedPlans(plans map[string]*admissionPlan) []*admissionPlan {
	ordered := make([]*admissionPlan, 0, len(plans))
	for _, p := range plans {
		ordered = append(ordered, p)
	}
	sort.Slice(ordered, func(i, j int) bool {
		return ordered[i].target.ScanTargetID < ordered[j].target.ScanTargetID
	})
	return ordered
}

func provePlanSources(
	ctx context.Context, tx db.Queryer, ordered []*admissionPlan,
	request vulnconfig.RunningImageDiscoveryRequest, authority InstanceAuthority,
) (map[*admissionPlan]bool, map[string]map[string]int, error) {
	drop := make(map[*admissionPlan]bool)
	skipped := make(map[string]map[string]int)
	record := func(plan *admissionPlan, reason string) {
		if skipped[reason] == nil {
			skipped[reason] = make(map[string]int)
		}
		skipped[reason][plan.target.AuthorizationDomain]++
	}
	producers := normalizedProducers(authority.EnabledProducers)
	for _, plan := range ordered {
		plan.proofs = make(map[int64]sourceProof, len(plan.target.Sources))
		plan.bindingIDs = nil
		seen := make(map[int64]vulnconfig.ScannerImageSourceBinding, len(plan.target.Sources))
		sources := append([]vulnconfig.ScannerImageSourceBinding(nil), plan.target.Sources...)
		sort.Slice(sources, func(i, j int) bool { return sources[i].SourceObservationID < sources[j].SourceObservationID })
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
			plan.proofs = make(map[int64]sourceProof)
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
			proof, err := proveSourceV2(ctx, tx, plan.item, plan.target, source, request, producers, authority.RegistryDomainsJSON)
			if err != nil {
				if !errors.Is(err, ErrTargetNotAuthorized) {
					return nil, nil, err
				}
				record(plan, schedule.DerivedTargetSkipReasonAdmissionUnauthorized)
				continue
			}
			plan.proofs[source.SourceObservationID] = proof
			plan.bindingIDs = append(plan.bindingIDs, bindingID(plan.target, plan.item, source, proof))
			proved = append(proved, source)
		}
		plan.target.Sources = proved
		if len(proved) == 0 && len(sources) > 0 {
			drop[plan] = true
		}
	}
	return drop, skipped, nil
}

func proveSourceV2(
	ctx context.Context, tx db.Queryer,
	item workflow.WorkItem, target vulnconfig.ScannerImageTarget,
	source vulnconfig.ScannerImageSourceBinding,
	request vulnconfig.RunningImageDiscoveryRequest,
	producers []string, registryDomainsJSON []byte,
) (sourceProof, error) {
	if source.SourceObservationID <= 0 || source.SourceFactID != "" ||
		request.ScannerCollectorInstanceID != item.CollectorInstanceID ||
		request.AuthorizationNamespace != target.AuthorizationNamespace ||
		request.TenantID != target.TenantID ||
		request.WorkspaceID != target.WorkspaceID ||
		request.SubjectClass != target.SubjectClass ||
		request.PolicyRevisionHash != target.PolicyRevisionHash {
		return sourceProof{}, ErrTargetNotAuthorized
	}
	localScopes := request.LocalSourceScopeIDs
	if localScopes == nil {
		localScopes = []string{}
	}
	rows, err := tx.QueryContext(ctx, scannerCanonicalSourceProofV2Query,
		source.SourceObservationID, item.CollectorInstanceID,
		producers, string(registryDomainsJSON),
		string(target.AuthorizationNamespace), target.TenantID,
		target.WorkspaceID, target.SubjectClass, target.PolicyRevisionHash,
		target.AuthorizationDomain, target.ManifestDigest,
		source.ManifestVerificationID, localScopes,
		request.ExpectedRolePolicyRevision, request.ExpectedDatabaseIdentity)
	if err != nil {
		return sourceProof{}, fmt.Errorf("scanner canonical source admission v2: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return sourceProof{}, fmt.Errorf("scanner canonical source admission v2: %w", err)
		}
		return sourceProof{}, ErrTargetNotAuthorized
	}
	var proof sourceProof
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
		return sourceProof{}, fmt.Errorf("scan canonical source proof v2: %w", err)
	}
	if err := rows.Err(); err != nil {
		return sourceProof{}, fmt.Errorf("scanner canonical source admission v2: %w", err)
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
		return sourceProof{}, ErrTargetNotAuthorized
	}
	if source.RuntimeDigestKind == vulnconfig.ScannerRuntimeDigestConfig &&
		(proof.manifestVerificationEpoch <= 0 || source.ManifestVerificationID == "") {
		return sourceProof{}, ErrTargetNotAuthorized
	}
	return proof, nil
}

// bindingID matches legacy control_scanner_targets.go verbatim: hashing all
// pinned authority epochs, role policy revision, and database identity ensures
// any policy or grant rotation mints a distinct immutable binding row.
func bindingID(
	target vulnconfig.ScannerImageTarget, item workflow.WorkItem,
	source vulnconfig.ScannerImageSourceBinding, proof sourceProof,
) string {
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

func upsertTargetAndBindings(ctx context.Context, tx db.ExecQueryer, plan *admissionPlan) error {
	target := plan.target
	accepted := 0
	seen := make(map[int64]struct{}, len(target.Sources))
	sources := append([]vulnconfig.ScannerImageSourceBinding(nil), target.Sources...)
	sort.Slice(sources, func(i, j int) bool { return sources[i].SourceObservationID < sources[j].SourceObservationID })
	for _, source := range sources {
		if _, dup := seen[source.SourceObservationID]; dup {
			continue
		}
		seen[source.SourceObservationID] = struct{}{}
		proof, exists := plan.proofs[source.SourceObservationID]
		if !exists {
			return ErrTargetNotAuthorized
		}
		bid := bindingID(target, plan.item, source, proof)
		if accepted == 0 {
			if _, err := tx.ExecContext(ctx, scannerTargetInsertQuery,
				target.ScanTargetID, string(target.AuthorizationNamespace), target.TenantID,
				target.WorkspaceID, target.SubjectClass, target.AuthorizationDomain,
				target.ManifestDigest); err != nil {
				return fmt.Errorf("scanner target insert: %w", err)
			}
			plan.bindingID = bid
		}
		accepted++
		var verificationID, verificationEpoch any
		if source.RuntimeDigestKind == vulnconfig.ScannerRuntimeDigestConfig {
			verificationID = source.ManifestVerificationID
			verificationEpoch = proof.manifestVerificationEpoch
		}
		if _, err := tx.ExecContext(ctx, scannerBindingInsertQuery,
			bid, target.ScanTargetID,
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
			return fmt.Errorf("scanner binding insert: %w", err)
		}
	}
	if accepted == 0 {
		return fmt.Errorf("scanner target has no distinct source: %w", ErrTargetNotAuthorized)
	}
	return nil
}

func isTargetBindingClosed(ctx context.Context, tx db.Queryer, scanScopeID, bid string) (bool, error) {
	rows, err := tx.QueryContext(ctx, scannerTargetClosedCoreQuery, scanScopeID, bid)
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return false, fmt.Errorf("scanner target state missing target")
	}
	var closed bool
	if err := rows.Scan(&closed); err != nil {
		return false, err
	}
	return closed, rows.Err()
}

func lockTargets(ctx context.Context, tx db.Executor, plans []*admissionPlan) error {
	keys := make([]int64, 0, len(plans))
	seen := make(map[int64]struct{}, len(plans))
	for _, plan := range plans {
		h := fnv.New64a()
		_, _ = h.Write([]byte("scanner-image\x00" + plan.target.ScanTargetID))
		key := int64(h.Sum64()) // #nosec G115 -- advisory-lock bit reinterpretation
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	for _, key := range keys {
		if _, err := tx.ExecContext(ctx, scannerAdvisoryLockQuery, key); err != nil {
			return fmt.Errorf("scanner target advisory lock: %w", err)
		}
	}
	return nil
}
