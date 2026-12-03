// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"sort"
	"strings"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

const (
	vulnIntelScopePrefix     = "vuln-intel://"
	sbomScopePrefix          = "sbom://"
	ociRegistryScopePrefix   = "oci_registry"
	ociRegistryDashPrefix    = "oci-registry"
	ociURIScopePrefix        = "oci://"
	pkgRegistryScopePrefix   = "package_registry"
	pkgRegistryDashPrefix    = "package-registry"
	securityAlertScopePrefix = "security_alert"
	securityAlertDashPrefix  = "security-alert"
)

// AssetDirtyTrigger requests a coalesced re-evaluation wake for one asset
// scope (#11943 Stage 1).
type AssetDirtyTrigger struct {
	AssetScopeID  string
	TriggerReason string
	SourceScopeID string
}

// AssetDirtyTriggerRow is one pending row in
// supply_chain_impact_asset_dirty_triggers.
type AssetDirtyTriggerRow struct {
	AssetScopeID   string
	DirtyVersion   int64
	TriggerReason  string
	SourceScopeID  string
	EnqueuedAt     time.Time
	UpdatedAt      time.Time
	CoalescedCount int64
}

// SupplyChainImpactAssetDirtyTriggerEnqueuer records dark/shadow asset dirty
// triggers from a vuln-intel:// impact pass (#11943 Stage 1).
type SupplyChainImpactAssetDirtyTriggerEnqueuer interface {
	EnqueueAssetDirtyTriggers(ctx context.Context, triggers []AssetDirtyTrigger) (inserted, coalesced int64, err error)
}

// IsAssetDirtyTriggerScope reports whether scopeID is an owned asset scope
// eligible for per-asset owner attribution and coalesced dirty triggers.
// Shared vulnerability-intelligence, operator suppression, and derived image
// scopes return false.
func IsAssetDirtyTriggerScope(scopeID string) bool {
	s := strings.TrimSpace(scopeID)
	if s == "" {
		return false
	}
	return strings.HasPrefix(s, scope.GitRepositoryScopePrefix) ||
		strings.HasPrefix(s, sbomScopePrefix) ||
		strings.HasPrefix(s, ociRegistryScopePrefix) ||
		strings.HasPrefix(s, ociRegistryDashPrefix) ||
		strings.HasPrefix(s, ociURIScopePrefix) ||
		strings.HasPrefix(s, pkgRegistryScopePrefix) ||
		strings.HasPrefix(s, pkgRegistryDashPrefix) ||
		strings.HasPrefix(s, securityAlertScopePrefix) ||
		strings.HasPrefix(s, securityAlertDashPrefix)
}

// ResolveAssetOwnerScopeID mirrors the SQL owner_scope_id attribution rule
// (#11943 Stage 1): asset scopes attribute to themselves; vuln-intel:// scopes
// resolve unambiguously to git-repository-scope:<repository_id> when
// repository_id is non-empty; unresolved legacy vuln-intel:// rows and
// non-asset scopes return "" so zero cross-tenant leakage occurs.
func ResolveAssetOwnerScopeID(scopeID, repositoryID string) string {
	s := strings.TrimSpace(scopeID)
	if IsAssetDirtyTriggerScope(s) {
		return s
	}
	if strings.HasPrefix(s, vulnIntelScopePrefix) {
		repo := strings.TrimSpace(repositoryID)
		if repo == "" {
			return ""
		}
		if strings.HasPrefix(repo, scope.GitRepositoryScopePrefix) {
			return repo
		}
		return scope.GitRepositoryScopePrefix + repo
	}
	return ""
}

// emitShadowAssetDirtyTriggers records dark/shadow coalesced dirty triggers
// for asset-scoped holders when a vuln-intel:// impact pass fans out (#11943
// Stage 1). It is strictly non-blocking: errors are logged and counted without
// affecting existing supports writes or holder fan-out.
func (h SupplyChainImpactHandler) emitShadowAssetDirtyTriggers(
	ctx context.Context,
	intent reducercontract.Intent,
	holders []string,
	cause string,
) {
	if h.AssetDirtyTriggers == nil || !strings.HasPrefix(strings.TrimSpace(intent.ScopeID), vulnIntelScopePrefix) {
		return
	}
	if len(holders) == 0 {
		return
	}
	seen := make(map[string]struct{}, len(holders))
	assets := make([]string, 0, len(holders))
	for _, holder := range holders {
		trimmed := strings.TrimSpace(holder)
		if !IsAssetDirtyTriggerScope(trimmed) {
			continue
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		assets = append(assets, trimmed)
	}
	if len(assets) == 0 {
		return
	}
	sort.Strings(assets)
	triggers := make([]AssetDirtyTrigger, len(assets))
	for i, asset := range assets {
		triggers[i] = AssetDirtyTrigger{
			AssetScopeID:  asset,
			TriggerReason: cause,
			SourceScopeID: intent.ScopeID,
		}
	}
	// SupplyChainImpactAssetDirtyTriggerStore owns enqueue/coalesced/error OTel
	// counters; the shadow handler only logs on failure so errors are not double-counted.
	if _, _, err := h.AssetDirtyTriggers.EnqueueAssetDirtyTriggers(ctx, triggers); err != nil {
		if h.Logger != nil {
			h.Logger.WarnContext(ctx, "supply chain impact shadow asset dirty trigger enqueue failed",
				"source_scope_id", intent.ScopeID,
				"trigger_count", len(triggers),
				"cause", cause,
				"error", err,
			)
		}
	}
}
