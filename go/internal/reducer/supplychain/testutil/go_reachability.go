// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testutil

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
)

// GoAffectedPackageEnvelopeWithRange builds a Go OSV affected-package envelope with an explicit version range.
func GoAffectedPackageEnvelopeWithRange(
	t *testing.T,
	osvID, modulePath string,
	affectedRanges []map[string]any,
	fixedVersions []string,
) facts.Envelope {
	t.Helper()
	payload := map[string]any{
		"advisory_id":  osvID,
		"cve_id":       osvID,
		"ecosystem":    "go",
		"package_name": modulePath,
		"module_path":  modulePath,
	}
	if len(affectedRanges) > 0 {
		ranges := make([]any, 0, len(affectedRanges))
		for _, r := range affectedRanges {
			rng := map[string]any{"type": r["type"]}
			if events, ok := r["events"].([]map[string]any); ok {
				eventsAny := make([]any, 0, len(events))
				for _, event := range events {
					eventsAny = append(eventsAny, map[string]any(event))
				}
				rng["events"] = eventsAny
			}
			ranges = append(ranges, rng)
		}
		payload["affected_ranges"] = ranges
	}
	if len(fixedVersions) > 0 {
		payload["fixed_versions"] = fixedVersions
	}
	return facts.Envelope{
		FactID:        facts.StableID(chain.VulnerabilityAffectedPackageFactKind, map[string]any{"osv": osvID, "module": modulePath}),
		FactKind:      chain.VulnerabilityAffectedPackageFactKind,
		SchemaVersion: chain.VulnerabilityIntelligenceSchemaVersionV1,
		Payload:       payload,
	}
}
