// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package canonical

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
)

func TestExtractOCIRegistryRowsPreservesMultipleRepositories(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, time.December, 3, 12, 0, 0, 0, time.UTC)
	repoEnvelope := func(factID, repoPath string) facts.Envelope {
		repoID := "oci-registry://ghcr.io/" + repoPath
		return facts.Envelope{
			FactID:           factID,
			ScopeID:          "oci-registry://ghcr.io/example-org",
			GenerationID:     "oci-gen-multi",
			FactKind:         chain.OCIRegistryRepositoryFactKind,
			StableFactKey:    repoID,
			SchemaVersion:    chain.OCIRegistryRepositorySchemaVersion,
			CollectorKind:    "oci_registry",
			SourceConfidence: facts.SourceConfidenceReported,
			ObservedAt:       observedAt,
			Payload: map[string]any{
				"provider":      "ghcr",
				"registry":      "ghcr.io",
				"repository":    repoPath,
				"repository_id": repoID,
				"visibility":    "private",
				"auth_mode":     "host_minted",
			},
			SourceRef: facts.Ref{
				SourceSystem:   "oci_registry",
				ScopeID:        "oci-registry://ghcr.io/example-org",
				GenerationID:   "oci-gen-multi",
				SourceRecordID: repoID,
			},
		}
	}

	envelopes := []facts.Envelope{
		repoEnvelope("oci-repo-1", "example-org/api"),
		repoEnvelope("oci-repo-2", "example-org/empty-repo"),
		repoEnvelope("oci-repo-3", "example-org/worker"),
		{
			FactID:        "oci-manifest-api",
			ScopeID:       "oci-registry://ghcr.io/example-org",
			GenerationID:  "oci-gen-multi",
			FactKind:      chain.OCIImageManifestFactKind,
			SchemaVersion: chain.OCIImageManifestSchemaVersion,
			CollectorKind: "oci_registry",
			ObservedAt:    observedAt,
			Payload: map[string]any{
				"provider":      "ghcr",
				"registry":      "ghcr.io",
				"repository":    "example-org/api",
				"repository_id": "oci-registry://ghcr.io/example-org/api",
				"digest":        "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			},
		},
	}

	mat := &CanonicalMaterialization{}
	if !mat.IsEmpty() {
		t.Fatal("empty CanonicalMaterialization.IsEmpty() = false, want true")
	}

	quarantined := ExtractOCIRegistryRows(mat, envelopes)
	if len(quarantined) != 0 {
		t.Fatalf("ExtractOCIRegistryRows() quarantined = %+v, want none", quarantined)
	}
	if mat.IsEmpty() {
		t.Fatal("populated CanonicalMaterialization.IsEmpty() = true, want false")
	}
	if got, want := len(mat.OCIRegistryRepositories), 3; got != want {
		t.Fatalf("len(OCIRegistryRepositories) = %d, want %d", got, want)
	}
	wantUIDs := []string{
		"oci-registry://ghcr.io/example-org/api",
		"oci-registry://ghcr.io/example-org/empty-repo",
		"oci-registry://ghcr.io/example-org/worker",
	}
	for i, wantUID := range wantUIDs {
		if got := mat.OCIRegistryRepositories[i].UID; got != wantUID {
			t.Fatalf("OCIRegistryRepositories[%d].UID = %q, want %q", i, got, wantUID)
		}
	}
	if got, want := len(mat.OCIImageManifests), 1; got != want {
		t.Fatalf("len(OCIImageManifests) = %d, want %d", got, want)
	}
}

func TestCanonicalMaterializationIsEmptyFalseWithOnlyOCIRegistryRepositories(t *testing.T) {
	t.Parallel()

	mat := CanonicalMaterialization{
		OCIRegistryRepositories: []OCIRegistryRepositoryRow{{
			UID:        "oci-registry://ghcr.io/example-org/empty-repo",
			Provider:   "ghcr",
			Registry:   "ghcr.io",
			Repository: "example-org/empty-repo",
		}},
	}
	if mat.IsEmpty() {
		t.Fatal("CanonicalMaterialization.IsEmpty() = true, want false when OCIRegistryRepositories is non-empty")
	}
}
