// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"slices"
	"strings"
	"time"
)

// EvidenceSourceCleanScan marks an active, non-stream-dropped scope generation
// that holds zero live facts (for example, a repository with zero open security
// alerts or an empty OCI registry whose active generation persists across
// subsequent unchanged polls). Note: scope_generations does not store SDK
// ResultPartial separately, so a committed zero-fact partial generation without
// stream_dropped also surfaces with this source.
const EvidenceSourceCleanScan = "clean_scan"

// FactEvidence summarizes persisted source, reducer, or clean-scan fact
// evidence for one collector runtime without exposing source payload
// identifiers. Zero-fact active generations flow through this record with
// EvidenceSource == EvidenceSourceCleanScan, ObservationCount == 0, and
// non-zero timestamps so runtime health transitions from registered to observed
// without reporting missing evidence.
type FactEvidence struct {
	InstanceID       string
	CollectorKind    string
	EvidenceSource   string
	SourceSystems    []string
	ObservationCount int
	LastObservedAt   time.Time
	UpdatedAt        time.Time
}

func CloneFactEvidence(rows []FactEvidence) []FactEvidence {
	cloned := slices.Clone(rows)
	for i := range cloned {
		cloned[i].SourceSystems = slices.Clone(rows[i].SourceSystems)
	}
	return cloned
}

func (b *runtimeStatusBuilder) addFactEvidence(rows []FactEvidence) {
	for _, row := range rows {
		collectorKind := strings.TrimSpace(row.CollectorKind)
		if collectorKind == "" || row.ObservationCount < 0 {
			continue
		}
		evidenceSource := strings.TrimSpace(row.EvidenceSource)
		if evidenceSource == "" {
			continue
		}
		lastObservedAt := row.LastObservedAt
		updatedAt := row.UpdatedAt
		if row.ObservationCount == 0 {
			if evidenceSource != EvidenceSourceCleanScan || (lastObservedAt.IsZero() && updatedAt.IsZero()) {
				continue
			}
			if lastObservedAt.IsZero() {
				lastObservedAt = updatedAt
			}
		}
		instanceID := strings.TrimSpace(row.InstanceID)
		if instanceID == "" {
			instanceID = b.instanceIDForCollectorKind(collectorKind)
			if row.ObservationCount == 0 && instanceID == collectorKind+"-persisted-facts" && b.hasCoordinatorInstance(collectorKind) {
				// Avoid creating a phantom unregistered row that would downgrade
				// an implemented multi-instance family when a zero-fact scope
				// lacks an instance identity (#12477).
				continue
			}
		}
		b.add(directEvidenceRuntimeStatus(
			instanceID,
			collectorKind,
			evidenceSource,
			row.SourceSystems,
			row.ObservationCount,
			"observed",
			lastObservedAt,
			updatedAt,
		))
	}
}

func (b runtimeStatusBuilder) hasCoordinatorInstance(collectorKind string) bool {
	for _, status := range b.statuses {
		if status.CollectorKind == collectorKind && status.CoordinatorRegistered {
			return true
		}
	}
	return false
}

func (b runtimeStatusBuilder) instanceIDForCollectorKind(collectorKind string) string {
	if collectorKind == "" {
		return ""
	}
	activeCoordinatorMatches := []string{}
	coordinatorMatches := []string{}
	for _, status := range b.statuses {
		if status.CollectorKind != collectorKind || !status.CoordinatorRegistered {
			continue
		}
		coordinatorMatches = append(coordinatorMatches, status.InstanceID)
		if !isDisabledRuntime(status) {
			activeCoordinatorMatches = append(activeCoordinatorMatches, status.InstanceID)
		}
	}
	if len(activeCoordinatorMatches) == 1 {
		return activeCoordinatorMatches[0]
	}
	if len(coordinatorMatches) == 1 {
		return coordinatorMatches[0]
	}
	matches := []string{}
	for _, status := range b.statuses {
		if status.CollectorKind != collectorKind {
			continue
		}
		matches = append(matches, status.InstanceID)
	}
	if len(matches) == 1 {
		return matches[0]
	}
	return collectorKind + "-persisted-facts"
}
