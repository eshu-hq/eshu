// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ifa

import (
	"path/filepath"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/tools/internal/ifa/familyodu"
	synthgcp "github.com/eshu-hq/eshu/go/tools/internal/synth/gcp"
)

func loadCassetteEnvelopes(t *testing.T, path string) []facts.Envelope {
	t.Helper()
	out, err := familyodu.LoadCassetteEnvelopes(path)
	if err != nil {
		t.Fatalf("%v", err)
	}
	return out
}

// TestIFALiveMatrixGenerationIDsAreUniqueAcrossScopes pins the database
// contract behind ingestion_scopes_active_generation_idx: every non-null
// active generation ID is globally unique, even when different fixture scopes
// are driven into the same live stack.
func TestIFALiveMatrixGenerationIDsAreUniqueAcrossScopes(t *testing.T) {
	t.Parallel()
	repoRoot := repoRootDir(t)
	fixturePaths := []string{
		"testdata/cassettes/sqlrelationships/ifa-sql-family.json",
		"testdata/cassettes/sqlrelationships/ifa-sql-family-delta.json",
		CodeCallFamilyCassettePath,
		DocumentationFamilyCassettePath,
		RationaleFamilyCassetteRelPath,
		RationaleFamilyDeltaCassetteRelPath,
		// The cloud_resource family cassette carries one scope per provider
		// (AWS, GCP, Azure) and each scope needs its own generation id:
		// scope_generations' PRIMARY KEY admits one row per id, so a shared
		// id leaves all but one scope without a delta baseline (#8358).
		cloudResourceFamilyCassettePath,
	}

	// A duplicate entry is the fail-open mode this list is prone to: two entries
	// naming the same cassette re-register one generation/scope pair, so the
	// family that was displaced drops out of the proof below while the test
	// still reports green. Caught here rather than trusted, because reading the
	// paths from consts does not prevent one const's VALUE from being pointed
	// at another's (#6053).
	seenPath := map[string]int{}
	for i, fixturePath := range fixturePaths {
		if prior, exists := seenPath[fixturePath]; exists {
			t.Fatalf("fixture list entries %d and %d both name %q; a duplicate silently drops the displaced family from this proof",
				prior, i, fixturePath)
		}
		seenPath[fixturePath] = i
	}

	generationScopes := map[string]string{}
	checkEnvelopes := func(label string, envelopes []facts.Envelope) {
		if len(envelopes) == 0 {
			t.Fatalf("live fixture %q contains no facts", label)
		}
		for _, envelope := range envelopes {
			if envelope.ScopeID == "" || envelope.GenerationID == "" {
				t.Fatalf("live fixture %q contains a blank scope/generation coordinate", label)
			}
			if priorScope, exists := generationScopes[envelope.GenerationID]; exists && priorScope != envelope.ScopeID {
				t.Fatalf("live generation ID %q belongs to both %q and %q; ingestion_scopes_active_generation_idx permits only one active scope",
					envelope.GenerationID, priorScope, envelope.ScopeID)
			}
			generationScopes[envelope.GenerationID] = envelope.ScopeID
		}
	}

	gcpEnvelopes, err := synthgcp.DemoOrgFactEnvelopes(synthgcp.DefaultDemoOrgProfile())
	if err != nil {
		t.Fatalf("synth/gcp.DemoOrgFactEnvelopes: %v", err)
	}
	checkEnvelopes("synth/gcp:demo-org", gcpEnvelopes)

	for _, fixturePath := range fixturePaths {
		checkEnvelopes(fixturePath, loadCassetteEnvelopes(t, filepath.Join(repoRoot, fixturePath)))
	}
}
