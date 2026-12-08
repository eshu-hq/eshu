// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"github.com/eshu-hq/eshu/go/internal/status/shared"
)

type RuntimeStatusJSON struct {
	InstanceID            string   `json:"instance_id"`
	CollectorKind         string   `json:"collector_kind"`
	Mode                  string   `json:"mode,omitempty"`
	RuntimeMode           string   `json:"runtime_mode"`
	StatusCategory        string   `json:"status_category"`
	CoordinatorRegistered bool     `json:"coordinator_registered"`
	Enabled               bool     `json:"enabled"`
	Bootstrap             bool     `json:"bootstrap"`
	ClaimsEnabled         bool     `json:"claims_enabled"`
	DisplayName           string   `json:"display_name,omitempty"`
	Health                string   `json:"health,omitempty"`
	EvidenceSources       []string `json:"evidence_sources"`
	SourceSystems         []string `json:"source_systems,omitempty"`
	ObservationCount      int      `json:"observation_count,omitempty"`
	LastObservedAt        string   `json:"last_observed_at,omitempty"`
	UpdatedAt             string   `json:"updated_at,omitempty"`
	DeactivatedAt         string   `json:"deactivated_at,omitempty"`
	Detail                string   `json:"detail,omitempty"`
	// LastFailureClass and LastFailureOperation are bounded tokens for the
	// newest unresolved terminal fetch failure; LastFailureTerminal and
	// LastFailureAt accompany them. All are omitted when no such failure exists.
	LastFailureClass     string `json:"last_failure_class,omitempty"`
	LastFailureOperation string `json:"last_failure_operation,omitempty"`
	LastFailureTerminal  bool   `json:"last_failure_terminal,omitempty"`
	LastFailureAt        string `json:"last_failure_at,omitempty"`
	// AcknowledgedFailure describes an operator-acknowledged terminal failure
	// (#8830); omitted when there is none. The operator's reason is never in it.
	AcknowledgedFailure *AcknowledgedFailureJSON `json:"acknowledged_failure,omitempty"`
	DeniedServices      []string                 `json:"denied_services,omitempty"`
	SkippedServices     []string                 `json:"skipped_services,omitempty"`
	WarningCount        int                      `json:"warning_count,omitempty"`
	WarningsTruncated   bool                     `json:"warnings_truncated,omitempty"`
}

func RuntimeStatusesJSON(rows []RuntimeStatus) []RuntimeStatusJSON {
	projected := make([]RuntimeStatusJSON, 0, len(rows))
	for _, row := range rows {
		projected = append(projected, RuntimeStatusJSON{
			InstanceID:            row.InstanceID,
			CollectorKind:         row.CollectorKind,
			Mode:                  row.Mode,
			RuntimeMode:           row.RuntimeMode,
			StatusCategory:        row.StatusCategory,
			CoordinatorRegistered: row.CoordinatorRegistered,
			Enabled:               row.Enabled,
			Bootstrap:             row.Bootstrap,
			ClaimsEnabled:         row.ClaimsEnabled,
			DisplayName:           row.DisplayName,
			Health:                row.Health,
			EvidenceSources:       row.EvidenceSources,
			SourceSystems:         row.SourceSystems,
			ObservationCount:      row.ObservationCount,
			LastObservedAt:        shared.NullableRFC3339Value(row.LastObservedAt),
			UpdatedAt:             shared.NullableRFC3339Value(row.UpdatedAt),
			DeactivatedAt:         shared.NullableRFC3339Value(row.DeactivatedAt),
			Detail:                row.Detail,
			LastFailureClass:      row.LastFailureClass,
			LastFailureOperation:  row.LastFailureOperation,
			LastFailureTerminal:   row.LastFailureTerminal,
			LastFailureAt:         shared.NullableRFC3339Value(row.LastFailureAt),
			AcknowledgedFailure:   acknowledgedFailureJSON(row.AcknowledgedFailure),
			DeniedServices:        row.DeniedServices,
			SkippedServices:       row.SkippedServices,
			WarningCount:          row.WarningCount,
			WarningsTruncated:     row.WarningsTruncated,
		})
	}
	return projected
}

// AcknowledgedFailureJSON is the wire shape of an AcknowledgedFailure.
type AcknowledgedFailureJSON struct {
	FailureClass     string `json:"failure_class"`
	FailureOperation string `json:"failure_operation"`
	FailedAt         string `json:"failed_at,omitempty"`
	AcknowledgedAt   string `json:"acknowledged_at,omitempty"`
}

func acknowledgedFailureJSON(failure *AcknowledgedFailure) *AcknowledgedFailureJSON {
	if failure == nil {
		return nil
	}
	return &AcknowledgedFailureJSON{
		FailureClass:     failure.FailureClass,
		FailureOperation: failure.FailureOperation,
		FailedAt:         shared.NullableRFC3339Value(failure.FailedAt),
		AcknowledgedAt:   shared.NullableRFC3339Value(failure.AcknowledgedAt),
	}
}
