// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iam

import (
	"context"
	"strings"
	"testing"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

const secretsIAMGraphEvidence = "reducer/secrets-iam-graph"

func saNodeRows() []map[string]any {
	return []map[string]any{
		{"uid": "sha256:sa1", "scope_id": "scope-1", "generation_id": "gen-1", "evidence_source": secretsIAMGraphEvidence, "confidence": "exact"},
		{"uid": "sha256:sa2", "scope_id": "scope-1", "generation_id": "gen-1", "evidence_source": secretsIAMGraphEvidence, "confidence": "exact"},
	}
}

func TestSecretsIAMGraphWriterEmptyRowsIsNoOp(t *testing.T) {
	t.Parallel()

	exec := &recordingExecutor{}
	w := NewSecretsIAMGraphWriter(exec, 0)
	if err := w.WriteServiceAccountNodes(context.Background(), nil); err != nil {
		t.Fatalf("WriteServiceAccountNodes(nil) error = %v", err)
	}
	if len(exec.calls) != 0 {
		t.Fatalf("empty rows issued %d statements, want 0", len(exec.calls))
	}
}

func TestSecretsIAMGraphWriterNilExecutor(t *testing.T) {
	t.Parallel()

	w := &SecretsIAMGraphWriter{}
	if err := w.WriteServiceAccountNodes(context.Background(), saNodeRows()); err == nil {
		t.Fatal("nil executor: error = nil, want non-nil")
	}
}

func TestSecretsIAMGraphWriterNodeCypherShape(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		label string
		call  func(*SecretsIAMGraphWriter) error
	}{
		{"service_account", "SecretsIAMServiceAccount", func(w *SecretsIAMGraphWriter) error {
			return w.WriteServiceAccountNodes(context.Background(), saNodeRows())
		}},
		{"vault_auth_role", "SecretsIAMVaultAuthRole", func(w *SecretsIAMGraphWriter) error {
			return w.WriteVaultAuthRoleNodes(context.Background(), []map[string]any{{"uid": "sha256:vr", "vault_mount_join_key": "k", "scope_id": "scope-1"}})
		}},
		{"vault_policy", "SecretsIAMVaultPolicy", func(w *SecretsIAMGraphWriter) error {
			return w.WriteVaultPolicyNodes(context.Background(), []map[string]any{{"uid": "sha256:pol", "scope_id": "scope-1"}})
		}},
		{"secret_metadata_path", "SecretsIAMSecretMetadataPath", func(w *SecretsIAMGraphWriter) error {
			return w.WriteSecretMetadataPathNodes(context.Background(), []map[string]any{{"uid": "sha256:path", "vault_mount_join_key": "k", "kv_path_fingerprint": "fp", "scope_id": "scope-1"}})
		}},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			exec := &recordingExecutor{}
			if err := tc.call(NewSecretsIAMGraphWriter(exec, 0)); err != nil {
				t.Fatalf("%s write error = %v", tc.name, err)
			}
			if len(exec.calls) != 1 {
				t.Fatalf("%s statements = %d, want 1", tc.name, len(exec.calls))
			}
			c := exec.calls[0].Cypher
			mergeTarget := "MERGE (n:" + tc.label + " {uid: row.uid})"
			for _, want := range []string{
				"UNWIND $rows AS row",
				mergeTarget,
				"n.scope_id = row.scope_id",
				"n.scope_ids = CASE",
				"WHEN n.scope_ids IS NULL THEN [row.scope_id]",
				"WHEN NOT row.scope_id IN n.scope_ids THEN n.scope_ids + row.scope_id",
			} {
				if !strings.Contains(c, want) {
					t.Fatalf("%s node cypher missing %q:\n%s", tc.name, want, c)
				}
			}
			if exec.calls[0].Operation != sourcecypher.OperationCanonicalUpsert {
				t.Fatalf("operation = %q, want canonical_upsert", exec.calls[0].Operation)
			}
			// MERGE identity must be uid-only — no mutable property in the MERGE clause.
			mergeLine := c[strings.Index(c, "MERGE") : strings.Index(c, "MERGE")+len(mergeTarget)]
			if strings.Contains(mergeLine, "confidence") || strings.Contains(mergeLine, "scope_id") {
				t.Fatalf("MERGE identity is not uid-only: %q", mergeLine)
			}
		})
	}
}

func TestSecretsIAMGraphWriterEdgeCypherMatchesEndpoints(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		call func(*SecretsIAMGraphWriter) error
		want []string
	}{
		{"uses_service_account", func(w *SecretsIAMGraphWriter) error {
			return w.WriteUsesServiceAccountEdges(context.Background(), []map[string]any{{"workload_uid": "wl-1", "service_account_uid": "sha256:sa1", "scope_id": "scope-1"}})
		}, []string{"MATCH (w:KubernetesWorkload {uid: row.workload_uid})", "MATCH (s:SecretsIAMServiceAccount {uid: row.service_account_uid})", "MERGE (w)-[rel:SECRETS_IAM_USES_SERVICE_ACCOUNT]->(s)"}},
		{"grants_secret_read", func(w *SecretsIAMGraphWriter) error {
			return w.WriteGrantsSecretReadEdges(context.Background(), []map[string]any{{"vault_policy_uid": "sha256:pol", "secret_path_uid": "sha256:path", "scope_id": "scope-1", "capabilities": []string{"read"}}})
		}, []string{"MATCH (p:SecretsIAMVaultPolicy {uid: row.vault_policy_uid})", "MATCH (s:SecretsIAMSecretMetadataPath {uid: row.secret_path_uid})", "MERGE (p)-[rel:SECRETS_IAM_GRANTS_SECRET_READ]->(s)", "rel.capabilities = row.capabilities"}},
		{"assumes_iam_role", func(w *SecretsIAMGraphWriter) error {
			return w.WriteAssumesIAMRoleEdges(context.Background(), []map[string]any{{"service_account_uid": "sha256:sa1", "cloud_resource_uid": "cr-uid", "assume_mode": "web_identity", "scope_id": "scope-1"}})
		}, []string{"MATCH (s:SecretsIAMServiceAccount {uid: row.service_account_uid})", "MATCH (c:CloudResource {uid: row.cloud_resource_uid})", "MERGE (s)-[rel:SECRETS_IAM_ASSUMES_IAM_ROLE]->(c)", "rel.assume_mode = row.assume_mode"}},
		{"authenticates_vault_role", func(w *SecretsIAMGraphWriter) error {
			return w.WriteAuthenticatesVaultRoleEdges(context.Background(), []map[string]any{{"service_account_uid": "sha256:sa1", "vault_auth_role_uid": "sha256:vr", "scope_id": "scope-1"}})
		}, []string{"MATCH (s:SecretsIAMServiceAccount {uid: row.service_account_uid})", "MATCH (v:SecretsIAMVaultAuthRole {uid: row.vault_auth_role_uid})", "MERGE (s)-[rel:SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE]->(v)"}},
		{"cloud_authenticates_vault_role", func(w *SecretsIAMGraphWriter) error {
			return w.WriteCloudAuthenticatesVaultRoleEdges(context.Background(), []map[string]any{{"cloud_resource_uid": "cr-uid", "vault_auth_role_uid": "sha256:vr", "principal_kind": "aws_iam_principal", "auth_method": "aws", "match_basis": "exact_bound_principal", "scope_id": "scope-1"}})
		}, []string{"MATCH (c:CloudResource {uid: row.cloud_resource_uid})", "MATCH (v:SecretsIAMVaultAuthRole {uid: row.vault_auth_role_uid})", "MERGE (c)-[rel:SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE]->(v)", "rel.principal_kind = row.principal_kind", "rel.auth_method = row.auth_method", "rel.match_basis = row.match_basis"}},
		{"uses_vault_policy", func(w *SecretsIAMGraphWriter) error {
			return w.WriteUsesVaultPolicyEdges(context.Background(), []map[string]any{{"vault_auth_role_uid": "sha256:vr", "vault_policy_uid": "sha256:pol", "scope_id": "scope-1"}})
		}, []string{"MATCH (v:SecretsIAMVaultAuthRole {uid: row.vault_auth_role_uid})", "MATCH (p:SecretsIAMVaultPolicy {uid: row.vault_policy_uid})", "MERGE (v)-[rel:SECRETS_IAM_USES_VAULT_POLICY]->(p)"}},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			exec := &recordingExecutor{}
			if err := tc.call(NewSecretsIAMGraphWriter(exec, 0)); err != nil {
				t.Fatalf("%s error = %v", tc.name, err)
			}
			if len(exec.calls) != 1 {
				t.Fatalf("%s statements = %d, want 1", tc.name, len(exec.calls))
			}
			for _, want := range tc.want {
				if !strings.Contains(exec.calls[0].Cypher, want) {
					t.Fatalf("%s cypher missing %q:\n%s", tc.name, want, exec.calls[0].Cypher)
				}
			}
		})
	}
}

// TestSecretsIAMCloudAuthenticatesVaultRoleNeverCreatesCloudResource proves
// the bridge edge only MATCHes the CloudResource endpoint: no MERGE or CREATE
// ever names CloudResource, so a missing node makes the row a no-op.
func TestSecretsIAMCloudAuthenticatesVaultRoleNeverCreatesCloudResource(t *testing.T) {
	t.Parallel()
	c := SecretsIAMCloudAuthenticatesVaultRoleEdgeUpsertCypher
	for _, banned := range []string{"MERGE (c:CloudResource", "CREATE (c", "MERGE (v:SecretsIAMVaultAuthRole"} {
		if strings.Contains(c, banned) {
			t.Fatalf("cloud bridge cypher contains %q:\n%s", banned, c)
		}
	}
}

func TestSecretsIAMGraphWriterRetractIsScoped(t *testing.T) {
	t.Parallel()

	exec := &recordingExecutor{}
	w := NewSecretsIAMGraphWriter(exec, 0)
	if err := w.RetractScope(context.Background(), []string{"scope-1"}, secretsIAMGraphEvidence); err != nil {
		t.Fatalf("RetractScope error = %v", err)
	}
	// Nine edge-anchored endpoint ownership releases + six scope-owned edge
	// retracts + four indexed primary orphan-guarded node prunes (#13587).
	if len(exec.calls) != 19 {
		t.Fatalf("retract statements = %d, want 19", len(exec.calls))
	}
	var sawRelease, sawEdge, sawNodeDelete int
	lastRelease := -1
	firstEdgeRetract := -1
	lastEdgeRetract := -1
	firstNodeDelete := -1
	for i, stmt := range exec.calls {
		if stmt.Operation != sourcecypher.OperationCanonicalRetract {
			t.Fatalf("retract operation = %q", stmt.Operation)
		}
		for _, want := range []string{
			"scope_id = $scope_id",
			"evidence_source = $evidence_source",
		} {
			if !strings.Contains(stmt.Cypher, want) {
				t.Fatalf("retract missing %q:\n%s", want, stmt.Cypher)
			}
		}
		if strings.Contains(stmt.Cypher, " IN $scope_ids") || strings.Contains(stmt.Cypher, "UNWIND $scope_ids") {
			t.Fatalf("retract uses list predicate or UNWIND mutation path:\n%s", stmt.Cypher)
		}
		if strings.Contains(stmt.Cypher, "WITH DISTINCT n") {
			sawRelease++
			lastRelease = i
			if strings.Contains(stmt.Cypher, "DELETE") {
				t.Fatalf("endpoint release must not delete:\n%s", stmt.Cypher)
			}
			for _, want := range []string{
				"SET n._scope_lock = true",
				"REMOVE n._scope_lock",
				"coalesce(n.scope_id, '') = $scope_id",
				"WHEN n.scope_id IS NULL OR n.scope_id = '' THEN edge_owners",
				"WHEN size(next_owners) = 0 THEN $scope_id",
			} {
				if !strings.Contains(stmt.Cypher, want) {
					t.Fatalf("endpoint release missing %q:\n%s", want, stmt.Cypher)
				}
			}
		}
		if strings.Contains(stmt.Cypher, "DELETE rel") {
			sawEdge++
			if firstEdgeRetract == -1 {
				firstEdgeRetract = i
			}
			lastEdgeRetract = i
		}
		if strings.Contains(stmt.Cypher, "DELETE n") {
			sawNodeDelete++
			if firstNodeDelete == -1 {
				firstNodeDelete = i
			}
			if strings.Contains(stmt.Cypher, "DETACH") {
				t.Fatalf("node prune uses DETACH, which would wipe another scope's edges:\n%s", stmt.Cypher)
			}
			if !strings.Contains(stmt.Cypher, "NOT EXISTS { MATCH (n)-[]-() }") {
				t.Fatalf("node prune missing orphan guard:\n%s", stmt.Cypher)
			}
			for _, want := range []string{
				"SET n._scope_lock = true",
				"REMOVE n._scope_lock",
				"[x IN coalesce(n.scope_ids, [n.scope_id]) WHERE x <> $scope_id] AS remaining",
				"collect(DISTINCT r.scope_id) AS edge_owners",
				"SET n.scope_ids = next_owners,",
				"n.scope_id = CASE WHEN size(next_owners) > 0 THEN next_owners[0] ELSE n.scope_id END",
				"WHERE size(next_owners) = 0 AND NOT EXISTS { MATCH (n)-[]-() }",
			} {
				if !strings.Contains(stmt.Cypher, want) {
					t.Fatalf("node prune missing ownership handoff %q:\n%s", want, stmt.Cypher)
				}
			}
		}
		// Retract must never touch the retained endpoint nodes.
		if strings.Contains(stmt.Cypher, "DETACH DELETE w") || strings.Contains(stmt.Cypher, "DELETE (w:KubernetesWorkload)") || strings.Contains(stmt.Cypher, "DELETE (r:CloudResource)") {
			t.Fatalf("retract deletes a retained endpoint node:\n%s", stmt.Cypher)
		}
	}
	if sawRelease != 9 || sawEdge != 6 || sawNodeDelete != 4 {
		t.Fatalf("retract shape: release=%d edge=%d nodeDelete=%d, want 9, 6, 4", sawRelease, sawEdge, sawNodeDelete)
	}
	if lastRelease >= firstEdgeRetract || lastEdgeRetract >= firstNodeDelete {
		t.Fatalf("retract phase order wrong: lastRelease=%d firstEdge=%d lastEdge=%d firstNode=%d", lastRelease, firstEdgeRetract, lastEdgeRetract, firstNodeDelete)
	}
	// Every owned edge type gets an explicit scope-scoped retract.
	joined := ""
	for _, stmt := range exec.calls {
		joined += stmt.Cypher + "\n"
	}
	for _, rel := range []string{
		"SECRETS_IAM_USES_SERVICE_ACCOUNT",
		"SECRETS_IAM_ASSUMES_IAM_ROLE",
		"SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE",
		"SECRETS_IAM_USES_VAULT_POLICY",
		"SECRETS_IAM_GRANTS_SECRET_READ",
	} {
		if !strings.Contains(joined, "[rel:"+rel+"]") {
			t.Fatalf("retract missing explicit edge retract for %s", rel)
		}
	}
	if got, ok := exec.calls[0].Parameters["scope_id"].(string); !ok || got != "scope-1" {
		t.Fatalf("retract scope_id param = %v", exec.calls[0].Parameters["scope_id"])
	}

	// Empty scope set is a no-op.
	exec2 := &recordingExecutor{}
	if err := NewSecretsIAMGraphWriter(exec2, 0).RetractScope(context.Background(), nil, secretsIAMGraphEvidence); err != nil || len(exec2.calls) != 0 {
		t.Fatalf("empty retract: err=%v calls=%d", err, len(exec2.calls))
	}
}

func TestSecretsIAMGraphWriterRetractUsesSequentialStatements(t *testing.T) {
	t.Parallel()

	exec := &secretsIAMRecordingGroupExecutor{}
	w := NewSecretsIAMGraphWriter(exec, 0)
	if err := w.RetractScope(context.Background(), []string{"scope-1"}, secretsIAMGraphEvidence); err != nil {
		t.Fatalf("RetractScope error = %v", err)
	}
	if exec.groupCalls != 0 {
		t.Fatalf("RetractScope used ExecuteGroup %d times, want 0", exec.groupCalls)
	}
	if got, want := len(exec.calls), 19; got != want {
		t.Fatalf("RetractScope Execute calls = %d, want %d (9 edge-anchored endpoint release + 6 edge + 4 primary indexed node)", got, want)
	}

	exec.calls = nil
	if err := w.WriteServiceAccountNodes(context.Background(), saNodeRows()); err != nil {
		t.Fatalf("WriteServiceAccountNodes error = %v", err)
	}
	if exec.groupCalls != 1 {
		t.Fatalf("WriteServiceAccountNodes ExecuteGroup calls = %d, want 1", exec.groupCalls)
	}
	if len(exec.calls) != 0 {
		t.Fatalf("WriteServiceAccountNodes Execute calls = %d, want 0", len(exec.calls))
	}
}

func TestSecretsIAMGraphWriterRetractScopeDeletesCloudAuthEdgesExplicitly(t *testing.T) {
	t.Parallel()

	exec := &recordingExecutor{}
	w := NewSecretsIAMGraphWriter(exec, 0)
	if err := w.RetractScope(context.Background(), []string{"aws-scope"}, secretsIAMGraphEvidence); err != nil {
		t.Fatalf("RetractScope error = %v", err)
	}
	wantCypher := "MATCH (:CloudResource)-[rel:SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE]->()\nUSING INDEX SEEK rel:SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE(scope_id)\nWHERE rel.scope_id = $scope_id AND rel.evidence_source = $evidence_source\nDELETE rel"
	found := false
	for _, stmt := range exec.calls {
		if stmt.Cypher == wantCypher {
			found = true
			if stmt.Parameters["scope_id"] != "aws-scope" || stmt.Parameters["evidence_source"] != secretsIAMGraphEvidence {
				t.Fatalf("cloud auth edge retract params = %#v", stmt.Parameters)
			}
		}
	}
	if !found {
		t.Fatalf("RetractScope missing explicit CloudResource->VaultRole edge retract (leaves stale edges when VaultAuthRole.scope_id was overwritten by another scope)")
	}
}

// TestSecretsIAMGraphWriterRetractScopeIsCrossScopeSafe pins the statement
// shape behind the Defect 1 fix (#13587): retracting scope B deletes only
// scope B's edges first, then prunes a SecretsIAM* node only when it is
// stamped to scope B and has no remaining relationship. A shared
// SecretsIAMServiceAccount that still carries scope A's
// SECRETS_IAM_ASSUMES_IAM_ROLE or SECRETS_IAM_USES_SERVICE_ACCOUNT edge
// therefore survives, because no statement DETACH DELETEs it and the prune's
// orphan guard excludes connected nodes. Live multi-scope graph behavior is
// proven in secrets_graph_multi_scope_live_test.go.
func TestSecretsIAMGraphWriterRetractScopeIsCrossScopeSafe(t *testing.T) {
	t.Parallel()

	exec := &recordingExecutor{}
	w := NewSecretsIAMGraphWriter(exec, 0)
	if err := w.RetractScope(context.Background(), []string{"scope-b"}, secretsIAMGraphEvidence); err != nil {
		t.Fatalf("RetractScope error = %v", err)
	}
	sawPrimaryServiceAccountPrune := false
	sawEdgeAnchoredRelease := false
	for _, stmt := range exec.calls {
		if got := stmt.Parameters["scope_id"]; got != "scope-b" {
			t.Fatalf("retract statement carries scope_id %v, want scope-b only:\n%s", got, stmt.Cypher)
		}
		if strings.Contains(stmt.Cypher, "DETACH DELETE") {
			t.Fatalf("retract still DETACH DELETEs, which clobbers other scopes' edges on shared nodes:\n%s", stmt.Cypher)
		}
		if strings.Contains(stmt.Cypher, "MATCH (n:SecretsIAMServiceAccount {scope_id: $scope_id})") {
			sawPrimaryServiceAccountPrune = true
			for _, want := range []string{
				"SET n._scope_lock = true",
				"REMOVE n._scope_lock",
				"n.evidence_source = $evidence_source",
				"collect(DISTINCT r.scope_id) AS edge_owners",
				"SET n.scope_ids = next_owners,",
				"size(next_owners) = 0 AND NOT EXISTS { MATCH (n)-[]-() }",
				"DELETE n",
			} {
				if !strings.Contains(stmt.Cypher, want) {
					t.Fatalf("primary service-account prune missing %q:\n%s", want, stmt.Cypher)
				}
			}
		}
		if strings.Contains(stmt.Cypher, "MATCH (n:SecretsIAMServiceAccount)-[rel:SECRETS_IAM_ASSUMES_IAM_ROLE]->(:CloudResource)") {
			sawEdgeAnchoredRelease = true
			for _, want := range []string{
				"rel.scope_id = $scope_id",
				"SET n._scope_lock = true",
				"coalesce(n.scope_id, '') = $scope_id",
				"WHEN n.scope_id IS NULL OR n.scope_id = '' THEN edge_owners",
			} {
				if !strings.Contains(stmt.Cypher, want) {
					t.Fatalf("edge-anchored service-account release missing %q:\n%s", want, stmt.Cypher)
				}
			}
		}
	}
	if !sawPrimaryServiceAccountPrune || !sawEdgeAnchoredRelease {
		t.Fatalf("retract missing primary (%v) or edge-anchored release (%v) SecretsIAMServiceAccount statement", sawPrimaryServiceAccountPrune, sawEdgeAnchoredRelease)
	}
}

func TestSecretsIAMGraphWriterBatches(t *testing.T) {
	t.Parallel()

	rows := make([]map[string]any, 0, 5)
	for i := 0; i < 5; i++ {
		rows = append(rows, map[string]any{"uid": string(rune('a' + i)), "scope_id": "scope-1"})
	}
	exec := &recordingExecutor{}
	if err := NewSecretsIAMGraphWriter(exec, 2).WriteVaultPolicyNodes(context.Background(), rows); err != nil {
		t.Fatalf("WriteVaultPolicyNodes error = %v", err)
	}
	if len(exec.calls) != 3 { // 2 + 2 + 1
		t.Fatalf("batched statements = %d, want 3", len(exec.calls))
	}
}

type secretsIAMRecordingGroupExecutor struct {
	calls      []sourcecypher.Statement
	groupCalls int
}

func (e *secretsIAMRecordingGroupExecutor) Execute(_ context.Context, stmt sourcecypher.Statement) error {
	e.calls = append(e.calls, stmt)
	return nil
}

func (e *secretsIAMRecordingGroupExecutor) ExecuteGroup(_ context.Context, _ []sourcecypher.Statement) error {
	e.groupCalls++
	return nil
}
