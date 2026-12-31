// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package canonical

import (
	"testing"

	"github.com/eshu-hq/eshu-sdk/factschema/fixturepack"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestOCIRegistryCassetteDecodesCleanlyThroughSeam is the durable guard against
// the stale-payload regression the Wave 4b typed-payload migration surfaced:
// OCI registry facts emitted by the satellite collector
// (eshu-collector-oci-registry) must decode cleanly through the projector's
// typed factschema seam. A payload whose optional field carries a shape the
// typed struct cannot decode (the historical bug: manifest "layers": 12 as an
// int, where the collector emits a descriptor array) dead-letters the whole
// fact through the projector's per-fact quarantine, producing ZERO manifest
// nodes.
//
// This test closes that gap without Docker: it loads the pinned contract
// payloads from factschema/fixturepack, feeds each oci fact through the SAME
// ExtractOCIRegistryRows path the projector runs, and asserts that (a) no
// valid fact is quarantined as input_invalid, and (b) every consumed oci kind
// materializes its canonical row.
func TestOCIRegistryCassetteDecodesCleanlyThroughSeam(t *testing.T) {
	t.Parallel()

	envelopes := loadOCIFixturePackEnvelopes(t)
	if len(envelopes) == 0 {
		t.Fatal("fixturepack carried no oci_registry facts; the projector would project nothing")
	}

	mat := &CanonicalMaterialization{}
	quarantined := ExtractOCIRegistryRows(mat, envelopes)

	if len(quarantined) != 0 {
		for _, q := range quarantined {
			t.Errorf("fixturepack fact %s (%s) quarantined as input_invalid on field %q; payload drifted from the current typed factschema seam", q.FactID, q.FactKind, q.Field)
		}
		t.FailNow()
	}

	if len(mat.OCIRegistryRepositories) == 0 {
		t.Error("repository fact did not materialize an OCIRegistryRepository row")
	}
	if len(mat.OCIImageManifests) == 0 {
		t.Error("image_manifest fact did not materialize an OCIImageManifest row")
	}
}

// loadOCIFixturePackEnvelopes builds facts.Envelope values for the OCI registry
// kinds consumed by ExtractOCIRegistryRows from the versioned
// factschema/fixturepack valid payloads.
func loadOCIFixturePackEnvelopes(t *testing.T) []facts.Envelope {
	t.Helper()

	kinds := []string{
		"oci_registry.repository",
		"oci_registry.image_manifest",
		"oci_registry.image_tag_observation",
	}
	envelopes := make([]facts.Envelope, 0, len(kinds))
	for i, kind := range kinds {
		payload, ok := fixturepack.ValidPayload(kind)
		if !ok {
			t.Fatalf("fixturepack missing valid payload for %q", kind)
		}
		envelopes = append(envelopes, facts.Envelope{
			FactID:        ociCassetteFactID(kind, i),
			ScopeID:       "oci_registry:ghcr.io:eshu-hq:supply-chain-demo",
			GenerationID:  "fixturepack-oci-gen1",
			FactKind:      kind,
			SchemaVersion: "1.0.0",
			StableFactKey: "fixturepack:" + kind,
			Payload:       payload,
		})
	}
	return envelopes
}

// ociCassetteFactID synthesizes a stable, unique fact id for a fixture fact so
// a quarantine message can name the offending fact deterministically.
func ociCassetteFactID(factKind string, index int) string {
	return "fixture:" + factKind + ":" + string(rune('0'+index)) // #nosec G115 -- index is the fact position within the 3-item OCI fixture slice, so '0'+index stays an ASCII digit
}
