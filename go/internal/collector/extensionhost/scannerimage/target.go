// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scannerimage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/collector/extensionhost"
	pgscanner "github.com/eshu-hq/eshu/go/internal/storage/postgres/scannerimage"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// DerivedImageScopePrefix identifies scanner_worker scopes whose targets are
// derived from staged running-image observations rather than static config.
const DerivedImageScopePrefix = "image://derived/"

// TargetStore abstracts the split claim-plane core PostgreSQL scanner worker
// lookup and scan-result receipt operations.
type TargetStore interface {
	LookupAuthorizedTarget(ctx context.Context, req pgscanner.LookupTargetRequest) (pgscanner.AuthorizedTargetResult, error)
	RecordScanResult(ctx context.Context, req pgscanner.RecordScanResultRequest) (string, error)
}

// IsDerivedImageScope reports whether scopeID names a derived running-image
// scanner scope.
func IsDerivedImageScope(scopeID string) bool {
	trimmed := strings.TrimSpace(scopeID)
	return strings.HasPrefix(trimmed, DerivedImageScopePrefix) && len(trimmed) > len(DerivedImageScopePrefix)
}

// ExtractRegistryDomainsJSON extracts and validates the optional
// registry_domains JSON array from an extension activation's config map. When
// absent or nil it returns nil, nil so non-image scanner activations (such as
// Go reachability) start cleanly.
func ExtractRegistryDomainsJSON(extensionConfig map[string]any) ([]byte, error) {
	if len(extensionConfig) == 0 {
		return nil, nil
	}
	rawVal, exists := extensionConfig["registry_domains"]
	if !exists || rawVal == nil {
		return nil, nil
	}
	encoded, err := json.Marshal(rawVal)
	if err != nil {
		return nil, fmt.Errorf("encode scanner registry_domains: %w", err)
	}
	var domains []json.RawMessage
	if err := json.Unmarshal(encoded, &domains); err != nil {
		return nil, fmt.Errorf("scanner registry_domains must be a JSON array: %w", err)
	}
	return encoded, nil
}

// DerivedImageTargetResolver resolves and re-proves derived running-image
// targets via authorize_scanner_attempt_v2 before launching a scanner_worker
// extension. Every non-image://derived/ scope returns nil, nil with no DB read.
func DerivedImageTargetResolver(
	store TargetStore,
	registryDomainsJSON []byte,
) extensionhost.DerivedTargetResolver {
	domainsCopy := append([]byte(nil), registryDomainsJSON...)
	return func(ctx context.Context, item workflow.WorkItem) (map[string]any, error) {
		if !IsDerivedImageScope(item.ScopeID) {
			return nil, nil
		}
		if store == nil {
			return nil, fmt.Errorf("%w: scanner target store is required", collector.ErrSlotScopeTransport)
		}
		if len(domainsCopy) == 0 {
			return nil, fmt.Errorf("%w: scanner registry_domains config is required", collector.ErrSlotScopeTransport)
		}
		req := lookupRequestFromWorkItem(item, domainsCopy)
		if err := req.Validate(); err != nil {
			return nil, fmt.Errorf("%w: %w", collector.ErrSlotScopeTransport, err)
		}
		result, err := store.LookupAuthorizedTarget(ctx, req)
		if err != nil {
			if errors.Is(err, pgscanner.ErrTargetNotAuthorized) {
				return nil, fmt.Errorf("%w: %w", collector.ErrSlotScopeTransport, err)
			}
			return nil, fmt.Errorf("lookup authorized scanner image target: %w", err)
		}
		encoded, err := encodeAuthorizedTarget(result)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", collector.ErrSlotScopeTransport, err)
		}
		return encoded, nil
	}
}

// OutcomeRecorder writes immutable scanner_image_scan_results receipts after
// ClaimedService durably commits a derived running-image scan generation.
type OutcomeRecorder struct {
	store               TargetStore
	registryDomainsJSON []byte
	logger              *slog.Logger
}

// NewOutcomeRecorder constructs a ClaimOutcomeRecorder for split claim-plane
// scanner_worker image scans.
func NewOutcomeRecorder(
	store TargetStore,
	registryDomainsJSON []byte,
	logger *slog.Logger,
) (*OutcomeRecorder, error) {
	if store == nil {
		return nil, fmt.Errorf("scanner image outcome recorder requires target store")
	}
	return &OutcomeRecorder{
		store:               store,
		registryDomainsJSON: append([]byte(nil), registryDomainsJSON...),
		logger:              logger,
	}, nil
}

// RecordClaimOutcome is a no-op because scanner_image_scan_results receipts are
// recorded only after ClaimedService durably commits the scan generation.
func (r *OutcomeRecorder) RecordClaimOutcome(context.Context, extensionhost.ClaimOutcome) error {
	return nil
}

// RecordClaimCommitted records the immutable scanner_image_scan_results receipt
// and closes the attempt atomically under live authority proof.
func (r *OutcomeRecorder) RecordClaimCommitted(ctx context.Context, outcome extensionhost.ClaimOutcome) error {
	if !IsDerivedImageScope(outcome.Item.ScopeID) || !outcome.Completed() {
		return nil
	}
	if len(r.registryDomainsJSON) == 0 {
		return fmt.Errorf("scanner scan result receipt requires registry_domains config")
	}
	receiptID := ReceiptIDForWorkItem(outcome.Item)
	req := pgscanner.RecordScanResultRequest{
		ResultReceiptID:     receiptID,
		LookupTargetRequest: lookupRequestFromWorkItem(outcome.Item, r.registryDomainsJSON),
	}
	storedID, err := r.store.RecordScanResult(ctx, req)
	if err != nil {
		if r.logger != nil {
			r.logger.WarnContext(ctx, "scanner image scan receipt record failed",
				"work_item_id", outcome.Item.WorkItemID,
				"scope_id", outcome.Item.ScopeID,
				"receipt_id", receiptID,
				"error", err,
			)
		}
		return fmt.Errorf("record scanner image scan result: %w", err)
	}
	if r.logger != nil {
		r.logger.InfoContext(ctx, "scanner image scan receipt recorded",
			"work_item_id", outcome.Item.WorkItemID,
			"scope_id", outcome.Item.ScopeID,
			"receipt_id", storedID,
		)
	}
	return nil
}

// RecordClaimRefused logs a structured warning for refused image://derived/
// generations and intentionally writes no scan receipt so the target stays open.
func (r *OutcomeRecorder) RecordClaimRefused(
	ctx context.Context,
	outcome extensionhost.ClaimOutcome,
	refusal collector.CommitRefusal,
) error {
	if !IsDerivedImageScope(outcome.Item.ScopeID) {
		return nil
	}
	if r.logger != nil {
		r.logger.WarnContext(ctx, "scanner image scan receipt skipped on refused commit",
			"work_item_id", outcome.Item.WorkItemID,
			"scope_id", outcome.Item.ScopeID,
			"refusal_reason", refusal.Reason,
		)
	}
	return nil
}

// ReceiptIDForWorkItem builds the deterministic idempotency receipt identifier
// for one fenced scanner claim.
func ReceiptIDForWorkItem(item workflow.WorkItem) string {
	return fmt.Sprintf(
		"scanner-receipt:%s:%s:%d",
		strings.TrimSpace(item.WorkItemID),
		strings.TrimSpace(item.CurrentClaimID),
		item.CurrentFencingToken,
	)
}

func lookupRequestFromWorkItem(item workflow.WorkItem, registryDomainsJSON []byte) pgscanner.LookupTargetRequest {
	return pgscanner.LookupTargetRequest{
		WorkItemID:                 strings.TrimSpace(item.WorkItemID),
		ScanScopeID:                strings.TrimSpace(item.ScopeID),
		ScanGenerationID:           strings.TrimSpace(item.GenerationID),
		ScannerCollectorInstanceID: strings.TrimSpace(item.CollectorInstanceID),
		RegistryDomainsJSON:        registryDomainsJSON,
		TenantID:                   strings.TrimSpace(item.TenantID),
		WorkspaceID:                strings.TrimSpace(item.WorkspaceID),
		SubjectClass:               strings.TrimSpace(item.SubjectClass),
		PolicyRevisionHash:         strings.TrimSpace(item.PolicyRevisionHash),
		ClaimID:                    strings.TrimSpace(item.CurrentClaimID),
		FencingToken:               item.CurrentFencingToken,
		OwnerID:                    strings.TrimSpace(item.CurrentOwnerID),
	}
}

func encodeAuthorizedTarget(result pgscanner.AuthorizedTargetResult) (map[string]any, error) {
	var domainConfig any
	if err := json.Unmarshal(result.Target.RegistryDomainConfig, &domainConfig); err != nil {
		return nil, fmt.Errorf("decode registry_domain_config: %w", err)
	}
	var authorityVector any
	if err := json.Unmarshal(result.AuthorityVector, &authorityVector); err != nil {
		return nil, fmt.Errorf("decode authority_vector: %w", err)
	}
	sources := make([]map[string]any, 0, len(result.Target.Sources))
	for _, src := range result.Target.Sources {
		sources = append(sources, map[string]any{
			"source_observation_id":        src.SourceObservationID,
			"source_collector_instance_id": src.SourceCollectorInstanceID,
			"source_scope_id":              src.SourceScopeID,
			"source_generation_id":         src.SourceGenerationID,
			"registry":                     src.Registry,
			"repository":                   src.Repository,
			"runtime_digest":               src.RuntimeDigest,
			"runtime_digest_kind":          string(src.RuntimeDigestKind),
			"runtime_image_reference":      src.RuntimeImageReference,
			"manifest_verification_id":     src.ManifestVerificationID,
		})
	}
	return map[string]any{
		"scope_id":                result.Target.ScanTargetID,
		"work_item_id":            result.Target.WorkItemID,
		"binding_id":              result.BindingID,
		"authorization_namespace": string(result.Target.AuthorizationNamespace),
		"tenant_id":               result.Target.TenantID,
		"workspace_id":            result.Target.WorkspaceID,
		"subject_class":           result.Target.SubjectClass,
		"policy_revision_hash":    result.Target.PolicyRevisionHash,
		"authorization_domain":    result.Target.AuthorizationDomain,
		"manifest_digest":         result.Target.ManifestDigest,
		"registry_domain_config":  domainConfig,
		"authority_vector":        authorityVector,
		"sources":                 sources,
	}, nil
}
