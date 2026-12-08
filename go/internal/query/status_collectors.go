// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/status/collector"
)

func collectorRuntimeStatusesToSlice(rows []collector.RuntimeStatus) []map[string]any {
	collectors := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		collectors = append(collectors, collectorRuntimeStatusToMap(row))
	}
	return collectors
}

func collectorRuntimeStatusToMap(row collector.RuntimeStatus) map[string]any {
	result := map[string]any{
		"instance_id":            row.InstanceID,
		"collector_kind":         row.CollectorKind,
		"mode":                   row.Mode,
		"runtime_mode":           row.RuntimeMode,
		"status_category":        row.StatusCategory,
		"coordinator_registered": row.CoordinatorRegistered,
		"enabled":                row.Enabled,
		"bootstrap":              row.Bootstrap,
		"claims_enabled":         row.ClaimsEnabled,
		"display_name":           row.DisplayName,
		"health":                 row.Health,
		"evidence_sources":       row.EvidenceSources,
		"source_systems":         row.SourceSystems,
		"observation_count":      row.ObservationCount,
		"last_observed_at":       nullableRFC3339(row.LastObservedAt),
		"updated_at":             nullableRFC3339(row.UpdatedAt),
		"deactivated_at":         nullableRFC3339(row.DeactivatedAt),
		"detail":                 row.Detail,
	}
	if row.LastFailureTerminal {
		// Bounded class and operation tokens only; the failure message and
		// provider status code never reach this payload (#8803).
		result["last_failure_class"] = row.LastFailureClass
		result["last_failure_operation"] = row.LastFailureOperation
		result["last_failure_terminal"] = true
		result["last_failure_at"] = nullableRFC3339(row.LastFailureAt)
	}
	if row.AcknowledgedFailure != nil {
		// An operator acknowledged a terminal failure (#8830). Bounded tokens
		// and times only; the operator's reason is admin-only and never here.
		result["acknowledged_failure"] = map[string]any{
			"failure_class":     row.AcknowledgedFailure.FailureClass,
			"failure_operation": row.AcknowledgedFailure.FailureOperation,
			"failed_at":         nullableRFC3339(row.AcknowledgedFailure.FailedAt),
			"acknowledged_at":   nullableRFC3339(row.AcknowledgedFailure.AcknowledgedAt),
		}
	}
	if len(row.DeniedServices) > 0 {
		result["denied_services"] = row.DeniedServices
	}
	if len(row.SkippedServices) > 0 {
		result["skipped_services"] = row.SkippedServices
	}
	if row.WarningCount > 0 {
		result["warning_count"] = row.WarningCount
	}
	if row.WarningsTruncated {
		result["warnings_truncated"] = true
	}
	return result
}

func scopedCollectorRuntimeStatusesToSlice(rows []collector.RuntimeStatus) []map[string]any {
	type aggregate struct {
		collectorKind              string
		runtimeMode                string
		statusCategory             string
		health                     string
		collectorCount             int
		coordinatorRegisteredCount int
		enabledCount               int
		bootstrapCount             int
		claimsEnabledCount         int
		observationCount           int
		warningCount               int
		warningsTruncated          bool
		lastObservedAt             time.Time
		updatedAt                  time.Time
		evidenceSources            map[string]struct{}
		deniedServices             map[string]struct{}
		skippedServices            map[string]struct{}
	}

	aggregates := map[string]*aggregate{}
	for _, row := range rows {
		key := strings.Join([]string{row.CollectorKind, row.RuntimeMode, row.StatusCategory, row.Health}, "\x00")
		current := aggregates[key]
		if current == nil {
			current = &aggregate{
				collectorKind:   row.CollectorKind,
				runtimeMode:     row.RuntimeMode,
				statusCategory:  row.StatusCategory,
				health:          row.Health,
				evidenceSources: map[string]struct{}{},
				deniedServices:  map[string]struct{}{},
				skippedServices: map[string]struct{}{},
			}
			aggregates[key] = current
		}
		current.collectorCount++
		if row.CoordinatorRegistered {
			current.coordinatorRegisteredCount++
		}
		if row.Enabled {
			current.enabledCount++
		}
		if row.Bootstrap {
			current.bootstrapCount++
		}
		if row.ClaimsEnabled {
			current.claimsEnabledCount++
		}
		current.observationCount += row.ObservationCount
		current.warningCount += row.WarningCount
		current.warningsTruncated = current.warningsTruncated || row.WarningsTruncated
		if row.LastObservedAt.After(current.lastObservedAt) {
			current.lastObservedAt = row.LastObservedAt
		}
		if row.UpdatedAt.After(current.updatedAt) {
			current.updatedAt = row.UpdatedAt
		}
		for _, source := range row.EvidenceSources {
			if source = strings.TrimSpace(source); source != "" {
				current.evidenceSources[source] = struct{}{}
			}
		}
		for _, svc := range row.DeniedServices {
			if svc = strings.TrimSpace(svc); svc != "" {
				current.deniedServices[svc] = struct{}{}
			}
		}
		for _, svc := range row.SkippedServices {
			if svc = strings.TrimSpace(svc); svc != "" {
				current.skippedServices[svc] = struct{}{}
			}
		}
	}

	keys := make([]string, 0, len(aggregates))
	for key := range aggregates {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	collectors := make([]map[string]any, 0, len(keys))
	for _, key := range keys {
		row := aggregates[key]
		entry := map[string]any{
			"collector_kind":               row.collectorKind,
			"runtime_mode":                 row.runtimeMode,
			"status_category":              row.statusCategory,
			"health":                       row.health,
			"collector_count":              row.collectorCount,
			"coordinator_registered_count": row.coordinatorRegisteredCount,
			"enabled_count":                row.enabledCount,
			"bootstrap_count":              row.bootstrapCount,
			"claims_enabled_count":         row.claimsEnabledCount,
			"evidence_sources":             sortedStringSetKeys(row.evidenceSources),
			"observation_count":            row.observationCount,
			"last_observed_at":             nullableRFC3339(row.lastObservedAt),
			"updated_at":                   nullableRFC3339(row.updatedAt),
		}
		if len(row.deniedServices) > 0 {
			entry["denied_services"] = sortedStringSetKeys(row.deniedServices)
		}
		if len(row.skippedServices) > 0 {
			entry["skipped_services"] = sortedStringSetKeys(row.skippedServices)
		}
		if row.warningCount > 0 {
			entry["warning_count"] = row.warningCount
		}
		if row.warningsTruncated {
			entry["warnings_truncated"] = true
		}
		collectors = append(collectors, entry)
	}
	return collectors
}

func sortedStringSetKeys(values map[string]struct{}) []string {
	result := make([]string, 0, len(values))
	for value := range values {
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}

func collectorRuntimeUpdatedAt(rows []collector.RuntimeStatus) any {
	var latest time.Time
	for _, row := range rows {
		if row.UpdatedAt.After(latest) {
			latest = row.UpdatedAt
		}
	}
	return nullableRFC3339(latest)
}
