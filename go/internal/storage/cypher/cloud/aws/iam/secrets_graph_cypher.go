// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iam

const (
	// canonicalPhaseSecretsIAMGraph is the StatementMetadataPhaseKey value
	// stamped onto every statement this writer emits for 3 AM operator
	// diagnostics.
	canonicalPhaseSecretsIAMGraph = "secrets_iam_graph"

	// Bounded entity labels stamped onto StatementMetadataEntityLabelKey.
	secretsIAMNodeServiceAccount     = "SecretsIAMServiceAccount"
	secretsIAMNodeVaultAuthRole      = "SecretsIAMVaultAuthRole"
	secretsIAMNodeVaultPolicy        = "SecretsIAMVaultPolicy"
	secretsIAMNodeSecretMetadataPath = "SecretsIAMSecretMetadataPath"

	// secretsIAMScopeLock acquires the node write lock in Neo4j READ_COMMITTED
	// before reading n.scope_id or n.scope_ids so concurrent upserts and
	// retracts cannot interleave between read and SET/DELETE (#13587).
	// #nosec G101 -- Cypher lock fragment; const name contains "secrets" but the value is a Cypher SET/REMOVE clause, not a credential literal
	secretsIAMScopeLock = `SET n._scope_lock = true
REMOVE n._scope_lock`

	// secretsIAMNodeRetractBody runs after the node match + write lock. It
	// re-checks ownership under lock, falls back to surviving same-evidence
	// incident edges for pre-upgrade dual-scope nodes lacking n.scope_ids,
	// hands off n.scope_id/n.scope_ids to remaining owners, and plain-DELETEs
	// only orphaned nodes with zero remaining owners and zero relationships.
	// #nosec G101 -- Cypher retract fragment; const name contains "secrets" but the value is a parameterized DELETE query clause, not a credential literal
	secretsIAMNodeRetractBody = `SET n._scope_lock = true
REMOVE n._scope_lock
WITH n
WHERE n.evidence_source = $evidence_source
  AND (n.scope_id = $scope_id OR $scope_id IN coalesce(n.scope_ids, []))
OPTIONAL MATCH (n)-[r]-()
WHERE r.evidence_source = $evidence_source
  AND r.scope_id IS NOT NULL AND r.scope_id <> '' AND r.scope_id <> $scope_id
WITH n,
     [x IN coalesce(n.scope_ids, [n.scope_id]) WHERE x <> $scope_id] AS remaining,
     collect(DISTINCT r.scope_id) AS edge_owners
WITH n, CASE WHEN size(remaining) > 0 THEN remaining ELSE edge_owners END AS next_owners
SET n.scope_ids = next_owners,
    n.scope_id = CASE WHEN size(next_owners) > 0 THEN next_owners[0] ELSE n.scope_id END
WITH n, next_owners
WHERE size(next_owners) = 0 AND NOT EXISTS { MATCH (n)-[]-() }
DELETE n`
)

// Node upsert templates. Every template is a static constant carrying only the
// redaction-safe columns produced by the extractor. Metadata is set on MERGE
// after acquiring n._scope_lock so duplicate delivery and concurrent multi-scope
// writes converge on one node without lost n.scope_ids updates (#13587).
const (
	// #nosec G101 -- Cypher template; const name contains "Secret"/"Account" but the value is a parameterized graph-write query, not a credential literal
	SecretsIAMServiceAccountNodeUpsertCypher = `UNWIND $rows AS row
MERGE (n:SecretsIAMServiceAccount {uid: row.uid})
` + secretsIAMScopeLock + `
WITH row, n, n.scope_id AS prev_scope_id
SET n.scope_id = row.scope_id,
    n.scope_ids = CASE
        WHEN n.scope_ids IS NULL AND prev_scope_id IS NOT NULL AND prev_scope_id <> '' AND prev_scope_id <> row.scope_id THEN [prev_scope_id, row.scope_id]
        WHEN n.scope_ids IS NULL THEN [row.scope_id]
        WHEN NOT row.scope_id IN n.scope_ids THEN n.scope_ids + row.scope_id
        ELSE n.scope_ids
    END,
    n.generation_id = row.generation_id,
    n.evidence_source = row.evidence_source,
    n.confidence = row.confidence`

	// #nosec G101 -- Cypher template; const name contains "Secret"/"Vault" but the value is a parameterized graph-write query, not a credential literal
	SecretsIAMVaultAuthRoleNodeUpsertCypher = `UNWIND $rows AS row
MERGE (n:SecretsIAMVaultAuthRole {uid: row.uid})
` + secretsIAMScopeLock + `
WITH row, n, n.scope_id AS prev_scope_id
SET n.vault_mount_join_key = row.vault_mount_join_key,
    n.scope_id = row.scope_id,
    n.scope_ids = CASE
        WHEN n.scope_ids IS NULL AND prev_scope_id IS NOT NULL AND prev_scope_id <> '' AND prev_scope_id <> row.scope_id THEN [prev_scope_id, row.scope_id]
        WHEN n.scope_ids IS NULL THEN [row.scope_id]
        WHEN NOT row.scope_id IN n.scope_ids THEN n.scope_ids + row.scope_id
        ELSE n.scope_ids
    END,
    n.generation_id = row.generation_id,
    n.evidence_source = row.evidence_source,
    n.confidence = row.confidence`

	// #nosec G101 -- Cypher template; const name contains "Secret"/"Policy" but the value is a parameterized graph-write query, not a credential literal
	SecretsIAMVaultPolicyNodeUpsertCypher = `UNWIND $rows AS row
MERGE (n:SecretsIAMVaultPolicy {uid: row.uid})
` + secretsIAMScopeLock + `
WITH row, n, n.scope_id AS prev_scope_id
SET n.scope_id = row.scope_id,
    n.scope_ids = CASE
        WHEN n.scope_ids IS NULL AND prev_scope_id IS NOT NULL AND prev_scope_id <> '' AND prev_scope_id <> row.scope_id THEN [prev_scope_id, row.scope_id]
        WHEN n.scope_ids IS NULL THEN [row.scope_id]
        WHEN NOT row.scope_id IN n.scope_ids THEN n.scope_ids + row.scope_id
        ELSE n.scope_ids
    END,
    n.generation_id = row.generation_id,
    n.evidence_source = row.evidence_source,
    n.confidence = row.confidence`

	// #nosec G101 -- Cypher template; const name contains "Secret"/"Metadata" but the value is a parameterized graph-write query, not a credential literal
	secretsIAMSecretMetadataPathNodeUpsertCypher = `UNWIND $rows AS row
MERGE (n:SecretsIAMSecretMetadataPath {uid: row.uid})
` + secretsIAMScopeLock + `
WITH row, n, n.scope_id AS prev_scope_id
SET n.vault_mount_join_key = row.vault_mount_join_key,
    n.kv_path_fingerprint = row.kv_path_fingerprint,
    n.scope_id = row.scope_id,
    n.scope_ids = CASE
        WHEN n.scope_ids IS NULL AND prev_scope_id IS NOT NULL AND prev_scope_id <> '' AND prev_scope_id <> row.scope_id THEN [prev_scope_id, row.scope_id]
        WHEN n.scope_ids IS NULL THEN [row.scope_id]
        WHEN NOT row.scope_id IN n.scope_ids THEN n.scope_ids + row.scope_id
        ELSE n.scope_ids
    END,
    n.generation_id = row.generation_id,
    n.evidence_source = row.evidence_source,
    n.confidence = row.confidence`
)

// Edge upsert templates. Two MATCHes precede the MERGE so a row whose endpoint
// node is absent produces no edge and no fabricated node. Both anchors are
// uid-indexed lookups.
const (
	// #nosec G101 -- Cypher template; const name contains "Secret"/"Account" but the value is a parameterized graph-write query, not a credential literal
	secretsIAMUsesServiceAccountEdgeUpsertCypher = `UNWIND $rows AS row
MATCH (w:KubernetesWorkload {uid: row.workload_uid})
MATCH (s:SecretsIAMServiceAccount {uid: row.service_account_uid})
MERGE (w)-[rel:SECRETS_IAM_USES_SERVICE_ACCOUNT]->(s)
SET rel.scope_id = row.scope_id,
    rel.generation_id = row.generation_id,
    rel.evidence_source = row.evidence_source,
    rel.confidence = row.confidence,
    rel.evidence_fact_ids = row.evidence_fact_ids`

	// #nosec G101 -- Cypher template; const name contains "Secret"/"IAMRole" but the value is a parameterized graph-write query, not a credential literal
	SecretsIAMAssumesIAMRoleEdgeUpsertCypher = `UNWIND $rows AS row
MATCH (s:SecretsIAMServiceAccount {uid: row.service_account_uid})
MATCH (c:CloudResource {uid: row.cloud_resource_uid})
MERGE (s)-[rel:SECRETS_IAM_ASSUMES_IAM_ROLE]->(c)
SET rel.assume_mode = row.assume_mode,
    rel.scope_id = row.scope_id,
    rel.generation_id = row.generation_id,
    rel.evidence_source = row.evidence_source,
    rel.confidence = row.confidence,
    rel.evidence_fact_ids = row.evidence_fact_ids`

	// #nosec G101 -- Cypher template; const name contains "Secret"/"Vault" but the value is a parameterized graph-write query, not a credential literal
	SecretsIAMAuthenticatesVaultRoleEdgeUpsertCypher = `UNWIND $rows AS row
MATCH (s:SecretsIAMServiceAccount {uid: row.service_account_uid})
MATCH (v:SecretsIAMVaultAuthRole {uid: row.vault_auth_role_uid})
MERGE (s)-[rel:SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE]->(v)
SET rel.scope_id = row.scope_id,
    rel.generation_id = row.generation_id,
    rel.evidence_source = row.evidence_source,
    rel.confidence = row.confidence,
    rel.evidence_fact_ids = row.evidence_fact_ids`

	// #nosec G101 -- Cypher template; const name contains "Secret"/"Vault" but the value is a parameterized graph-write query, not a credential literal
	SecretsIAMCloudAuthenticatesVaultRoleEdgeUpsertCypher = `UNWIND $rows AS row
MATCH (c:CloudResource {uid: row.cloud_resource_uid})
MATCH (v:SecretsIAMVaultAuthRole {uid: row.vault_auth_role_uid})
MERGE (c)-[rel:SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE]->(v)
SET rel.principal_kind = row.principal_kind,
    rel.auth_method = row.auth_method,
    rel.match_basis = row.match_basis,
    rel.scope_id = row.scope_id,
    rel.generation_id = row.generation_id,
    rel.evidence_source = row.evidence_source,
    rel.confidence = row.confidence,
    rel.evidence_fact_ids = row.evidence_fact_ids`

	// #nosec G101 -- Cypher template; const name contains "Secret"/"Policy" but the value is a parameterized graph-write query, not a credential literal
	SecretsIAMUsesVaultPolicyEdgeUpsertCypher = `UNWIND $rows AS row
MATCH (v:SecretsIAMVaultAuthRole {uid: row.vault_auth_role_uid})
MATCH (p:SecretsIAMVaultPolicy {uid: row.vault_policy_uid})
MERGE (v)-[rel:SECRETS_IAM_USES_VAULT_POLICY]->(p)
SET rel.scope_id = row.scope_id,
    rel.generation_id = row.generation_id,
    rel.evidence_source = row.evidence_source,
    rel.confidence = row.confidence,
    rel.evidence_fact_ids = row.evidence_fact_ids`

	// #nosec G101 -- Cypher template; const name contains "Secret"/"Read" but the value is a parameterized graph-write query, not a credential literal
	secretsIAMGrantsSecretReadEdgeUpsertCypher = `UNWIND $rows AS row
MATCH (p:SecretsIAMVaultPolicy {uid: row.vault_policy_uid})
MATCH (s:SecretsIAMSecretMetadataPath {uid: row.secret_path_uid})
MERGE (p)-[rel:SECRETS_IAM_GRANTS_SECRET_READ]->(s)
SET rel.capabilities = row.capabilities,
    rel.scope_id = row.scope_id,
    rel.generation_id = row.generation_id,
    rel.evidence_source = row.evidence_source,
    rel.confidence = row.confidence,
    rel.evidence_fact_ids = row.evidence_fact_ids`
)

// Retract templates. Primary node retracts anchor on the indexed
// secrets_iam_*_scope_id equality predicate (NodeIndexSeek); secondary-owner
// node retracts run separately for multi-scope nodes whose n.scope_id was
// overwritten by a later writer so the primary index seek is never defeated by
// an OR predicate (#13587).
const (
	// #nosec G101 -- Cypher retract template; const name contains "Secret"/"Account" but the value is a scoped DELETE query with bound parameters, not a credential literal
	SecretsIAMServiceAccountNodeRetractCypher = `MATCH (n:SecretsIAMServiceAccount {scope_id: $scope_id})
WHERE n.evidence_source = $evidence_source
` + secretsIAMNodeRetractBody

	// #nosec G101 -- Cypher retract template; const name contains "Secret"/"Vault" but the value is a scoped DELETE query with bound parameters, not a credential literal
	SecretsIAMVaultAuthRoleNodeRetractCypher = `MATCH (n:SecretsIAMVaultAuthRole {scope_id: $scope_id})
WHERE n.evidence_source = $evidence_source
` + secretsIAMNodeRetractBody

	// #nosec G101 -- Cypher retract template; const name contains "Secret"/"Policy" but the value is a scoped DELETE query with bound parameters, not a credential literal
	SecretsIAMVaultPolicyNodeRetractCypher = `MATCH (n:SecretsIAMVaultPolicy {scope_id: $scope_id})
WHERE n.evidence_source = $evidence_source
` + secretsIAMNodeRetractBody

	// #nosec G101 -- Cypher retract template; const name contains "Secret"/"Metadata" but the value is a scoped DELETE query with bound parameters, not a credential literal
	secretsIAMSecretMetadataPathNodeRetractCypher = `MATCH (n:SecretsIAMSecretMetadataPath {scope_id: $scope_id})
WHERE n.evidence_source = $evidence_source
` + secretsIAMNodeRetractBody

	// #nosec G101 -- Cypher retract template; const name contains "Secret"/"Account" but the value is a scoped DELETE query with bound parameters, not a credential literal
	secretsIAMServiceAccountSecondaryOwnerNodeRetractCypher = `MATCH (n:SecretsIAMServiceAccount)
WHERE n.evidence_source = $evidence_source
  AND n.scope_ids IS NOT NULL
  AND n.scope_id <> $scope_id
  AND $scope_id IN n.scope_ids
` + secretsIAMNodeRetractBody

	// #nosec G101 -- Cypher retract template; const name contains "Secret"/"Vault" but the value is a scoped DELETE query with bound parameters, not a credential literal
	secretsIAMVaultAuthRoleSecondaryOwnerNodeRetractCypher = `MATCH (n:SecretsIAMVaultAuthRole)
WHERE n.evidence_source = $evidence_source
  AND n.scope_ids IS NOT NULL
  AND n.scope_id <> $scope_id
  AND $scope_id IN n.scope_ids
` + secretsIAMNodeRetractBody

	// #nosec G101 -- Cypher retract template; const name contains "Secret"/"Policy" but the value is a scoped DELETE query with bound parameters, not a credential literal
	secretsIAMVaultPolicySecondaryOwnerNodeRetractCypher = `MATCH (n:SecretsIAMVaultPolicy)
WHERE n.evidence_source = $evidence_source
  AND n.scope_ids IS NOT NULL
  AND n.scope_id <> $scope_id
  AND $scope_id IN n.scope_ids
` + secretsIAMNodeRetractBody

	// #nosec G101 -- Cypher retract template; const name contains "Secret"/"Metadata" but the value is a scoped DELETE query with bound parameters, not a credential literal
	secretsIAMSecretMetadataPathSecondaryOwnerNodeRetractCypher = `MATCH (n:SecretsIAMSecretMetadataPath)
WHERE n.evidence_source = $evidence_source
  AND n.scope_ids IS NOT NULL
  AND n.scope_id <> $scope_id
  AND $scope_id IN n.scope_ids
` + secretsIAMNodeRetractBody

	// #nosec G101 -- Cypher retract template; const name contains "Secret"/"Account" but the value is a scoped DELETE query with bound parameters, not a credential literal
	secretsIAMUsesServiceAccountEdgeRetractCypher = `MATCH (:KubernetesWorkload)-[rel:SECRETS_IAM_USES_SERVICE_ACCOUNT]->()
WHERE rel.scope_id = $scope_id AND rel.evidence_source = $evidence_source
DELETE rel`

	// #nosec G101 -- Cypher retract template; const name contains "Secret"/"IAMRole" but the value is a scoped DELETE query with bound parameters, not a credential literal
	secretsIAMAssumesIAMRoleEdgeRetractCypher = `MATCH (:SecretsIAMServiceAccount)-[rel:SECRETS_IAM_ASSUMES_IAM_ROLE]->()
WHERE rel.scope_id = $scope_id AND rel.evidence_source = $evidence_source
DELETE rel`

	// #nosec G101 -- Cypher retract template; const name contains "Secret"/"Vault" but the value is a scoped DELETE query with bound parameters, not a credential literal
	secretsIAMAuthenticatesVaultRoleEdgeRetractCypher = `MATCH (:SecretsIAMServiceAccount)-[rel:SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE]->()
WHERE rel.scope_id = $scope_id AND rel.evidence_source = $evidence_source
DELETE rel`

	// #nosec G101 -- Cypher retract template; const name contains "Secret"/"Vault" but the value is a scoped DELETE query with bound parameters, not a credential literal
	secretsIAMCloudAuthenticatesVaultRoleEdgeRetractCypher = `MATCH (:CloudResource)-[rel:SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE]->()
WHERE rel.scope_id = $scope_id AND rel.evidence_source = $evidence_source
DELETE rel`

	// #nosec G101 -- Cypher retract template; const name contains "Secret"/"Policy" but the value is a scoped DELETE query with bound parameters, not a credential literal
	secretsIAMUsesVaultPolicyEdgeRetractCypher = `MATCH (:SecretsIAMVaultAuthRole)-[rel:SECRETS_IAM_USES_VAULT_POLICY]->()
WHERE rel.scope_id = $scope_id AND rel.evidence_source = $evidence_source
DELETE rel`

	// #nosec G101 -- Cypher retract template; const name contains "Secret"/"Read" but the value is a scoped DELETE query with bound parameters, not a credential literal
	secretsIAMGrantsSecretReadEdgeRetractCypher = `MATCH (:SecretsIAMVaultPolicy)-[rel:SECRETS_IAM_GRANTS_SECRET_READ]->()
WHERE rel.scope_id = $scope_id AND rel.evidence_source = $evidence_source
DELETE rel`
)
