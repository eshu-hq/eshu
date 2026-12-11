// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/status/shared"
)

// DefaultPromotionStaleAfter is the freshness window used when the
// status render derives promotion proofs. Evidence older than this window marks
// a collector family stale so operators notice silently aging lanes.
const DefaultPromotionStaleAfter = 24 * time.Hour

type PromotionProofJSON struct {
	CollectorKind    string   `json:"collector_kind"`
	InstanceID       string   `json:"instance_id,omitempty"`
	DisplayName      string   `json:"display_name,omitempty"`
	PromotionState   string   `json:"promotion_state"`
	RuntimeCategory  string   `json:"runtime_category,omitempty"`
	Health           string   `json:"health,omitempty"`
	ClaimDriven      bool     `json:"claim_driven"`
	ClaimState       string   `json:"claim_state,omitempty"`
	SourceScope      string   `json:"source_scope,omitempty"`
	FixtureOnly      bool     `json:"fixture_only,omitempty"`
	EvidenceSources  []string `json:"evidence_sources,omitempty"`
	SourceSystems    []string `json:"source_systems,omitempty"`
	ObservationCount int      `json:"observation_count,omitempty"`
	ReducerReadback  string   `json:"reducer_readback,omitempty"`
	TelemetryHandles []string `json:"telemetry_handles,omitempty"`
	Blockers         []string `json:"blockers,omitempty"`
	LastObservedAt   string   `json:"last_observed_at,omitempty"`
	UpdatedAt        string   `json:"updated_at,omitempty"`
	// LastFailureClass, LastFailureOperation, and LastFailureAt are present only
	// when the instance has an unresolved terminal fetch failure. The class
	// and operation are bounded tokens; no failure message is ever included.
	LastFailureClass     string `json:"last_failure_class,omitempty"`
	LastFailureOperation string `json:"last_failure_operation,omitempty"`
	LastFailureAt        string `json:"last_failure_at,omitempty"`
	// AcknowledgedFailure describes an operator-acknowledged terminal failure
	// (#8830); omitted when there is none. The operator's reason is never in it.
	AcknowledgedFailure *AcknowledgedFailureJSON `json:"acknowledged_failure,omitempty"`
	// RetiredDisabledInstances lists disabled or deactivated sibling instances
	// coexisting with an active instance of the same family (#12218). Omitted
	// when none exist.
	RetiredDisabledInstances []RetiredInstanceJSON `json:"retired_disabled_instances,omitempty"`
	DeniedServices           []string              `json:"denied_services,omitempty"`
	SkippedServices          []string              `json:"skipped_services,omitempty"`
	WarningCount             int                   `json:"warning_count,omitempty"`
	WarningsTruncated        bool                  `json:"warnings_truncated,omitempty"`
}

// RetiredInstanceJSON is the wire shape of one retired disabled sibling
// instance attached to an active family's promotion proof (#12218).
type RetiredInstanceJSON struct {
	InstanceID     string `json:"instance_id"`
	DeactivatedAt  string `json:"deactivated_at,omitempty"`
	LastObservedAt string `json:"last_observed_at,omitempty"`
	UpdatedAt      string `json:"updated_at,omitempty"`
}

func PromotionProofsJSON(rows []PromotionProof) []PromotionProofJSON {
	projected := make([]PromotionProofJSON, 0, len(rows))
	for _, row := range rows {
		projected = append(projected, PromotionProofJSON{
			CollectorKind:        row.CollectorKind,
			InstanceID:           row.InstanceID,
			DisplayName:          row.DisplayName,
			PromotionState:       row.PromotionState,
			RuntimeCategory:      row.RuntimeCategory,
			Health:               row.Health,
			ClaimDriven:          row.ClaimDriven,
			ClaimState:           row.ClaimState,
			SourceScope:          row.SourceScope,
			FixtureOnly:          row.FixtureOnly,
			EvidenceSources:      row.EvidenceSources,
			SourceSystems:        row.SourceSystems,
			ObservationCount:     row.ObservationCount,
			ReducerReadback:      row.ReducerReadback,
			TelemetryHandles:     row.TelemetryHandles,
			Blockers:             row.Blockers,
			LastObservedAt:       shared.NullableRFC3339Value(row.LastObservedAt),
			UpdatedAt:            shared.NullableRFC3339Value(row.UpdatedAt),
			LastFailureClass:     row.LastFailureClass,
			LastFailureOperation: row.LastFailureOperation,
			LastFailureAt:        shared.NullableRFC3339Value(row.LastFailureAt),

			AcknowledgedFailure:      acknowledgedFailureJSON(row.AcknowledgedFailure),
			RetiredDisabledInstances: retiredInstancesJSON(row.RetiredDisabledInstances),
			DeniedServices:           row.DeniedServices,
			SkippedServices:          row.SkippedServices,
			WarningCount:             row.WarningCount,
			WarningsTruncated:        row.WarningsTruncated,
		})
	}
	return projected
}

func retiredInstancesJSON(rows []RetiredInstance) []RetiredInstanceJSON {
	if len(rows) == 0 {
		return nil
	}
	projected := make([]RetiredInstanceJSON, 0, len(rows))
	for _, row := range rows {
		projected = append(projected, RetiredInstanceJSON{
			InstanceID:     row.InstanceID,
			DeactivatedAt:  shared.NullableRFC3339Value(row.DeactivatedAt),
			LastObservedAt: shared.NullableRFC3339Value(row.LastObservedAt),
			UpdatedAt:      shared.NullableRFC3339Value(row.UpdatedAt),
		})
	}
	return projected
}

func partialHealthBlocker(row RuntimeStatus) string {
	var details []string
	if len(row.DeniedServices) > 0 {
		details = append(details, "denied services: "+strings.Join(row.DeniedServices, ", "))
	}
	if len(row.SkippedServices) > 0 {
		details = append(details, "skipped services: "+strings.Join(row.SkippedServices, ", "))
	}
	if len(details) > 0 {
		return "runtime health partial: aws_warning " + strings.Join(details, "; ")
	}
	return "runtime health partial: some work did not complete"
}

// RenderPromotionProofLines renders one compact, shareable line per
// collector promotion proof for the plain-text status surface.
func RenderPromotionProofLines(rows []PromotionProof) []string {
	if len(rows) == 0 {
		return nil
	}
	lines := []string{"Collector promotion proofs:"}
	for _, row := range rows {
		identity := row.CollectorKind
		if row.InstanceID != "" {
			identity = row.InstanceID + " kind=" + row.CollectorKind
		}
		line := fmt.Sprintf("  %s state=%s readback=%s", identity, row.PromotionState, row.ReducerReadback)
		if row.FixtureOnly {
			line += " fixture_only=true"
		}
		if len(row.Blockers) > 0 {
			line += fmt.Sprintf(" blocker=%q", row.Blockers[0])
		}
		if len(row.RetiredDisabledInstances) > 0 {
			line += fmt.Sprintf(" retired_disabled=%d", len(row.RetiredDisabledInstances))
		}
		lines = append(lines, line)
	}
	return lines
}
