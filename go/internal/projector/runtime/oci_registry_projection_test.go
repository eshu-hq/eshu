// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runtime

import (
	"context"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/projector/canonical"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

func TestBuildCanonicalMaterializationExtractsOCIRegistryRows(t *testing.T) {
	t.Parallel()

	sc := ociRegistryScope()
	gen := ociRegistryGeneration()
	result, _, _ := canonical.BuildMaterialization(sc, gen, ociRegistryFacts())

	if got, want := len(result.OCIRegistryRepositories), 1; got != want {
		t.Fatalf("len(OCIRegistryRepositories) = %d, want %d", got, want)
	}
	repository := result.OCIRegistryRepositories[0]
	if got, want := repository.UID, "oci-registry://registry.example.com/team/api"; got != want {
		t.Fatalf("repository UID = %q, want %q", got, want)
	}
	if got, want := repository.Provider, "ghcr"; got != want {
		t.Fatalf("repository Provider = %q, want %q", got, want)
	}

	if got, want := len(result.OCIImageManifests), 1; got != want {
		t.Fatalf("len(OCIImageManifests) = %d, want %d", got, want)
	}
	manifest := result.OCIImageManifests[0]
	if got, want := manifest.UID, ociManifestDescriptorID(); got != want {
		t.Fatalf("manifest UID = %q, want %q", got, want)
	}
	if got, want := manifest.Digest, ociManifestDigest(); got != want {
		t.Fatalf("manifest Digest = %q, want %q", got, want)
	}
	if got, want := manifest.SourceTag, "prod"; got != want {
		t.Fatalf("manifest SourceTag = %q, want %q", got, want)
	}
	if got, want := manifest.ConfigDigest, ociConfigDigest(); got != want {
		t.Fatalf("manifest ConfigDigest = %q, want %q", got, want)
	}
	if got, want := manifest.LayerDigests[0], ociLayerDigest(); got != want {
		t.Fatalf("manifest LayerDigests[0] = %q, want %q", got, want)
	}

	if got, want := len(result.OCIImageIndexes), 1; got != want {
		t.Fatalf("len(OCIImageIndexes) = %d, want %d", got, want)
	}
	index := result.OCIImageIndexes[0]
	if got, want := index.ManifestDigests[0], ociManifestDigest(); got != want {
		t.Fatalf("index ManifestDigests[0] = %q, want %q", got, want)
	}

	if got, want := len(result.OCIImageTagObservations), 1; got != want {
		t.Fatalf("len(OCIImageTagObservations) = %d, want %d", got, want)
	}
	tag := result.OCIImageTagObservations[0]
	if got, want := tag.Tag, "prod"; got != want {
		t.Fatalf("tag Tag = %q, want %q", got, want)
	}
	if got, want := tag.ImageRef, "registry.example.com/team/api:prod"; got != want {
		t.Fatalf("tag ImageRef = %q, want %q", got, want)
	}
	if got, want := tag.ResolvedDigest, ociManifestDigest(); got != want {
		t.Fatalf("tag ResolvedDigest = %q, want %q", got, want)
	}
	if got, want := tag.IdentityStrength, "weak_tag"; got != want {
		t.Fatalf("tag IdentityStrength = %q, want %q", got, want)
	}
	if got, want := tag.ResolvedDescriptorUID, ociManifestDescriptorID(); got != want {
		t.Fatalf("tag ResolvedDescriptorUID = %q, want %q", got, want)
	}
}

func TestBuildCanonicalMaterializationPreservesMultipleOCIRegistryRepositories(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, time.May, 12, 15, 0, 0, 0, time.UTC)
	sc := ociRegistryScope()
	sc.ScopeID = "oci-registry://registry.example.com/team"
	sc.PartitionKey = "oci-registry://registry.example.com/team"
	gen := ociRegistryGeneration()
	gen.ScopeID = sc.ScopeID

	repoFact := func(factID, repository string) facts.Envelope {
		repoID := "oci-registry://registry.example.com/" + repository
		return facts.Envelope{
			FactID:           factID,
			ScopeID:          sc.ScopeID,
			GenerationID:     gen.GenerationID,
			FactKind:         chain.OCIRegistryRepositoryFactKind,
			StableFactKey:    repoID,
			SchemaVersion:    chain.OCIRegistryRepositorySchemaVersion,
			CollectorKind:    "oci_registry",
			SourceConfidence: facts.SourceConfidenceReported,
			ObservedAt:       observedAt,
			Payload: map[string]any{
				"collector_instance_id": "oci-collector-1",
				"provider":              "ghcr",
				"registry":              "registry.example.com",
				"repository":            repository,
				"repository_id":         repoID,
				"visibility":            "private",
				"auth_mode":             "host_minted",
			},
			SourceRef: facts.Ref{
				SourceSystem:   "oci_registry",
				ScopeID:        sc.ScopeID,
				GenerationID:   gen.GenerationID,
				SourceRecordID: repoID,
			},
		}
	}

	input := []facts.Envelope{
		repoFact("oci-repo-api", "team/api"),
		repoFact("oci-repo-empty", "team/empty-0-tags"),
		repoFact("oci-repo-worker", "team/worker"),
		{
			FactID:           "oci-manifest-api",
			ScopeID:          sc.ScopeID,
			GenerationID:     gen.GenerationID,
			FactKind:         chain.OCIImageManifestFactKind,
			StableFactKey:    ociManifestDescriptorID(),
			SchemaVersion:    chain.OCIImageManifestSchemaVersion,
			CollectorKind:    "oci_registry",
			SourceConfidence: facts.SourceConfidenceReported,
			ObservedAt:       observedAt,
			Payload: map[string]any{
				"provider":      "ghcr",
				"registry":      "registry.example.com",
				"repository":    "team/api",
				"repository_id": "oci-registry://registry.example.com/team/api",
				"descriptor_id": ociManifestDescriptorID(),
				"digest":        ociManifestDigest(),
			},
		},
	}

	result, quarantined, err := canonical.BuildMaterialization(sc, gen, input)
	if err != nil {
		t.Fatalf("BuildMaterialization() error = %v", err)
	}
	if len(quarantined) != 0 {
		t.Fatalf("BuildMaterialization() quarantined = %+v, want none", quarantined)
	}
	if got, want := len(result.OCIRegistryRepositories), 3; got != want {
		t.Fatalf("len(OCIRegistryRepositories) = %d, want %d", got, want)
	}
	wantUIDs := []string{
		"oci-registry://registry.example.com/team/api",
		"oci-registry://registry.example.com/team/empty-0-tags",
		"oci-registry://registry.example.com/team/worker",
	}
	for i, wantUID := range wantUIDs {
		if got := result.OCIRegistryRepositories[i].UID; got != wantUID {
			t.Fatalf("OCIRegistryRepositories[%d].UID = %q, want %q", i, got, wantUID)
		}
	}
	if got, want := len(result.OCIImageManifests), 1; got != want {
		t.Fatalf("len(OCIImageManifests) = %d, want %d", got, want)
	}
}

func TestBuildCanonicalMaterializationSkipsTagOnlyOCIIdentity(t *testing.T) {
	t.Parallel()

	input := append(ociRegistryFacts(), facts.Envelope{
		FactID:        "oci-tag-only",
		ScopeID:       "oci-scope-1",
		GenerationID:  "oci-generation-1",
		FactKind:      chain.OCIImageTagObservationFactKind,
		SchemaVersion: chain.OCIImageTagObservationSchemaVersion,
		Payload: map[string]any{
			"provider":      "ghcr",
			"registry":      "registry.example.com",
			"repository":    "team/api",
			"repository_id": "oci-registry://registry.example.com/team/api",
			"tag":           "latest",
		},
	})

	result, _, _ := canonical.BuildMaterialization(ociRegistryScope(), ociRegistryGeneration(), input)

	if got, want := len(result.OCIImageTagObservations), 1; got != want {
		t.Fatalf("len(OCIImageTagObservations) = %d, want %d", got, want)
	}
	if got, want := result.OCIImageTagObservations[0].Tag, "prod"; got != want {
		t.Fatalf("remaining tag = %q, want %q", got, want)
	}
}

func TestRuntimeProjectRejectsUnknownOCIRegistrySchemaVersion(t *testing.T) {
	t.Parallel()

	runtime := Runtime{
		CanonicalWriter: &recordingCanonicalWriter{},
		ContentWriter:   &recordingContentWriter{},
	}

	_, err := runtime.Project(
		context.Background(),
		ociRegistryScope(),
		ociRegistryGeneration(),
		[]facts.Envelope{{
			FactID:        "oci-manifest-1",
			ScopeID:       "oci-scope-1",
			GenerationID:  "oci-generation-1",
			FactKind:      chain.OCIImageManifestFactKind,
			SchemaVersion: "2.0.0",
			Payload: map[string]any{
				"repository_id": "oci-registry://registry.example.com/team/api",
				"descriptor_id": ociManifestDescriptorID(),
				"digest":        ociManifestDigest(),
			},
		}},
	)
	if err == nil {
		t.Fatal("Project() error = nil, want non-nil")
	}
}

func ociRegistryScope() scope.IngestionScope {
	return scope.IngestionScope{
		ScopeID:       "oci-scope-1",
		SourceSystem:  "oci_registry",
		ScopeKind:     scope.KindContainerRegistryRepository,
		CollectorKind: scope.CollectorOCIRegistry,
		PartitionKey:  "oci-registry://registry.example.com/team/api",
	}
}

func ociRegistryGeneration() scope.ScopeGeneration {
	return scope.ScopeGeneration{
		GenerationID: "oci-generation-1",
		ScopeID:      "oci-scope-1",
		ObservedAt:   time.Date(2026, time.May, 12, 15, 0, 0, 0, time.UTC),
		IngestedAt:   time.Date(2026, time.May, 12, 15, 1, 0, 0, time.UTC),
		Status:       scope.GenerationStatusPending,
		TriggerKind:  scope.TriggerKindSnapshot,
	}
}

func ociRegistryFacts() []facts.Envelope {
	observedAt := time.Date(2026, time.May, 12, 15, 0, 0, 0, time.UTC)
	return []facts.Envelope{
		{
			FactID:           "oci-repository-1",
			ScopeID:          "oci-scope-1",
			GenerationID:     "oci-generation-1",
			FactKind:         chain.OCIRegistryRepositoryFactKind,
			StableFactKey:    "oci-registry://registry.example.com/team/api",
			SchemaVersion:    chain.OCIRegistryRepositorySchemaVersion,
			CollectorKind:    "oci_registry",
			SourceConfidence: facts.SourceConfidenceReported,
			ObservedAt:       observedAt,
			Payload: map[string]any{
				"collector_instance_id": "oci-collector-1",
				"provider":              "ghcr",
				"registry":              "registry.example.com",
				"repository":            "team/api",
				"repository_id":         "oci-registry://registry.example.com/team/api",
				"visibility":            "private",
				"auth_mode":             "credentialed",
				"correlation_anchors":   []any{"oci-registry://registry.example.com/team/api"},
			},
			SourceRef: facts.Ref{
				SourceSystem:   "oci_registry",
				ScopeID:        "oci-scope-1",
				GenerationID:   "oci-generation-1",
				SourceRecordID: "oci-registry://registry.example.com/team/api",
			},
		},
		{
			FactID:           "oci-tag-1",
			ScopeID:          "oci-scope-1",
			GenerationID:     "oci-generation-1",
			FactKind:         chain.OCIImageTagObservationFactKind,
			StableFactKey:    "oci-tag:prod",
			SchemaVersion:    chain.OCIImageTagObservationSchemaVersion,
			CollectorKind:    "oci_registry",
			SourceConfidence: facts.SourceConfidenceReported,
			ObservedAt:       observedAt,
			Payload: map[string]any{
				"collector_instance_id": "oci-collector-1",
				"provider":              "ghcr",
				"registry":              "registry.example.com",
				"repository":            "team/api",
				"repository_id":         "oci-registry://registry.example.com/team/api",
				"tag":                   "prod",
				"resolved_digest":       ociManifestDigest(),
				"media_type":            "application/vnd.oci.image.manifest.v1+json",
				"identity_strength":     "weak_tag",
			},
		},
		{
			FactID:           "oci-manifest-1",
			ScopeID:          "oci-scope-1",
			GenerationID:     "oci-generation-1",
			FactKind:         chain.OCIImageManifestFactKind,
			StableFactKey:    ociManifestDescriptorID(),
			SchemaVersion:    chain.OCIImageManifestSchemaVersion,
			CollectorKind:    "oci_registry",
			SourceConfidence: facts.SourceConfidenceReported,
			ObservedAt:       observedAt,
			Payload: map[string]any{
				"collector_instance_id": "oci-collector-1",
				"provider":              "ghcr",
				"registry":              "registry.example.com",
				"repository":            "team/api",
				"repository_id":         "oci-registry://registry.example.com/team/api",
				"descriptor_id":         ociManifestDescriptorID(),
				"digest":                ociManifestDigest(),
				"media_type":            "application/vnd.oci.image.manifest.v1+json",
				"size_bytes":            int64(1024),
				"artifact_type":         "application/vnd.example.release",
				"source_tag":            "prod",
				"config": map[string]any{
					"digest":     ociConfigDigest(),
					"media_type": "application/vnd.oci.image.config.v1+json",
				},
				"layers": []any{
					map[string]any{
						"digest":     ociLayerDigest(),
						"media_type": "application/vnd.oci.image.layer.v1.tar+gzip",
					},
				},
				"correlation_anchors": []any{"oci-registry://registry.example.com/team/api", ociManifestDigest()},
			},
			SourceRef: facts.Ref{
				SourceSystem:   "oci_registry",
				ScopeID:        "oci-scope-1",
				GenerationID:   "oci-generation-1",
				SourceRecordID: ociManifestDescriptorID(),
			},
		},
		{
			FactID:           "oci-index-1",
			ScopeID:          "oci-scope-1",
			GenerationID:     "oci-generation-1",
			FactKind:         chain.OCIImageIndexFactKind,
			StableFactKey:    ociIndexDescriptorID(),
			SchemaVersion:    chain.OCIImageIndexSchemaVersion,
			CollectorKind:    "oci_registry",
			SourceConfidence: facts.SourceConfidenceReported,
			ObservedAt:       observedAt,
			Payload: map[string]any{
				"provider":      "ghcr",
				"registry":      "registry.example.com",
				"repository":    "team/api",
				"repository_id": "oci-registry://registry.example.com/team/api",
				"descriptor_id": ociIndexDescriptorID(),
				"digest":        ociIndexDigest(),
				"media_type":    "application/vnd.oci.image.index.v1+json",
				"manifests": []any{
					map[string]any{
						"digest":     ociManifestDigest(),
						"media_type": "application/vnd.oci.image.manifest.v1+json",
					},
				},
			},
		},
	}
}

func ociManifestDigest() string {
	return "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
}

func ociIndexDigest() string {
	return "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
}

func ociConfigDigest() string {
	return "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
}

func ociLayerDigest() string {
	return "sha256:dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
}

func ociManifestDescriptorID() string {
	return "oci-descriptor://registry.example.com/team/api@" + ociManifestDigest()
}

func ociIndexDescriptorID() string {
	return "oci-descriptor://registry.example.com/team/api@" + ociIndexDigest()
}
