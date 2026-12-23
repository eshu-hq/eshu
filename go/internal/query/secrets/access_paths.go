// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secrets

import (
	"context"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
)

// IAMSecretAccessPathStore reads reducer-owned Vault policy-to-KV
// metadata access paths reachable from an exact identity chain.
type IAMSecretAccessPathStore interface {
	ListSecretsIAMSecretAccessPaths(context.Context, IAMSecretAccessPathFilter) ([]IAMSecretAccessPathRow, error)
}

// IAMSecretAccessPathFilter bounds reads to a reducer scope, path, parent
// chain, Vault mount join key, Vault structural filter, or state. At least one
// anchor is required.
type IAMSecretAccessPathFilter struct {
	ScopeID           string
	PathID            string
	ChainID           string
	VaultMountJoinKey string
	State             string
	VaultRole         string
	VaultMount        string
	VaultPolicy       string
	KVPath            string
	Capability        string
	AfterPathID       string
	Limit             int
}

// IAMSecretAccessPathRow is one durable secret access path fact with optional
// additive structural Vault names resolved via a scope-bound join to
// vault_inventory_current.
type IAMSecretAccessPathRow struct {
	PathID             string
	ChainID            string
	State              string
	Confidence         string
	KVPathFingerprint  string
	VaultMountJoinKey  string
	VaultPolicyJoinKey string
	VaultClusterID     string
	VaultNamespace     string
	VaultMountPath     string
	VaultPolicyName    string
	KVPath             string
	Capabilities       []string
	EvidenceFactIDs    []string
}

// PostgresIAMSecretAccessPathStore reads active secret access path facts
// from Postgres using bounded payload predicates and a scope-bound join to
// vault_inventory_current.
type PostgresIAMSecretAccessPathStore struct {
	DB     secretsIAMReadQueryer
	reader db.Queryer
}

// NewPostgresIAMSecretAccessPathStore creates the Postgres-backed secret
// access path read model.
func NewPostgresIAMSecretAccessPathStore(
	db secretsIAMReadQueryer,
) PostgresIAMSecretAccessPathStore {
	return PostgresIAMSecretAccessPathStore{DB: db}
}

// NewPostgresIAMSecretAccessPathStoreWithReadStore reads through a guarded
// query-only connection.
func NewPostgresIAMSecretAccessPathStoreWithReadStore(reader db.Queryer) PostgresIAMSecretAccessPathStore {
	return PostgresIAMSecretAccessPathStore{reader: reader}
}

func (s PostgresIAMSecretAccessPathStore) queryer() db.Queryer {
	if s.reader != nil {
		return s.reader
	}
	return sqlSecretsQueryer{inner: s.DB}
}

// ListSecretsIAMSecretAccessPaths returns one bounded page of active reducer
// secret access path facts.
func (s PostgresIAMSecretAccessPathStore) ListSecretsIAMSecretAccessPaths(
	ctx context.Context,
	filter IAMSecretAccessPathFilter,
) ([]IAMSecretAccessPathRow, error) {
	if s.DB == nil && s.reader == nil {
		return nil, fmt.Errorf("secrets/IAM secret access path database is required")
	}
	if !filter.hasScope() {
		return nil, fmt.Errorf("scope_id, path_id, chain_id, vault_mount_join_key, vault_role, vault_mount, vault_policy, or kv_path is required")
	}
	if filter.Limit <= 0 || filter.Limit > secretsIAMTrustChainMaxLimit+1 {
		return nil, fmt.Errorf("limit must be between 1 and %d", secretsIAMTrustChainMaxLimit)
	}

	rows, err := s.queryer().QueryContext(
		ctx,
		listSecretsIAMSecretAccessPathsQuery,
		secretsIAMSecretAccessPathFactKind,
		filter.ScopeID,
		filter.PathID,
		filter.ChainID,
		filter.VaultMountJoinKey,
		filter.State,
		filter.AfterPathID,
		filter.VaultRole,
		filter.VaultMount,
		filter.VaultPolicy,
		filter.KVPath,
		filter.Capability,
		filter.Limit,
	)
	if err != nil {
		return nil, fmt.Errorf("list secrets/IAM secret access paths: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]IAMSecretAccessPathRow, 0, filter.Limit)
	for rows.Next() {
		var (
			factID          string
			payloadBytes    []byte
			vaultClusterID  string
			vaultNamespace  string
			vaultMountPath  string
			vaultPolicyName string
			kvPath          string
		)
		if err := rows.Scan(&factID, &payloadBytes, &vaultClusterID, &vaultNamespace, &vaultMountPath, &vaultPolicyName, &kvPath); err != nil {
			return nil, fmt.Errorf("list secrets/IAM secret access paths: %w", err)
		}
		payload, err := payloadstore.UnmarshalFactPayload(payloadBytes)
		if err != nil {
			return nil, fmt.Errorf("decode secrets/IAM secret access path: %w", err)
		}
		out = append(out, IAMSecretAccessPathRow{
			PathID:             factID,
			ChainID:            querycontract.StringVal(payload, "chain_id"),
			State:              querycontract.StringVal(payload, "state"),
			Confidence:         querycontract.StringVal(payload, "confidence"),
			KVPathFingerprint:  querycontract.StringVal(payload, "kv_path_fingerprint"),
			VaultMountJoinKey:  querycontract.StringVal(payload, "vault_mount_join_key"),
			VaultPolicyJoinKey: querycontract.StringVal(payload, "vault_policy_join_key"),
			VaultClusterID:     vaultClusterID,
			VaultNamespace:     vaultNamespace,
			VaultMountPath:     vaultMountPath,
			VaultPolicyName:    vaultPolicyName,
			KVPath:             kvPath,
			Capabilities:       querycontract.StringSliceVal(payload, "capabilities"),
			EvidenceFactIDs:    querycontract.StringSliceVal(payload, "evidence_fact_ids"),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list secrets/IAM secret access paths: %w", err)
	}
	return out, nil
}

// #nosec G101 -- SQL SELECT whose const name contains "Secrets"/"IAM"; the value is a fully-parameterized query, not a credential literal
const listSecretsIAMSecretAccessPathsQuery = `
SELECT fact.fact_id,
       fact.payload,
       COALESCE(NULLIF(vi_kv.vault_cluster_id, ''), NULLIF(vi_mount.vault_cluster_id, ''), vi_pol.vault_cluster_id, '') AS vault_cluster_id,
       COALESCE(NULLIF(vi_kv.namespace, ''), NULLIF(vi_mount.namespace, ''), vi_pol.namespace, '') AS vault_namespace,
       COALESCE(NULLIF(vi_kv.mount_path, ''), vi_mount.mount_path, '') AS vault_mount_path,
       COALESCE(vi_pol.policy_name, '') AS vault_policy_name,
       COALESCE(vi_kv.kv_path, '') AS kv_path
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
LEFT JOIN vault_inventory_current AS vi_kv
  ON vi_kv.scope_id = fact.scope_id
 AND vi_kv.entity_kind = 'kv_metadata'
 AND vi_kv.entity_key = COALESCE(fact.payload->>'vault_mount_join_key', '') || '|' || COALESCE(fact.payload->>'kv_path_fingerprint', '')
LEFT JOIN vault_inventory_current AS vi_mount
  ON vi_mount.scope_id = fact.scope_id
 AND vi_mount.entity_kind = 'secret_engine_mount'
 AND vi_mount.entity_key = fact.payload->>'vault_mount_join_key'
LEFT JOIN vault_inventory_current AS vi_pol
  ON vi_pol.scope_id = fact.scope_id
 AND vi_pol.entity_kind = 'acl_policy'
 AND vi_pol.entity_key = fact.payload->>'vault_policy_join_key'
WHERE fact.fact_kind = $1
  AND fact.domain_family = 'reducer_derived'
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'
  AND ($2 = '' OR fact.scope_id = $2)
  AND ($3 = '' OR fact.fact_id = $3)
  AND ($4 = '' OR fact.payload->>'chain_id' = $4)
  AND ($5 = '' OR fact.payload->>'vault_mount_join_key' = $5)
  AND ($6 = '' OR fact.payload->>'state' = $6)
  AND ($7 = '' OR fact.fact_id > $7)
  AND ($8 = '' OR EXISTS (
        SELECT 1
        FROM fact_records AS chain_fact
        JOIN vault_inventory_current AS chain_role
          ON chain_role.scope_id = chain_fact.scope_id
         AND chain_role.entity_kind = 'auth_role'
         AND chain_role.entity_key = chain_fact.payload->>'vault_role_join_key'
        WHERE chain_fact.scope_id = fact.scope_id
          AND chain_fact.generation_id = fact.generation_id
          AND chain_fact.fact_kind IN ('reducer_secrets_iam_identity_trust_chain', 'reducer_secrets_iam_vault_cloud_bridge')
          AND chain_fact.domain_family = 'reducer_derived'
          AND chain_fact.is_tombstone = FALSE
          AND (
            chain_fact.payload->>'chain_id' = fact.payload->>'chain_id'
            OR chain_fact.payload->>'bridge_id' = fact.payload->>'chain_id'
            OR chain_fact.fact_id = fact.payload->>'chain_id'
          )
          AND chain_role.role_name = $8
      ))
  AND ($9 = '' OR COALESCE(NULLIF(vi_kv.mount_path, ''), vi_mount.mount_path, '') = $9)
  AND ($10 = '' OR vi_pol.policy_name = $10)
  AND ($11 = '' OR vi_kv.kv_path = $11)
  AND ($12 = '' OR (
        CASE WHEN jsonb_typeof(fact.payload->'capabilities') = 'array'
             THEN fact.payload->'capabilities'
             ELSE '[]'::jsonb
        END
      ) ? $12)
ORDER BY fact.fact_id ASC
LIMIT $13
`

func (f IAMSecretAccessPathFilter) hasScope() bool {
	return f.ScopeID != "" ||
		f.PathID != "" ||
		f.ChainID != "" ||
		f.VaultMountJoinKey != "" ||
		f.VaultRole != "" ||
		f.VaultMount != "" ||
		f.VaultPolicy != "" ||
		f.KVPath != ""
}
