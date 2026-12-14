// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secrets

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	pgvault "github.com/eshu-hq/eshu/go/internal/storage/postgres/vault/readmodel"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// VaultInventoryCapability identifies the Vault structural inventory list route.
const VaultInventoryCapability = "vault.inventory.list"

const (
	vaultInventoryRoute          = "GET /api/v0/vault/inventory"
	vaultInventoryDefaultLimit   = 50
	vaultInventoryMaxLimit       = 200
	vaultInventoryCursorVersion  = 1
	vaultInventoryCursorMaxBytes = 4096
)

var errBadVaultInventoryCursor = errors.New("cursor is invalid or does not match query filters; restart paging without it")

// VaultInventoryStore reads bounded pages of non-secret HashiCorp Vault
// structural objects from vault_inventory_current.
type VaultInventoryStore interface {
	ListVaultInventory(context.Context, VaultInventoryFilter) ([]VaultInventoryItem, error)
}

// VaultInventoryKeyset identifies the last returned vault_inventory_current row
// for deterministic keyset pagination along the primary key.
type VaultInventoryKeyset struct {
	ScopeID    string
	EntityKind string
	EntityKey  string
}

// VaultInventoryFilter bounds reads over vault_inventory_current by scope,
// cluster, namespace, entity kind, mount path, role, policy, KV path, or ACL
// capability.
type VaultInventoryFilter struct {
	ScopeID        string
	VaultClusterID string
	Namespace      string
	EntityKind     string
	MountPath      string
	RoleName       string
	PolicyName     string
	KVPath         string
	Capability     string
	After          *VaultInventoryKeyset
	Limit          int
}

// VaultInventoryRule is one closed, non-secret ACL policy path rule returned by
// GET /api/v0/vault/inventory.
type VaultInventoryRule struct {
	Path                    string   `json:"path,omitempty"`
	PathFingerprint         string   `json:"path_fingerprint,omitempty"`
	PathDepth               int      `json:"path_depth,omitempty"`
	Capabilities            []string `json:"capabilities,omitempty"`
	DeniedParametersPresent bool     `json:"denied_parameters_present,omitempty"`
	AllowedParametersKeys   []string `json:"allowed_parameters_keys,omitempty"`
}

// VaultInventoryMetadata is the closed set of non-secret, non-ARN structural
// metadata fields projected onto VaultInventoryItem. Raw AWS ARNs, raw GCP
// ServiceAccount names, secret values, tokens, leases, and credentials are
// never included.
type VaultInventoryMetadata struct {
	MountJoinKey       string   `json:"mount_join_key,omitempty"`
	MountType          string   `json:"mount_type,omitempty"`
	KVVersion          string   `json:"kv_version,omitempty"`
	EngineVersion      string   `json:"engine_version,omitempty"`
	Local              *bool    `json:"local,omitempty"`
	PolicyJoinKeys     []string `json:"policy_join_keys,omitempty"`
	BoundAudiences     []string `json:"bound_audiences,omitempty"`
	BoundClaimsKeys    []string `json:"bound_claims_keys,omitempty"`
	AliasNameSource    string   `json:"alias_name_source,omitempty"`
	KVPathFingerprint  string   `json:"kv_path_fingerprint,omitempty"`
	PathDepth          int      `json:"path_depth,omitempty"`
	CurrentVersion     *int64   `json:"current_version,omitempty"`
	MaxVersions        *int64   `json:"max_versions,omitempty"`
	CASRequired        *bool    `json:"cas_required,omitempty"`
	CustomMetadataKeys []string `json:"custom_metadata_keys,omitempty"`
	EntityJoinKey      string   `json:"entity_join_key,omitempty"`
	EntityID           string   `json:"entity_id,omitempty"`
	Disabled           *bool    `json:"disabled,omitempty"`
	AliasCount         *int64   `json:"alias_count,omitempty"`
	GroupCount         *int64   `json:"group_count,omitempty"`
	GroupIDs           []string `json:"group_ids,omitempty"`
	GroupID            string   `json:"group_id,omitempty"`
	GroupType          string   `json:"group_type,omitempty"`
	MemberEntityIDs    []string `json:"member_entity_ids,omitempty"`
	MemberGroupIDs     []string `json:"member_group_ids,omitempty"`
}

func (m VaultInventoryMetadata) isZero() bool {
	return m.MountJoinKey == "" && m.MountType == "" && m.KVVersion == "" &&
		m.EngineVersion == "" && m.Local == nil && len(m.PolicyJoinKeys) == 0 &&
		len(m.BoundAudiences) == 0 && len(m.BoundClaimsKeys) == 0 &&
		m.AliasNameSource == "" && m.KVPathFingerprint == "" && m.PathDepth == 0 &&
		m.CurrentVersion == nil && m.MaxVersions == nil && m.CASRequired == nil &&
		len(m.CustomMetadataKeys) == 0 && m.EntityJoinKey == "" && m.EntityID == "" &&
		m.Disabled == nil && m.AliasCount == nil && m.GroupCount == nil &&
		len(m.GroupIDs) == 0 && m.GroupID == "" && m.GroupType == "" &&
		len(m.MemberEntityIDs) == 0 && len(m.MemberGroupIDs) == 0
}

// VaultInventoryItem is one closed, non-secret structural HashiCorp Vault row
// returned by GET /api/v0/vault/inventory. It exposes structural mounts, roles,
// policies, KV metadata paths, capabilities, and join keys while excluding raw
// IAM ARNs, ServiceAccount names, secret values, tokens, leases, and
// credentials.
type VaultInventoryItem struct {
	ScopeID                     string                  `json:"scope_id"`
	EntityKind                  string                  `json:"entity_kind"`
	EntityKey                   string                  `json:"entity_key"`
	GenerationID                string                  `json:"generation_id,omitempty"`
	FactID                      string                  `json:"fact_id,omitempty"`
	VaultClusterID              string                  `json:"vault_cluster_id,omitempty"`
	Namespace                   string                  `json:"namespace,omitempty"`
	MountPath                   string                  `json:"mount_path,omitempty"`
	AuthMethod                  string                  `json:"auth_method,omitempty"`
	EngineType                  string                  `json:"engine_type,omitempty"`
	RoleName                    string                  `json:"role_name,omitempty"`
	PolicyName                  string                  `json:"policy_name,omitempty"`
	KVPath                      string                  `json:"kv_path,omitempty"`
	GroupName                   string                  `json:"group_name,omitempty"`
	EntityName                  string                  `json:"entity_name,omitempty"`
	AliasName                   string                  `json:"alias_name,omitempty"`
	Capabilities                []string                `json:"capabilities,omitempty"`
	PolicyNames                 []string                `json:"policy_names,omitempty"`
	BoundServiceAccountJoinKeys []string                `json:"bound_service_account_join_keys,omitempty"`
	BoundNamespaces             []string                `json:"bound_namespaces,omitempty"`
	ConfiguredRoles             []string                `json:"configured_roles,omitempty"`
	Rules                       []VaultInventoryRule    `json:"rules,omitempty"`
	RuleCount                   int                     `json:"rule_count,omitempty"`
	Metadata                    *VaultInventoryMetadata `json:"metadata,omitempty"`
	ObservedAt                  time.Time               `json:"observed_at"`
}

type vaultInventoryCursor struct {
	Version      int    `json:"v"`
	FilterDigest string `json:"f"`
	ScopeID      string `json:"s"`
	EntityKind   string `json:"k"`
	EntityKey    string `json:"e"`
}

func vaultInventoryFilterDigest(f VaultInventoryFilter) string {
	raw, _ := json.Marshal([]string{
		f.ScopeID, f.VaultClusterID, f.Namespace, f.EntityKind,
		f.MountPath, f.RoleName, f.PolicyName, f.KVPath, f.Capability,
	})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:12])
}

func encodeVaultInventoryCursor(f VaultInventoryFilter, key VaultInventoryKeyset) (string, error) {
	payload, err := json.Marshal(vaultInventoryCursor{
		Version:      vaultInventoryCursorVersion,
		FilterDigest: vaultInventoryFilterDigest(f),
		ScopeID:      key.ScopeID,
		EntityKind:   key.EntityKind,
		EntityKey:    key.EntityKey,
	})
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(payload), nil
}

func decodeVaultInventoryCursor(raw string, f VaultInventoryFilter) (*VaultInventoryKeyset, error) {
	if len(raw) == 0 || len(raw) > vaultInventoryCursorMaxBytes {
		return nil, errBadVaultInventoryCursor
	}
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil, errBadVaultInventoryCursor
	}
	dec := json.NewDecoder(bytes.NewReader(decoded))
	dec.DisallowUnknownFields()
	var c vaultInventoryCursor
	if err := dec.Decode(&c); err != nil {
		return nil, errBadVaultInventoryCursor
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, errBadVaultInventoryCursor
	}
	if c.Version != vaultInventoryCursorVersion ||
		c.FilterDigest != vaultInventoryFilterDigest(f) ||
		c.ScopeID == "" || c.EntityKind == "" || c.EntityKey == "" {
		return nil, errBadVaultInventoryCursor
	}
	return &VaultInventoryKeyset{
		ScopeID:    c.ScopeID,
		EntityKind: c.EntityKind,
		EntityKey:  c.EntityKey,
	}, nil
}

func parseVaultInventoryLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := querycontract.QueryParam(r, "limit")
	if raw == "" {
		return vaultInventoryDefaultLimit, true
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit <= 0 || limit > vaultInventoryMaxLimit {
		querycontract.WriteError(w, http.StatusBadRequest, fmt.Sprintf("limit must be between 1 and %d", vaultInventoryMaxLimit))
		return 0, false
	}
	return limit, true
}

func (h *Handler) listVaultInventory(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(
		r,
		telemetry.SpanQueryVaultInventory,
		vaultInventoryRoute,
		VaultInventoryCapability,
	)
	defer span.End()

	if querycontract.CapabilityUnsupported(h.profile(), VaultInventoryCapability) {
		querycontract.WriteContractError(
			w, r, http.StatusNotImplemented,
			"vault inventory requires the Postgres reducer read model",
			querycontract.ErrorCodeUnsupportedCapability,
			VaultInventoryCapability,
			h.profile(),
			querycontract.RequiredProfile(VaultInventoryCapability),
		)
		return
	}
	limit, ok := parseVaultInventoryLimit(w, r)
	if !ok {
		return
	}
	entityKind := strings.TrimSpace(querycontract.QueryParam(r, "entity_kind"))
	if entityKind != "" && !pgvault.EntityKind(entityKind).Known() {
		querycontract.WriteError(w, http.StatusBadRequest, "entity_kind must be a supported Vault inventory entity kind")
		return
	}
	filter := VaultInventoryFilter{
		ScopeID:        strings.TrimSpace(querycontract.QueryParam(r, "scope_id")),
		VaultClusterID: strings.TrimSpace(querycontract.QueryParam(r, "vault_cluster_id")),
		Namespace:      strings.TrimSpace(querycontract.QueryParam(r, "namespace")),
		EntityKind:     entityKind,
		MountPath:      strings.TrimSpace(querycontract.QueryParam(r, "mount_path")),
		RoleName:       strings.TrimSpace(querycontract.QueryParam(r, "role_name")),
		PolicyName:     strings.TrimSpace(querycontract.QueryParam(r, "policy_name")),
		KVPath:         strings.TrimSpace(querycontract.QueryParam(r, "kv_path")),
		Capability:     strings.TrimSpace(querycontract.QueryParam(r, "capability")),
		Limit:          limit + 1,
	}
	if !authorizeSecretsIAMScopedScope(w, r, filter.ScopeID) {
		return
	}
	rawCursor := strings.TrimSpace(querycontract.QueryParam(r, "cursor"))
	if rawCursor != "" {
		after, err := decodeVaultInventoryCursor(rawCursor, filter)
		if err != nil {
			querycontract.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		filter.After = after
	}
	if h.VaultInventory == nil {
		querycontract.WriteContractError(
			w, r, http.StatusServiceUnavailable,
			"vault inventory requires the Postgres reducer read model",
			querycontract.ErrorCodeBackendUnavailable,
			VaultInventoryCapability,
			h.profile(),
			querycontract.RequiredProfile(VaultInventoryCapability),
		)
		return
	}

	rows, err := h.VaultInventory.ListVaultInventory(r.Context(), filter)
	if err != nil {
		writeSecretsReadFailure(w, r, err, VaultInventoryCapability, vaultInventoryFailedMessage)
		return
	}
	truncated := len(rows) > limit
	if truncated {
		rows = rows[:limit]
	}
	if rows == nil {
		rows = []VaultInventoryItem{}
	}
	var nextArgs map[string]any
	body := map[string]any{
		"items":     rows,
		"count":     len(rows),
		"limit":     limit,
		"truncated": truncated,
	}
	if truncated && len(rows) > 0 {
		last := rows[len(rows)-1]
		if token, err := encodeVaultInventoryCursor(filter, VaultInventoryKeyset{
			ScopeID:    last.ScopeID,
			EntityKind: last.EntityKind,
			EntityKey:  last.EntityKey,
		}); err == nil {
			body["next_cursor"] = token
			nextArgs = map[string]any{"cursor": token}
		}
	}
	body["pagination"] = pagination.CursorLowerBound(len(rows), limit, rawCursor != "", truncated, nextArgs, "")
	querycontract.WriteSuccess(w, r, http.StatusOK, body, querycontract.BuildTruthEnvelope(
		h.profile(),
		VaultInventoryCapability,
		querycontract.TruthBasisSemanticFacts,
		"resolved via the indexed Vault structural inventory read model; exposes mounts, roles, policies, KV metadata paths, capabilities, and join keys only, never secret values, tokens, leases, credentials, raw IAM ARNs, or ServiceAccount names",
	))
}
