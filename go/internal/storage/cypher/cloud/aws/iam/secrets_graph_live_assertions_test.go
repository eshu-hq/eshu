// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iam_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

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

func ensureSecretsIAMLiveSchema(t *testing.T, ctx context.Context, exec liveSecretsIAMExecutor) {
	t.Helper()
	for _, ddl := range []string{
		`CREATE CONSTRAINT secrets_iam_service_account_uid_unique IF NOT EXISTS FOR (n:SecretsIAMServiceAccount) REQUIRE n.uid IS UNIQUE`,
		`CREATE CONSTRAINT secrets_iam_vault_auth_role_uid_unique IF NOT EXISTS FOR (n:SecretsIAMVaultAuthRole) REQUIRE n.uid IS UNIQUE`,
		`CREATE CONSTRAINT secrets_iam_vault_policy_uid_unique IF NOT EXISTS FOR (n:SecretsIAMVaultPolicy) REQUIRE n.uid IS UNIQUE`,
		`CREATE CONSTRAINT secrets_iam_secret_metadata_path_uid_unique IF NOT EXISTS FOR (n:SecretsIAMSecretMetadataPath) REQUIRE n.uid IS UNIQUE`,
		`CREATE INDEX secrets_iam_service_account_scope_id IF NOT EXISTS FOR (n:SecretsIAMServiceAccount) ON (n.scope_id)`,
		`CREATE INDEX secrets_iam_vault_auth_role_scope_id IF NOT EXISTS FOR (n:SecretsIAMVaultAuthRole) ON (n.scope_id)`,
		`CREATE INDEX secrets_iam_vault_policy_scope_id IF NOT EXISTS FOR (n:SecretsIAMVaultPolicy) ON (n.scope_id)`,
		`CREATE INDEX secrets_iam_secret_metadata_path_scope_id IF NOT EXISTS FOR (n:SecretsIAMSecretMetadataPath) ON (n.scope_id)`,
		`CREATE INDEX secrets_iam_uses_service_account_scope_id IF NOT EXISTS FOR ()-[r:SECRETS_IAM_USES_SERVICE_ACCOUNT]-() ON (r.scope_id)`,
		`CREATE INDEX secrets_iam_assumes_iam_role_scope_id IF NOT EXISTS FOR ()-[r:SECRETS_IAM_ASSUMES_IAM_ROLE]-() ON (r.scope_id)`,
		`CREATE INDEX secrets_iam_authenticates_to_vault_role_scope_id IF NOT EXISTS FOR ()-[r:SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE]-() ON (r.scope_id)`,
		`CREATE INDEX secrets_iam_uses_vault_policy_scope_id IF NOT EXISTS FOR ()-[r:SECRETS_IAM_USES_VAULT_POLICY]-() ON (r.scope_id)`,
		`CREATE INDEX secrets_iam_grants_secret_read_scope_id IF NOT EXISTS FOR ()-[r:SECRETS_IAM_GRANTS_SECRET_READ]-() ON (r.scope_id)`,
		`CALL db.awaitIndexes(30)`,
	} {
		if err := exec.Execute(ctx, sourcecypher.Statement{Cypher: ddl}); err != nil {
			t.Fatalf("ensure schema %q: %v", ddl, err)
		}
	}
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

func countSuspiciousSecretsIAMLiveValues(
	ctx context.Context,
	exec liveSecretsIAMExecutor,
	scope string,
	evidence string,
) (int, error) {
	queries := []string{
		`MATCH (n:SecretsIAMServiceAccount {scope_id: $scope, evidence_source: $evidence_source})
RETURN n.uid, n.scope_id, n.generation_id, n.evidence_source, n.confidence`,
		`MATCH (n:SecretsIAMVaultAuthRole {scope_id: $scope, evidence_source: $evidence_source})
RETURN n.uid, n.vault_mount_join_key, n.scope_id, n.generation_id, n.evidence_source, n.confidence`,
		`MATCH (n:SecretsIAMVaultPolicy {scope_id: $scope, evidence_source: $evidence_source})
RETURN n.uid, n.scope_id, n.generation_id, n.evidence_source, n.confidence`,
		`MATCH (n:SecretsIAMSecretMetadataPath {scope_id: $scope, evidence_source: $evidence_source})
RETURN n.uid, n.vault_mount_join_key, n.kv_path_fingerprint, n.scope_id, n.generation_id, n.evidence_source, n.confidence`,
		`MATCH ()-[r:SECRETS_IAM_USES_SERVICE_ACCOUNT]->() WHERE r.scope_id = $scope AND r.evidence_source = $evidence_source
RETURN r.scope_id, r.generation_id, r.evidence_source, r.confidence, r.evidence_fact_ids`,
		`MATCH ()-[r:SECRETS_IAM_ASSUMES_IAM_ROLE]->() WHERE r.scope_id = $scope AND r.evidence_source = $evidence_source
RETURN r.assume_mode, r.scope_id, r.generation_id, r.evidence_source, r.confidence, r.evidence_fact_ids`,
		`MATCH ()-[r:SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE]->() WHERE r.scope_id = $scope AND r.evidence_source = $evidence_source
RETURN r.scope_id, r.generation_id, r.evidence_source, r.confidence, r.evidence_fact_ids`,
		`MATCH ()-[r:SECRETS_IAM_USES_VAULT_POLICY]->() WHERE r.scope_id = $scope AND r.evidence_source = $evidence_source
RETURN r.scope_id, r.generation_id, r.evidence_source, r.confidence, r.evidence_fact_ids`,
		`MATCH ()-[r:SECRETS_IAM_GRANTS_SECRET_READ]->() WHERE r.scope_id = $scope AND r.evidence_source = $evidence_source
RETURN r.capabilities, r.scope_id, r.generation_id, r.evidence_source, r.confidence, r.evidence_fact_ids`,
	}
	params := map[string]any{"scope": scope, "evidence_source": evidence}
	suspicious := 0
	for _, query := range queries {
		values, err := exec.values(ctx, query, params)
		if err != nil {
			return 0, err
		}
		suspicious += countSuspiciousLiveValues(values)
	}
	return suspicious, nil
}

func countSuspiciousLiveValues(values []any) int {
	forbidden := []string{"arn:", "secret/data", "secret-value", "vault/path", "-----begin"}
	count := 0
	for _, value := range values {
		count += countSuspiciousLiveValue(value, forbidden)
	}
	return count
}

func countSuspiciousLiveValue(value any, forbidden []string) int {
	switch typed := value.(type) {
	case string:
		lower := strings.ToLower(typed)
		for _, marker := range forbidden {
			if strings.Contains(lower, marker) {
				return 1
			}
		}
	case []any:
		count := 0
		for _, item := range typed {
			count += countSuspiciousLiveValue(item, forbidden)
		}
		return count
	case []string:
		count := 0
		for _, item := range typed {
			count += countSuspiciousLiveValue(item, forbidden)
		}
		return count
	}
	return 0
}
