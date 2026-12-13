// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
)

// TestBuildSupplyChainImpactIndexQuarantinesMalformedSBOMComponent proves the
// supply_chain_impact index decodes sbom.component through the typed contract
// seam (#12257). A component missing its required document_id, or carrying a
// non-string purl, is quarantined as a per-fact input_invalid dead letter
// instead of entering the index with a blank or stringified identity, while a
// valid sibling component in the same batch still indexes.
func TestBuildSupplyChainImpactIndexQuarantinesMalformedSBOMComponent(t *testing.T) {
	t.Parallel()

	missingDocument := facts.Envelope{
		FactID:        "component-missing-document",
		FactKind:      chain.SBOMComponentFactKind,
		SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"purl": "pkg:npm/left-pad@1.3.0",
		},
	}
	numericPURL := facts.Envelope{
		FactID:        "component-numeric-purl",
		FactKind:      chain.SBOMComponentFactKind,
		SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"document_id": "doc-1",
			"purl":        12345,
		},
	}
	valid := facts.Envelope{
		FactID:        "component-valid",
		FactKind:      chain.SBOMComponentFactKind,
		SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"document_id": " doc-1 ",
			"purl":        " pkg:npm/lodash@4.17.21 ",
		},
	}

	index, quarantined, err := buildSupplyChainImpactIndexWithQuarantine(
		[]facts.Envelope{missingDocument, numericPURL, valid},
	)
	if err != nil {
		t.Fatalf("buildSupplyChainImpactIndexWithQuarantine() error = %v, want nil", err)
	}

	gotQuarantined := map[string]bool{}
	for _, q := range quarantined {
		gotQuarantined[q.FactID] = true
	}
	for _, want := range []string{missingDocument.FactID, numericPURL.FactID} {
		if !gotQuarantined[want] {
			t.Errorf("quarantined = %#v, want fact %q quarantined", quarantined, want)
		}
	}
	if gotQuarantined[valid.FactID] {
		t.Fatalf("valid component %q quarantined, want indexed", valid.FactID)
	}

	if len(index.components) != 1 {
		t.Fatalf("index.components = %#v, want only the valid component", index.components)
	}
	got := index.components[0]
	if got.FactID != valid.FactID || got.DocumentID != "doc-1" || got.PURL != "pkg:npm/lodash@4.17.21" {
		t.Fatalf("indexed component = %#v, want trimmed doc-1 lodash component", got)
	}
	if got.PackageID == "" || got.Version != "4.17.21" {
		t.Fatalf("indexed component identity = %#v, want derived package id and purl version", got)
	}
}

// TestSBOMComponentWildcardProductCriteria proves wildcard CPE 2.3 probe
// derivation returns probes only when decoding succeeds and the component has
// a concrete, non-conflicting effective version.
func TestSBOMComponentWildcardProductCriteria(t *testing.T) {
	t.Parallel()

	const concreteCPE = "cpe:2.3:a:openssl:openssl:3.0.12:*:*:*:*:*:*:*"
	const wildcardCPE = "cpe:2.3:a:openssl:openssl:*:*:*:*:*:*:*:*"
	const wantWildcard = "cpe:2.3:a:openssl:openssl:*:*:*:*:*:*:*:*"

	cases := []struct {
		name     string
		payload  map[string]any
		wantNone bool
	}{
		{
			name: "valid concrete version returns wildcard probe",
			payload: map[string]any{
				"document_id": "doc-1",
				"cpe":         concreteCPE,
				"version":     "3.0.12",
			},
			wantNone: false,
		},
		{
			name: "decode error returns nil",
			payload: map[string]any{
				"cpe":     concreteCPE,
				"version": "3.0.12",
			},
			wantNone: true,
		},
		{
			name: "conflicting payload and purl versions fail closed",
			payload: map[string]any{
				"document_id": "doc-1",
				"cpe":         wildcardCPE,
				"version":     "3.0.12",
				"purl":        "pkg:generic/openssl@3.0.13",
			},
			wantNone: true,
		},
		{
			name: "empty effective version returns nil",
			payload: map[string]any{
				"document_id": "doc-1",
				"cpe":         wildcardCPE,
			},
			wantNone: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := facts.Envelope{
				FactID:        "sbom-wildcard-" + tc.name,
				FactKind:      chain.SBOMComponentFactKind,
				SchemaVersion: "1.0.0",
				Payload:       tc.payload,
			}
			got := sbomComponentWildcardProductCriteria(env)
			if tc.wantNone {
				if len(got) != 0 {
					t.Fatalf("sbomComponentWildcardProductCriteria() = %v, want nil", got)
				}
				return
			}
			if len(got) != 1 || got[0] != wantWildcard {
				t.Fatalf("sbomComponentWildcardProductCriteria() = %v, want [%q]", got, wantWildcard)
			}
		})
	}
}
