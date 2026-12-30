// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossplane

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestExtractCrossplaneSatisfiedByEdgeRowsSortIsTotalAndDeterministic pins
// every comparator key of the row sort in ExtractCrossplaneSatisfiedByEdgeRows:
// rel_type first, then claim_uid, then xrd_uid. Each key's order deliberately
// opposes the next key's order, so a comparator that skips or inverts any one
// key produces a visibly different row order (issue #13461 mutation gate).
func TestExtractCrossplaneSatisfiedByEdgeRowsSortIsTotalAndDeterministic(t *testing.T) {
	t.Parallel()

	xrdDB := crossplaneContentEntityEnvelope("xrd:z-db", crossplaneEntityTypeXRD, map[string]any{
		"group": "database.example.org", "kind": "XPostgreSQL", "claim_kind": "PostgreSQL",
	})
	xrdCache := crossplaneContentEntityEnvelope("xrd:a-cache", crossplaneEntityTypeXRD, map[string]any{
		"group": "cache.example.org", "kind": "XRedis", "claim_kind": "Redis",
	})
	// Claims are listed in reverse claim_uid order, and each claim's XRD uid
	// opposes its claim_uid order (a-claim -> xrd:z-db, z-claim -> xrd:a-cache),
	// so neither insertion order nor an xrd_uid-only sort matches the contract.
	zClaim := crossplaneContentEntityEnvelope("z-claim", crossplaneEntityTypeK8sResource, map[string]any{
		"api_version": "cache.example.org/v1", "kind": "Redis",
	})
	dupClaimDB := crossplaneContentEntityEnvelope("dup-claim", crossplaneEntityTypeK8sResource, map[string]any{
		"api_version": "database.example.org/v1", "kind": "PostgreSQL",
	})
	aClaim := crossplaneContentEntityEnvelope("a-claim", crossplaneEntityTypeK8sResource, map[string]any{
		"api_version": "database.example.org/v1", "kind": "PostgreSQL",
	})
	// Same claim_uid as dupClaimDB but resolving to the other XRD: only the
	// xrd_uid tiebreak can order the two dup-claim rows.
	dupClaimCache := crossplaneContentEntityEnvelope("dup-claim", crossplaneEntityTypeK8sResource, map[string]any{
		"api_version": "cache.example.org/v1", "kind": "Redis",
	})
	// The Composition's claim_uid sorts after every Claim's, so only the
	// rel_type key (IMPLEMENTS < SATISFIED_BY) can put it first.
	zzComposition := crossplaneContentEntityEnvelope("zz-comp", "CrossplaneComposition", map[string]any{
		"composite_api_version": "database.example.org/v1", "composite_kind": "XPostgreSQL",
	})

	rows, tally, err := ExtractCrossplaneSatisfiedByEdgeRows([]facts.Envelope{
		xrdDB, xrdCache, zClaim, dupClaimDB, aClaim, dupClaimCache, zzComposition,
	})
	if err != nil {
		t.Fatalf("ExtractCrossplaneSatisfiedByEdgeRows() error = %v", err)
	}
	got := make([]string, 0, len(rows))
	for _, row := range rows {
		got = append(got, row["rel_type"].(string)+":"+row["claim_uid"].(string)+"->"+row["xrd_uid"].(string))
	}
	want := []string{
		"IMPLEMENTS:zz-comp->xrd:z-db",
		"SATISFIED_BY:a-claim->xrd:z-db",
		"SATISFIED_BY:dup-claim->xrd:a-cache",
		"SATISFIED_BY:dup-claim->xrd:z-db",
		"SATISFIED_BY:z-claim->xrd:a-cache",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("sorted rows = %v, want %v", got, want)
	}
	if tally.totalMaterialized() != 5 || tally.ambiguousSkipped != 0 {
		t.Fatalf("tally materialized = %v ambiguous = %d, want 5 materialized and 0 ambiguous",
			tally.materialized, tally.ambiguousSkipped)
	}
}

// TestCrossplaneCompositionCandidateFromPayloadRejectsMissingIdentity pins the
// fail-closed identity checks of crossplaneCompositionCandidateFromPayload
// directly: an empty entity_id, an empty composite_kind, and a core-group
// composite_api_version (no "/") must each exclude the row. These cases are
// unobservable through ExtractCrossplaneSatisfiedByEdgeRows alone, because an
// empty group or kind can never equal an XRD join key there either
// (issue #13461 mutation gate).
func TestCrossplaneCompositionCandidateFromPayloadRejectsMissingIdentity(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		entityID string
		metadata map[string]any
	}{
		{
			name:     "empty entity_id",
			entityID: "",
			metadata: map[string]any{
				"composite_api_version": "database.example.org/v1", "composite_kind": "XPostgreSQL",
			},
		},
		{
			name:     "empty composite_kind",
			entityID: "comp:no-kind",
			metadata: map[string]any{
				"composite_api_version": "database.example.org/v1", "composite_kind": "",
			},
		},
		{
			name:     "core-group composite_api_version without slash",
			entityID: "comp:core",
			metadata: map[string]any{
				"composite_api_version": "v1", "composite_kind": "XPostgreSQL",
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			payload := crossplaneContentEntityEnvelope(tc.entityID, "CrossplaneComposition", tc.metadata).Payload
			candidate, ok := crossplaneCompositionCandidateFromPayload(payload)
			if ok {
				t.Fatalf("crossplaneCompositionCandidateFromPayload(%s) = %+v, true; want rejected", tc.name, candidate)
			}
			if candidate != (crossplaneCompositionCandidate{}) {
				t.Fatalf("rejected candidate = %+v, want zero value", candidate)
			}
		})
	}

	payload := crossplaneContentEntityEnvelope("comp:valid", "CrossplaneComposition", map[string]any{
		"composite_api_version": "database.example.org/v1alpha1", "composite_kind": "XPostgreSQL",
	}).Payload
	candidate, ok := crossplaneCompositionCandidateFromPayload(payload)
	if !ok {
		t.Fatal("crossplaneCompositionCandidateFromPayload(valid) rejected a complete identity")
	}
	if want := (crossplaneCompositionCandidate{uid: "comp:valid", group: "database.example.org", kind: "XPostgreSQL"}); candidate != want {
		t.Fatalf("candidate = %+v, want %+v", candidate, want)
	}
}
