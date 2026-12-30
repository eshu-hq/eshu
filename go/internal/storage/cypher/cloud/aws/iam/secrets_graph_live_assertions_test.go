// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iam_test

import (
	"context"
	"strings"
	"testing"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

func ensureSecretsIAMLiveSchema(t *testing.T, ctx context.Context, exec liveSecretsIAMExecutor) {
	t.Helper()
	for _, ddl := range []string{
		`CREATE CONSTRAINT secrets_i_a_m_service_account_uid_unique IF NOT EXISTS FOR (n:SecretsIAMServiceAccount) REQUIRE n.uid IS UNIQUE`,
		`CREATE CONSTRAINT secrets_i_a_m_vault_auth_role_uid_unique IF NOT EXISTS FOR (n:SecretsIAMVaultAuthRole) REQUIRE n.uid IS UNIQUE`,
		`CREATE CONSTRAINT secrets_i_a_m_vault_policy_uid_unique IF NOT EXISTS FOR (n:SecretsIAMVaultPolicy) REQUIRE n.uid IS UNIQUE`,
		`CREATE CONSTRAINT secrets_i_a_m_secret_metadata_path_uid_unique IF NOT EXISTS FOR (n:SecretsIAMSecretMetadataPath) REQUIRE n.uid IS UNIQUE`,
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
