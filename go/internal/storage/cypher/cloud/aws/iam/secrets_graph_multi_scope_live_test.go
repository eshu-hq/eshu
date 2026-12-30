// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_neo4j_answer_truth

package iam_test

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/iam"
	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

func openSecretsIAMMultiScopeBoltExecutor(t *testing.T) liveSecretsIAMExecutor {
	t.Helper()
	dsn := firstNonEmptyEnv("ESHU_CYPHER_BOLT_DSN", "ESHU_NEO4J_URI", "NEO4J_URI")
	if dsn == "" {
		t.Fatalf("ESHU_CYPHER_BOLT_DSN/ESHU_NEO4J_URI/NEO4J_URI must be set when running -tags live_neo4j_answer_truth")
	}
	database := firstNonEmptyEnv("ESHU_CYPHER_BOLT_DATABASE", "ESHU_LIVE_GRAPH_DATABASE", "ESHU_NEO4J_DATABASE")
	if database == "" {
		database = "neo4j"
	}
	user := firstNonEmptyEnv("ESHU_NEO4J_USERNAME", "NEO4J_USERNAME")
	pass := firstNonEmptyEnv("ESHU_NEO4J_PASSWORD", "NEO4J_PASSWORD")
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

func firstNonEmptyEnv(keys ...string) string {
	for _, key := range keys {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
	}
	return ""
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
		legacyBothWriters  bool
	}{
		{name: "retract_last_writer_first", firstRetractIsLast: true},
		{name: "retract_first_writer_first", firstRetractIsLast: false},
		{name: "legacy_node_without_scope_ids_retract_last_first", firstRetractIsLast: true, legacyFirstWriter: true},
		{name: "both_legacy_nodes_without_scope_ids_retract_last_first", firstRetractIsLast: true, legacyBothWriters: true},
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
			if tc.legacyBothWriters {
				// Both Scope A and Scope B wrote pre-upgrade without n.scope_ids;
				// Scope B overwrote n.scope_id = scopeB while both scopes' edges remain.
				if err := exec.Execute(ctx, sourcecypher.Statement{
					Cypher: `MERGE (n:SecretsIAMServiceAccount {uid: $uid})
SET n.scope_id = $scope_id, n.generation_id = 'gen-1', n.evidence_source = $evidence, n.confidence = 'exact'`,
					Parameters: map[string]any{"uid": saUID, "scope_id": scopeB, "evidence": evidence},
				}); err != nil {
					t.Fatalf("seed dual-legacy SA node for %s: %v", scopeB, err)
				}
			} else if tc.legacyFirstWriter {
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
			assertScopeEdges := func(phase, scope string, want int64) {
				t.Helper()
				for _, relType := range []string{"SECRETS_IAM_USES_SERVICE_ACCOUNT", "SECRETS_IAM_ASSUMES_IAM_ROLE"} {
					if got := edgeCount(relType, scope); got != want {
						t.Fatalf("%s: %s %s edges = %d, want %d", phase, scope, relType, got, want)
					}
				}
			}
			if got := saCount(); got != 1 {
				t.Fatalf("shared SA node count = %d, want 1", got)
			}
			assertScopeEdges("seeded", scopeA, 1)
			assertScopeEdges("seeded", scopeB, 1)

			firstScope, secondScope := scopeA, scopeB
			if tc.firstRetractIsLast {
				firstScope, secondScope = scopeB, scopeA
			}
			if err := w.RetractScope(ctx, []string{firstScope}, evidence); err != nil {
				t.Fatalf("retract first scope %s: %v", firstScope, err)
			}
			assertScopeEdges("after first retract", firstScope, 0)
			assertScopeEdges("after first retract", secondScope, 1)
			if got := saCount(); got != 1 {
				t.Fatalf("shared SA node deleted by first retract: %d, want 1", got)
			}
			if err := w.RetractScope(ctx, []string{secondScope}, evidence); err != nil {
				t.Fatalf("retract second scope %s: %v", secondScope, err)
			}
			assertScopeEdges("after second retract", secondScope, 0)
			if got := saCount(); got != 0 {
				t.Fatalf("orphaned SA node survived both retracts: %d, want 0", got)
			}
		})
	}
}

// TestSecretsIAMGraphWriterLiveConcurrentRetractAndWriteContention proves
// under real Neo4j READ_COMMITTED concurrency that overlapping RetractScope(A)
// with concurrent WriteServiceAccountNodes + WriteAssumesIAMRoleEdges for
// scopes B and C on the same shared SecretsIAMServiceAccount never loses an
// owner in n.scope_ids and never drops a sibling scope's edge (#13587).
func TestSecretsIAMGraphWriterLiveConcurrentRetractAndWriteContention(t *testing.T) {
	exec := openSecretsIAMMultiScopeBoltExecutor(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	runID := secretsIAMLiveTestRunID(t)
	evidence := "test/reducer/secrets-iam-contention/" + runID
	saUID := "test:eshu:secrets-iam:" + runID + ":contended-sa"
	scopeA := "kubernetes_live:test:contention-a:" + runID
	scopeB := "aws:test:contention-b:" + runID
	scopeC := "aws:test:contention-c:" + runID
	roleA := "cloud:test:eshu:contention:" + runID + ":role-a"
	roleB := "cloud:test:eshu:contention:" + runID + ":role-b"
	roleC := "cloud:test:eshu:contention:" + runID + ":role-c"

	for _, roleUID := range []string{roleA, roleB, roleC} {
		if err := exec.Execute(ctx, sourcecypher.Statement{
			Cypher: `MERGE (c:CloudResource {uid: $uid})`, Parameters: map[string]any{"uid": roleUID},
		}); err != nil {
			t.Fatalf("seed role %s: %v", roleUID, err)
		}
	}
	w := iam.NewSecretsIAMGraphWriter(exec, 0)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cleanupCancel()
		_ = w.RetractScope(cleanupCtx, []string{scopeA, scopeB, scopeC}, evidence)
		for _, uid := range []string{roleA, roleB, roleC} {
			_ = exec.Execute(cleanupCtx, sourcecypher.Statement{
				Cypher: `MATCH (c:CloudResource {uid: $uid}) DETACH DELETE c`, Parameters: map[string]any{"uid": uid},
			})
		}
		_ = exec.Execute(cleanupCtx, sourcecypher.Statement{
			Cypher: `MATCH (n:SecretsIAMServiceAccount {uid: $uid}) DETACH DELETE n`, Parameters: map[string]any{"uid": saUID},
		})
	})

	var retries atomic.Int64
	retryOp := func(fn func() error) error {
		var err error
		for attempt := 0; attempt < 8; attempt++ {
			if err = fn(); err == nil {
				return nil
			}
			retries.Add(1)
		}
		return err
	}
	nodeRow := func(scope string) []map[string]any {
		return []map[string]any{{"uid": saUID, "scope_id": scope, "generation_id": "gen-1", "evidence_source": evidence, "confidence": "exact"}}
	}
	edgeRow := func(scope, roleUID string) []map[string]any {
		return []map[string]any{{"service_account_uid": saUID, "cloud_resource_uid": roleUID, "assume_mode": "web_identity", "scope_id": scope, "generation_id": "gen-1", "evidence_source": evidence, "confidence": "exact", "evidence_fact_ids": []string{"f-" + scope}}}
	}

	for iter := 0; iter < 15; iter++ {
		if err := w.WriteServiceAccountNodes(ctx, nodeRow(scopeA)); err != nil {
			t.Fatalf("iter %d seed scopeA node: %v", iter, err)
		}
		if err := w.WriteAssumesIAMRoleEdges(ctx, edgeRow(scopeA, roleA)); err != nil {
			t.Fatalf("iter %d seed scopeA edge: %v", iter, err)
		}
		start := make(chan struct{})
		var wg sync.WaitGroup
		errs := make(chan error, 3)
		wg.Add(3)
		go func() {
			defer wg.Done()
			<-start
			if err := retryOp(func() error { return w.RetractScope(ctx, []string{scopeA}, evidence) }); err != nil {
				errs <- fmt.Errorf("retract A: %w", err)
			}
		}()
		go func() {
			defer wg.Done()
			<-start
			if err := retryOp(func() error {
				if err := w.WriteServiceAccountNodes(ctx, nodeRow(scopeB)); err != nil {
					return err
				}
				return w.WriteAssumesIAMRoleEdges(ctx, edgeRow(scopeB, roleB))
			}); err != nil {
				errs <- fmt.Errorf("write B: %w", err)
			}
		}()
		go func() {
			defer wg.Done()
			<-start
			if err := retryOp(func() error {
				if err := w.WriteServiceAccountNodes(ctx, nodeRow(scopeC)); err != nil {
					return err
				}
				return w.WriteAssumesIAMRoleEdges(ctx, edgeRow(scopeC, roleC))
			}); err != nil {
				errs <- fmt.Errorf("write C: %w", err)
			}
		}()
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("iter %d concurrent error: %v", iter, err)
		}
		// Directly assert exact n.scope_ids == {scopeB, scopeC} and n.scope_id in {scopeB, scopeC}
		// BEFORE sequential retracts so a lost owner cannot be masked by edge-owner fallback.
		ownerSess := exec.driver.NewSession(ctx, neo4jdriver.SessionConfig{DatabaseName: exec.database})
		ownerRes, err := ownerSess.Run(ctx, `MATCH (n:SecretsIAMServiceAccount {uid: $uid}) RETURN n.scope_id AS scope_id, n.scope_ids AS scope_ids`, map[string]any{"uid": saUID})
		if err != nil {
			_ = ownerSess.Close(ctx)
			t.Fatalf("iter %d read owners: %v", iter, err)
		}
		ownerRec, err := ownerRes.Single(ctx)
		_ = ownerSess.Close(ctx)
		if err != nil {
			t.Fatalf("iter %d read single owner row: %v", iter, err)
		}
		gotScopeID, _ := ownerRec.Get("scope_id")
		gotScopeIDsRaw, _ := ownerRec.Get("scope_ids")
		var gotScopeIDs []string
		if rawList, ok := gotScopeIDsRaw.([]any); ok {
			for _, item := range rawList {
				if s, ok := item.(string); ok {
					gotScopeIDs = append(gotScopeIDs, s)
				}
			}
		}
		slices.Sort(gotScopeIDs)
		wantScopeIDs := []string{scopeB, scopeC}
		slices.Sort(wantScopeIDs)
		if !slices.Equal(gotScopeIDs, wantScopeIDs) || (gotScopeID != scopeB && gotScopeID != scopeC) {
			t.Fatalf("iter %d lost-update violation: scope_id=%v scope_ids=%v, want scope_id in %v and scope_ids=%v", iter, gotScopeID, gotScopeIDs, wantScopeIDs, wantScopeIDs)
		}
		// Both B and C edges must survive, and retracting B then C must prune cleanly with zero orphans.
		for _, check := range []string{scopeB, scopeC} {
			got, err := exec.count(ctx, `MATCH (:SecretsIAMServiceAccount {uid: $uid})-[r:SECRETS_IAM_ASSUMES_IAM_ROLE]->() WHERE r.scope_id = $scope AND r.evidence_source = $evidence RETURN count(r)`,
				map[string]any{"uid": saUID, "scope": check, "evidence": evidence})
			if err != nil || got != 1 {
				t.Fatalf("iter %d scope %s edge count = %d (err=%v), want 1", iter, check, got, err)
			}
		}
		for _, scope := range []string{scopeB, scopeC} {
			if err := w.RetractScope(ctx, []string{scope}, evidence); err != nil {
				t.Fatalf("iter %d retract %s: %v", iter, scope, err)
			}
		}
		saRemaining, err := exec.count(ctx, `MATCH (n:SecretsIAMServiceAccount {uid: $uid}) RETURN count(n)`, map[string]any{"uid": saUID})
		if err != nil || saRemaining != 0 {
			t.Fatalf("iter %d orphaned SA node after retracting A,B,C = %d (err=%v), want 0", iter, saRemaining, err)
		}
	}
	t.Logf("contention 15/15 exact-owner assertions passed (transient_retries=%d)", retries.Load())
}

// TestSecretsIAMGraphWriterLiveScaledRetractProfile proves on a 2,000-node /
// 2,000-edge multi-scope fixture (50 scopes x 40 service accounts) that the
// primary node retract executes as NodeIndexSeek on
// secrets_iam_service_account_scope_id (zero NodeByLabelScan) and logs exact
// PROFILE db hits, rows, and full RetractScope wall time (#13587).
func TestSecretsIAMGraphWriterLiveScaledRetractProfile(t *testing.T) {
	exec := openSecretsIAMMultiScopeBoltExecutor(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	for _, ddl := range []string{
		`CREATE CONSTRAINT secrets_iam_service_account_uid_unique IF NOT EXISTS FOR (n:SecretsIAMServiceAccount) REQUIRE n.uid IS UNIQUE`,
		`CREATE INDEX secrets_iam_service_account_scope_id IF NOT EXISTS FOR (n:SecretsIAMServiceAccount) ON (n.scope_id)`,
	} {
		if err := exec.Execute(ctx, sourcecypher.Statement{Cypher: ddl}); err != nil {
			t.Fatalf("ensure schema %q: %v", ddl, err)
		}
	}

	runID := secretsIAMLiveTestRunID(t)
	evidence := "test/reducer/secrets-iam-scale/" + runID
	roleUID := "cloud:test:eshu:scale:" + runID + ":role"
	targetScope := fmt.Sprintf("k8s:scale:%s:00", runID)
	if err := exec.Execute(ctx, sourcecypher.Statement{
		Cypher: `MERGE (c:CloudResource {uid: $uid})`, Parameters: map[string]any{"uid": roleUID},
	}); err != nil {
		t.Fatalf("seed role: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanupCancel()
		_ = exec.Execute(cleanupCtx, sourcecypher.Statement{
			Cypher: `MATCH (n:SecretsIAMServiceAccount) WHERE n.evidence_source = $ev DETACH DELETE n`, Parameters: map[string]any{"ev": evidence},
		})
		_ = exec.Execute(cleanupCtx, sourcecypher.Statement{
			Cypher: `MATCH (c:CloudResource {uid: $uid}) DETACH DELETE c`, Parameters: map[string]any{"uid": roleUID},
		})
	})

	if err := exec.Execute(ctx, sourcecypher.Statement{
		Cypher: `UNWIND range(0, 49) AS s
UNWIND range(0, 39) AS i
WITH 'k8s:scale:' + $run + ':' + CASE WHEN s < 10 THEN '0' + toString(s) ELSE toString(s) END AS scope,
     'test:eshu:scale:' + $run + ':' + toString(s) + ':' + toString(i) AS uid
MATCH (c:CloudResource {uid: $role})
CREATE (n:SecretsIAMServiceAccount {uid: uid, scope_id: scope, scope_ids: [scope], generation_id: 'g1', evidence_source: $ev, confidence: 'exact'})
CREATE (n)-[:SECRETS_IAM_ASSUMES_IAM_ROLE {scope_id: scope, generation_id: 'g1', evidence_source: $ev, confidence: 'exact'}]->(c)`,
		Parameters: map[string]any{"run": runID, "ev": evidence, "role": roleUID},
	}); err != nil {
		t.Fatalf("seed 2000-node fixture: %v", err)
	}

	// PROFILE both the edge retract and primary indexed node retract on targetScope.
	sess := exec.driver.NewSession(ctx, neo4jdriver.SessionConfig{DatabaseName: exec.database})
	defer func() { _ = sess.Close(ctx) }()
	profileStmt := func(label, cypher string) string {
		t.Helper()
		started := time.Now()
		res, err := sess.Run(ctx, "PROFILE "+cypher, map[string]any{"scope_id": targetScope, "evidence_source": evidence})
		if err != nil {
			t.Fatalf("PROFILE %s: %v", label, err)
		}
		summary, err := res.Consume(ctx)
		if err != nil {
			t.Fatalf("consume PROFILE %s: %v", label, err)
		}
		var ops []string
		var totalHits int64
		var walk func(p neo4jdriver.ProfiledPlan)
		walk = func(p neo4jdriver.ProfiledPlan) {
			if p == nil {
				return
			}
			ops = append(ops, fmt.Sprintf("%s(rows=%d,hits=%d)", p.Operator(), p.Records(), p.DbHits()))
			totalHits += p.DbHits()
			for _, child := range p.Children() {
				walk(child)
			}
		}
		walk(summary.Profile())
		planStr := strings.Join(ops, " -> ")
		t.Logf("PROFILE %s (2000 nodes / 50 scopes): dur=%s total_hits=%d plan=%s", label, time.Since(started), totalHits, planStr)
		return planStr
	}
	_ = profileStmt("edge retract", iam.RetractSecretsIAMAssumesIAMRoleEdgeCypher)
	planStr := profileStmt("primary node retract", iam.SecretsIAMServiceAccountNodeRetractCypher)
	if !strings.Contains(planStr, "NodeIndexSeek") || strings.Contains(planStr, "NodeByLabelScan") {
		t.Fatalf("primary node retract did not use NodeIndexSeek cleanly: %s", planStr)
	}

	// Measure full 14-statement RetractScope on a second populated scope (40 nodes + 40 edges).
	w := iam.NewSecretsIAMGraphWriter(exec, 0)
	retractStart := time.Now()
	if err := w.RetractScope(ctx, []string{fmt.Sprintf("k8s:scale:%s:01", runID)}, evidence); err != nil {
		t.Fatalf("RetractScope(scope 01): %v", err)
	}
	retractDur := time.Since(retractStart)
	remaining, err := exec.count(ctx, `MATCH (n:SecretsIAMServiceAccount) WHERE n.evidence_source = $ev RETURN count(n)`, map[string]any{"ev": evidence})
	if err != nil || remaining != 1920 {
		t.Fatalf("remaining nodes after retracting 2/50 scopes = %d (err=%v), want 1920", remaining, err)
	}
	t.Logf("full RetractScope(1/50 scope of 2000 nodes+edges): dur=%s remaining=%d", retractDur, remaining)
}
