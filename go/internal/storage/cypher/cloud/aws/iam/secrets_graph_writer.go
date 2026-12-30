// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iam

import (
	"context"
	"fmt"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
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

// RetractScope removes every reducer-owned SecretsIAM* edge and releases node
// ownership for the given scopes in three index-anchored phases (#13587):
//  1. Edge-anchored endpoint releases seek the SECRETS_IAM_* relationship
//     scope_id indexes before edge deletion, acquiring n._scope_lock to remove
//     the retracting scope from n.scope_ids and hand off or promote n.scope_id
//     (covering edge-backed secondary owners and scope-retirement-demoted nodes
//     whose n.scope_id is NULL without any label scan; an edgeless secondary
//     owner converges once its own primary-owner retract runs after handoff).
//  2. Edge retracts seek the same relationship scope_id indexes and delete
//     only the retracting scope's relationships.
//  3. Primary node retracts seek the secrets_iam_*_scope_id node indexes and
//     plain-DELETE only nodes with zero remaining owners and zero incident
//     relationships.
//
// It is cross-scope safe, idempotent under concurrent writes/retracts, a no-op
// for an empty scope set, and never touches CloudResource or KubernetesWorkload
// nodes.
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
	retracts := []struct {
		label  string
		cypher string
	}{
		{secretsIAMNodeServiceAccount, secretsIAMUsesServiceAccountEndpointReleaseCypher},
		{secretsIAMNodeServiceAccount, secretsIAMAssumesIAMRoleEndpointReleaseCypher},
		{secretsIAMNodeServiceAccount, secretsIAMAuthenticatesVaultRoleServiceAccountReleaseCypher},
		{secretsIAMNodeVaultAuthRole, secretsIAMAuthenticatesVaultRoleTargetReleaseCypher},
		{secretsIAMNodeVaultAuthRole, secretsIAMCloudAuthenticatesVaultRoleTargetReleaseCypher},
		{secretsIAMNodeVaultAuthRole, secretsIAMUsesVaultPolicyRoleReleaseCypher},
		{secretsIAMNodeVaultPolicy, secretsIAMUsesVaultPolicyTargetReleaseCypher},
		{secretsIAMNodeVaultPolicy, secretsIAMGrantsSecretReadPolicyReleaseCypher},
		{secretsIAMNodeSecretMetadataPath, secretsIAMGrantsSecretReadTargetReleaseCypher},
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
	return w.dispatchSequential(ctx, stmts)
}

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
