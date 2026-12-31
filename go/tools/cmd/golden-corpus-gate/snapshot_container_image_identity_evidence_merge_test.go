// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu-sdk/factschema/fixturepack"
	"github.com/eshu-hq/eshu/go/internal/replay/cassette"
)

const containerImageIdentityEvidenceMergeQuery = "GET /api/v0/supply-chain/container-images/identities?digest=sha256:00000000000000000000000000000000000000000000000000000000000000ff&limit=10"

func TestGoldenSnapshotPinsContainerImageIdentityEvidenceMerge(t *testing.T) {
	t.Parallel()

	snapshot, err := LoadSnapshot(goldenSnapshotPath())
	if err != nil {
		t.Fatalf("LoadSnapshot() error = %v", err)
	}
	shape, ok := snapshot.QueryShapes.HTTP[containerImageIdentityEvidenceMergeQuery]
	if !ok {
		t.Fatalf("query_shapes.http missing %q", containerImageIdentityEvidenceMergeQuery)
	}
	if shape.MinimumResults != 1 || shape.MaximumResults != 1 {
		t.Fatalf("result bounds = [%d,%d], want [1,1]", shape.MinimumResults, shape.MaximumResults)
	}
	if shape.ResultsField != "identities" {
		t.Fatalf("results_field = %q, want identities", shape.ResultsField)
	}

	valid := []byte(`{
		"identities":[{
			"digest":"sha256:00000000000000000000000000000000000000000000000000000000000000ff",
			"evidence_fact_ids":[
				"2b207a0d89b9f25f5a3cc056092b5b54b898446d84f8eab395a0ba31d7034e4b",
				"91516d563e2dd52dbcf527740c02b2130e61a6b4b77ad4be218417ac0057b51f",
				"b0803c884786f7b08f472376bb5a6139bfdb5770e398823ca47bb3e615cfc01b",
				"d086f4dbe49ed067afe50377a6377043a0b6d4a3806d81f64d193855dd50503f"
			],
			"identity_strength":"explicit_digest",
			"source_repository_ids":["repository:r_19519f37"],
			"source_revision":"3b4c5d6e7f80912a3b4c5d6e7f80912a3b4c5d6e",
			"source_revision_provenance":"ci_run_commit"
		}],
		"count":1,
		"limit":10,
		"truncated":false,
		"next_cursor":{},
		"collector_readiness":{}
	}`)
	if finding := EvaluateQueryShape("container-image-identity-evidence-merge", shape, valid); !finding.OK {
		t.Fatalf("valid merged identity failed: %s", finding.Detail)
	}

	missingRuntime := []byte(strings.Replace(
		string(valid),
		"d086f4dbe49ed067afe50377a6377043a0b6d4a3806d81f64d193855dd50503f",
		"runtime-evidence-dropped",
		1,
	))
	if finding := EvaluateQueryShape("container-image-identity-evidence-merge-missing-runtime", shape, missingRuntime); finding.OK {
		t.Fatal("snapshot accepted an identity that dropped the AWS runtime observation")
	}

	weakStrength := []byte(strings.Replace(string(valid), "explicit_digest", "artifact_digest_with_registry_observation", 1))
	if finding := EvaluateQueryShape("container-image-identity-evidence-merge-weaker-strength", shape, weakStrength); finding.OK {
		t.Fatal("snapshot accepted an identity that hid the runtime-observed strength")
	}

	duplicate := []byte(strings.Replace(string(valid), `}],`, `},{"digest":"duplicate"}],`, 1))
	if finding := EvaluateQueryShape("container-image-identity-evidence-merge-duplicate", shape, duplicate); finding.OK {
		t.Fatal("snapshot accepted duplicate identities for one digest")
	}
}

func TestGoldenCICDCassetteCollidesRuntimeAndArtifactEvidence(t *testing.T) {
	t.Parallel()

	const (
		scopeID      = "ci_cd_run:github_actions:acme:container-ci-lineage"
		runKey       = "ci_cd_run:github_actions:container-ci-lineage:run:9101"
		artifactKey  = runKey + ":artifact:image"
		digest       = "sha256:00000000000000000000000000000000000000000000000000000000000000ff"
		repositoryID = "repository:r_19519f37"
	)
	runPayload, ok := fixturepack.ValidPayload("ci.run")
	if !ok {
		t.Fatal("fixturepack missing valid payload for ci.run")
	}
	runPayload["run_id"] = "9101"
	runPayload["repository_id"] = repositoryID
	artifactPayload, ok := fixturepack.ValidPayload("ci.artifact")
	if !ok {
		t.Fatal("fixturepack missing valid payload for ci.artifact")
	}
	artifactPayload["run_id"] = "9101"
	artifactPayload["artifact_type"] = "container_image"
	artifactPayload["artifact_digest"] = digest

	raw, err := json.Marshal(cassette.File{
		Collector:     "ci_cd_run",
		SchemaVersion: cassette.SchemaVersionV1,
		Scopes: []cassette.Scope{{
			ScopeID:       scopeID,
			SourceSystem:  "ci_cd_run",
			ScopeKind:     "ci_cd_run",
			CollectorKind: "ci_cd_run",
			GenerationID:  "fixture-cicd-cilineage-gen1",
			ObservedAt:    time.Date(2026, 6, 25, 0, 10, 0, 0, time.UTC),
			Facts: []cassette.Fact{
				{
					FactKind:         "ci.run",
					StableFactKey:    runKey,
					SchemaVersion:    "1.0.0",
					CollectorKind:    "ci_cd_run",
					FencingToken:     1,
					SourceConfidence: "reported",
					Payload:          runPayload,
				},
				{
					FactKind:         "ci.artifact",
					StableFactKey:    artifactKey,
					SchemaVersion:    "1.0.0",
					CollectorKind:    "ci_cd_run",
					FencingToken:     1,
					SourceConfidence: "reported",
					Payload:          artifactPayload,
				},
			},
		}},
	})
	if err != nil {
		t.Fatalf("marshal cicd cassette: %v", err)
	}
	file, err := cassette.ParseAndValidate(raw)
	if err != nil {
		t.Fatalf("cassette.ParseAndValidate() error = %v", err)
	}

	foundRun := 0
	foundArtifact := 0
	for _, scope := range file.Scopes {
		if scope.ScopeID != scopeID {
			continue
		}
		for _, fact := range scope.Facts {
			env := factschema.Envelope{
				FactKind:      fact.FactKind,
				SchemaVersion: fact.SchemaVersion,
				StableFactKey: fact.StableFactKey,
				ScopeID:       scope.ScopeID,
				GenerationID:  scope.GenerationID,
				Payload:       fact.Payload,
			}
			switch fact.StableFactKey {
			case runKey:
				foundRun++
				run, err := factschema.DecodeCICDRun(env)
				if err != nil {
					t.Fatalf("DecodeCICDRun() error = %v", err)
				}
				if run.RepositoryID == nil || *run.RepositoryID != repositoryID {
					t.Fatalf("run 9101 repository_id = %v, want %s", run.RepositoryID, repositoryID)
				}
			case artifactKey:
				foundArtifact++
				art, err := factschema.DecodeCICDArtifact(env)
				if err != nil {
					t.Fatalf("DecodeCICDArtifact() error = %v", err)
				}
				if art.ArtifactDigest == nil || *art.ArtifactDigest != digest {
					t.Fatalf("run 9101 artifact digest = %v, want %s", art.ArtifactDigest, digest)
				}
			}
		}
	}
	if foundRun != 1 || foundArtifact != 1 {
		t.Fatalf("run 9101 facts = run:%d artifact:%d, want one same-generation pair", foundRun, foundArtifact)
	}
}
