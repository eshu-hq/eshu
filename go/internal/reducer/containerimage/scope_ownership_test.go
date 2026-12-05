// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package containerimage

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
)

func TestContainerImageIdentityHandlerUnrelatedGitScopeEmitsZeroForeignRows(t *testing.T) {
	t.Parallel()

	const (
		unrelatedRepoID = "repository:r_unrelated_12152"
		foreignBuildID  = "repository:r_foreign_builder_12152"
		foreignDeployID = "repository:r_foreign_deploy_12152"
		foreignDigest   = "sha256:1215200000000000000000000000000000000000000000000000000000000001"
		foreignECRRepo  = "123456789012.dkr.ecr.us-east-1.amazonaws.com/team/foreign-app"
		foreignTagRef   = foreignECRRepo + ":prod"
	)

	loader := &stubContainerImageIdentityFactLoader{
		scopeFacts: []facts.Envelope{
			repositoryRemoteFact(unrelatedRepoID, "https://github.com/example/unrelated.git"),
		},
		active: []facts.Envelope{
			// Foreign deploying repo's image reference and foreign AWS image ref.
			{
				FactID:   "foreign-deploy-content",
				ScopeID:  foreignDeployID,
				FactKind: factload.FactKindContentEntity,
				Payload: map[string]any{
					"repository_id": foreignDeployID,
					"entity_metadata": map[string]any{
						"container_images": []any{foreignTagRef},
					},
				},
			},
			{
				FactID:   "foreign-aws-ref",
				ScopeID:  "aws-account:123456789012",
				FactKind: cloud.AWSImageReferenceFactKind,
				Payload: map[string]any{
					"account_id":      "123456789012",
					"region":          "us-east-1",
					"service_kind":    "ecs",
					"repository_name": "team/foreign-app",
					"registry_id":     "123456789012",
					"image_digest":    foreignDigest,
					"manifest_digest": foreignDigest,
					"tag":             "prod",
				},
			},
			// Foreign OCI manifest carrying a source label pointing to foreignBuildID.
			{
				FactID:   "foreign-oci-manifest",
				ScopeID:  "oci-registry://" + foreignECRRepo,
				FactKind: chain.OCIImageManifestFactKind,
				Payload: map[string]any{
					"repository_id": "oci-registry://" + foreignECRRepo,
					"digest":        foreignDigest,
					"config_labels": map[string]any{
						"org.opencontainers.image.source":   "https://github.com/example/foreign-builder",
						"org.opencontainers.image.revision": "deadbeef",
					},
				},
			},
			// Foreign unresolved tag ref that would trigger warning load & hold if not filtered.
			{
				FactID:   "foreign-unresolved-ref",
				ScopeID:  foreignDeployID,
				FactKind: factload.FactKindContentEntity,
				Payload: map[string]any{
					"repository_id": foreignDeployID,
					"entity_metadata": map[string]any{
						"container_images": []any{foreignECRRepo + ":missing-tag"},
					},
				},
			},
			repositoryRemoteFact(foreignBuildID, "https://github.com/example/foreign-builder.git"),
		},
		warnings: []facts.Envelope{
			{
				FactID:   "foreign-warning",
				ScopeID:  "oci-registry://" + foreignECRRepo,
				FactKind: chain.OCIRegistryWarningFactKind,
				Payload: map[string]any{
					"repository_id": "oci-registry://" + foreignECRRepo,
					"warning_code":  "tag_list_truncated",
				},
			},
		},
	}
	writer := &recordingContainerImageIdentityWriter{}
	builtFromWriter := &recordingContainerImageProvenanceEdgeWriter{}
	derivedFromWriter := &recordingContainerImageDerivedFromEdgeWriter{}
	handler := ContainerImageIdentityHandler{
		FactLoader:            loader,
		Writer:                writer,
		ProvenanceEdgeWriter:  builtFromWriter,
		DerivedFromEdgeWriter: derivedFromWriter,
	}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-12152-unrelated-git",
		ScopeID:      "git-repository-scope:" + unrelatedRepoID,
		GenerationID: "gen-unrelated-1",
		SourceSystem: "git",
		Domain:       reducercontract.DomainContainerImageIdentity,
		Cause:        "unrelated repo refresh",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(writer.write.Decisions) != 0 {
		t.Fatalf("unrelated git scope emitted %d foreign decisions, want 0: %#v", len(writer.write.Decisions), writer.write.Decisions)
	}
	if len(writer.write.HeldDecisions) != 0 {
		t.Fatalf("unrelated git scope emitted %d foreign held decisions, want 0: %#v", len(writer.write.HeldDecisions), writer.write.HeldDecisions)
	}
	if result.CanonicalWrites != 0 {
		t.Fatalf("CanonicalWrites = %d, want 0", result.CanonicalWrites)
	}
	if len(builtFromWriter.writeRows) != 0 {
		t.Fatalf("unrelated git scope wrote BUILT_FROM edges %#v, want none", builtFromWriter.writeRows)
	}
	if len(derivedFromWriter.writeRows) != 0 {
		t.Fatalf("unrelated git scope wrote DERIVED_FROM edges %#v, want none", derivedFromWriter.writeRows)
	}
	if loader.warningCalls != 0 {
		t.Fatalf("warningCalls = %d, want 0 when unrelated scope owns no decisions", loader.warningCalls)
	}
}

func TestContainerImageIdentityHandlerDeployingAndBuildingGitScopesRetainOwnedDecisionsAndEdges(t *testing.T) {
	t.Parallel()

	const (
		deployRepoID  = "repository:r_deploy_12152"
		buildRepoID   = "repository:r_builder_12152"
		foreignRepoID = "repository:r_foreign_12152"
		appDigest     = "sha256:1215200000000000000000000000000000000000000000000000000000000010"
		baseDigest    = "sha256:1215200000000000000000000000000000000000000000000000000000000011"
		foreignDigest = "sha256:1215200000000000000000000000000000000000000000000000000000000012"
		appRepo       = "123456789012.dkr.ecr.us-east-1.amazonaws.com/team/app"
		baseRepo      = "123456789012.dkr.ecr.us-east-1.amazonaws.com/team/base"
		foreignRepo   = "123456789012.dkr.ecr.us-east-1.amazonaws.com/team/other"
	)

	sharedActive := []facts.Envelope{
		// Tag observation for deploying repo's tag ref.
		{
			FactID:   "oci-tag-app-prod",
			ScopeID:  "oci-registry://" + appRepo,
			FactKind: chain.OCIImageTagObservationFactKind,
			Payload: map[string]any{
				"repository_id":   "oci-registry://" + appRepo,
				"tag":             "prod",
				"resolved_digest": appDigest,
			},
		},
		// Manifest for built image with OCI source label matching buildRepoID.
		{
			FactID:   "oci-manifest-app",
			ScopeID:  "oci-registry://" + appRepo,
			FactKind: chain.OCIImageManifestFactKind,
			Payload: map[string]any{
				"repository_id": "oci-registry://" + appRepo,
				"digest":        appDigest,
				"config_labels": map[string]any{
					"org.opencontainers.image.source":   "https://github.com/example/builder",
					"org.opencontainers.image.revision": "cafe1234",
				},
			},
		},
		// Manifest for base image.
		{
			FactID:   "oci-manifest-base",
			ScopeID:  "oci-registry://" + baseRepo,
			FactKind: chain.OCIImageManifestFactKind,
			Payload: map[string]any{
				"repository_id": "oci-registry://" + baseRepo,
				"digest":        baseDigest,
			},
		},
		// Foreign manifest & foreign deploy ref that neither deployRepoID nor buildRepoID owns.
		{
			FactID:   "oci-manifest-foreign",
			ScopeID:  "oci-registry://" + foreignRepo,
			FactKind: chain.OCIImageManifestFactKind,
			Payload: map[string]any{
				"repository_id": "oci-registry://" + foreignRepo,
				"digest":        foreignDigest,
				"config_labels": map[string]any{
					"org.opencontainers.image.source": "https://github.com/example/foreign",
				},
			},
		},
		repositoryRemoteFact(buildRepoID, "https://github.com/example/builder.git"),
		repositoryRemoteFact(foreignRepoID, "https://github.com/example/foreign.git"),
	}

	t.Run("deploying git scope resolves own tag and drops foreign images", func(t *testing.T) {
		t.Parallel()
		writer := &recordingContainerImageIdentityWriter{}
		handler := ContainerImageIdentityHandler{
			FactLoader: &stubContainerImageIdentityFactLoader{
				scopeFacts: []facts.Envelope{
					{
						FactID:   "deploy-content-entity",
						ScopeID:  "git-repository-scope:" + deployRepoID,
						FactKind: factload.FactKindContentEntity,
						Payload: map[string]any{
							"repository_id": deployRepoID,
							"entity_metadata": map[string]any{
								"container_images": []any{appRepo + ":prod"},
							},
						},
					},
				},
				active: sharedActive,
			},
			Writer: writer,
		}
		_, err := handler.Handle(context.Background(), reducercontract.Intent{
			IntentID:     "intent-12152-deploy",
			ScopeID:      "git-repository-scope:" + deployRepoID,
			GenerationID: "gen-deploy-1",
			SourceSystem: "git",
			Domain:       reducercontract.DomainContainerImageIdentity,
		})
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if got, want := len(writer.write.Decisions), 1; got != want {
			t.Fatalf("deploying scope decisions = %d, want %d: %#v", got, want, writer.write.Decisions)
		}
		if writer.write.Decisions[0].ImageRef != appRepo+":prod" || writer.write.Decisions[0].Digest != appDigest {
			t.Fatalf("deploying scope decision = %#v, want %s -> %s", writer.write.Decisions[0], appRepo+":prod", appDigest)
		}
	})

	t.Run("building git scope retains built and base images and projects BUILT_FROM and DERIVED_FROM", func(t *testing.T) {
		t.Parallel()
		writer := &recordingContainerImageIdentityWriter{}
		builtFromWriter := &recordingContainerImageProvenanceEdgeWriter{}
		derivedFromWriter := &recordingContainerImageDerivedFromEdgeWriter{}
		builderActive := append([]facts.Envelope{
			dockerfileStagesFact(
				"builder-dockerfile",
				buildRepoID,
				"Dockerfile",
				map[string]any{
					"stage_index": 0,
					"base_image":  baseRepo + "@" + baseDigest,
					"base_tag":    "",
				},
			),
		}, sharedActive...)
		handler := ContainerImageIdentityHandler{
			FactLoader: &stubContainerImageIdentityFactLoader{
				active: builderActive,
			},
			Writer:                writer,
			ProvenanceEdgeWriter:  builtFromWriter,
			DerivedFromEdgeWriter: derivedFromWriter,
		}
		_, err := handler.Handle(context.Background(), reducercontract.Intent{
			IntentID:     "intent-12152-builder",
			ScopeID:      "git-repository-scope:" + buildRepoID,
			GenerationID: "gen-builder-1",
			SourceSystem: "git",
			Domain:       reducercontract.DomainContainerImageIdentity,
		})
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if got, want := len(writer.write.Decisions), 2; got != want {
			t.Fatalf("building scope decisions = %d, want %d (app + base, excluding foreign): %#v", got, want, writer.write.Decisions)
		}
		for _, decision := range writer.write.Decisions {
			if decision.Digest == foreignDigest {
				t.Fatalf("building scope leaked foreign image decision: %#v", decision)
			}
		}
		if len(builtFromWriter.writeRows) != 1 || len(builtFromWriter.writeRows[0]) != 1 ||
			builtFromWriter.writeRows[0][0]["digest"] != appDigest ||
			builtFromWriter.writeRows[0][0]["repository_id"] != buildRepoID {
			t.Fatalf("BUILT_FROM rows = %#v, want single edge (%s -> %s)", builtFromWriter.writeRows, appDigest, buildRepoID)
		}
		if len(derivedFromWriter.writeRows) != 1 || len(derivedFromWriter.writeRows[0]) != 1 ||
			derivedFromWriter.writeRows[0][0]["digest"] != appDigest ||
			derivedFromWriter.writeRows[0][0]["base_digest"] != baseDigest {
			t.Fatalf("DERIVED_FROM rows = %#v, want single edge (%s -> %s)", derivedFromWriter.writeRows, appDigest, baseDigest)
		}
	})
}

func TestContainerImageIdentityHandlerOCIRegistryScopePrefixAndBoundary(t *testing.T) {
	t.Parallel()

	const (
		ownDigest     = "sha256:1215200000000000000000000000000000000000000000000000000000000020"
		siblingDigest = "sha256:1215200000000000000000000000000000000000000000000000000000000021"
	)

	active := []facts.Envelope{
		// Matching org/repo under prefix oci-registry://ghcr.io/example-org
		{
			FactID:   "deploy-own-ref",
			ScopeID:  "repository:deploy",
			FactKind: factload.FactKindContentEntity,
			Payload: map[string]any{
				"repository_id": "repository:deploy",
				"entity_metadata": map[string]any{
					"container_images": []any{
						"ghcr.io/example-org/svc@" + ownDigest,
						"ghcr.io/example-org/svc:unobserved-tag",
						"ghcr.io/example-org-two/svc@" + siblingDigest,
					},
				},
			},
		},
		{
			FactID:   "oci-manifest-own",
			ScopeID:  "oci-registry://ghcr.io/example-org",
			FactKind: chain.OCIImageManifestFactKind,
			Payload: map[string]any{
				"repository_id": "oci-registry://ghcr.io/example-org/svc",
				"digest":        ownDigest,
			},
		},
		{
			FactID:   "oci-manifest-sibling",
			ScopeID:  "oci-registry://ghcr.io/example-org-two",
			FactKind: chain.OCIImageManifestFactKind,
			Payload: map[string]any{
				"repository_id": "oci-registry://ghcr.io/example-org-two/svc",
				"digest":        siblingDigest,
			},
		},
	}

	writer := &recordingContainerImageIdentityWriter{}
	handler := ContainerImageIdentityHandler{
		FactLoader: &stubContainerImageIdentityFactLoader{
			active: active,
			warnings: []facts.Envelope{{
				FactID:   "warn-org-repo-list",
				ScopeID:  "oci-registry://ghcr.io/example-org",
				FactKind: chain.OCIRegistryWarningFactKind,
				Payload: map[string]any{
					"repository_id": "oci-registry://ghcr.io/example-org",
					"warning_code":  "repository_list_truncated",
				},
			}},
		},
		Writer: writer,
	}

	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-12152-oci-prefix",
		ScopeID:      "oci-registry://ghcr.io/example-org",
		GenerationID: "gen-oci-1",
		SourceSystem: "oci_registry",
		Domain:       reducercontract.DomainContainerImageIdentity,
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if got, want := len(writer.write.Decisions), 2; got != want {
		t.Fatalf("OCI prefix scope decisions = %d, want %d (own digest + own unresolved tag, excluding sibling org): %#v", got, want, writer.write.Decisions)
	}
	for _, decision := range writer.write.Decisions {
		if strings.Contains(decision.ImageRef, "example-org-two") {
			t.Fatalf("OCI prefix scope admitted sibling org ref %q", decision.ImageRef)
		}
	}
	if got, want := len(writer.write.HeldDecisions), 1; got != want {
		t.Fatalf("OCI prefix scope held decisions = %d, want %d (own unresolved tag held under repository_list_truncated): %#v", got, want, writer.write.HeldDecisions)
	}
}
