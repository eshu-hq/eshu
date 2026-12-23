// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secrets

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
)

const secretsIAMIdentityTrustChainFactKind = "reducer_secrets_iam_identity_trust_chain"

// IAMIdentityTrustChainStore reads reducer-owned secrets/IAM identity
// trust chains (issue #25). The store is the read half of the reducer producer
// (reducer_secrets_iam_identity_trust_chain facts); it writes nothing and
// projects no graph edges. Rows carry stable fingerprints, join keys, and
// optional additive structural Vault names (vault_role_name, vault_mount_path,
// vault_policy_names) resolved via a scope-bound join to
// vault_inventory_current. Raw IAM ARNs, ServiceAccount names, secret values,
// tokens, leases, and credentials are never emitted.
type IAMIdentityTrustChainStore interface {
	ListSecretsIAMIdentityTrustChains(context.Context, IAMIdentityTrustChainFilter) ([]IAMIdentityTrustChainRow, error)
}

// IAMIdentityTrustChainFilter bounds chain reads to a concrete reducer
// scope, chain, workload object, ServiceAccount join key, IAM role fingerprint,
// Vault structural filter, or chain state. At least one anchor is required so a
// read never scans the whole fact store.
type IAMIdentityTrustChainFilter struct {
	ScopeID               string
	ChainID               string
	WorkloadObjectID      string
	ServiceAccountJoinKey string
	IAMRoleFingerprint    string
	State                 string
	VaultRole             string
	VaultMount            string
	VaultPolicy           string
	KVPath                string
	Capability            string
	AfterChainID          string
	Limit                 int
}

// IAMIdentityTrustChainRow is one durable identity trust-chain fact with
// optional additive structural Vault names resolved via a scope-bound join to
// vault_inventory_current.
type IAMIdentityTrustChainRow struct {
	ChainID               string
	State                 string
	Confidence            string
	ServiceAccountJoinKey string
	WorkloadObjectID      string
	WorkloadKind          string
	IAMRoleFingerprint    string
	VaultRoleJoinKey      string
	VaultMountJoinKey     string
	VaultPolicyJoinKeys   []string
	VaultRoleName         string
	VaultMountPath        string
	VaultPolicyNames      []string
	EvidenceFactIDs       []string
	MissingEvidence       []string
	SourceScopes          []string
	SourceGenerations     []string
}

type secretsIAMIdentityTrustChainQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// PostgresIAMIdentityTrustChainStore reads active identity trust-chain
// facts from Postgres using bounded payload predicates against the shared
// active-fact read model.
type PostgresIAMIdentityTrustChainStore struct {
	DB     secretsIAMIdentityTrustChainQueryer
	reader db.Queryer
}

// NewPostgresIAMIdentityTrustChainStore creates the Postgres-backed
// secrets/IAM identity trust-chain read model.
func NewPostgresIAMIdentityTrustChainStore(
	db secretsIAMIdentityTrustChainQueryer,
) PostgresIAMIdentityTrustChainStore {
	return PostgresIAMIdentityTrustChainStore{DB: db}
}

// NewPostgresIAMIdentityTrustChainStoreWithReadStore reads through a guarded query-only connection.
func NewPostgresIAMIdentityTrustChainStoreWithReadStore(reader db.Queryer) PostgresIAMIdentityTrustChainStore {
	return PostgresIAMIdentityTrustChainStore{reader: reader}
}

func (s PostgresIAMIdentityTrustChainStore) queryer() db.Queryer {
	if s.reader != nil {
		return s.reader
	}
	return sqlSecretsQueryer{inner: s.DB}
}

// ListSecretsIAMIdentityTrustChains returns one bounded page of active reducer
// identity trust-chain facts. It requires a concrete scope anchor and a bounded
// limit, and orders by fact_id so after_chain_id pagination is deterministic.
func (s PostgresIAMIdentityTrustChainStore) ListSecretsIAMIdentityTrustChains(
	ctx context.Context,
	filter IAMIdentityTrustChainFilter,
) ([]IAMIdentityTrustChainRow, error) {
	if s.DB == nil && s.reader == nil {
		return nil, fmt.Errorf("secrets/IAM identity trust-chain database is required")
	}
	if !filter.hasScope() {
		return nil, fmt.Errorf("scope_id, chain_id, workload_object_id, service_account_join_key, iam_role_fingerprint, vault_role, vault_mount, vault_policy, or kv_path is required")
	}
	if filter.Limit <= 0 || filter.Limit > secretsIAMTrustChainMaxLimit+1 {
		return nil, fmt.Errorf("limit must be between 1 and %d", secretsIAMTrustChainMaxLimit)
	}

	rows, err := s.queryer().QueryContext(
		ctx,
		listSecretsIAMIdentityTrustChainsQuery,
		secretsIAMIdentityTrustChainFactKind,
		filter.ScopeID,
		filter.ChainID,
		filter.WorkloadObjectID,
		filter.ServiceAccountJoinKey,
		filter.IAMRoleFingerprint,
		filter.State,
		filter.AfterChainID,
		filter.VaultRole,
		filter.VaultMount,
		filter.VaultPolicy,
		filter.KVPath,
		filter.Capability,
		filter.Limit,
	)
	if err != nil {
		return nil, fmt.Errorf("list secrets/IAM identity trust chains: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]IAMIdentityTrustChainRow, 0, filter.Limit)
	for rows.Next() {
		var (
			factID           string
			payloadBytes     []byte
			vaultRoleName    string
			vaultMountPath   string
			vaultPolicyNames array.StringArray
		)
		if err := rows.Scan(&factID, &payloadBytes, &vaultRoleName, &vaultMountPath, &vaultPolicyNames); err != nil {
			return nil, fmt.Errorf("list secrets/IAM identity trust chains: %w", err)
		}
		row, err := decodeSecretsIAMIdentityTrustChainRow(factID, payloadBytes, vaultRoleName, vaultMountPath, []string(vaultPolicyNames))
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list secrets/IAM identity trust chains: %w", err)
	}
	return out, nil
}

// #nosec G101 -- SQL SELECT whose const name contains "Secrets"/"IAM"; the value is a fully-parameterized query, not a credential literal
const listSecretsIAMIdentityTrustChainsQuery = `
SELECT fact.fact_id,
       fact.payload,
       COALESCE(vi_role.role_name, '') AS vault_role_name,
       COALESCE(NULLIF(vi_role.mount_path, ''), vi_mount.mount_path, '') AS vault_mount_path,
       COALESCE(
         NULLIF(
           ARRAY(
             SELECT vp.policy_name
             FROM vault_inventory_current AS vp
             WHERE vp.scope_id = fact.scope_id
               AND vp.entity_kind = 'acl_policy'
               AND vp.entity_key IN (
                 SELECT jsonb_array_elements_text(
                   CASE WHEN jsonb_typeof(fact.payload->'vault_policy_join_keys') = 'array'
                        THEN fact.payload->'vault_policy_join_keys'
                        ELSE '[]'::jsonb
                   END
                 )
               )
               AND vp.policy_name <> ''
             ORDER BY vp.policy_name ASC
           ),
           '{}'::text[]
         ),
         COALESCE(vi_role.policy_names, '{}'::text[])
       ) AS vault_policy_names
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
LEFT JOIN vault_inventory_current AS vi_role
  ON vi_role.scope_id = fact.scope_id
 AND vi_role.entity_kind = 'auth_role'
 AND vi_role.entity_key = fact.payload->>'vault_role_join_key'
LEFT JOIN vault_inventory_current AS vi_mount
  ON vi_mount.scope_id = fact.scope_id
 AND vi_mount.entity_kind = 'auth_mount'
 AND vi_mount.entity_key = fact.payload->>'vault_mount_join_key'
WHERE fact.fact_kind = $1
  AND fact.domain_family = 'reducer_derived'
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'
  AND ($2 = '' OR fact.scope_id = $2)
  AND ($3 = '' OR fact.fact_id = $3)
  AND ($4 = '' OR fact.payload->>'workload_object_id' = $4)
  AND ($5 = '' OR fact.payload->>'service_account_join_key' = $5)
  AND ($6 = '' OR fact.payload->>'iam_role_fingerprint' = $6)
  AND ($7 = '' OR fact.payload->>'state' = $7)
  AND ($8 = '' OR fact.fact_id > $8)
  AND ($9 = '' OR vi_role.role_name = $9)
  AND ($10 = '' OR COALESCE(NULLIF(vi_role.mount_path, ''), vi_mount.mount_path, '') = $10)
  AND ($11 = '' OR (
        $11 = ANY(COALESCE(vi_role.policy_names, '{}'::text[]))
        OR EXISTS (
          SELECT 1
          FROM vault_inventory_current AS vp
          WHERE vp.scope_id = fact.scope_id
            AND vp.entity_kind = 'acl_policy'
            AND vp.entity_key IN (
              SELECT jsonb_array_elements_text(
                CASE WHEN jsonb_typeof(fact.payload->'vault_policy_join_keys') = 'array'
                     THEN fact.payload->'vault_policy_join_keys'
                     ELSE '[]'::jsonb
                END
              )
            )
            AND vp.policy_name = $11
        )
      ))
  AND ($12 = '' OR EXISTS (
        SELECT 1
        FROM fact_records AS sap
        JOIN vault_inventory_current AS sap_kv
          ON sap_kv.scope_id = sap.scope_id
         AND sap_kv.entity_kind = 'kv_metadata'
         AND sap_kv.entity_key = COALESCE(sap.payload->>'vault_mount_join_key', '') || '|' || COALESCE(sap.payload->>'kv_path_fingerprint', '')
        WHERE sap.scope_id = fact.scope_id
          AND sap.generation_id = fact.generation_id
          AND sap.fact_kind = 'reducer_secrets_iam_secret_access_path'
          AND sap.domain_family = 'reducer_derived'
          AND sap.is_tombstone = FALSE
          AND (sap.payload->>'chain_id' = fact.payload->>'chain_id' OR sap.payload->>'chain_id' = fact.fact_id)
          AND sap_kv.kv_path = $12
      ))
  AND ($13 = '' OR (
        EXISTS (
          SELECT 1
          FROM vault_inventory_current AS vp
          WHERE vp.scope_id = fact.scope_id
            AND vp.entity_kind = 'acl_policy'
            AND vp.entity_key IN (
              SELECT jsonb_array_elements_text(
                CASE WHEN jsonb_typeof(fact.payload->'vault_policy_join_keys') = 'array'
                     THEN fact.payload->'vault_policy_join_keys'
                     ELSE '[]'::jsonb
                END
              )
            )
            AND vp.capabilities @> ARRAY[$13]::text[]
        )
        OR EXISTS (
          SELECT 1
          FROM fact_records AS sap
          WHERE sap.scope_id = fact.scope_id
            AND sap.generation_id = fact.generation_id
            AND sap.fact_kind = 'reducer_secrets_iam_secret_access_path'
            AND sap.domain_family = 'reducer_derived'
            AND sap.is_tombstone = FALSE
            AND (sap.payload->>'chain_id' = fact.payload->>'chain_id' OR sap.payload->>'chain_id' = fact.fact_id)
            AND (
              CASE WHEN jsonb_typeof(sap.payload->'capabilities') = 'array'
                   THEN sap.payload->'capabilities'
                   ELSE '[]'::jsonb
              END
            ) ? $13
        )
      ))
ORDER BY fact.fact_id ASC
LIMIT $14
`

func (f IAMIdentityTrustChainFilter) hasScope() bool {
	return f.ScopeID != "" ||
		f.ChainID != "" ||
		f.WorkloadObjectID != "" ||
		f.ServiceAccountJoinKey != "" ||
		f.IAMRoleFingerprint != "" ||
		f.VaultRole != "" ||
		f.VaultMount != "" ||
		f.VaultPolicy != "" ||
		f.KVPath != ""
}

func decodeSecretsIAMIdentityTrustChainRow(
	factID string,
	payloadBytes []byte,
	vaultRoleName string,
	vaultMountPath string,
	vaultPolicyNames []string,
) (IAMIdentityTrustChainRow, error) {
	payload, err := payloadstore.UnmarshalFactPayload(payloadBytes)
	if err != nil {
		return IAMIdentityTrustChainRow{}, fmt.Errorf("decode secrets/IAM identity trust chain: %w", err)
	}
	return IAMIdentityTrustChainRow{
		ChainID:               factID,
		State:                 querycontract.StringVal(payload, "state"),
		Confidence:            querycontract.StringVal(payload, "confidence"),
		ServiceAccountJoinKey: querycontract.StringVal(payload, "service_account_join_key"),
		WorkloadObjectID:      querycontract.StringVal(payload, "workload_object_id"),
		WorkloadKind:          querycontract.StringVal(payload, "workload_kind"),
		IAMRoleFingerprint:    querycontract.StringVal(payload, "iam_role_fingerprint"),
		VaultRoleJoinKey:      querycontract.StringVal(payload, "vault_role_join_key"),
		VaultMountJoinKey:     querycontract.StringVal(payload, "vault_mount_join_key"),
		VaultPolicyJoinKeys:   querycontract.StringSliceVal(payload, "vault_policy_join_keys"),
		VaultRoleName:         vaultRoleName,
		VaultMountPath:        vaultMountPath,
		VaultPolicyNames:      nonEmptySlice(vaultPolicyNames),
		EvidenceFactIDs:       querycontract.StringSliceVal(payload, "evidence_fact_ids"),
		MissingEvidence:       querycontract.StringSliceVal(payload, "missing_evidence"),
		SourceScopes:          querycontract.StringSliceVal(payload, "source_scopes"),
		SourceGenerations:     querycontract.StringSliceVal(payload, "source_generations"),
	}, nil
}
