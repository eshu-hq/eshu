// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_neo4j_answer_truth

package iam_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/iam"
)

func openSecretsIAMMultiScopeBoltExecutor(t *testing.T) liveSecretsIAMExecutor {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_CYPHER_BOLT_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_NEO4J_URI"))
	}
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("NEO4J_URI"))
	}
	if dsn == "" {
		t.Fatalf("ESHU_CYPHER_BOLT_DSN/ESHU_NEO4J_URI/NEO4J_URI must be set when running -tags live_neo4j_answer_truth")
	}
	database := strings.TrimSpace(os.Getenv("ESHU_CYPHER_BOLT_DATABASE"))
	if database == "" {
		database = strings.TrimSpace(os.Getenv("ESHU_LIVE_GRAPH_DATABASE"))
	}
	if database == "" {
		database = strings.TrimSpace(os.Getenv("ESHU_NEO4J_DATABASE"))
	}
	if database == "" {
		database = "neo4j"
	}

	user := strings.TrimSpace(os.Getenv("ESHU_NEO4J_USERNAME"))
	if user == "" {
		user = strings.TrimSpace(os.Getenv("NEO4J_USERNAME"))
	}
	pass := os.Getenv("ESHU_NEO4J_PASSWORD")
	if pass == "" {
		pass = os.Getenv("NEO4J_PASSWORD")
	}
	auth := neo4jdriver.NoAuth()
	if user != "" || pass != "" {
		auth = neo4jdriver.BasicAuth(user, pass, "")
	}

	driver, err := neo4jdriver.NewDriverWithContext(dsn, auth)
	if err != nil {
		t.Fatalf("open bolt driver %q: %v", dsn, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := driver.VerifyConnectivity(ctx); err != nil {
		_ = driver.Close(ctx)
		t.Fatalf("verify bolt connectivity %q: %v", dsn, err)
	}
	registerSecretsIAMLiveDriverClose(t, driver.Close)
	return liveSecretsIAMExecutor{driver: driver, database: database}
}

// TestSecretsIAMGraphWriterLiveMultiScopeRetractIsCrossScopeSafe is the
// live Defect 1 regression (#13587): scope A and scope B both upsert the
// same SecretsIAMServiceAccount uid (so scope B is the last writer and
// overwrites n.scope_id = scopeB while both are recorded in n.scope_ids)
// and attach SECRETS_IAM_USES_SERVICE_ACCOUNT and
// SECRETS_IAM_ASSUMES_IAM_ROLE edges. Both retract orders are verified:
//   - retract_last_writer_first (B then A): exercises the
//     NOT EXISTS { MATCH (n)-[]-() } orphan guard and scope_ids handoff
//     when retracting the scope stamped on n.scope_id.
//   - retract_first_writer_first (A then B): exercises scope_ids membership
//     removal when retracting a scope whose n.scope_id was overwritten,
//     followed by clean orphan deletion once B retracts.
func TestSecretsIAMGraphWriterLiveMultiScopeRetractIsCrossScopeSafe(t *testing.T) {
	exec := openSecretsIAMMultiScopeBoltExecutor(t)

	orders := []struct {
		name               string
		firstRetractIsLast bool
		legacyFirstWriter  bool
	}{
		{name: "retract_last_writer_first", firstRetractIsLast: true},
		{name: "retract_first_writer_first", firstRetractIsLast: false},
		{name: "legacy_node_without_scope_ids_retract_last_first", firstRetractIsLast: true, legacyFirstWriter: true},
	}

	for _, tc := range orders {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()

			runID := secretsIAMLiveTestRunID(t)
			scopeA := "kubernetes_live:test:secrets-iam-multi:" + runID
			scopeB := "aws:test:secrets-iam-multi:" + runID
			evidence := "test/reducer/secrets-iam-graph/" + runID
			saUID := "test:eshu:secrets-iam:" + runID + ":shared-service-account"
			workloadA := "k8s://test/eshu/secrets-iam/" + runID + "/workload-a"
			workloadB := "k8s://test/eshu/secrets-iam/" + runID + "/workload-b"
			roleA := "cloud:test:eshu:secrets-iam:" + runID + ":role-a"
			roleB := "cloud:test:eshu:secrets-iam:" + runID + ":role-b"

			for _, seed := range []struct{ cypher, uid string }{
				{`MERGE (w:KubernetesWorkload {uid: $uid})`, workloadA},
				{`MERGE (w:KubernetesWorkload {uid: $uid})`, workloadB},
				{`MERGE (c:CloudResource {uid: $uid})`, roleA},
				{`MERGE (c:CloudResource {uid: $uid})`, roleB},
			} {
				if err := exec.Execute(ctx, sourcecypher.Statement{
					Cypher: seed.cypher, Parameters: map[string]any{"uid": seed.uid},
				}); err != nil {
					t.Fatalf("seed endpoint %s: %v", seed.uid, err)
				}
			}
			w := iam.NewSecretsIAMGraphWriter(exec, 0)
			t.Cleanup(func() {
				cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cleanupCancel()
				_ = w.RetractScope(cleanupCtx, []string{scopeA, scopeB}, evidence)
				for _, uid := range []string{workloadA, workloadB, roleA, roleB} {
					_ = exec.Execute(cleanupCtx, sourcecypher.Statement{
						Cypher: `MATCH (n {uid: $uid}) DETACH DELETE n`, Parameters: map[string]any{"uid": uid},
					})
				}
				_ = exec.Execute(cleanupCtx, sourcecypher.Statement{
					Cypher: `MATCH (n:SecretsIAMServiceAccount {uid: $uid}) DETACH DELETE n`, Parameters: map[string]any{"uid": saUID},
				})
			})

			row := func(scope, generation string, extra map[string]any) map[string]any {
				out := map[string]any{"scope_id": scope, "generation_id": generation, "evidence_source": evidence, "confidence": "exact"}
				for k, v := range extra {
					out[k] = v
				}
				return out
			}
			// Scope A writes first (optionally as a pre-upgrade node without
			// n.scope_ids), then Scope B writes second so n.scope_id = scopeB
			// and n.scope_ids = [scopeA, scopeB].
			if tc.legacyFirstWriter {
				if err := exec.Execute(ctx, sourcecypher.Statement{
					Cypher: `MERGE (n:SecretsIAMServiceAccount {uid: $uid})
SET n.scope_id = $scope_id, n.generation_id = 'gen-1', n.evidence_source = $evidence, n.confidence = 'exact'`,
					Parameters: map[string]any{"uid": saUID, "scope_id": scopeA, "evidence": evidence},
				}); err != nil {
					t.Fatalf("seed legacy SA node for %s: %v", scopeA, err)
				}
				if err := w.WriteServiceAccountNodes(ctx, []map[string]any{row(scopeB, "gen-1", map[string]any{"uid": saUID})}); err != nil {
					t.Fatalf("write shared SA node for %s over legacy node: %v", scopeB, err)
				}
			} else {
				for _, scope := range []string{scopeA, scopeB} {
					if err := w.WriteServiceAccountNodes(ctx, []map[string]any{row(scope, "gen-1", map[string]any{"uid": saUID})}); err != nil {
						t.Fatalf("write shared SA node for %s: %v", scope, err)
					}
				}
			}
			if err := w.WriteUsesServiceAccountEdges(ctx, []map[string]any{
				row(scopeA, "gen-1", map[string]any{"workload_uid": workloadA, "service_account_uid": saUID, "evidence_fact_ids": []string{"fa"}}),
				row(scopeB, "gen-1", map[string]any{"workload_uid": workloadB, "service_account_uid": saUID, "evidence_fact_ids": []string{"fb"}}),
			}); err != nil {
				t.Fatalf("write uses-service-account edges: %v", err)
			}
			if err := w.WriteAssumesIAMRoleEdges(ctx, []map[string]any{
				row(scopeA, "gen-1", map[string]any{"service_account_uid": saUID, "cloud_resource_uid": roleA, "assume_mode": "web_identity", "evidence_fact_ids": []string{"fa"}}),
				row(scopeB, "gen-1", map[string]any{"service_account_uid": saUID, "cloud_resource_uid": roleB, "assume_mode": "web_identity", "evidence_fact_ids": []string{"fb"}}),
			}); err != nil {
				t.Fatalf("write assumes-iam-role edges: %v", err)
			}

			count := func(query string, params map[string]any) int64 {
				t.Helper()
				got, err := exec.count(ctx, query, params)
				if err != nil {
					t.Fatalf("count %q: %v", query, err)
				}
				return got
			}
			saCount := func() int64 {
				return count(`MATCH (n:SecretsIAMServiceAccount {uid: $uid}) RETURN count(n)`, map[string]any{"uid": saUID})
			}
			edgeCount := func(relType, scope string) int64 {
				return count(`MATCH ()-[r:`+relType+`]->() WHERE r.scope_id = $scope AND r.evidence_source = $evidence RETURN count(r)`,
					map[string]any{"scope": scope, "evidence": evidence})
			}
			if got := saCount(); got != 1 {
				t.Fatalf("shared SA node count = %d, want 1", got)
			}
			for _, scope := range []string{scopeA, scopeB} {
				if got := edgeCount("SECRETS_IAM_USES_SERVICE_ACCOUNT", scope); got != 1 {
					t.Fatalf("%s uses-service-account edges = %d, want 1", scope, got)
				}
				if got := edgeCount("SECRETS_IAM_ASSUMES_IAM_ROLE", scope); got != 1 {
					t.Fatalf("%s assumes-iam-role edges = %d, want 1", scope, got)
				}
			}

			firstScope, secondScope := scopeA, scopeB
			if tc.firstRetractIsLast {
				firstScope, secondScope = scopeB, scopeA
			}

			// First retract removes only firstScope's edges and preserves both
			// the shared SA node and secondScope's edges.
			if err := w.RetractScope(ctx, []string{firstScope}, evidence); err != nil {
				t.Fatalf("retract first scope %s: %v", firstScope, err)
			}
			if got := edgeCount("SECRETS_IAM_USES_SERVICE_ACCOUNT", firstScope); got != 0 {
				t.Fatalf("first scope uses-service-account edges after retract = %d, want 0", got)
			}
			if got := edgeCount("SECRETS_IAM_ASSUMES_IAM_ROLE", firstScope); got != 0 {
				t.Fatalf("first scope assumes-iam-role edges after retract = %d, want 0", got)
			}
			if got := edgeCount("SECRETS_IAM_USES_SERVICE_ACCOUNT", secondScope); got != 1 {
				t.Fatalf("second scope uses-service-account edges clobbered by first retract: %d, want 1", got)
			}
			if got := edgeCount("SECRETS_IAM_ASSUMES_IAM_ROLE", secondScope); got != 1 {
				t.Fatalf("second scope assumes-iam-role edges clobbered by first retract: %d, want 1", got)
			}
			if got := saCount(); got != 1 {
				t.Fatalf("shared SA node deleted by first retract: %d, want 1", got)
			}

			// Second retract removes secondScope's edges and prunes the now-orphaned SA node.
			if err := w.RetractScope(ctx, []string{secondScope}, evidence); err != nil {
				t.Fatalf("retract second scope %s: %v", secondScope, err)
			}
			if got := edgeCount("SECRETS_IAM_USES_SERVICE_ACCOUNT", secondScope); got != 0 {
				t.Fatalf("second scope uses-service-account edges after retract = %d, want 0", got)
			}
			if got := edgeCount("SECRETS_IAM_ASSUMES_IAM_ROLE", secondScope); got != 0 {
				t.Fatalf("second scope assumes-iam-role edges after retract = %d, want 0", got)
			}
			if got := saCount(); got != 0 {
				t.Fatalf("orphaned SA node survived both retracts: %d, want 0", got)
			}
		})
	}
}
