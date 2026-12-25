// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package capture

import (
	"os"
	"strings"
	"testing"
)

// backendDivergenceAllowlistPath is the divergence allowlist pinned to the
// current allowlist contract.
const backendDivergenceAllowlistPath = "../../../../specs/backend-divergence-allowlist.v1.yaml"

const allowlistEntryCount = 141

func loadBackendDivergenceAllowlist(t *testing.T) *Allowlist {
	t.Helper()
	raw, err := os.ReadFile(backendDivergenceAllowlistPath)
	if err != nil {
		t.Fatalf("read %s: %v", backendDivergenceAllowlistPath, err)
	}
	allow, err := ParseAllowlist(raw)
	if err != nil {
		t.Fatalf("ParseAllowlist(%s): %v", backendDivergenceAllowlistPath, err)
	}
	return allow
}

// TestAllowlistEntryCountPin keeps the allowlist's size deliberate:
// every added or removed entry updates this pin in the same change.
func TestAllowlistEntryCountPin(t *testing.T) {
	t.Parallel()
	allow := loadBackendDivergenceAllowlist(t)
	if len(allow.entries) != allowlistEntryCount {
		t.Fatalf("allowlist entries = %d, want %d (update the pin with the deliberate add/remove)",
			len(allow.entries), allowlistEntryCount)
	}
}

// TestAllowlistCarriesNoIDOrUIDAnchor pins the stale shape out: no refreshed
// entry may carry an unindexed id-OR-uid predicate.
func TestAllowlistCarriesNoIDOrUIDAnchor(t *testing.T) {
	t.Parallel()
	allow := loadBackendDivergenceAllowlist(t)
	anchors := []string{
		"OR source.uid = $entity_id",
		"OR target.uid = $entity_id",
		"OR class.uid = $entity_id",
		"OR e.uid = $entity_id",
		"OR start.uid = $start_entity_id",
		"OR end.uid = $end_entity_id",
	}
	for i, entry := range allow.entries {
		for _, anchor := range anchors {
			if strings.Contains(entry.Statement, anchor) {
				t.Errorf("entry %d still carries the pre-#7057 anchor %q; refresh it to the current builder text", i, anchor)
			}
		}
	}
}
