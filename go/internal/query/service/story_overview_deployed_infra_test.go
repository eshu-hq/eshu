// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package service

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/impact/deployment"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func TestBuildServiceStoryResponsePreservesDeployedInfrastructureAndSection(t *testing.T) {
	t.Parallel()

	t.Run("with deployed infrastructure items", func(t *testing.T) {
		t.Parallel()
		summary := map[string]any{
			"repository_id":                  "repo-billing",
			"total_items":                    3,
			"cloud_resource_count":           1,
			"terraform_state_resource_count": 1,
			"dns_record_count":               1,
		}
		got := BuildServiceStoryResponse("billing", map[string]any{
			"id":                      "workload:billing",
			"name":                    "billing",
			"deployed_infrastructure": summary,
		})
		if _, ok := got["deployed_infrastructure"].(map[string]any); !ok {
			t.Fatalf("deployed_infrastructure missing from service story response: %#v", got["deployed_infrastructure"])
		}
		sections, ok := got["story_sections"].([]map[string]any)
		if !ok {
			t.Fatalf("story_sections type = %T, want []map[string]any", got["story_sections"])
		}
		var foundSummary string
		for _, section := range sections {
			if section["title"] == "deployed_infrastructure" {
				foundSummary, _ = section["summary"].(string)
				break
			}
		}
		wantSummary := "3 deployed infrastructure item(s) (1 cloud resource(s), 1 terraform state resource(s), 1 DNS record(s))"
		if foundSummary != wantSummary {
			t.Fatalf("deployed_infrastructure section summary = %q, want %q", foundSummary, wantSummary)
		}
	})

	t.Run("without deployed infrastructure", func(t *testing.T) {
		t.Parallel()
		got := BuildServiceStoryResponse("billing", map[string]any{
			"id":   "workload:billing",
			"name": "billing",
		})
		if _, ok := got["deployed_infrastructure"]; ok {
			t.Fatalf("unexpected deployed_infrastructure on service story response: %#v", got["deployed_infrastructure"])
		}
		sections, ok := got["story_sections"].([]map[string]any)
		if !ok {
			t.Fatalf("story_sections type = %T, want []map[string]any", got["story_sections"])
		}
		for _, section := range sections {
			if section["title"] == "deployed_infrastructure" {
				t.Fatalf("unexpected deployed_infrastructure section when summary is absent: %#v", section)
			}
		}
	})
}

type goal5StoryStubGraph struct {
	queries []string
	rowsFn  func(cypher string) []map[string]any
}

func (g *goal5StoryStubGraph) Run(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
	g.queries = append(g.queries, cypher)
	if g.rowsFn != nil {
		return g.rowsFn(cypher), nil
	}
	return nil, nil
}

func (g *goal5StoryStubGraph) RunSingle(_ context.Context, cypher string, _ map[string]any) (map[string]any, error) {
	g.queries = append(g.queries, cypher)
	return nil, nil
}

func TestFork2bScopedServiceStoryGCPCloudResourcesAndVaultWithhold(t *testing.T) {
	t.Parallel()

	// 1. Scoped LoadMaterializedServiceCloudResourceDependencies runs (no stale
	// early return) and binds instance.repo_id BEFORE LIMIT.
	scopedNoScopeCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		AllowedRepositoryIDs: []string{"repo-checkout"},
	})
	g := &goal5StoryStubGraph{
		rowsFn: func(cypher string) []map[string]any {
			if strings.Contains(cypher, "INSTANCE_OF") && strings.Contains(cypher, "CloudResource") {
				return []map[string]any{{
					"id": "gcp:run:checkout", "name": "checkout",
					"resource_type": "gcp_cloud_run_service", "provider": "gcp",
				}}
			}
			return nil
		},
	}
	cloudRows, err := deployment.LoadMaterializedServiceCloudResourceDependencies(scopedNoScopeCtx, g, "repo-checkout", "workload:checkout", 10)
	if err != nil {
		t.Fatalf("LoadMaterializedServiceCloudResourceDependencies: %v", err)
	}
	if len(cloudRows) != 1 || cloudRows[0]["provider"] != "gcp" {
		t.Fatalf("scoped GCP cloud resources = %+v, want 1 gcp row", cloudRows)
	}
	if len(g.queries) != 1 || !strings.Contains(g.queries[0], "instance.repo_id IN") {
		t.Fatalf("cypher missing instance.repo_id predicate: %v", g.queries)
	}

	// 2. Scoped caller without scope_id grant withholds Vault access paths with
	// Fork 2b limitation token, while still returning Jira work items & Confluence docs.
	g2 := &goal5StoryStubGraph{
		rowsFn: func(cypher string) []map[string]any {
			switch {
			case strings.Contains(cypher, "DOCUMENTS_REPO"):
				return []map[string]any{{"uid": "doc:1", "document_id": "d1", "title": "Checkout Runbook", "document_class": "runbook", "source_system": "confluence"}}
			case strings.Contains(cypher, "LINKED_TO_REPO"):
				return []map[string]any{{"uid": "wi:1", "work_item_key": "PLAT-101", "issue_type": "Epic"}}
			default:
				return nil
			}
		},
	}
	wlCtx := map[string]any{"id": "workload:checkout", "name": "checkout", "repo_id": "repo-checkout"}
	enrichServiceStoryKnowledgeVaultContext(scopedNoScopeCtx, g2, wlCtx, QueryEnrichmentOptions{}, "service_story", "checkout", "repo-checkout")
	if _, hasVault := wlCtx["vault_access_paths"]; hasVault {
		t.Fatalf("vault_access_paths should be withheld when scoped without scope_id grant")
	}
	lims := querycontract.StringSliceVal(wlCtx, "limitations")
	if !querycontract.ContainsString(lims, LimitationVaultAccessPathsRequireUnscopedOrScopeGrant) {
		t.Fatalf("limitations = %v, want %q", lims, LimitationVaultAccessPathsRequireUnscopedOrScopeGrant)
	}
	if len(querycontract.MapSliceValue(wlCtx, "work_items")) != 1 || len(querycontract.MapSliceValue(wlCtx, "documentation_documents")) != 1 {
		t.Fatalf("expected work_items and documentation_documents on story context: %+v", wlCtx)
	}

	// 3. Unscoped (or scope-granted) caller receives Vault access paths (metadata-only)
	// and BuildServiceStoryResponse surfaces all three knowledge/Vault sections,
	// using the real schema labels/edges (DocumentationSection, BINDS_LIVE_WORKLOAD,
	// SecretsIAMServiceAccount, SECRETS_IAM_ASSUMES_IAM_ROLE).
	g3 := &goal5StoryStubGraph{
		rowsFn: func(cypher string) []map[string]any {
			switch {
			case strings.Contains(cypher, "SECRETS_IAM_GRANTS_SECRET_READ"):
				return []map[string]any{{"vault_auth_role_uid": "vr:1", "vault_policy_uid": "vp:1", "secret_path_uid": "sp:1", "kv_path_fingerprint": "sha256:kv-1"}}
			case strings.Contains(cypher, "LINKED_TO_REPO") && !strings.Contains(cypher, "DOCUMENTS_REPO"):
				return []map[string]any{{"uid": "wi:1", "work_item_key": "PLAT-101"}}
			case strings.Contains(cypher, "DOCUMENTS_REPO"):
				return []map[string]any{{"uid": "doc:1", "title": "Checkout Runbook", "document_class": "runbook"}}
			default:
				return nil
			}
		},
	}
	wlCtx3 := map[string]any{"id": "workload:checkout", "name": "checkout", "repo_id": "repo-checkout"}
	enrichServiceStoryKnowledgeVaultContext(context.Background(), g3, wlCtx3, QueryEnrichmentOptions{}, "service_story", "checkout", "repo-checkout")
	story := BuildServiceStoryResponse("checkout", wlCtx3)
	for _, key := range []string{"vault_access_paths", "work_items", "documentation_documents"} {
		if len(querycontract.MapSliceValue(story, key)) != 1 {
			t.Fatalf("story[%q] missing or wrong length: %+v", key, story[key])
		}
	}
	joined := strings.Join(g3.queries, "\n")
	for _, want := range []string{
		"<-[:BINDS_LIVE_WORKLOAD]-(k:KubernetesWorkload)-[:SECRETS_IAM_USES_SERVICE_ACCOUNT]->(sa:SecretsIAMServiceAccount)",
		"[:SECRETS_IAM_ASSUMES_IAM_ROLE]->(c:CloudResource)-[:SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE]",
		"<-[:DOCUMENTS_REPO]-(s:DocumentationSection)",
		"uid: 'docdocument:' + s.document_id",
		"<-[:REFERENCES_WORK_ITEM]-(doc:DocumentationDocument)",
		"coalesce(doc.document_class, doc.document_type, '')",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("service story queries missing %q:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "KubernetesServiceAccount") {
		t.Fatalf("service story query must not reference non-existent KubernetesServiceAccount label:\n%s", joined)
	}
}
