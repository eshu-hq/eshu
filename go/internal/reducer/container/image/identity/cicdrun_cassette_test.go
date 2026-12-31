// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// package containerimage_test (external) is deliberate here, not
// package containerimage: internal/replay/cassette transitively imports
// internal/reducer (root), and root imports containerimage for its
// compatibility aliases (the container-image stanza of compat_cloud.go, issue #6061).
// An internal test file pulls that whole chain into containerimage's own
// test build and creates an import cycle; an external test package is a
// separate compilation unit nothing else imports, so the same transitive
// path back to containerimage is not a cycle. This mirrors why the
// pre-move file lived in package reducer_test at the root.
package identity_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/container/image/identity"
	"github.com/eshu-hq/eshu/go/internal/replay/cassette"
)

const (
	lambdaImageDigest     = "sha256:0000000000000000000000000000000000000000000000000000000000aaaacc"
	lambdaImageRunID      = "5152"
	lambdaImageRepository = "repository:r_217415d9"
	lambdaImageScope      = "ci_cd_run:github_actions:acme:deployable-config-resource-proof"
	lambdaImageGeneration = "cassette-cicd-scd-resource-gen1"
)

func TestSupplyChainDemoCICDCassetteCarriesLambdaImageBuildEvidence(t *testing.T) {
	t.Parallel()

	envelopes := replaySupplyChainDemoCICDCassette(t)
	var foundRunInActiveGeneration, foundArtifacts, primaryPatchRuns int
	for _, envelope := range envelopes {
		schemaEnvelope := factschema.Envelope{
			FactKind: envelope.FactKind, SchemaVersion: envelope.SchemaVersion,
			StableFactKey: envelope.StableFactKey, ScopeID: envelope.ScopeID,
			GenerationID: envelope.GenerationID, CollectorKind: envelope.CollectorKind,
			SourceConfidence: envelope.SourceConfidence, ObservedAt: envelope.ObservedAt,
			IsTombstone: envelope.IsTombstone, Payload: envelope.Payload,
		}
		switch envelope.FactKind {
		case facts.CICDRunFactKind:
			run, err := factschema.DecodeCICDRun(schemaEnvelope)
			if err != nil {
				t.Fatalf("DecodeCICDRun(%q) error = %v", envelope.StableFactKey, err)
			}
			if envelope.ScopeID == "ci_cd_run:github_actions:eshu-hq:supply-chain-demo" &&
				envelope.GenerationID == "cassette-cicd-scd-gen2-artifact" {
				primaryPatchRuns++
			}
			if run.RunID == lambdaImageRunID && envelope.ScopeID == lambdaImageScope &&
				envelope.GenerationID == lambdaImageGeneration {
				foundRunInActiveGeneration++
				if run.RepositoryID == nil || *run.RepositoryID != lambdaImageRepository ||
					envelope.FencingToken != 1 {
					t.Fatalf("Lambda image run identity/lifecycle = %#v, generation %q, fencing %d", run, envelope.GenerationID, envelope.FencingToken)
				}
			}
		case facts.CICDArtifactFactKind:
			artifact, err := factschema.DecodeCICDArtifact(schemaEnvelope)
			if err != nil {
				t.Fatalf("DecodeCICDArtifact(%q) error = %v", envelope.StableFactKey, err)
			}
			if artifact.RunID == lambdaImageRunID {
				foundArtifacts++
				if artifact.ArtifactType == nil || *artifact.ArtifactType != "container_image" ||
					artifact.ArtifactDigest == nil || *artifact.ArtifactDigest != lambdaImageDigest ||
					envelope.ScopeID != lambdaImageScope || envelope.GenerationID != lambdaImageGeneration ||
					envelope.FencingToken != 1 {
					t.Fatalf("Lambda image artifact identity/lifecycle = %#v, generation %q, fencing %d", artifact, envelope.GenerationID, envelope.FencingToken)
				}
			}
		}
	}
	if foundRunInActiveGeneration != 1 || foundArtifacts != 1 {
		t.Fatalf("active Lambda image build evidence counts = (runs %d, artifacts %d), want (1, 1)", foundRunInActiveGeneration, foundArtifacts)
	}
	if primaryPatchRuns != 0 {
		t.Fatalf("primary artifact-patch generation ci.run facts = %d, want 0 so retained runs and deployment events are rebuilt", primaryPatchRuns)
	}
}

func TestSupplyChainDemoCICDCassetteProducesLambdaImageBuiltFromRow(t *testing.T) {
	t.Parallel()

	envelopes := activeLambdaImageGeneration(replaySupplyChainDemoCICDCassette(t))
	envelopes = append(envelopes, replayCassetteFile(t, lambdaOCIImageFixtureCassette())...)
	decisions := identity.BuildContainerImageIdentityDecisions(envelopes)
	rows := identity.ContainerImageBuiltFromRowsForReplayTest(decisions)
	want := map[string]any{"digest": lambdaImageDigest, "repository_id": lambdaImageRepository}
	matches := 0
	for _, row := range rows {
		if reflect.DeepEqual(row, want) {
			matches++
		}
	}
	if matches != 1 {
		t.Fatalf("Lambda image BUILT_FROM row matches = %d, want 1; rows = %#v", matches, rows)
	}
}

func activeLambdaImageGeneration(envelopes []facts.Envelope) []facts.Envelope {
	active := make([]facts.Envelope, 0, len(envelopes))
	for _, envelope := range envelopes {
		if envelope.ScopeID == lambdaImageScope && envelope.GenerationID == lambdaImageGeneration {
			active = append(active, envelope)
		}
	}
	return active
}

func replaySupplyChainDemoCICDCassette(t *testing.T) []facts.Envelope {
	t.Helper()
	return replayCassetteFile(t, lambdaCICDRunFixtureCassette())
}

func lambdaCICDRunFixtureCassette() cassette.File {
	observed := time.Date(2026, 6, 25, 0, 12, 0, 0, time.UTC)
	return cassette.File{
		Collector:     "ci_cd_run",
		SchemaVersion: cassette.SchemaVersionV1,
		Scopes: []cassette.Scope{
			{
				ScopeID:       "ci_cd_run:github_actions:eshu-hq:supply-chain-demo",
				SourceSystem:  "ci_cd_run",
				ScopeKind:     "ci_cd_run",
				CollectorKind: "ci_cd_run",
				GenerationID:  "cassette-cicd-scd-gen2-artifact",
				ObservedAt:    observed,
				Facts: []cassette.Fact{
					{
						FactKind:         facts.CICDArtifactFactKind,
						StableFactKey:    "ci_cd_run:github_actions:supply-chain-demo:run:5150:artifact:image",
						SchemaVersion:    "1.0.0",
						CollectorKind:    "ci_cd_run",
						FencingToken:     2,
						SourceConfidence: "reported",
						Payload: map[string]any{
							"collector_instance_id": "cicd-collector-scd",
							"provider":              "github_actions",
							"run_id":                "5150",
							"run_attempt":           "1",
							"artifact_id":           "art-image-5150",
							"artifact_name":         "supply-chain-demo-image",
							"artifact_type":         "container_image",
							"artifact_digest":       "sha256:abcdef1234567890abcdef1234567890abcdef1234567890abcdef1234567890",
						},
					},
				},
			},
			{
				ScopeID:       lambdaImageScope,
				SourceSystem:  "ci_cd_run",
				ScopeKind:     "ci_cd_run",
				CollectorKind: "ci_cd_run",
				GenerationID:  lambdaImageGeneration,
				ObservedAt:    observed,
				Facts: []cassette.Fact{
					{
						FactKind:         facts.CICDRunFactKind,
						StableFactKey:    "ci_cd_run:github_actions:deployable-config-resource-proof:run:5152",
						SchemaVersion:    "1.0.0",
						CollectorKind:    "ci_cd_run",
						FencingToken:     1,
						SourceConfidence: "reported",
						Payload: map[string]any{
							"collector_instance_id":  "cicd-collector-scd",
							"provider":               "github_actions",
							"run_id":                 lambdaImageRunID,
							"run_attempt":            "1",
							"run_number":             "130",
							"workflow_name":          "lambda-image",
							"event":                  "push",
							"status":                 "completed",
							"result":                 "success",
							"branch":                 "main",
							"commit_sha":             "2b3c4d5e6f7081928374655647382910abcdef12",
							"repository_id":          lambdaImageRepository,
							"provider_repository_id": "github.com/acme/deployable-config",
							"repository_url":         "https://github.com/acme/deployable-config",
							"correlation_anchors":    []any{"github_actions::5152"},
						},
					},
					{
						FactKind:         facts.CICDArtifactFactKind,
						StableFactKey:    "ci_cd_run:github_actions:deployable-config-resource-proof:run:5152:artifact:image",
						SchemaVersion:    "1.0.0",
						CollectorKind:    "ci_cd_run",
						FencingToken:     1,
						SourceConfidence: "reported",
						Payload: map[string]any{
							"collector_instance_id": "cicd-collector-scd",
							"provider":              "github_actions",
							"run_id":                lambdaImageRunID,
							"run_attempt":           "1",
							"artifact_id":           "art-image-5152",
							"artifact_name":         "supply-chain-demo-lambda-image",
							"artifact_type":         "container_image",
							"artifact_digest":       lambdaImageDigest,
							"correlation_anchors":   []any{"github_actions::5152", lambdaImageDigest},
						},
					},
				},
			},
		},
	}
}

func lambdaOCIImageFixtureCassette() cassette.File {
	observed := time.Date(2026, 6, 25, 0, 0, 0, 0, time.UTC)
	return cassette.File{
		Collector:     "oci_registry",
		SchemaVersion: cassette.SchemaVersionV1,
		Scopes: []cassette.Scope{
			{
				ScopeID:       "oci_registry:123456789012.dkr.ecr.us-east-1.amazonaws.com:supply-chain-demo",
				SourceSystem:  "oci_registry",
				ScopeKind:     "container_registry_repository",
				CollectorKind: "oci_registry",
				GenerationID:  "cassette-oci-scd-ecs-gen1",
				ObservedAt:    observed,
				Facts: []cassette.Fact{
					{
						FactKind:         "oci_registry.image_manifest",
						StableFactKey:    "oci_registry:123456789012.dkr.ecr.us-east-1.amazonaws.com:supply-chain-demo:" + lambdaImageDigest,
						SchemaVersion:    "1.0.0",
						CollectorKind:    "oci_registry",
						FencingToken:     1,
						SourceConfidence: "observed",
						Payload: map[string]any{
							"collector_instance_id": "oci-collector-scd",
							"provider":              "ecr",
							"registry":              "123456789012.dkr.ecr.us-east-1.amazonaws.com",
							"repository":            "supply-chain-demo",
							"repository_id":         "oci-registry://123456789012.dkr.ecr.us-east-1.amazonaws.com/supply-chain-demo",
							"descriptor_id":         "oci-descriptor://123456789012.dkr.ecr.us-east-1.amazonaws.com/supply-chain-demo@" + lambdaImageDigest,
							"digest":                lambdaImageDigest,
							"media_type":            "application/vnd.oci.image.manifest.v1+json",
							"source_tag":            "latest",
						},
					},
				},
			},
		},
	}
}

func replayCassetteFile(t *testing.T, file cassette.File) []facts.Envelope {
	t.Helper()

	source := &cassette.Source{File: file}
	var envelopes []facts.Envelope
	for {
		generation, ok, nextErr := source.Next(context.Background())
		if nextErr != nil {
			t.Fatalf("Source.Next() error = %v", nextErr)
		}
		if !ok {
			break
		}
		for envelope := range generation.Facts {
			envelopes = append(envelopes, envelope)
		}
	}
	return envelopes
}
