// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_neo4j_answer_truth

package iam_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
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
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := driver.VerifyConnectivity(ctx); err != nil {
		_ = driver.Close(ctx)
		t.Fatalf("verify bolt connectivity %q: %v", dsn, err)
	}
	registerSecretsIAMLiveDriverClose(t, driver.Close)
	exec := liveSecretsIAMExecutor{driver: driver, database: database}
	ensureSecretsIAMLiveSchema(t, ctx, exec)
	return exec
}

func firstNonEmptyEnv(keys ...string) string {
	for _, key := range keys {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
	}
	return ""
}

type profilingSecretsIAMExecutor struct {
	sess     neo4jdriver.SessionWithContext
	plans    []string
	hits     []int64
	totalHit int64
}

func (p *profilingSecretsIAMExecutor) Execute(ctx context.Context, stmt sourcecypher.Statement) error {
	res, err := p.sess.Run(ctx, "PROFILE "+stmt.Cypher, stmt.Parameters)
	if err != nil {
		return err
	}
	summary, err := res.Consume(ctx)
	if err != nil {
		return err
	}
	planStr, hits := formatSecretsIAMProfile(summary.Profile())
	p.plans = append(p.plans, planStr)
	p.hits = append(p.hits, hits)
	p.totalHit += hits
	return nil
}

func formatSecretsIAMProfile(root neo4jdriver.ProfiledPlan) (string, int64) {
	var ops []string
	var totalHits int64
	var walk func(neo4jdriver.ProfiledPlan)
	walk = func(p neo4jdriver.ProfiledPlan) {
		if p == nil {
			return
		}
		ops = append(ops, fmt.Sprintf("%s(rows=%d,hits=%d)", p.Operator(), p.Records(), p.DbHits()))
		totalHits += p.DbHits()
		for _, c := range p.Children() {
			walk(c)
		}
	}
	walk(root)
	return strings.Join(ops, " -> "), totalHits
}

func seedScaledSecretsIAMFixture(t *testing.T, ctx context.Context, exec liveSecretsIAMExecutor, runID, evidence, wlUID, roleUID, targetScope, siblingScope string) {
	t.Helper()
	if err := exec.Execute(ctx, sourcecypher.Statement{
		Cypher: `UNWIND range(0, 49) AS s
UNWIND range(0, 9) AS i
WITH 'k8s:scale:' + $run + ':' + CASE WHEN s < 10 THEN '0' + toString(s) ELSE toString(s) END AS sc, $run + ':' + toString(s) + ':' + toString(i) AS k
MATCH (w:KubernetesWorkload {uid: $wl}), (c:CloudResource {uid: $role})
CREATE (sa:SecretsIAMServiceAccount {uid: 'sa:'+k, scope_id: sc, scope_ids: [sc], generation_id: 'g1', evidence_source: $ev, confidence: 'exact'})
CREATE (vr:SecretsIAMVaultAuthRole {uid: 'vr:'+k, vault_mount_join_key: 'm', scope_id: sc, scope_ids: [sc], generation_id: 'g1', evidence_source: $ev, confidence: 'exact'})
CREATE (vp:SecretsIAMVaultPolicy {uid: 'vp:'+k, scope_id: sc, scope_ids: [sc], generation_id: 'g1', evidence_source: $ev, confidence: 'exact'})
CREATE (sp:SecretsIAMSecretMetadataPath {uid: 'sp:'+k, vault_mount_join_key: 'm', kv_path_fingerprint: k, scope_id: sc, scope_ids: [sc], generation_id: 'g1', evidence_source: $ev, confidence: 'exact'})
CREATE (w)-[:SECRETS_IAM_USES_SERVICE_ACCOUNT {scope_id: sc, generation_id: 'g1', evidence_source: $ev}]->(sa)
CREATE (sa)-[:SECRETS_IAM_ASSUMES_IAM_ROLE {scope_id: sc, generation_id: 'g1', evidence_source: $ev}]->(c)
CREATE (sa)-[:SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE {scope_id: sc, generation_id: 'g1', evidence_source: $ev}]->(vr)
CREATE (vr)-[:SECRETS_IAM_USES_VAULT_POLICY {scope_id: sc, generation_id: 'g1', evidence_source: $ev}]->(vp)
CREATE (vp)-[:SECRETS_IAM_GRANTS_SECRET_READ {scope_id: sc, generation_id: 'g1', evidence_source: $ev}]->(sp)`,
		Parameters: map[string]any{"run": runID, "ev": evidence, "wl": wlUID, "role": roleUID},
	}); err != nil {
		t.Fatalf("seed 50-scope multi-label fixture: %v", err)
	}
	if err := exec.Execute(ctx, sourcecypher.Statement{
		Cypher: `MATCH (sa:SecretsIAMServiceAccount {uid: 'sa:'+$run+':49:0'}), (vr:SecretsIAMVaultAuthRole {uid: 'vr:'+$run+':49:0'}), (vp:SecretsIAMVaultPolicy {uid: 'vp:'+$run+':49:0'}), (sp:SecretsIAMSecretMetadataPath {uid: 'sp:'+$run+':49:0'}), (c:CloudResource {uid: $role})
SET sa.scope_ids = [$target, $sib], vr.scope_ids = [$target, $sib], vp.scope_ids = [$target, $sib], sp.scope_ids = [$target, $sib]
CREATE (sa)-[:SECRETS_IAM_ASSUMES_IAM_ROLE {scope_id: $target, generation_id: 'g1', evidence_source: $ev}]->(c)
CREATE (sa)-[:SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE {scope_id: $target, generation_id: 'g1', evidence_source: $ev}]->(vr)
CREATE (vr)-[:SECRETS_IAM_USES_VAULT_POLICY {scope_id: $target, generation_id: 'g1', evidence_source: $ev}]->(vp)
CREATE (vp)-[:SECRETS_IAM_GRANTS_SECRET_READ {scope_id: $target, generation_id: 'g1', evidence_source: $ev}]->(sp)`,
		Parameters: map[string]any{"run": runID, "ev": evidence, "role": roleUID, "target": targetScope, "sib": siblingScope},
	}); err != nil {
		t.Fatalf("seed shared secondary-owner chain: %v", err)
	}
}
