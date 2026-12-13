// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossrepo

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/relationships"
)

func TestCrossRepoResolutionNormalizesScopedRepositoryIDs(t *testing.T) {
	t.Parallel()

	evidence := []relationships.EvidenceFact{
		{
			EvidenceKind:     relationships.EvidenceKindTerraformAppRepo,
			RelationshipType: relationships.RelProvisionsDependencyFor,
			SourceRepoID:     "git-repository-scope:repository:r_infra",
			TargetRepoID:     "repository:r_app",
			Confidence:       0.99,
			Rationale:        "Terraform app_repo points at the target repository",
		},
	}

	persister := &fakeResolutionPersister{}
	intentWriter := &recordingRepoDependencyIntentWriter{sink: persister}

	handler := CrossRepoRelationshipHandler{
		EvidenceLoader: &fakeEvidenceFactLoader{facts: evidence},
		IntentWriter:   intentWriter,
		Persister:      persister,
	}

	count, err := handler.Resolve(context.Background(), "scope-1", "gen-1")
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if count != 1 {
		t.Fatalf("Resolve() = %d, want 1", count)
	}
	if len(intentWriter.rows) != 1 || len(intentWriter.rows[0]) != 1 {
		t.Fatalf("unexpected intent writes: %#v", intentWriter.rows)
	}
	if got, want := intentWriter.rows[0][0].Payload["repo_id"], "repository:r_infra"; got != want {
		t.Fatalf("write repo_id = %v, want %q", got, want)
	}
	if got, want := intentWriter.rows[0][0].Payload["target_repo_id"], "repository:r_app"; got != want {
		t.Fatalf("write target_repo_id = %v, want %q", got, want)
	}
	if len(persister.resolved) != 1 {
		t.Fatalf("persisted resolved = %d, want 1", len(persister.resolved))
	}
	if got, want := persister.resolved[0].SourceRepoID, "repository:r_infra"; got != want {
		t.Fatalf("persisted source repo = %q, want %q", got, want)
	}
}

func TestCrossRepoResolutionPersistsAuditTrail(t *testing.T) {
	t.Parallel()

	evidence := []relationships.EvidenceFact{
		{
			EvidenceKind:     relationships.EvidenceKindTerraformAppRepo,
			RelationshipType: relationships.RelProvisionsDependencyFor,
			SourceRepoID:     "infra-repo",
			TargetRepoID:     "app-repo",
			Confidence:       0.99,
			Rationale:        "Terraform app_repo points at target",
		},
	}

	persister := &fakeResolutionPersister{}

	handler := CrossRepoRelationshipHandler{
		EvidenceLoader: &fakeEvidenceFactLoader{facts: evidence},
		IntentWriter:   &recordingRepoDependencyIntentWriter{sink: persister},
		Persister:      persister,
	}

	_, err := handler.Resolve(context.Background(), "scope-1", "gen-1")
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}

	if len(persister.candidates) == 0 {
		t.Fatal("expected candidates to be persisted")
	}
	if len(persister.resolved) == 0 {
		t.Fatal("expected resolved relationships to be persisted")
	}
}

func TestCrossRepoResolutionRespectsAssertionRejections(t *testing.T) {
	t.Parallel()

	evidence := []relationships.EvidenceFact{
		{
			EvidenceKind:     relationships.EvidenceKindTerraformAppRepo,
			RelationshipType: relationships.RelProvisionsDependencyFor,
			SourceRepoID:     "infra-repo",
			TargetRepoID:     "app-repo",
			Confidence:       0.99,
			Rationale:        "Terraform app_repo points at target",
		},
	}

	assertions := []relationships.Assertion{
		{
			SourceRepoID:     "infra-repo",
			TargetRepoID:     "app-repo",
			RelationshipType: relationships.RelProvisionsDependencyFor,
			Decision:         "reject",
			Reason:           "false positive",
			Actor:            "admin",
		},
	}

	intentWriter := &recordingRepoDependencyIntentWriter{}

	handler := CrossRepoRelationshipHandler{
		EvidenceLoader: &fakeEvidenceFactLoader{facts: evidence},
		Assertions:     &fakeAssertionLoader{assertions: assertions},
		IntentWriter:   intentWriter,
	}

	count, err := handler.Resolve(context.Background(), "scope-1", "gen-1")
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if count != 1 {
		t.Fatalf("Resolve() = %d, want one retract intent (rejected by assertion)", count)
	}
	if len(intentWriter.rows) != 1 || len(intentWriter.rows[0]) != 1 {
		t.Fatalf("intent writes = %#v, want one retract row", intentWriter.rows)
	}
	row := intentWriter.rows[0][0]
	if got, want := stringValue(row.Payload["repo_id"]), "infra-repo"; got != want {
		t.Fatalf("payload repo_id = %q, want %q", got, want)
	}
	if got, want := stringValue(row.Payload["action"]), "retract"; got != want {
		t.Fatalf("payload action = %q, want %q", got, want)
	}
	if got := stringValue(row.Payload["target_repo_id"]); got != "" {
		t.Fatalf("payload target_repo_id = %q, want blank for retract-only row", got)
	}
}

func TestCrossRepoResolutionFiltersLowConfidence(t *testing.T) {
	t.Parallel()

	evidence := []relationships.EvidenceFact{
		{
			EvidenceKind:     relationships.EvidenceKindTerraformConfigPath,
			RelationshipType: relationships.RelProvisionsDependencyFor,
			SourceRepoID:     "infra-repo",
			TargetRepoID:     "app-repo",
			Confidence:       0.50, // below threshold
			Rationale:        "low confidence match",
		},
	}

	intentWriter := &recordingRepoDependencyIntentWriter{}

	handler := CrossRepoRelationshipHandler{
		EvidenceLoader: &fakeEvidenceFactLoader{facts: evidence},
		IntentWriter:   intentWriter,
	}

	count, err := handler.Resolve(context.Background(), "scope-1", "gen-1")
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if count != 1 {
		t.Fatalf("Resolve() = %d, want one retract intent (below confidence threshold)", count)
	}
	if len(intentWriter.rows) != 1 || len(intentWriter.rows[0]) != 1 {
		t.Fatalf("intent writes = %#v, want one retract row", intentWriter.rows)
	}
	row := intentWriter.rows[0][0]
	if got, want := stringValue(row.Payload["repo_id"]), "infra-repo"; got != want {
		t.Fatalf("payload repo_id = %q, want %q", got, want)
	}
	if got, want := stringValue(row.Payload["action"]), "retract"; got != want {
		t.Fatalf("payload action = %q, want %q", got, want)
	}
	if got := stringValue(row.Payload["target_repo_id"]); got != "" {
		t.Fatalf("payload target_repo_id = %q, want blank for retract-only row", got)
	}
}

func TestCrossRepoResolutionMultipleRelationshipTypes(t *testing.T) {
	t.Parallel()

	evidence := []relationships.EvidenceFact{
		{
			EvidenceKind:     relationships.EvidenceKindTerraformAppRepo,
			RelationshipType: relationships.RelProvisionsDependencyFor,
			SourceRepoID:     "infra-repo",
			TargetRepoID:     "app-repo-1",
			Confidence:       0.99,
			Rationale:        "terraform app_repo",
		},
		{
			EvidenceKind:     relationships.EvidenceKindHelmChart,
			RelationshipType: relationships.RelDeploysFrom,
			SourceRepoID:     "deploy-repo",
			TargetRepoID:     "app-repo-2",
			Confidence:       0.90,
			Rationale:        "helm chart reference",
		},
	}

	intentWriter := &recordingRepoDependencyIntentWriter{}

	handler := CrossRepoRelationshipHandler{
		EvidenceLoader: &fakeEvidenceFactLoader{facts: evidence},
		IntentWriter:   intentWriter,
	}

	count, err := handler.Resolve(context.Background(), "scope-1", "gen-1")
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if count != 2 {
		t.Fatalf("Resolve() = %d, want 2", count)
	}

	if len(intentWriter.rows) != 1 {
		t.Fatalf("expected 1 intent write, got %d", len(intentWriter.rows))
	}
	if len(intentWriter.rows[0]) != 2 {
		t.Fatalf("expected 2 intent rows, got %d", len(intentWriter.rows[0]))
	}
}

func TestCrossRepoResolutionPreservesGitHubActionsTypedRelationships(t *testing.T) {
	t.Parallel()

	evidence := []relationships.EvidenceFact{
		{
			EvidenceKind:     relationships.EvidenceKindGitHubActionsReusableWorkflow,
			RelationshipType: relationships.RelDeploysFrom,
			SourceRepoID:     "repo-service",
			TargetRepoID:     "repo-automation",
			Confidence:       0.93,
		},
		{
			EvidenceKind:     relationships.EvidenceKindGitHubActionsWorkflowInputRepository,
			RelationshipType: relationships.RelDiscoversConfigIn,
			SourceRepoID:     "repo-service",
			TargetRepoID:     "repo-automation",
			Confidence:       0.90,
		},
	}

	intentWriter := &recordingRepoDependencyIntentWriter{}

	handler := CrossRepoRelationshipHandler{
		EvidenceLoader: &fakeEvidenceFactLoader{facts: evidence},
		IntentWriter:   intentWriter,
	}

	count, err := handler.Resolve(context.Background(), "scope-gha", "gen-gha")
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if count != 2 {
		t.Fatalf("Resolve() = %d, want 2", count)
	}

	if len(intentWriter.rows) != 1 {
		t.Fatalf("expected 1 intent write, got %d", len(intentWriter.rows))
	}
	rows := intentWriter.rows[0]
	if len(rows) != 2 {
		t.Fatalf("expected 2 write rows, got %d", len(rows))
	}

	gotTypes := map[string]struct{}{}
	for _, row := range rows {
		gotTypes[stringValue(row.Payload["relationship_type"])] = struct{}{}
		if got := stringValue(row.Payload["repo_id"]); got != "repo-service" {
			t.Fatalf("row repo_id = %q, want %q", got, "repo-service")
		}
		if got := stringValue(row.Payload["target_repo_id"]); got != "repo-automation" {
			t.Fatalf("row target_repo_id = %q, want %q", got, "repo-automation")
		}
		if got := stringValue(row.Payload["generation_id"]); got != "gen-gha" {
			t.Fatalf("row generation_id = %q, want %q", got, "gen-gha")
		}
		if got := stringValue(row.Payload["resolved_id"]); got == "" {
			t.Fatalf("row missing resolved_id: %#v", row.Payload)
		}
		if got := stringValue(row.Payload["resolution_source"]); got != string(relationships.ResolutionSourceInferred) {
			t.Fatalf("row resolution_source = %q, want %q", got, relationships.ResolutionSourceInferred)
		}
		if got := intValue(row.Payload["evidence_count"]); got != 1 {
			t.Fatalf("row evidence_count = %d, want 1", got)
		}
		if got := stringSliceValue(row.Payload["evidence_kinds"]); len(got) != 1 {
			t.Fatalf("row evidence_kinds = %#v, want one kind", got)
		}
	}
	for _, want := range []string{string(relationships.RelDeploysFrom), string(relationships.RelDiscoversConfigIn)} {
		if _, ok := gotTypes[want]; !ok {
			t.Fatalf("missing relationship_type %q in write rows", want)
		}
	}
}

func TestCrossRepoResolutionDeduplicatesEvidence(t *testing.T) {
	t.Parallel()

	// Same evidence duplicated — should produce only 1 resolved edge.
	evidence := []relationships.EvidenceFact{
		{
			EvidenceKind:     relationships.EvidenceKindTerraformAppRepo,
			RelationshipType: relationships.RelProvisionsDependencyFor,
			SourceRepoID:     "infra-repo",
			TargetRepoID:     "app-repo",
			Confidence:       0.99,
			Rationale:        "Terraform app_repo points at target",
		},
		{
			EvidenceKind:     relationships.EvidenceKindTerraformAppRepo,
			RelationshipType: relationships.RelProvisionsDependencyFor,
			SourceRepoID:     "infra-repo",
			TargetRepoID:     "app-repo",
			Confidence:       0.99,
			Rationale:        "Terraform app_repo points at target",
		},
	}

	intentWriter := &recordingRepoDependencyIntentWriter{}

	handler := CrossRepoRelationshipHandler{
		EvidenceLoader: &fakeEvidenceFactLoader{facts: evidence},
		IntentWriter:   intentWriter,
	}

	count, err := handler.Resolve(context.Background(), "scope-1", "gen-1")
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if count != 1 {
		t.Fatalf("Resolve() = %d, want 1 (deduped)", count)
	}
}
