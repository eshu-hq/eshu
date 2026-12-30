// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_neo4j_answer_truth

package iam_test

import (
	"context"
	"fmt"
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

// TestSecretsIAMGraphWriterLiveMultiScopeRetractIsCrossScopeSafe proves
// multi-scope cross-scope-safe retraction across retract orders, pre-upgrade
// legacy nodes lacking n.scope_ids, and scope-retirement-demoted nodes whose
// n.scope_id is NULL (#13587).
func TestSecretsIAMGraphWriterLiveMultiScopeRetractIsCrossScopeSafe(t *testing.T) {
	exec := openSecretsIAMMultiScopeBoltExecutor(t)

	orders := []struct {
		name                string
		firstRetractIsLast  bool
		legacyFirstWriter   bool
		legacyBothWriters   bool
		demoteBeforeRetract bool
		edgelessFirstOwner  bool
	}{
		{name: "retract_last_writer_first", firstRetractIsLast: true},
		{name: "retract_first_writer_first", firstRetractIsLast: false},
		{name: "legacy_node_without_scope_ids_retract_last_first", firstRetractIsLast: true, legacyFirstWriter: true},
		{name: "both_legacy_nodes_without_scope_ids_retract_last_first", firstRetractIsLast: true, legacyBothWriters: true},
		{name: "demoted_node_with_null_scope_id_prunes_cleanly", firstRetractIsLast: false, demoteBeforeRetract: true},
		{name: "edgeless_secondary_owner_converges_after_handoff", firstRetractIsLast: false, edgelessFirstOwner: true},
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
			if !tc.edgelessFirstOwner {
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
			} else {
				if err := w.WriteUsesServiceAccountEdges(ctx, []map[string]any{
					row(scopeB, "gen-1", map[string]any{"workload_uid": workloadB, "service_account_uid": saUID, "evidence_fact_ids": []string{"fb"}}),
				}); err != nil {
					t.Fatalf("write scopeB uses-service-account edge: %v", err)
				}
				if err := w.WriteAssumesIAMRoleEdges(ctx, []map[string]any{
					row(scopeB, "gen-1", map[string]any{"service_account_uid": saUID, "cloud_resource_uid": roleB, "assume_mode": "web_identity", "evidence_fact_ids": []string{"fb"}}),
				}); err != nil {
					t.Fatalf("write scopeB assumes-iam-role edge: %v", err)
				}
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
			if tc.edgelessFirstOwner {
				assertScopeEdges("seeded", scopeA, 0)
				assertScopeEdges("seeded", scopeB, 1)
				// Scope A has no edges and is not primary (n.scope_id=scopeB), so
				// RetractScope(A) leaves scopeB intact; RetractScope(B) removes B's
				// edges and hands n.scope_id back to A; a subsequent RetractScope(A)
				// then finds n via NodeIndexSeek({scope_id: A}) and prunes it cleanly.
				if err := w.RetractScope(ctx, []string{scopeA}, evidence); err != nil {
					t.Fatalf("retract edgeless scopeA: %v", err)
				}
				assertScopeEdges("after edgeless scopeA retract", scopeB, 1)
				if err := w.RetractScope(ctx, []string{scopeB}, evidence); err != nil {
					t.Fatalf("retract edge-backed scopeB: %v", err)
				}
				assertScopeEdges("after scopeB retract", scopeB, 0)
				if err := w.RetractScope(ctx, []string{scopeA}, evidence); err != nil {
					t.Fatalf("retract scopeA after handoff: %v", err)
				}
				if got := saCount(); got != 0 {
					t.Fatalf("edgeless SA node survived post-handoff retract: %d, want 0", got)
				}
				return
			}
			assertScopeEdges("seeded", scopeA, 1)
			assertScopeEdges("seeded", scopeB, 1)

			if tc.demoteBeforeRetract {
				// Simulate ScopeRetirementDemoteSharedNodesCypher retiring scopeA:
				// scopeA's edges are deleted and n.scope_id/n.generation_id are
				// removed while n.scope_ids retains [scopeA, scopeB] and scopeB's
				// edges remain. RetractScope(scopeB) must cleanly prune the node.
				for _, cypher := range []string{
					`MATCH ()-[r:SECRETS_IAM_USES_SERVICE_ACCOUNT]->() WHERE r.scope_id = $scope AND r.evidence_source = $ev DELETE r`,
					`MATCH ()-[r:SECRETS_IAM_ASSUMES_IAM_ROLE]->() WHERE r.scope_id = $scope AND r.evidence_source = $ev DELETE r`,
					`MATCH (n:SecretsIAMServiceAccount {uid: $uid}) REMOVE n.scope_id, n.generation_id`,
				} {
					if err := exec.Execute(ctx, sourcecypher.Statement{Cypher: cypher, Parameters: map[string]any{"scope": scopeA, "ev": evidence, "uid": saUID}}); err != nil {
						t.Fatalf("simulate scope-retirement demotion: %v", err)
					}
				}
				if err := w.RetractScope(ctx, []string{scopeB}, evidence); err != nil {
					t.Fatalf("retract surviving scope %s after demotion: %v", scopeB, err)
				}
				assertScopeEdges("after demoted retract", scopeB, 0)
				if got := saCount(); got != 0 {
					t.Fatalf("demoted SA node leaked as orphan: %d, want 0", got)
				}
				return
			}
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

// TestSecretsIAMGraphWriterLiveScaledRetractProfile proves on a 50-scope
// multi-label / 5-edge-type fixture with shared secondary-owner nodes that all
// 19 production RetractScope statements execute via DirectedRelationshipIndexSeek
// and NodeIndexSeek (zero NodeByLabelScan, zero RelationshipTypeScan), stay
// strictly under the db-hit budget vs unindexed scans, preserve secondary-owner
// nodes owned by sibling scopes, and prune sole-owner nodes cleanly (#13587).
func TestSecretsIAMGraphWriterLiveScaledRetractProfile(t *testing.T) {
	exec := openSecretsIAMMultiScopeBoltExecutor(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	ensureSecretsIAMLiveSchema(t, ctx, exec)

	runID := secretsIAMLiveTestRunID(t)
	evidence := "test/reducer/secrets-iam-scale/" + runID
	wlUID, roleUID := "k8s:scale:"+runID+":wl", "cloud:scale:"+runID+":role"
	targetScope, siblingScope := fmt.Sprintf("k8s:scale:%s:00", runID), fmt.Sprintf("k8s:scale:%s:49", runID)
	for _, s := range []struct{ c, u string }{{`MERGE (w:KubernetesWorkload {uid: $uid})`, wlUID}, {`MERGE (c:CloudResource {uid: $uid})`, roleUID}} {
		if err := exec.Execute(ctx, sourcecypher.Statement{Cypher: s.c, Parameters: map[string]any{"uid": s.u}}); err != nil {
			t.Fatalf("seed endpoint %s: %v", s.u, err)
		}
	}
	t.Cleanup(func() {
		cCtx, cCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cCancel()
		for _, lbl := range []string{"SecretsIAMServiceAccount", "SecretsIAMVaultAuthRole", "SecretsIAMVaultPolicy", "SecretsIAMSecretMetadataPath"} {
			_ = exec.Execute(cCtx, sourcecypher.Statement{Cypher: `MATCH (n:` + lbl + `) WHERE n.evidence_source = $ev DETACH DELETE n`, Parameters: map[string]any{"ev": evidence}})
		}
		for _, u := range []string{wlUID, roleUID} {
			_ = exec.Execute(cCtx, sourcecypher.Statement{Cypher: `MATCH (n {uid: $uid}) DETACH DELETE n`, Parameters: map[string]any{"uid": u}})
		}
	})
	seedScaledSecretsIAMFixture(t, ctx, exec, runID, evidence, wlUID, roleUID, targetScope, siblingScope)

	sess := exec.driver.NewSession(ctx, neo4jdriver.SessionConfig{DatabaseName: exec.database})
	defer func() { _ = sess.Close(ctx) }()
	// Before-baseline: unindexed 4-label NodeByLabelScan hits on this exact fixture.
	var baselineHits int64
	for _, lbl := range []string{"SecretsIAMServiceAccount", "SecretsIAMVaultAuthRole", "SecretsIAMVaultPolicy", "SecretsIAMSecretMetadataPath"} {
		res, err := sess.Run(ctx, "PROFILE MATCH (n:"+lbl+") WHERE n.evidence_source = $ev AND $scope_id IN coalesce(n.scope_ids, []) RETURN count(n)", map[string]any{"scope_id": targetScope, "ev": evidence})
		if err != nil {
			t.Fatalf("baseline profile %s: %v", lbl, err)
		}
		sum, err := res.Consume(ctx)
		if err != nil {
			t.Fatalf("baseline consume %s: %v", lbl, err)
		}
		_, h := formatSecretsIAMProfile(sum.Profile())
		baselineHits += h
	}

	// After: PROFILE all 19 production RetractScope statements end-to-end.
	prof := &profilingSecretsIAMExecutor{sess: sess}
	retractStart := time.Now()
	if err := iam.NewSecretsIAMGraphWriter(prof, 0).RetractScope(ctx, []string{targetScope}, evidence); err != nil {
		t.Fatalf("profiled RetractScope(%s): %v", targetScope, err)
	}
	retractDur := time.Since(retractStart)
	if len(prof.plans) != 19 {
		t.Fatalf("profiled statements = %d, want 19", len(prof.plans))
	}
	for i, plan := range prof.plans {
		if strings.Contains(plan, "NodeByLabelScan") || strings.Contains(plan, "RelationshipTypeScan") || strings.Contains(plan, "RelationshipIndexScan") {
			t.Fatalf("stmt %d ran unindexed/full scan (hits=%d): %s", i, prof.hits[i], plan)
		}
		if i < 15 && !strings.Contains(plan, "RelationshipIndexSeek") {
			t.Fatalf("edge-anchored stmt %d did not use RelationshipIndexSeek (hits=%d): %s", i, prof.hits[i], plan)
		}
		if i >= 15 && !strings.Contains(plan, "NodeIndexSeek") {
			t.Fatalf("primary node stmt %d did not use NodeIndexSeek (hits=%d): %s", i, prof.hits[i], plan)
		}
	}
	if prof.totalHit >= baselineHits || prof.totalHit > 3500 {
		t.Fatalf("indexed 19-stmt RetractScope total_hits=%d exceeded budget (baseline_label_scans=%d, cap=3500)", prof.totalHit, baselineHits)
	}
	for _, lbl := range []string{"SecretsIAMServiceAccount", "SecretsIAMVaultAuthRole", "SecretsIAMVaultPolicy", "SecretsIAMSecretMetadataPath"} {
		rem, err := exec.count(ctx, `MATCH (n:`+lbl+`) WHERE n.evidence_source = $ev RETURN count(n)`, map[string]any{"ev": evidence})
		if err != nil || rem != 490 {
			t.Fatalf("remaining %s = %d (err=%v), want 490", lbl, rem, err)
		}
	}
	stillShared, err := exec.count(ctx, `MATCH (n:SecretsIAMServiceAccount {uid: 'sa:'+$run+':49:0'}) WHERE $target IN coalesce(n.scope_ids, []) RETURN count(n)`, map[string]any{"run": runID, "target": targetScope})
	if err != nil || stillShared != 0 {
		t.Fatalf("shared SA still contains retracted secondary scope %s: %d (err=%v)", targetScope, stillShared, err)
	}
	t.Logf("scaled 19-stmt RetractScope PROFILE (50 scopes, 4 labels, 5 edge types, secondary-owner shared): dur=%s indexed_total_hits=%d baseline_4label_scans=%d (zero NodeByLabelScan, zero RelationshipTypeScan, zero RelationshipIndexScan)", retractDur, prof.totalHit, baselineHits)
}
