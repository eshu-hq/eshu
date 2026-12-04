// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"testing"
	"time"

	gcpv1 "github.com/eshu-hq/eshu-sdk/factschema/gcp/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

func TestDiscoverEvidenceSkipsTombstonedEnvelopesAndContentIndex(t *testing.T) {
	t.Parallel()

	catalog := []CatalogEntry{
		{RepoID: "repo-control", Aliases: []string{"repo-control", "control-repo"}},
		{RepoID: "repo-config", Aliases: []string{"repo-config", "config-repo"}},
		{RepoID: "repo-app", Aliases: []string{"repo-app", "payments-api"}},
	}

	tombstonedTerraform := facts.Envelope{
		FactID:       "fact-tf-tomb",
		ScopeID:      "git-repository-scope:repo-control",
		GenerationID: "gen-1",
		FactKind:     "content",
		ObservedAt:   time.Unix(1, 0).UTC(),
		IsTombstone:  true,
		Payload: map[string]any{
			"repo_id":       "repo-control",
			"artifact_type": "terraform",
			"relative_path": "main.tf",
			"content":       `module "app" { source = "github.com/acme/payments-api" }`,
		},
	}

	if got := DiscoverEvidence([]facts.Envelope{tombstonedTerraform}, catalog); len(got) != 0 {
		t.Fatalf("DiscoverEvidence(tombstoned terraform) returned %d facts, want 0: %+v", len(got), got)
	}

	liveAppSet := facts.Envelope{
		FactID:       "fact-appset-live",
		ScopeID:      "git-repository-scope:repo-control",
		GenerationID: "gen-1",
		FactKind:     "content",
		ObservedAt:   time.Unix(2, 0).UTC(),
		IsTombstone:  false,
		Payload: map[string]any{
			"repo_id":       "repo-control",
			"artifact_type": "argocd",
			"relative_path": "appsets/services.yaml",
			"content": `apiVersion: argoproj.io/v1alpha1
kind: ApplicationSet
metadata:
  name: services
spec:
  generators:
    - git:
        repoURL: https://github.com/acme/config-repo.git
        files:
          - path: "apps/*/config.yaml"
  template:
    spec:
      source:
        repoURL: https://github.com/acme/{{ .service }}.git
`,
		},
	}

	tombstonedConfigFile := facts.Envelope{
		FactID:       "fact-cfg-tomb",
		ScopeID:      "git-repository-scope:repo-config",
		GenerationID: "gen-1",
		FactKind:     "content",
		ObservedAt:   time.Unix(3, 0).UTC(),
		IsTombstone:  true,
		Payload: map[string]any{
			"repo_id":       "repo-config",
			"relative_path": "apps/payments/config.yaml",
			"content":       "service: payments-api\n",
		},
	}

	idx := buildEvidenceContentIndex([]facts.Envelope{tombstonedConfigFile})
	if len(idx) != 0 {
		t.Fatalf("buildEvidenceContentIndex(tombstone) indexed %d repos, want 0: %+v", len(idx), idx)
	}

	got := DiscoverEvidence([]facts.Envelope{liveAppSet, tombstonedConfigFile}, catalog)
	for _, ev := range got {
		if ev.TargetRepoID == "repo-app" {
			t.Fatalf("DiscoverEvidence synthesized edge to repo-app from tombstoned config file: %+v", ev)
		}
	}
}

func TestResolveArgoCDGeneratorConfigReposSkipsTombstones(t *testing.T) {
	t.Parallel()

	catalog := []CatalogEntry{
		{RepoID: "repo-control", Aliases: []string{"repo-control"}},
		{RepoID: "repo-config", Aliases: []string{"repo-config", "config-repo"}},
	}

	tombstonedAppSet := facts.Envelope{
		FactID:       "fact-appset-tomb",
		ScopeID:      "git-repository-scope:repo-control",
		GenerationID: "gen-1",
		FactKind:     "content",
		ObservedAt:   time.Unix(1, 0).UTC(),
		IsTombstone:  true,
		Payload: map[string]any{
			"repo_id":       "repo-control",
			"artifact_type": "argocd",
			"relative_path": "appsets/services.yaml",
			"content": `apiVersion: argoproj.io/v1alpha1
kind: ApplicationSet
metadata:
  name: services
spec:
  generators:
    - git:
        repoURL: https://github.com/acme/config-repo.git
        files:
          - path: "apps/*/config.yaml"
`,
		},
	}

	refs := ResolveArgoCDGeneratorConfigRepos([]facts.Envelope{tombstonedAppSet}, catalog)
	if len(refs) != 0 {
		t.Fatalf("ResolveArgoCDGeneratorConfigRepos(tombstone) = %+v, want empty", refs)
	}
}

func TestDiscoverEvidenceSkipsTombstonedGCPCloudRelationship(t *testing.T) {
	t.Parallel()

	catalog := []CatalogEntry{
		{RepoID: "repo-orders", Aliases: []string{"order-gateway"}},
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}
	live := emitterGCPRelationshipEnvelope(t, cloud.GCPCloudRelationshipSchemaVersion, gcpv1.Relationship{
		SourceFullResourceName: "//run.googleapis.com/projects/demo/locations/us-central1/services/order-gateway",
		TargetFullResourceName: "//secretmanager.googleapis.com/projects/demo/secrets/payments-service",
		RelationshipType:       "run_service_uses_secret",
		SourceAssetType:        strptr("run.googleapis.com/Service"),
		TargetAssetType:        strptr("secretmanager.googleapis.com/Secret"),
		SupportState:           strptr("supported"),
	})
	if got := DiscoverEvidence([]facts.Envelope{live}, catalog); len(got) != 1 || got[0].EvidenceKind != EvidenceKindGCPCloudRelationship {
		t.Fatalf("live gcp_cloud_relationship = %+v, want 1 gcp_cloud_relationship evidence", got)
	}

	tombstoned := live
	tombstoned.IsTombstone = true
	if got := DiscoverEvidence([]facts.Envelope{tombstoned}, catalog); len(got) != 0 {
		t.Fatalf("DiscoverEvidence(tombstoned gcp_cloud_relationship) = %+v, want empty", got)
	}
	if got, _ := DiscoverEvidenceWithStats([]facts.Envelope{tombstoned}, catalog); len(got) != 0 {
		t.Fatalf("DiscoverEvidenceWithStats(tombstoned gcp_cloud_relationship) = %+v, want empty", got)
	}
}
