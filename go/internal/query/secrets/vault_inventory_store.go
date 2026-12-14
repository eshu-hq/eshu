// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secrets

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgvault "github.com/eshu-hq/eshu/go/internal/storage/postgres/vault/readmodel"
)

// PostgresVaultInventoryStore reads non-secret structural HashiCorp Vault rows
// from vault_inventory_current.
type PostgresVaultInventoryStore struct {
	DB     secretsIAMReadQueryer
	reader db.Queryer
}

// NewPostgresVaultInventoryStoreWithReadStore reads through a guarded
// query-only connection.
func NewPostgresVaultInventoryStoreWithReadStore(reader db.Queryer) PostgresVaultInventoryStore {
	return PostgresVaultInventoryStore{reader: reader}
}

func (s PostgresVaultInventoryStore) queryer() db.Queryer {
	if s.reader != nil {
		return s.reader
	}
	return sqlSecretsQueryer{inner: s.DB}
}

// ListVaultInventory returns one bounded, keyset-ordered page of
// vault_inventory_current rows.
func (s PostgresVaultInventoryStore) ListVaultInventory(
	ctx context.Context,
	filter VaultInventoryFilter,
) ([]VaultInventoryItem, error) {
	if s.DB == nil && s.reader == nil {
		return nil, fmt.Errorf("vault inventory database is required")
	}
	if filter.Limit <= 0 || filter.Limit > vaultInventoryMaxLimit+1 {
		return nil, fmt.Errorf("limit must be between 1 and %d", vaultInventoryMaxLimit)
	}
	query, args := buildVaultInventorySQL(filter)
	rows, err := s.queryer().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list vault inventory: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]VaultInventoryItem, 0, filter.Limit)
	for rows.Next() {
		item, err := scanVaultInventoryRow(rows)
		if err != nil {
			return nil, fmt.Errorf("list vault inventory: %w", err)
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list vault inventory: %w", err)
	}
	return out, nil
}

func buildVaultInventorySQL(filter VaultInventoryFilter) (string, []any) {
	var (
		clauses []string
		args    []any
	)
	bind := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	if v := strings.TrimSpace(filter.ScopeID); v != "" {
		clauses = append(clauses, "scope_id = "+bind(v))
	}
	if v := strings.TrimSpace(filter.VaultClusterID); v != "" {
		clauses = append(clauses, "vault_cluster_id = "+bind(v))
	}
	if v := strings.TrimSpace(filter.Namespace); v != "" {
		clauses = append(clauses, "namespace = "+bind(v))
	}
	if v := strings.TrimSpace(filter.EntityKind); v != "" {
		clauses = append(clauses, "entity_kind = "+bind(v))
	}
	if v := strings.TrimSpace(filter.MountPath); v != "" {
		clauses = append(clauses, "mount_path <> '' AND mount_path = "+bind(v))
	}
	if v := strings.TrimSpace(filter.RoleName); v != "" {
		clauses = append(clauses, "role_name <> '' AND role_name = "+bind(v))
	}
	if v := strings.TrimSpace(filter.PolicyName); v != "" {
		clauses = append(clauses, "policy_name <> '' AND policy_name = "+bind(v))
	}
	if v := strings.TrimSpace(filter.KVPath); v != "" {
		clauses = append(clauses, "kv_path <> '' AND kv_path = "+bind(v))
	}
	if v := strings.TrimSpace(filter.Capability); v != "" {
		clauses = append(clauses, "capabilities @> ARRAY["+bind(v)+"]::text[]")
	}
	if filter.After != nil {
		s := bind(filter.After.ScopeID)
		k := bind(filter.After.EntityKind)
		e := bind(filter.After.EntityKey)
		clauses = append(clauses, fmt.Sprintf("(scope_id, entity_kind, entity_key) > (%s, %s, %s)", s, k, e))
	}
	where := ""
	if len(clauses) > 0 {
		where = "\nWHERE " + strings.Join(clauses, "\n  AND ")
	}
	limitParam := bind(filter.Limit)
	query := `SELECT scope_id, entity_kind, entity_key, generation_id, fact_id,
       vault_cluster_id, namespace, mount_path, auth_method, engine_type,
       role_name, policy_name, kv_path, group_name, entity_name, alias_name,
       capabilities, policy_names, bound_service_account_join_keys,
       bound_namespaces, configured_roles, rules, rule_count, metadata,
       observed_at
FROM vault_inventory_current` + where + `
ORDER BY scope_id ASC, entity_kind ASC, entity_key ASC
LIMIT ` + limitParam
	return query, args
}

func scanVaultInventoryRow(rows db.Rows) (VaultInventoryItem, error) {
	var (
		item          VaultInventoryItem
		capabilities  array.StringArray
		policyNames   array.StringArray
		boundSAKeys   array.StringArray
		boundNS       array.StringArray
		configRoles   array.StringArray
		rulesBytes    []byte
		metadataBytes []byte
	)
	if err := rows.Scan(
		&item.ScopeID,
		&item.EntityKind,
		&item.EntityKey,
		&item.GenerationID,
		&item.FactID,
		&item.VaultClusterID,
		&item.Namespace,
		&item.MountPath,
		&item.AuthMethod,
		&item.EngineType,
		&item.RoleName,
		&item.PolicyName,
		&item.KVPath,
		&item.GroupName,
		&item.EntityName,
		&item.AliasName,
		&capabilities,
		&policyNames,
		&boundSAKeys,
		&boundNS,
		&configRoles,
		&rulesBytes,
		&item.RuleCount,
		&metadataBytes,
		&item.ObservedAt,
	); err != nil {
		return VaultInventoryItem{}, err
	}
	item.Capabilities = nonEmptySlice([]string(capabilities))
	item.PolicyNames = nonEmptySlice([]string(policyNames))
	item.BoundServiceAccountJoinKeys = nonEmptySlice([]string(boundSAKeys))
	item.BoundNamespaces = nonEmptySlice([]string(boundNS))
	item.ConfiguredRoles = nonEmptySlice([]string(configRoles))

	if len(rulesBytes) > 0 {
		var rawRules []pgvault.Rule
		if err := json.Unmarshal(rulesBytes, &rawRules); err != nil {
			return VaultInventoryItem{}, fmt.Errorf("decode vault rules: %w", err)
		}
		if len(rawRules) > 0 {
			rules := make([]VaultInventoryRule, 0, len(rawRules))
			for _, r := range rawRules {
				rules = append(rules, VaultInventoryRule{
					Path:                    r.Path,
					PathFingerprint:         r.PathFingerprint,
					PathDepth:               r.PathDepth,
					Capabilities:            nonEmptySlice(r.Capabilities),
					DeniedParametersPresent: r.DeniedParametersPresent,
					AllowedParametersKeys:   nonEmptySlice(r.AllowedParametersKeys),
				})
			}
			item.Rules = rules
		}
	}
	if len(metadataBytes) > 0 {
		var rawMeta pgvault.Metadata
		if err := json.Unmarshal(metadataBytes, &rawMeta); err != nil {
			return VaultInventoryItem{}, fmt.Errorf("decode vault metadata: %w", err)
		}
		// Project ONLY non-ARN, non-ServiceAccount structural fields into the
		// closed wire struct (Fork 1).
		meta := projectVaultInventoryMetadata(rawMeta)
		if !meta.isZero() {
			item.Metadata = &meta
		}
	}
	return item, nil
}

func projectVaultInventoryMetadata(raw pgvault.Metadata) VaultInventoryMetadata {
	return VaultInventoryMetadata{
		MountJoinKey:       raw.MountJoinKey,
		MountType:          raw.MountType,
		KVVersion:          raw.KVVersion,
		EngineVersion:      raw.EngineVersion,
		Local:              raw.Local,
		PolicyJoinKeys:     nonEmptySlice(raw.PolicyJoinKeys),
		BoundAudiences:     nonEmptySlice(raw.BoundAudiences),
		BoundClaimsKeys:    nonEmptySlice(raw.BoundClaimsKeys),
		AliasNameSource:    raw.AliasNameSource,
		KVPathFingerprint:  raw.KVPathFingerprint,
		PathDepth:          raw.PathDepth,
		CurrentVersion:     raw.CurrentVersion,
		MaxVersions:        raw.MaxVersions,
		CASRequired:        raw.CASRequired,
		CustomMetadataKeys: nonEmptySlice(raw.CustomMetadataKeys),
		EntityJoinKey:      raw.EntityJoinKey,
		EntityID:           raw.EntityID,
		Disabled:           raw.Disabled,
		AliasCount:         raw.AliasCount,
		GroupCount:         raw.GroupCount,
		GroupIDs:           nonEmptySlice(raw.GroupIDs),
		GroupID:            raw.GroupID,
		GroupType:          raw.GroupType,
		MemberEntityIDs:    nonEmptySlice(raw.MemberEntityIDs),
		MemberGroupIDs:     nonEmptySlice(raw.MemberGroupIDs),
	}
}

func nonEmptySlice(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	return in
}
