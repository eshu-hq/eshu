// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reverse

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/impact/deployment"
	"github.com/eshu-hq/eshu/go/internal/query/impact/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

type stubGoal5Graph struct {
	queries []string
	rows    []map[string]any
}

func (s *stubGoal5Graph) Run(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
	s.queries = append(s.queries, cypher)
	return s.rows, nil
}

func (s *stubGoal5Graph) RunSingle(_ context.Context, cypher string, _ map[string]any) (map[string]any, error) {
	s.queries = append(s.queries, cypher)
	if len(s.rows) == 0 {
		return nil, nil
	}
	return s.rows[0], nil
}

func TestGoal5AnchorPredicatesAccessAndProvenance(t *testing.T) {
	t.Parallel()

	for _, lbl := range []string{"WorkItem", "DocumentationDocument", "SecretsIAMVaultAuthRole", "SecretsIAMVaultPolicy", "SecretsIAMSecretMetadataPath"} {
		if !IsGoal5AnchorLabel(lbl) {
			t.Fatalf("IsGoal5AnchorLabel(%q) = false, want true", lbl)
		}
		if len(Goal5SelectorPredicates(lbl, true)) == 0 || len(Goal5SelectorPredicates(lbl, false)) == 0 {
			t.Fatalf("missing predicates for %q", lbl)
		}
	}
	if IsGoal5AnchorLabel("CloudResource") {
		t.Fatal("IsGoal5AnchorLabel(CloudResource) = true, want false")
	}

	// Scoped caller without scope_id grant is denied Vault anchors.
	noScopeCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		AllowedRepositoryIDs: []string{"repo-1"},
	})
	noScopeAccess := querycontract.RepositoryAccessFilterFromContext(noScopeCtx)
	if got := Goal5SelectorAccessClause("SecretsIAMVaultAuthRole", noScopeAccess); !strings.Contains(got, "allowed_scope_ids") {
		t.Fatalf("vault access clause without scope grant = %q, want allowed_scope_ids guard", got)
	}
	vaultGraph := &stubGoal5Graph{}
	admitted, err := AdmittedGoal5AnchorKeys(noScopeCtx, vaultGraph, noScopeAccess, "SecretsIAMSecretMetadataPath", []string{"vault-path-1"})
	if err != nil || len(admitted) != 0 || len(vaultGraph.queries) != 0 {
		t.Fatalf("expected zero vault admission without scope grant: admitted=%v queries=%d err=%v", admitted, len(vaultGraph.queries), err)
	}

	// WorkItem trace provenance attaches work_item_context, paths, and workloads.
	wiGraph := &stubGoal5Graph{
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

	// DocumentationDocument trace provenance attaches documentation_context.
	docGraph := &stubGoal5Graph{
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
	docStart := &deployment.ResolvedImpactAnchor{Label: "DocumentationDocument", UID: "doc:1", ID: "doc:1"}
	if err := AttachReverseTraceProvenance(context.Background(), docGraph, ownership.Checker{}, querycontract.RepositoryAccessFilter{}, docStart, 10, docResp, &docPaths); err != nil {
		t.Fatalf("AttachReverseTraceProvenance(DocumentationDocument): %v", err)
	}
	docCtx, ok := docResp["documentation_context"].(map[string]any)
	if !ok || docCtx["document_class"] != "runbook" || len(docPaths) != 1 {
		t.Fatalf("unexpected documentation_context=%+v paths=%+v", docResp["documentation_context"], docPaths)
	}

	// Vault trace provenance attaches metadata-only vault_context when scope granted.
	withScopeCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		AllowedRepositoryIDs: []string{"repo-1"},
		AllowedScopeIDs:      []string{"scope-vault-1"},
	})
	withScopeAccess := querycontract.RepositoryAccessFilterFromContext(withScopeCtx)
	vGraph := &stubGoal5Graph{
		rows: []map[string]any{
			{
				"repo_id": "repo-1", "repo_name": "checkout",
				"vault_mount_join_key": "sha256:mnt-1", "kv_path_fingerprint": "sha256:kv-1",
				"scope_id": "scope-vault-1",
			},
		},
	}
	vResp := map[string]any{}
	vPaths := []map[string]any{}
	vStart := &deployment.ResolvedImpactAnchor{Label: "SecretsIAMSecretMetadataPath", UID: "sp:1", ID: "sp:1"}
	if err := AttachReverseTraceProvenance(withScopeCtx, vGraph, ownership.Checker{}, withScopeAccess, vStart, 10, vResp, &vPaths); err != nil {
		t.Fatalf("AttachReverseTraceProvenance(Vault): %v", err)
	}
	vCtx, ok := vResp["vault_context"].(map[string]any)
	if !ok || vCtx["kv_path_fingerprint"] != "sha256:kv-1" || len(vPaths) != 1 {
		t.Fatalf("unexpected vault_context=%+v paths=%+v", vResp["vault_context"], vPaths)
	}
	if len(vGraph.queries) == 0 || !strings.Contains(vGraph.queries[0], "allowed_scope_ids") {
		t.Fatalf("vault trace query missing scope guard: %v", vGraph.queries)
	}
}
