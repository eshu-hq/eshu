// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reverse

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/impact/deployment"
	"github.com/eshu-hq/eshu/go/internal/query/impact/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

type stubKnowledgeVaultGraph struct {
	queries []string
	rows    []map[string]any
}

func (s *stubKnowledgeVaultGraph) Run(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
	s.queries = append(s.queries, cypher)
	return s.rows, nil
}

func (s *stubKnowledgeVaultGraph) RunSingle(_ context.Context, cypher string, _ map[string]any) (map[string]any, error) {
	s.queries = append(s.queries, cypher)
	if len(s.rows) == 0 {
		return nil, nil
	}
	return s.rows[0], nil
}

func TestKnowledgeVaultAnchorPredicatesAccessAndProvenance(t *testing.T) {
	t.Parallel()

	// F5: exact predicates must use ONLY bare schema-indexed properties (no coalesce, no unindexed fields).
	wantExact := map[string][]string{
		"WorkItem":                     {"n.uid = $selector", "n.work_item_key = $selector"},
		"DocumentationDocument":        {"n.uid = $selector", "n.source_url = $selector"},
		"SecretsIAMVaultAuthRole":      {"n.uid = $selector"},
		"SecretsIAMVaultPolicy":        {"n.uid = $selector"},
		"SecretsIAMSecretMetadataPath": {"n.uid = $selector"},
	}
	for lbl, want := range wantExact {
		if !IsKnowledgeVaultAnchorLabel(lbl) {
			t.Fatalf("IsKnowledgeVaultAnchorLabel(%q) = false, want true", lbl)
		}
		got := KnowledgeVaultSelectorPredicates(lbl, true)
		if !slices.Equal(got, want) {
			t.Fatalf("KnowledgeVaultSelectorPredicates(%q, true) = %v, want %v", lbl, got, want)
		}
		if len(KnowledgeVaultSelectorPredicates(lbl, false)) == 0 {
			t.Fatalf("missing fuzzy predicates for %q", lbl)
		}
	}
	if IsKnowledgeVaultAnchorLabel("CloudResource") {
		t.Fatal("IsKnowledgeVaultAnchorLabel(CloudResource) = true, want false")
	}

	// Scoped caller without scope_id grant is denied Vault anchors.
	noScopeCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		AllowedRepositoryIDs: []string{"repo-1"},
	})
	noScopeAccess := querycontract.RepositoryAccessFilterFromContext(noScopeCtx)
	if got := KnowledgeVaultSelectorAccessClause("SecretsIAMVaultAuthRole", noScopeAccess); !strings.Contains(got, "allowed_scope_ids") {
		t.Fatalf("vault access clause without scope grant = %q, want allowed_scope_ids guard", got)
	}
	// F3: DocumentationDocument access clause traverses DocumentationSection prefix seek + REFERENCES_WORK_ITEM + scope_id.
	docAccessClause := KnowledgeVaultSelectorAccessClause("DocumentationDocument", noScopeAccess)
	for _, want := range []string{
		"s:DocumentationSection",
		"s.uid STARTS WITH ('docsection:' + n.document_id + '|')",
		"s.scope_id = n.scope_id",
		"REFERENCES_WORK_ITEM",
		"n.scope_id IN coalesce($allowed_scope_ids, [])",
	} {
		if !strings.Contains(docAccessClause, want) {
			t.Fatalf("DocumentationDocument access clause missing %q:\n%s", want, docAccessClause)
		}
	}

	vaultGraph := &stubKnowledgeVaultGraph{}
	admitted, err := AdmittedKnowledgeVaultAnchorKeys(noScopeCtx, vaultGraph, noScopeAccess, "SecretsIAMSecretMetadataPath", []string{"vault-path-1"})
	if err != nil || len(admitted) != 0 || len(vaultGraph.queries) != 0 {
		t.Fatalf("expected zero vault admission without scope grant: admitted=%v queries=%d err=%v", admitted, len(vaultGraph.queries), err)
	}

	// WorkItem trace provenance attaches work_item_context, paths, and workloads.
	wiGraph := &stubKnowledgeVaultGraph{
		rows: []map[string]any{
			{
				"repo_id": "repo-1", "repo_name": "checkout",
				"workload_id": "wl-1", "workload_name": "checkout-svc",
				"work_item_key": "PLAT-101", "project_key": "PLAT",
				"issue_type": "Story", "status": "In Progress", "epic_key": "PLAT-10",
			},
		},
	}
	resp := map[string]any{}
	paths := []map[string]any{}
	start := &deployment.ResolvedImpactAnchor{Label: "WorkItem", UID: "wi:1", ID: "wi:1"}
	if err := AttachReverseTraceProvenance(context.Background(), wiGraph, ownership.Checker{}, querycontract.RepositoryAccessFilter{}, start, 10, resp, &paths); err != nil {
		t.Fatalf("AttachReverseTraceProvenance(WorkItem): %v", err)
	}
	if len(paths) != 1 || paths[0]["repo_id"] != "repo-1" {
		t.Fatalf("unexpected paths: %+v", paths)
	}
	wiCtx, ok := resp["work_item_context"].(map[string]any)
	if !ok || wiCtx["work_item_key"] != "PLAT-101" {
		t.Fatalf("unexpected work_item_context: %+v", resp["work_item_context"])
	}

	// F3: DocumentationDocument trace provenance traverses DocumentationSection prefix seek + REFERENCES_WORK_ITEM.
	docGraph := &stubKnowledgeVaultGraph{
		rows: []map[string]any{
			{
				"repo_id": "repo-1", "repo_name": "checkout",
				"document_id": "doc-1", "title": "Checkout Runbook",
				"source_system": "confluence", "space_key": "PLAT", "document_class": "runbook",
			},
		},
	}
	docResp := map[string]any{}
	docPaths := []map[string]any{}
	docStart := &deployment.ResolvedImpactAnchor{Label: "DocumentationDocument", UID: "docdocument:doc-1", ID: "docdocument:doc-1"}
	if err := AttachReverseTraceProvenance(context.Background(), docGraph, ownership.Checker{}, querycontract.RepositoryAccessFilter{}, docStart, 10, docResp, &docPaths); err != nil {
		t.Fatalf("AttachReverseTraceProvenance(DocumentationDocument): %v", err)
	}
	docCtx, ok := docResp["documentation_context"].(map[string]any)
	if !ok || docCtx["document_class"] != "runbook" || len(docPaths) != 1 {
		t.Fatalf("unexpected documentation_context=%+v paths=%+v", docResp["documentation_context"], docPaths)
	}
	for _, want := range []string{
		"s:DocumentationSection",
		"s.uid STARTS WITH ('docsection:' + d.document_id + '|')",
		"REFERENCES_WORK_ITEM",
		"coalesce(d.document_class, d.document_type, '')",
	} {
		if len(docGraph.queries) == 0 || !strings.Contains(docGraph.queries[0], want) {
			t.Fatalf("DocumentationDocument provenance query missing %q:\n%v", want, docGraph.queries)
		}
	}

	// F4: Vault trace provenance covers cloud principal, direct K8s SA, and K8s IRSA/WI cloud-bridge hops.
	withScopeCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		AllowedRepositoryIDs: []string{"repo-1"},
		AllowedScopeIDs:      []string{"scope-vault-1"},
	})
	withScopeAccess := querycontract.RepositoryAccessFilterFromContext(withScopeCtx)
	vGraph := &stubKnowledgeVaultGraph{
		rows: []map[string]any{
			{
				"repo_id": "repo-1", "repo_name": "checkout",
				"workload_id": "wl-1", "workload_name": "checkout-svc",
				"vault_mount_join_key": "sha256:mnt-1", "kv_path_fingerprint": "sha256:kv-1",
				"scope_id": "scope-vault-1",
			},
		},
	}
	vResp := map[string]any{}
	vPaths := []map[string]any{}
	vStart := &deployment.ResolvedImpactAnchor{Label: "SecretsIAMSecretMetadataPath", UID: "vault-path-1", ID: "vault-path-1"}
	if err := AttachReverseTraceProvenance(withScopeCtx, vGraph, ownership.Checker{}, withScopeAccess, vStart, 10, vResp, &vPaths); err != nil {
		t.Fatalf("AttachReverseTraceProvenance(Vault): %v", err)
	}
	vCtx, ok := vResp["vault_context"].(map[string]any)
	if !ok || vCtx["kv_path_fingerprint"] != "sha256:kv-1" || len(vPaths) != 1 {
		t.Fatalf("unexpected vault_context=%+v paths=%+v", vResp["vault_context"], vPaths)
	}
	for _, want := range []string{
		"(sa:SecretsIAMServiceAccount)<-[:SECRETS_IAM_USES_SERVICE_ACCOUNT]-(k:KubernetesWorkload)-[:BINDS_LIVE_WORKLOAD]->(inst:WorkloadInstance)",
		"(c:CloudResource)<-[:SECRETS_IAM_ASSUMES_IAM_ROLE]-(sa:SecretsIAMServiceAccount)",
	} {
		if len(vGraph.queries) == 0 || !strings.Contains(vGraph.queries[0], want) {
			t.Fatalf("Vault provenance query missing %q:\n%v", want, vGraph.queries)
		}
	}
}
