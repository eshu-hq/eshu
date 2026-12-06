// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"slices"
	"sort"
	"time"
)

// RetiredInstance captures non-blocking historical metadata for a disabled or
// deactivated collector instance coexisting with at least one active instance
// of the same collector family (#12218).
type RetiredInstance struct {
	// InstanceID identifies the disabled or deactivated collector instance.
	InstanceID string
	// DeactivatedAt is when reconciliation deactivated the instance, if set.
	DeactivatedAt time.Time
	// LastObservedAt is the newest historical observation timestamp, if any.
	LastObservedAt time.Time
	// UpdatedAt is the newest update timestamp for the retired registration.
	UpdatedAt time.Time
}

// FamilyProof collapses per-instance PromotionProof rows to one authoritative
// family-level readiness verdict per collector_kind (#12218). Active
// (non-disabled) instances determine the family's promotion verdict and
// runtime fields; PromotionDisabled is reported only when every configured
// instance for the family is disabled or deactivated. Disabled sibling
// instances alongside active instances are surfaced separately in
// RetiredDisabledInstances as non-blocking historical metadata.
type FamilyProof struct {
	// CollectorKind is the durable collector family identifier.
	CollectorKind string
	// DisplayName is the operator-facing family label.
	DisplayName string
	// PromotionState is the derived promotion verdict (implemented, gated, ...).
	PromotionState string
	// Health is the underlying runtime health, empty when no instance exists.
	Health string
	// ClaimState describes how the family executes (claim_driven, direct, ...).
	ClaimState string
	// ReducerReadback reports whether reducer-projected evidence is available.
	ReducerReadback string
	// LastObservedAt is the newest proof-artifact observation timestamp across
	// the authoritative instances for this family.
	LastObservedAt time.Time
	// TelemetryHandles lists stable metric and span names for diagnosis.
	TelemetryHandles []string
	// Blockers are safe, human-readable reasons the family is not implemented.
	Blockers []string
	// RetiredDisabledInstances lists disabled or deactivated sibling instances
	// coexisting with active instances of this family. Empty when the family
	// has no retired disabled siblings or when all instances are disabled.
	RetiredDisabledInstances []RetiredInstance
}

func isDisabledRuntime(row RuntimeStatus) bool {
	return row.StatusCategory == RuntimeDisabled || row.Health == "disabled"
}

func isConfiguredActiveRuntime(row RuntimeStatus) bool {
	return row.CoordinatorRegistered && !isDisabledRuntime(row)
}

func partitionFamilyRuntimeStatuses(rows []RuntimeStatus) ([]RuntimeStatus, []RuntimeStatus, bool) {
	var active []RuntimeStatus
	var disabled []RuntimeStatus
	hasConfiguredActive := false
	for _, row := range rows {
		if isDisabledRuntime(row) {
			disabled = append(disabled, row)
			continue
		}
		if isConfiguredActiveRuntime(row) {
			hasConfiguredActive = true
		}
		active = append(active, row)
	}
	return active, disabled, hasConfiguredActive
}

func retiredInstancesFromRuntime(rows []RuntimeStatus) []RetiredInstance {
	if len(rows) == 0 {
		return nil
	}
	retired := make([]RetiredInstance, 0, len(rows))
	for _, row := range rows {
		retired = append(retired, RetiredInstance{
			InstanceID:     row.InstanceID,
			DeactivatedAt:  row.DeactivatedAt,
			LastObservedAt: row.LastObservedAt,
			UpdatedAt:      row.UpdatedAt,
		})
	}
	sort.Slice(retired, func(i, j int) bool {
		return retired[i].InstanceID < retired[j].InstanceID
	})
	return retired
}

// RollupFamilyProofs collapses per-instance PromotionProof rows to one
// authoritative FamilyProof per collector_kind, sorted by CollectorKind.
//
// When a family has one or more non-unregistered active (non-disabled) proofs,
// active proofs participate in the worst-verdict rollup and LastObservedAt
// calculation; any disabled sibling proofs or pre-attached
// RetiredDisabledInstances are merged into RetiredDisabledInstances as
// non-blocking historical metadata. When zero non-unregistered active proofs
// exist and at least one disabled proof exists, disabled proofs remain
// authoritative so synthetic unregistered evidence cannot override
// PromotionDisabled.
func RollupFamilyProofs(proofs []PromotionProof) []FamilyProof {
	grouped := map[string][]PromotionProof{}
	kinds := make([]string, 0, len(proofs))
	for _, proof := range proofs {
		if _, seen := grouped[proof.CollectorKind]; !seen {
			kinds = append(kinds, proof.CollectorKind)
		}
		grouped[proof.CollectorKind] = append(grouped[proof.CollectorKind], proof)
	}
	sort.Strings(kinds)

	families := make([]FamilyProof, 0, len(kinds))
	for _, kind := range kinds {
		families = append(families, rollupOneFamily(grouped[kind]))
	}
	return families
}

func rollupOneFamily(proofs []PromotionProof) FamilyProof {
	var active []PromotionProof
	var disabled []PromotionProof
	hasNonUnregisteredActive := false
	for _, proof := range proofs {
		if proof.PromotionState == PromotionDisabled {
			disabled = append(disabled, proof)
			continue
		}
		if proof.RuntimeCategory != RuntimeUnregistered {
			hasNonUnregisteredActive = true
		}
		active = append(active, proof)
	}

	var authoritative []PromotionProof
	var retired []RetiredInstance
	switch {
	case hasNonUnregisteredActive:
		authoritative = active
		retired = mergeRetiredInstances(active, disabled)
	case len(disabled) > 0:
		authoritative = disabled
	default:
		authoritative = active
	}

	first := authoritative[0]
	family := FamilyProof{
		CollectorKind:            first.CollectorKind,
		DisplayName:              first.DisplayName,
		PromotionState:           first.PromotionState,
		Health:                   first.Health,
		ClaimState:               first.ClaimState,
		ReducerReadback:          first.ReducerReadback,
		LastObservedAt:           first.LastObservedAt,
		TelemetryHandles:         slices.Clone(first.TelemetryHandles),
		Blockers:                 slices.Clone(first.Blockers),
		RetiredDisabledInstances: retired,
	}
	for _, proof := range authoritative[1:] {
		if proof.LastObservedAt.After(family.LastObservedAt) {
			family.LastObservedAt = proof.LastObservedAt
		}
		if promotionSeverity(proof.PromotionState) > promotionSeverity(family.PromotionState) {
			// Adopt every runtime field from the worse-verdict instance so the
			// rolled-up row never reports a failed/gated family while showing
			// the claim or readback state of a healthier sibling.
			family.PromotionState = proof.PromotionState
			family.Health = proof.Health
			family.Blockers = slices.Clone(proof.Blockers)
			family.ClaimState = proof.ClaimState
			family.ReducerReadback = proof.ReducerReadback
		}
	}
	return family
}

func mergeRetiredInstances(active []PromotionProof, disabled []PromotionProof) []RetiredInstance {
	byID := map[string]RetiredInstance{}
	add := func(candidate RetiredInstance) {
		if candidate.InstanceID == "" {
			return
		}
		existing, ok := byID[candidate.InstanceID]
		if !ok {
			byID[candidate.InstanceID] = candidate
			return
		}
		if candidate.DeactivatedAt.After(existing.DeactivatedAt) {
			existing.DeactivatedAt = candidate.DeactivatedAt
		}
		if candidate.LastObservedAt.After(existing.LastObservedAt) {
			existing.LastObservedAt = candidate.LastObservedAt
		}
		if candidate.UpdatedAt.After(existing.UpdatedAt) {
			existing.UpdatedAt = candidate.UpdatedAt
		}
		byID[candidate.InstanceID] = existing
	}

	for _, proof := range active {
		for _, retired := range proof.RetiredDisabledInstances {
			add(retired)
		}
	}
	for _, proof := range disabled {
		add(RetiredInstance{
			InstanceID:     proof.InstanceID,
			LastObservedAt: proof.LastObservedAt,
			UpdatedAt:      proof.UpdatedAt,
		})
	}
	if len(byID) == 0 {
		return nil
	}
	out := make([]RetiredInstance, 0, len(byID))
	for _, item := range byID {
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].InstanceID < out[j].InstanceID
	})
	return out
}

// promotionSeverity ranks promotion verdicts so a family rolls up to its
// least-healthy authoritative instance. Higher is worse. Disabled instances
// are partitioned out before ranking whenever an active sibling exists.
func promotionSeverity(state string) int {
	switch state {
	case PromotionImplemented:
		return 0
	case PromotionPartial:
		return 1
	case PromotionStale:
		return 2
	case PromotionGated:
		return 3
	case PromotionDisabled:
		return 4
	case PromotionPermissionHidden:
		return 5
	case PromotionUnsupported:
		return 6
	case PromotionFailed:
		return 7
	default:
		return 1
	}
}
