// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iam

import (
	"context"
	"fmt"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// canonicalPhaseSecretsIAMGraph names the secrets/IAM graph-projection phase for
// grouped-backend statement metadata and diagnostics (issue #1347, ADR #1314).
const canonicalPhaseSecretsIAMGraph = "secrets_iam_graph"

// Static node labels and relationship types (ADR #1314 §5/§6). Every label and
// relationship token below is a fixed constant baked into the const templates,
// so this writer interpolates NO data-driven token into the Cypher: identity is
// always the uid (nodes) or the two endpoint uids plus the static relationship
// token (edges), and every mutable value lives in a SET property.
const (
	secretsIAMNodeServiceAccount     = "SecretsIAMServiceAccount"
	secretsIAMNodeVaultAuthRole      = "SecretsIAMVaultAuthRole"
	secretsIAMNodeVaultPolicy        = "SecretsIAMVaultPolicy"
	secretsIAMNodeSecretMetadataPath = "SecretsIAMSecretMetadataPath"
)

// Node upsert templates. MERGE keys on uid only; mutable properties are SET
// after the identity MERGE so duplicate delivery converges on one node. Each
// node also tracks its active owner set in n.scope_ids alongside n.scope_id so
// multi-scope retracts hand off ownership cleanly in either order (#13587).
const (
	// #nosec G101 -- Cypher template; const name contains "Secret"/"Account" but the value is a parameterized graph-write query, not a credential literal
	SecretsIAMServiceAccountNodeUpsertCypher = `UNWIND $rows AS row
MERGE (n:SecretsIAMServiceAccount {uid: row.uid})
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
// node is absent (an unmaterialized KubernetesWorkload, for example) produces no
// edge and no fabricated node. Both anchors are uid-indexed lookups (no scan).
// MERGE keys on the two endpoint uids plus the static relationship token only.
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

	// SecretsIAMCloudAuthenticatesVaultRoleEdgeUpsertCypher links a cloud
	// principal CloudResource (AWS IAM role/user or GCP service account) to the
	// Vault auth role that binds it exactly (#12263). Both endpoints are
	// uid-constrained and MATCH-only: a missing CloudResource is a no-op and is
	// never created. RetractScope also runs an explicit CloudResource-anchored
	// edge retract so stale edges are deleted even when another scope overwrote
	// SecretsIAMVaultAuthRole.scope_id.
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

// Retract templates. Each scopes by the reducer's own scope_id +
// evidence_source so retract removes only this projection's writes.
// Cross-scope safety (#13587): several scopes upsert the same SecretsIAM*
// uid and overwrite n.scope_id, so a node DETACH DELETE would wipe edges
// another scope owns, and a single-scope_id predicate would orphan a node
// when the last writer retracts before the first writer. Retract therefore
// deletes this scope's edges first, then removes $scope_id from n.scope_ids
// (handing n.scope_id to the next remaining owner) and deletes n only when
// no owner remains and NOT EXISTS { MATCH (n)-[]-() } (legacy NOT (n)--()
// is a proven no-op on Neo4j, #5147). Plain DELETE n (never DETACH) keeps a
// concurrently re-linked node from being clobbered.
const (
	// #nosec G101 -- Cypher retract template; const name contains "Secret"/"Account" but the value is a scoped DELETE query with bound parameters, not a credential literal
	SecretsIAMServiceAccountNodeRetractCypher = `MATCH (n:SecretsIAMServiceAccount)
WHERE n.evidence_source = $evidence_source
  AND (n.scope_id = $scope_id OR $scope_id IN coalesce(n.scope_ids, []))
WITH collect(DISTINCT n.uid) AS uids UNWIND uids AS uid
MATCH (n:SecretsIAMServiceAccount {uid: uid})
WITH n, [x IN coalesce(n.scope_ids, [n.scope_id]) WHERE x <> $scope_id] AS remaining
SET n.scope_ids = remaining,
    n.scope_id = CASE WHEN size(remaining) > 0 THEN remaining[0] ELSE n.scope_id END
WITH n, remaining
WHERE size(remaining) = 0 AND NOT EXISTS { MATCH (n)-[]-() }
DELETE n`

	// #nosec G101 -- Cypher retract template; const name contains "Secret"/"Vault" but the value is a scoped DELETE query with bound parameters, not a credential literal
	SecretsIAMVaultAuthRoleNodeRetractCypher = `MATCH (n:SecretsIAMVaultAuthRole)
WHERE n.evidence_source = $evidence_source
  AND (n.scope_id = $scope_id OR $scope_id IN coalesce(n.scope_ids, []))
WITH collect(DISTINCT n.uid) AS uids UNWIND uids AS uid
MATCH (n:SecretsIAMVaultAuthRole {uid: uid})
WITH n, [x IN coalesce(n.scope_ids, [n.scope_id]) WHERE x <> $scope_id] AS remaining
SET n.scope_ids = remaining,
    n.scope_id = CASE WHEN size(remaining) > 0 THEN remaining[0] ELSE n.scope_id END
WITH n, remaining
WHERE size(remaining) = 0 AND NOT EXISTS { MATCH (n)-[]-() }
DELETE n`

	// #nosec G101 -- Cypher retract template; const name contains "Secret"/"Policy" but the value is a scoped DELETE query with bound parameters, not a credential literal
	SecretsIAMVaultPolicyNodeRetractCypher = `MATCH (n:SecretsIAMVaultPolicy)
WHERE n.evidence_source = $evidence_source
  AND (n.scope_id = $scope_id OR $scope_id IN coalesce(n.scope_ids, []))
WITH collect(DISTINCT n.uid) AS uids UNWIND uids AS uid
MATCH (n:SecretsIAMVaultPolicy {uid: uid})
WITH n, [x IN coalesce(n.scope_ids, [n.scope_id]) WHERE x <> $scope_id] AS remaining
SET n.scope_ids = remaining,
    n.scope_id = CASE WHEN size(remaining) > 0 THEN remaining[0] ELSE n.scope_id END
WITH n, remaining
WHERE size(remaining) = 0 AND NOT EXISTS { MATCH (n)-[]-() }
DELETE n`

	// #nosec G101 -- Cypher retract template; const name contains "Secret"/"Metadata" but the value is a scoped DELETE query with bound parameters, not a credential literal
	secretsIAMSecretMetadataPathNodeRetractCypher = `MATCH (n:SecretsIAMSecretMetadataPath)
WHERE n.evidence_source = $evidence_source
  AND (n.scope_id = $scope_id OR $scope_id IN coalesce(n.scope_ids, []))
WITH collect(DISTINCT n.uid) AS uids UNWIND uids AS uid
MATCH (n:SecretsIAMSecretMetadataPath {uid: uid})
WITH n, [x IN coalesce(n.scope_ids, [n.scope_id]) WHERE x <> $scope_id] AS remaining
SET n.scope_ids = remaining,
    n.scope_id = CASE WHEN size(remaining) > 0 THEN remaining[0] ELSE n.scope_id END
WITH n, remaining
WHERE size(remaining) = 0 AND NOT EXISTS { MATCH (n)-[]-() }
DELETE n`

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

	// Explicit CloudResource-anchored edge retract for Vault cloud auth bridges
	// (#12263): a shared SecretsIAMVaultAuthRole node can have its scope_id
	// overwritten by another scope's upsert, so relying solely on node
	// deletion would leave stale cloud-auth edges behind.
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

// Registry-contract holders for the #6228 materialized-edge retract registry
// (docs/internal/design/6228-materialized-edge-retract-registry-contract.md).
// The registry in go/internal/storage/cypher/edge/materialized must hold the
// production consts themselves, never a copy of their text. These aliases
// re-export the package-private SECRETS_IAM_* edge-retract templates (#13587)
// plus the uses_service_account and grants_secret_read write/node templates
// directly so the drift guard pins the exact Cypher this writer executes.
const (
	// #nosec G101 -- Cypher template holder; const name contains "Secret"/"Account" but the value is a parameterized graph-write query alias, not a credential literal
	CanonicalSecretsIAMUsesServiceAccountEdgeUpsertCypher = secretsIAMUsesServiceAccountEdgeUpsertCypher
	// #nosec G101 -- Cypher retract holder; const name contains "Secret"/"Account" but the value is a scoped DELETE query alias with bound parameters, not a credential literal
	RetractSecretsIAMUsesServiceAccountEdgeCypher = secretsIAMUsesServiceAccountEdgeRetractCypher
	// #nosec G101 -- Cypher retract holder (#13587); const name contains "Secret"/"IAMRole" but the value is a scoped DELETE query alias with bound parameters, not a credential literal
	RetractSecretsIAMAssumesIAMRoleEdgeCypher = secretsIAMAssumesIAMRoleEdgeRetractCypher
	// #nosec G101 -- Cypher retract holder (#13587); const name contains "Secret"/"Vault" but the value is a scoped DELETE query alias with bound parameters, not a credential literal
	RetractSecretsIAMAuthenticatesVaultRoleEdgeCypher = secretsIAMAuthenticatesVaultRoleEdgeRetractCypher
	// #nosec G101 -- Cypher retract holder (#13587); const name contains "Secret"/"Vault" but the value is a scoped DELETE query alias with bound parameters, not a credential literal
	RetractSecretsIAMCloudAuthenticatesVaultRoleEdgeCypher = secretsIAMCloudAuthenticatesVaultRoleEdgeRetractCypher
	// #nosec G101 -- Cypher retract holder (#13587); const name contains "Secret"/"Policy" but the value is a scoped DELETE query alias with bound parameters, not a credential literal
	RetractSecretsIAMUsesVaultPolicyEdgeCypher = secretsIAMUsesVaultPolicyEdgeRetractCypher
	// #nosec G101 -- Cypher retract holder (#13587); const name contains "Secret"/"Read" but the value is a scoped DELETE query alias with bound parameters, not a credential literal
	RetractSecretsIAMGrantsSecretReadEdgeCypher = secretsIAMGrantsSecretReadEdgeRetractCypher
	// #nosec G101 -- Cypher template holder (#6228 grants_secret_read); const name contains "Secret"/"Read" but the value is a parameterized graph-write query alias, not a credential literal
	SecretsIAMGrantsSecretReadEdgeUpsertCypher = secretsIAMGrantsSecretReadEdgeUpsertCypher
	// #nosec G101 -- Cypher template holder (#6228 grants_secret_read); const name contains "Secret"/"Metadata" but the value is a parameterized graph-write query alias, not a credential literal
	SecretsIAMSecretMetadataPathNodeUpsertCypher = secretsIAMSecretMetadataPathNodeUpsertCypher
	// #nosec G101 -- Cypher retract holder (#6228 grants_secret_read); const name contains "Secret"/"Metadata" but the value is a scoped DELETE query alias with bound parameters, not a credential literal
	SecretsIAMSecretMetadataPathNodeRetractCypher = secretsIAMSecretMetadataPathNodeRetractCypher
)

// SecretsIAMGraphWriter materializes the reducer-owned secrets/IAM graph
// projection: the four SecretsIAM* nodes and the five resolvable
// SECRETS_IAM_* edges, plus scoped retract. It writes through the
// backend-neutral Executor seam and persists only the redaction-safe rows the
// extractor produced — it performs no judgement of its own.
type SecretsIAMGraphWriter struct {
	executor  sourcecypher.Executor
	batchSize int
}

// NewSecretsIAMGraphWriter returns a writer backed by the given Executor. A
// batchSize of 0 or less uses DefaultBatchSize (500).
func NewSecretsIAMGraphWriter(executor sourcecypher.Executor, batchSize int) *SecretsIAMGraphWriter {
	if batchSize <= 0 {
		batchSize = sourcecypher.DefaultBatchSize
	}
	return &SecretsIAMGraphWriter{executor: executor, batchSize: batchSize}
}

// WriteServiceAccountNodes upserts SecretsIAMServiceAccount nodes.
func (w *SecretsIAMGraphWriter) WriteServiceAccountNodes(ctx context.Context, rows []map[string]any) error {
	return w.writeBatched(ctx, SecretsIAMServiceAccountNodeUpsertCypher, secretsIAMNodeServiceAccount, rows)
}

// WriteVaultAuthRoleNodes upserts SecretsIAMVaultAuthRole nodes.
func (w *SecretsIAMGraphWriter) WriteVaultAuthRoleNodes(ctx context.Context, rows []map[string]any) error {
	return w.writeBatched(ctx, SecretsIAMVaultAuthRoleNodeUpsertCypher, secretsIAMNodeVaultAuthRole, rows)
}

// WriteVaultPolicyNodes upserts SecretsIAMVaultPolicy nodes.
func (w *SecretsIAMGraphWriter) WriteVaultPolicyNodes(ctx context.Context, rows []map[string]any) error {
	return w.writeBatched(ctx, SecretsIAMVaultPolicyNodeUpsertCypher, secretsIAMNodeVaultPolicy, rows)
}

// WriteSecretMetadataPathNodes upserts SecretsIAMSecretMetadataPath nodes.
func (w *SecretsIAMGraphWriter) WriteSecretMetadataPathNodes(ctx context.Context, rows []map[string]any) error {
	return w.writeBatched(ctx, secretsIAMSecretMetadataPathNodeUpsertCypher, secretsIAMNodeSecretMetadataPath, rows)
}

// WriteUsesServiceAccountEdges upserts KubernetesWorkload->ServiceAccount edges.
func (w *SecretsIAMGraphWriter) WriteUsesServiceAccountEdges(ctx context.Context, rows []map[string]any) error {
	return w.writeBatched(ctx, secretsIAMUsesServiceAccountEdgeUpsertCypher, "SECRETS_IAM_USES_SERVICE_ACCOUNT", rows)
}

// WriteAssumesIAMRoleEdges upserts SecretsIAMServiceAccount->CloudResource
// (IAM role) edges. The CloudResource MATCH resolves the existing IAM-role node
// by uid; a row whose CloudResource endpoint is absent is a no-op, never a
// fabricated CloudResource node. RetractScope deletes these edges explicitly
// by scope before pruning orphaned nodes (#13587).
func (w *SecretsIAMGraphWriter) WriteAssumesIAMRoleEdges(ctx context.Context, rows []map[string]any) error {
	return w.writeBatched(ctx, SecretsIAMAssumesIAMRoleEdgeUpsertCypher, "SECRETS_IAM_ASSUMES_IAM_ROLE", rows)
}

// WriteAuthenticatesVaultRoleEdges upserts ServiceAccount->VaultAuthRole edges.
func (w *SecretsIAMGraphWriter) WriteAuthenticatesVaultRoleEdges(ctx context.Context, rows []map[string]any) error {
	return w.writeBatched(ctx, SecretsIAMAuthenticatesVaultRoleEdgeUpsertCypher, "SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE", rows)
}

// WriteCloudAuthenticatesVaultRoleEdges upserts CloudResource->VaultAuthRole
// edges for exact Vault cloud bridges. The CloudResource endpoint is MATCHed,
// never created.
func (w *SecretsIAMGraphWriter) WriteCloudAuthenticatesVaultRoleEdges(ctx context.Context, rows []map[string]any) error {
	return w.writeBatched(ctx, SecretsIAMCloudAuthenticatesVaultRoleEdgeUpsertCypher, "SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE", rows)
}

// WriteUsesVaultPolicyEdges upserts VaultAuthRole->VaultPolicy edges.
func (w *SecretsIAMGraphWriter) WriteUsesVaultPolicyEdges(ctx context.Context, rows []map[string]any) error {
	return w.writeBatched(ctx, SecretsIAMUsesVaultPolicyEdgeUpsertCypher, "SECRETS_IAM_USES_VAULT_POLICY", rows)
}

// WriteGrantsSecretReadEdges upserts VaultPolicy->SecretMetadataPath edges.
func (w *SecretsIAMGraphWriter) WriteGrantsSecretReadEdges(ctx context.Context, rows []map[string]any) error {
	return w.writeBatched(ctx, secretsIAMGrantsSecretReadEdgeUpsertCypher, "SECRETS_IAM_GRANTS_SECRET_READ", rows)
}

// RetractScope removes every reducer-owned SecretsIAM* edge for the given
// scopes, then removes those scopes from matching SecretsIAM* nodes'
// n.scope_ids ownership sets (handing off n.scope_id when other owners remain)
// and prunes nodes with no remaining owners or relationships. It is cross-scope
// safe: retracting one scope never deletes a shared SecretsIAM* node another
// scope's edges still hang off (#13587). It is a no-op for an empty scope set.
// It never touches CloudResource or KubernetesWorkload nodes.
func (w *SecretsIAMGraphWriter) RetractScope(
	ctx context.Context,
	scopeIDs []string,
	evidenceSource string,
) error {
	if len(scopeIDs) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("secrets/iam graph writer executor is required")
	}
	// Delete this scope's edges first (every owned SECRETS_IAM_* type,
	// both SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE anchors), then prune
	// SecretsIAM* nodes stamped to this scope that no longer carry any
	// relationship. Ordering matters: pruning first would either block on
	// this scope's own edges or (with DETACH) wipe another scope's edges
	// off a shared node (#13587). Each statement carries its own bounded
	// entity label for 3 AM operator diagnostics; the writer's phase
	// spans/metrics in the reducer handler cover the retract.
	retracts := []struct {
		label  string
		cypher string
	}{
		{"SECRETS_IAM_USES_SERVICE_ACCOUNT", secretsIAMUsesServiceAccountEdgeRetractCypher},
		{"SECRETS_IAM_ASSUMES_IAM_ROLE", secretsIAMAssumesIAMRoleEdgeRetractCypher},
		{"SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE", secretsIAMAuthenticatesVaultRoleEdgeRetractCypher},
		{"SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE", secretsIAMCloudAuthenticatesVaultRoleEdgeRetractCypher},
		{"SECRETS_IAM_USES_VAULT_POLICY", secretsIAMUsesVaultPolicyEdgeRetractCypher},
		{"SECRETS_IAM_GRANTS_SECRET_READ", secretsIAMGrantsSecretReadEdgeRetractCypher},
		{secretsIAMNodeServiceAccount, SecretsIAMServiceAccountNodeRetractCypher},
		{secretsIAMNodeVaultAuthRole, SecretsIAMVaultAuthRoleNodeRetractCypher},
		{secretsIAMNodeVaultPolicy, SecretsIAMVaultPolicyNodeRetractCypher},
		{secretsIAMNodeSecretMetadataPath, secretsIAMSecretMetadataPathNodeRetractCypher},
	}
	stmts := make([]sourcecypher.Statement, 0, len(retracts)*len(scopeIDs))
	for _, scopeID := range scopeIDs {
		for _, r := range retracts {
			stmts = append(stmts, sourcecypher.Statement{
				Operation: sourcecypher.OperationCanonicalRetract,
				Cypher:    r.cypher,
				Parameters: map[string]any{
					"scope_id":                                   scopeID,
					"evidence_source":                            evidenceSource,
					sourcecypher.StatementMetadataPhaseKey:       canonicalPhaseSecretsIAMGraph,
					sourcecypher.StatementMetadataEntityLabelKey: r.label,
					sourcecypher.StatementMetadataSummaryKey:     fmt.Sprintf("retract entity=%s scope=1", r.label),
				},
			})
		}
	}
	// Retracts commit one bounded entity cleanup at a time. The statements are
	// idempotent by scope+evidence_source, keeping each label's cleanup bounded.
	return w.dispatchSequential(ctx, stmts)
}

// writeBatched upserts rows in deterministic batches. When the executor
// implements GroupExecutor all batches dispatch in one atomic transaction;
// otherwise sequentially. The write is idempotent: a duplicate row converges on
// one node/edge identity, and a missing edge endpoint is a no-op (no fabricated
// node).
func (w *SecretsIAMGraphWriter) writeBatched(ctx context.Context, cypher, label string, rows []map[string]any) error {
	if len(rows) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("secrets/iam graph writer executor is required")
	}
	stmts := sourcecypher.BuildBatchedStatements(cypher, rows, w.batchSize)
	for index := range stmts {
		batchRows := stmts[index].Parameters["rows"].([]map[string]any)
		stmts[index].Operation = sourcecypher.OperationCanonicalUpsert
		stmts[index].Parameters[sourcecypher.StatementMetadataPhaseKey] = canonicalPhaseSecretsIAMGraph
		stmts[index].Parameters[sourcecypher.StatementMetadataEntityLabelKey] = label
		stmts[index].Parameters[sourcecypher.StatementMetadataSummaryKey] = fmt.Sprintf("entity=%s rows=%d", label, len(batchRows))
	}
	return w.dispatch(ctx, stmts)
}

func (w *SecretsIAMGraphWriter) dispatch(ctx context.Context, stmts []sourcecypher.Statement) error {
	if len(stmts) == 0 {
		return nil
	}
	if ge, ok := w.executor.(sourcecypher.GroupExecutor); ok {
		if err := ge.ExecuteGroup(ctx, stmts); err != nil {
			return sourcecypher.WrapRetryableNeo4jError(err)
		}
		return nil
	}
	for _, stmt := range stmts {
		if err := w.executor.Execute(ctx, stmt); err != nil {
			return sourcecypher.WrapRetryableNeo4jError(err)
		}
	}
	return nil
}

func (w *SecretsIAMGraphWriter) dispatchSequential(ctx context.Context, stmts []sourcecypher.Statement) error {
	for _, stmt := range stmts {
		if err := w.executor.Execute(ctx, stmt); err != nil {
			return sourcecypher.WrapRetryableNeo4jError(err)
		}
	}
	return nil
}
