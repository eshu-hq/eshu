// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil"
)

type knowledgeVaultInvestigationGraph struct {
	mu             sync.Mutex
	calls          []resourceInvestigationRunCall
	selectorLabel  string
	selectorRows   []map[string]any
	admittedKeys   []string
	provenanceRows []map[string]any
}

func (g *knowledgeVaultInvestigationGraph) Run(
	_ context.Context,
	cypher string,
	params map[string]any,
) ([]map[string]any, error) {
	g.mu.Lock()
	g.calls = append(g.calls, resourceInvestigationRunCall{cypher: cypher, params: params})
	g.mu.Unlock()

	trimmed := strings.TrimSpace(cypher)
	if strings.HasPrefix(trimmed, "MATCH (n:"+g.selectorLabel+")") {
		return g.selectorRows, nil
	}
	if strings.HasPrefix(trimmed, "UNWIND $keys AS k") {
		rows := make([]map[string]any, 0, len(g.admittedKeys))
		for _, k := range g.admittedKeys {
			rows = append(rows, map[string]any{"key": k})
		}
		return rows, nil
	}
	if strings.Contains(trimmed, "{uid: $uid}") {
		return g.provenanceRows, nil
	}
	return nil, nil
}

func (g *knowledgeVaultInvestigationGraph) RunSingle(
	context.Context,
	string,
	map[string]any,
) (map[string]any, error) {
	return nil, nil
}

func TestResourceInvestigationResourceRefIncludesKnowledgeVaultLabels(t *testing.T) {
	t.Parallel()

	for _, label := range []string{
		"WorkItem",
		"DocumentationDocument",
		"SecretsIAMVaultAuthRole",
		"SecretsIAMVaultPolicy",
		"SecretsIAMSecretMetadataPath",
	} {
		got := ResourceInvestigationResourceRef(&ResourceInvestigationCandidate{
			ID:     "uid:" + label,
			UID:    "uid:" + label,
			Labels: []string{label},
		})
		want := "resource:" + label
		if got != want {
			t.Errorf("ResourceInvestigationResourceRef(%q) = %q, want %q", label, got, want)
		}
	}
}

func TestInvestigateResourceHandlesAllKnowledgeVaultAnchorLabels(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name           string
		query          string
		resourceType   string
		label          string
		uid            string
		selectorRow    map[string]any
		provenanceRows []map[string]any
		wantContextKey string
		wantContextVal map[string]any
		wantPathCount  int
		wantWorkloads  int
		wantAnchorFrag string
	}{
		{
			name:           "WorkItem DEVOPS-7755 with linked repository",
			query:          "DEVOPS-7755",
			label:          "WorkItem",
			uid:            "workitem:jira:DEVOPS-7755",
			selectorRow:    map[string]any{"id": "workitem:jira:DEVOPS-7755", "uid": "workitem:jira:DEVOPS-7755", "name": "DEVOPS-7755", "labels": []any{"WorkItem"}},
			wantAnchorFrag: "MATCH (w:WorkItem {uid: $uid})-[:LINKED_TO_REPO]->(r:Repository)",
			provenanceRows: []map[string]any{{
				"repo_id": "repository:r_payments", "repo_name": "payments-api",
				"workload_id": "workload:payments", "workload_name": "payments-svc",
				"work_item_key": "DEVOPS-7755", "project_key": "DEVOPS",
				"issue_type": "Task", "status": "In Progress", "summary": "Investigate QA query",
			}},
			wantContextKey: "work_item_context",
			wantContextVal: map[string]any{"work_item_key": "DEVOPS-7755", "project_key": "DEVOPS"},
			wantPathCount:  1,
			wantWorkloads:  1,
		},
		{
			name:           "WorkItem DEVOPS-7755 without linked repository returns 200",
			query:          "DEVOPS-7755",
			resourceType:   "work_item",
			label:          "WorkItem",
			uid:            "workitem:jira:DEVOPS-7755",
			selectorRow:    map[string]any{"id": "workitem:jira:DEVOPS-7755", "uid": "workitem:jira:DEVOPS-7755", "name": "DEVOPS-7755", "labels": []any{"WorkItem"}},
			wantAnchorFrag: "MATCH (w:WorkItem {uid: $uid})-[:LINKED_TO_REPO]->(r:Repository)",
			provenanceRows: nil,
			wantPathCount:  0,
			wantWorkloads:  0,
		},
		{
			name:           "DocumentationDocument",
			query:          "docdocument:runbook-1",
			resourceType:   "documentation",
			label:          "DocumentationDocument",
			uid:            "docdocument:runbook-1",
			selectorRow:    map[string]any{"id": "docdocument:runbook-1", "uid": "docdocument:runbook-1", "name": "Payments Runbook", "labels": []any{"DocumentationDocument"}},
			wantAnchorFrag: "MATCH (d:DocumentationDocument {uid: $uid})",
			provenanceRows: []map[string]any{{
				"repo_id": "repository:r_payments", "repo_name": "payments-api",
				"workload_id": "workload:payments", "workload_name": "payments-svc",
				"document_id": "runbook-1", "title": "Payments Runbook",
				"source_system": "confluence", "space_key": "OPS", "document_class": "runbook",
			}},
			wantContextKey: "documentation_context",
			wantContextVal: map[string]any{"document_id": "runbook-1", "space_key": "OPS", "document_class": "runbook"},
			wantPathCount:  1,
			wantWorkloads:  1,
		},
		{
			name:           "SecretsIAMVaultAuthRole",
			query:          "vault:authrole:prod-app",
			resourceType:   "vault_role",
			label:          "SecretsIAMVaultAuthRole",
			uid:            "vault:authrole:prod-app",
			selectorRow:    map[string]any{"id": "vault:authrole:prod-app", "uid": "vault:authrole:prod-app", "name": "prod-app", "labels": []any{"SecretsIAMVaultAuthRole"}},
			wantAnchorFrag: "MATCH (vr:SecretsIAMVaultAuthRole {uid: $uid})",
			provenanceRows: []map[string]any{{
				"repo_id": "repository:r_payments", "repo_name": "payments-api",
				"workload_id": "workload:payments", "workload_name": "payments-svc",
				"vault_mount_join_key": "sha256:mnt-1", "scope_id": "scope:vault-prod",
			}},
			wantContextKey: "vault_context",
			wantContextVal: map[string]any{"label": "SecretsIAMVaultAuthRole", "scope_id": "scope:vault-prod"},
			wantPathCount:  1,
			wantWorkloads:  1,
		},
		{
			name:           "SecretsIAMVaultPolicy",
			query:          "vault:policy:prod-read",
			resourceType:   "vault_policy",
			label:          "SecretsIAMVaultPolicy",
			uid:            "vault:policy:prod-read",
			selectorRow:    map[string]any{"id": "vault:policy:prod-read", "uid": "vault:policy:prod-read", "name": "prod-read", "labels": []any{"SecretsIAMVaultPolicy"}},
			wantAnchorFrag: "MATCH (n:SecretsIAMVaultPolicy {uid: $uid})",
			provenanceRows: []map[string]any{{
				"repo_id": "repository:r_payments", "repo_name": "payments-api",
				"workload_id": "workload:payments", "workload_name": "payments-svc",
				"vault_mount_join_key": "sha256:mnt-1", "scope_id": "scope:vault-prod",
			}},
			wantContextKey: "vault_context",
			wantContextVal: map[string]any{"label": "SecretsIAMVaultPolicy", "scope_id": "scope:vault-prod"},
			wantPathCount:  1,
			wantWorkloads:  1,
		},
		{
			name:           "SecretsIAMSecretMetadataPath",
			query:          "vault:path:kv-prod-payments",
			resourceType:   "secret_path",
			label:          "SecretsIAMSecretMetadataPath",
			uid:            "vault:path:kv-prod-payments",
			selectorRow:    map[string]any{"id": "vault:path:kv-prod-payments", "uid": "vault:path:kv-prod-payments", "name": "kv-prod-payments", "labels": []any{"SecretsIAMSecretMetadataPath"}},
			wantAnchorFrag: "MATCH (n:SecretsIAMSecretMetadataPath {uid: $uid})",
			provenanceRows: []map[string]any{{
				"repo_id": "repository:r_payments", "repo_name": "payments-api",
				"workload_id": "workload:payments", "workload_name": "payments-svc",
				"vault_mount_join_key": "sha256:mnt-1", "kv_path_fingerprint": "sha256:kv-1",
				"scope_id": "scope:vault-prod",
			}},
			wantContextKey: "vault_context",
			wantContextVal: map[string]any{"label": "SecretsIAMSecretMetadataPath", "kv_path_fingerprint": "sha256:kv-1"},
			wantPathCount:  1,
			wantWorkloads:  1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			graph := &knowledgeVaultInvestigationGraph{
				selectorLabel:  tc.label,
				selectorRows:   []map[string]any{tc.selectorRow},
				provenanceRows: tc.provenanceRows,
			}
			handler := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
			mux := http.NewServeMux()
			handler.Mount(mux)

			body, err := json.Marshal(map[string]any{
				"query":         tc.query,
				"resource_type": tc.resourceType,
				"limit":         10,
			})
			if err != nil {
				t.Fatalf("marshal request: %v", err)
			}
			req := httptest.NewRequest(http.MethodPost, "/api/v0/impact/resource-investigation", bytes.NewReader(body))
			req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)

			if got, want := w.Code, http.StatusOK; got != want {
				t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
			}
			data := testutil.DecodeImpactEnvelopeData(t, w)
			resolution := data["target_resolution"].(map[string]any)
			if got, want := resolution["status"], "resolved"; got != want {
				t.Fatalf("resolution.status = %#v, want %#v", got, want)
			}
			paths := data["provisioning_paths"].([]any)
			if got, want := len(paths), tc.wantPathCount; got != want {
				t.Fatalf("provisioning_paths len = %d, want %d; data=%#v", got, want, data)
			}
			workloads := data["workloads"].([]any)
			if got, want := len(workloads), tc.wantWorkloads; got != want {
				t.Fatalf("workloads len = %d, want %d", got, want)
			}
			if tc.wantContextKey != "" {
				ctxMap, ok := data[tc.wantContextKey].(map[string]any)
				if !ok {
					t.Fatalf("response missing %q: %#v", tc.wantContextKey, data)
				}
				for k, wantV := range tc.wantContextVal {
					if gotV := ctxMap[k]; gotV != wantV {
						t.Errorf("%s[%q] = %#v, want %#v", tc.wantContextKey, k, gotV, wantV)
					}
				}
			}
			var sawProvenance bool
			for _, call := range graph.calls {
				if strings.Contains(call.cypher, tc.wantAnchorFrag) {
					sawProvenance = true
					if gotUID := call.params["uid"]; gotUID != tc.uid {
						t.Fatalf("provenance uid param = %#v, want %q", gotUID, tc.uid)
					}
				}
				if strings.Contains(call.cypher, "MATCH (instance:WorkloadInstance)") {
					t.Fatalf("knowledge/vault label unexpectedly fell through to infra section loader:\n%s", call.cypher)
				}
			}
			if !sawProvenance {
				t.Fatalf("expected indexed provenance query containing %q, calls=%#v", tc.wantAnchorFrag, graph.calls)
			}
		})
	}
}

func TestInvestigateResourceKnowledgeVaultScopedTokenIsolation(t *testing.T) {
	t.Parallel()

	t.Run("scoped caller admitted for WorkItem via LINKED_TO_REPO", func(t *testing.T) {
		t.Parallel()

		graph := &knowledgeVaultInvestigationGraph{
			selectorLabel: "WorkItem",
			selectorRows: []map[string]any{{
				"id": "workitem:jira:DEVOPS-7755", "uid": "workitem:jira:DEVOPS-7755",
				"name": "DEVOPS-7755", "labels": []any{"WorkItem"},
			}},
			admittedKeys: []string{"workitem:jira:DEVOPS-7755"},
			provenanceRows: []map[string]any{{
				"repo_id": "repository:r_allowed", "repo_name": "allowed-svc",
				"work_item_key": "DEVOPS-7755", "project_key": "DEVOPS",
			}},
		}
		handler := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
		mux := http.NewServeMux()
		handler.Mount(mux)

		req := httptest.NewRequest(
			http.MethodPost,
			"/api/v0/impact/resource-investigation",
			bytes.NewBufferString(`{"query":"DEVOPS-7755","resource_type":"work_item","limit":10}`),
		)
		req = req.WithContext(auth.ContextWithAuthContext(req.Context(), testutil.ScopedTestAuthContext("tenant-a", []string{"repository:r_allowed"})))
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if got, want := w.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
		}
		data := testutil.DecodeImpactEnvelopeData(t, w)
		resolution := data["target_resolution"].(map[string]any)
		if got, want := resolution["status"], "resolved"; got != want {
			t.Fatalf("resolution.status = %#v, want resolved", got)
		}
		var sawOwnershipCheck, sawScopedProvenance bool
		for _, call := range graph.calls {
			if strings.Contains(call.cypher, "UNWIND $keys AS k") && strings.Contains(call.cypher, "MATCH (n:WorkItem {uid: k})-[:LINKED_TO_REPO]->(r:Repository)") {
				sawOwnershipCheck = true
			}
			if strings.Contains(call.cypher, "MATCH (w:WorkItem {uid: $uid})") && strings.Contains(call.cypher, "r.id IN $allowed_repository_ids") {
				sawScopedProvenance = true
			}
		}
		if !sawOwnershipCheck {
			t.Fatalf("scoped WorkItem resolution skipped AdmittedKnowledgeVaultAnchorKeys: %#v", graph.calls)
		}
		if !sawScopedProvenance {
			t.Fatalf("scoped WorkItem provenance missing repository grant predicate: %#v", graph.calls)
		}
	})

	t.Run("scoped caller denied for ungranted WorkItem returns no_match without provenance", func(t *testing.T) {
		t.Parallel()

		graph := &knowledgeVaultInvestigationGraph{
			selectorLabel: "WorkItem",
			selectorRows: []map[string]any{{
				"id": "workitem:jira:DEVOPS-7755", "uid": "workitem:jira:DEVOPS-7755",
				"name": "DEVOPS-7755", "labels": []any{"WorkItem"},
			}},
			admittedKeys: nil,
			provenanceRows: []map[string]any{{
				"repo_id": "repository:r_secret", "repo_name": "secret-svc",
				"work_item_key": "DEVOPS-7755",
			}},
		}
		handler := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
		mux := http.NewServeMux()
		handler.Mount(mux)

		req := httptest.NewRequest(
			http.MethodPost,
			"/api/v0/impact/resource-investigation",
			bytes.NewBufferString(`{"query":"DEVOPS-7755","resource_type":"work_item","limit":10}`),
		)
		req = req.WithContext(auth.ContextWithAuthContext(req.Context(), testutil.ScopedTestAuthContext("tenant-a", []string{"repository:r_other"})))
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if got, want := w.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
		}
		data := testutil.DecodeImpactEnvelopeData(t, w)
		resolution := data["target_resolution"].(map[string]any)
		if got, want := resolution["status"], "no_match"; got != want {
			t.Fatalf("resolution.status = %#v, want no_match", got)
		}
		for _, call := range graph.calls {
			if strings.Contains(call.cypher, "{uid: $uid}") {
				t.Fatalf("ungranted WorkItem must not run provenance read:\n%s", call.cypher)
			}
		}
	})

	t.Run("scoped caller without scope grant denied Vault anchor; with scope grant succeeds", func(t *testing.T) {
		t.Parallel()

		for _, withScope := range []bool{false, true} {
			graph := &knowledgeVaultInvestigationGraph{
				selectorLabel: "SecretsIAMVaultAuthRole",
				selectorRows: []map[string]any{{
					"id": "vault:authrole:prod-app", "uid": "vault:authrole:prod-app",
					"name": "prod-app", "labels": []any{"SecretsIAMVaultAuthRole"},
				}},
				admittedKeys: []string{"vault:authrole:prod-app"},
				provenanceRows: []map[string]any{{
					"repo_id": "repository:r_allowed", "repo_name": "allowed-svc",
					"vault_mount_join_key": "sha256:mnt-1", "scope_id": "scope:vault-prod",
				}},
			}
			handler := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
			mux := http.NewServeMux()
			handler.Mount(mux)

			ac := testutil.ScopedTestAuthContext("tenant-a", []string{"repository:r_allowed"})
			if withScope {
				ac.AllowedScopeIDs = []string{"scope:vault-prod"}
			}
			req := httptest.NewRequest(
				http.MethodPost,
				"/api/v0/impact/resource-investigation",
				bytes.NewBufferString(`{"query":"vault:authrole:prod-app","resource_type":"vault_role","limit":10}`),
			)
			req = req.WithContext(auth.ContextWithAuthContext(req.Context(), ac))
			req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)

			if got, want := w.Code, http.StatusOK; got != want {
				t.Fatalf("withScope=%v status = %d, want %d; body = %s", withScope, got, want, w.Body.String())
			}
			data := testutil.DecodeImpactEnvelopeData(t, w)
			resolution := data["target_resolution"].(map[string]any)
			wantStatus := "no_match"
			if withScope {
				wantStatus = "resolved"
			}
			if got := resolution["status"]; got != wantStatus {
				t.Fatalf("withScope=%v resolution.status = %#v, want %q", withScope, got, wantStatus)
			}
		}
	})
}
