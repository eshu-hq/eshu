// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package inventory

import (
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factsidentity "github.com/eshu-hq/eshu/go/internal/facts/identity"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced"
	pgvault "github.com/eshu-hq/eshu/go/internal/storage/postgres/vault/readmodel"
)

// factKinds are the kinds the projection loads: the eight Vault structural
// kinds plus the coverage warning that marks a generation partial.
var factKinds = []string{
	factsidentity.VaultAuthMountFactKind,
	factsidentity.VaultAuthRoleFactKind,
	factsidentity.VaultACLPolicyFactKind,
	factsidentity.VaultSecretEngineMountFactKind,
	factsidentity.VaultKVMetadataFactKind,
	factsidentity.VaultIdentityEntityFactKind,
	factsidentity.VaultIdentityAliasFactKind,
	factsidentity.VaultIdentityGroupFactKind,
	factsidentity.SecretsIAMCoverageWarningFactKind,
}

// built is one scope generation's write plus the facts it quarantined.
type built struct {
	write       pgvault.Write
	quarantined []factdecode.QuarantinedFact
	partial     bool
}

// buildWrite decodes the generation's own Vault facts into one
// vault_inventory_current write. The Vault collector emits a full snapshot
// per generation, so the write is a complete snapshot (prunes absent rows)
// unless the generation carries a secrets_iam_coverage_warning, which marks
// some path as unread. A malformed fact is quarantined and also makes the
// snapshot partial, so a fact that failed to decode is never pruned as if
// it had disappeared.
func buildWrite(envelopes []facts.Envelope, scopeID, generationID string) (built, error) {
	out := built{write: pgvault.Write{ScopeID: scopeID, GenerationID: generationID}}
	snapshot := fenced.Fence{GenerationID: generationID}
	for _, env := range envelopes {
		if env.ScopeID != scopeID || env.GenerationID != generationID {
			continue
		}
		if env.FactKind == factsidentity.SecretsIAMCoverageWarningFactKind {
			if !env.IsTombstone {
				out.partial = true
			}
			continue
		}
		entry, ok, err := decodeEntry(env)
		if err != nil {
			q, quarantined, fatal := factdecode.PartitionDecodeFailures(env, err)
			if fatal != nil {
				return built{}, fatal
			}
			if quarantined {
				out.quarantined = append(out.quarantined, q)
				out.partial = true
			}
			continue
		}
		if !ok {
			continue
		}
		snapshot = maxFence(snapshot, entry.Fence)
		if env.IsTombstone {
			out.write.Deletions = append(out.write.Deletions, pgvault.Deletion{Fence: entry.Fence, Key: entry.Key})
			continue
		}
		out.write.Entries = append(out.write.Entries, entry)
	}
	if !out.partial && !snapshot.ObservedAt.IsZero() {
		out.write.Snapshot = &snapshot
	}
	return out, nil
}

// maxFence keeps the generation's highest token and latest observed_at, so
// the snapshot fence outranks every row the generation itself wrote under the
// same-generation rule and every older generation's row under the
// cross-generation rule.
func maxFence(acc, f fenced.Fence) fenced.Fence {
	if f.Token > acc.Token {
		acc.Token = f.Token
	}
	if f.ObservedAt.After(acc.ObservedAt) {
		acc.ObservedAt = f.ObservedAt
	}
	return acc
}

func fenceOf(env facts.Envelope) fenced.Fence {
	return fenced.Fence{GenerationID: env.GenerationID, Token: env.FencingToken, ObservedAt: env.ObservedAt}
}

// decodeEntry maps one Vault fact to its row. ok is false for a kind this
// projection does not store.
func decodeEntry(env facts.Envelope) (pgvault.Entry, bool, error) {
	var (
		entry pgvault.Entry
		err   error
	)
	switch env.FactKind {
	case factsidentity.VaultAuthMountFactKind:
		entry, err = authMount(env)
	case factsidentity.VaultAuthRoleFactKind:
		entry, err = authRole(env)
	case factsidentity.VaultACLPolicyFactKind:
		entry, err = aclPolicy(env)
	case factsidentity.VaultSecretEngineMountFactKind:
		entry, err = secretEngineMount(env)
	case factsidentity.VaultKVMetadataFactKind:
		entry, err = kvMetadata(env)
	case factsidentity.VaultIdentityEntityFactKind:
		entry, err = identityEntity(env)
	case factsidentity.VaultIdentityAliasFactKind:
		entry, err = identityAlias(env)
	case factsidentity.VaultIdentityGroupFactKind:
		entry, err = identityGroup(env)
	default:
		return pgvault.Entry{}, false, nil
	}
	if err != nil {
		return pgvault.Entry{}, false, err
	}
	entry.Fence = fenceOf(env)
	entry.FactID = env.FactID
	return entry, true, nil
}

func requireKey(env facts.Envelope, field, value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", factdecode.BlankIdentityError(env.FactKind, field)
	}
	return value, nil
}

func authMount(env facts.Envelope) (pgvault.Entry, error) {
	m, err := schemadecode.DecodeVaultAuthMount(env)
	if err != nil {
		return pgvault.Entry{}, err
	}
	key, err := requireKey(env, "mount_join_key", m.MountJoinKey)
	if err != nil {
		return pgvault.Entry{}, err
	}
	return pgvault.Entry{
		Key:            pgvault.Key{EntityKind: pgvault.KindAuthMount, EntityKey: key},
		VaultClusterID: strings.TrimSpace(m.VaultClusterID), Namespace: deref(m.Namespace),
		MountPath: deref(m.MountPath), AuthMethod: strings.TrimSpace(m.AuthMethod),
		Metadata: pgvault.Metadata{Local: m.Local, PathDepth: derefInt(m.MountPathDepth)},
	}, nil
}

func authRole(env facts.Envelope) (pgvault.Entry, error) {
	r, err := schemadecode.DecodeVaultAuthRole(env)
	if err != nil {
		return pgvault.Entry{}, err
	}
	key, err := requireKey(env, "role_join_key", r.RoleJoinKey)
	if err != nil {
		return pgvault.Entry{}, err
	}
	return pgvault.Entry{
		Key:            pgvault.Key{EntityKind: pgvault.KindAuthRole, EntityKey: key},
		VaultClusterID: deref(r.VaultClusterID), Namespace: deref(r.Namespace),
		MountPath: deref(r.MountPath), AuthMethod: deref(r.AuthMethod), RoleName: deref(r.RoleName),
		PolicyNames:                 cleanSorted(r.PolicyNames),
		BoundServiceAccountJoinKeys: cleanSorted(r.BoundServiceAccountJoinKeys),
		BoundServiceAccounts:        cleanSorted(r.BoundServiceAccounts),
		BoundNamespaces:             cleanSorted(r.BoundNamespaces),
		Metadata: pgvault.Metadata{
			MountJoinKey:            deref(r.MountJoinKey),
			PolicyJoinKeys:          cleanSorted(r.TokenPolicyJoinKeys),
			BoundAWSARNs:            cleanSorted(r.BoundAWSARNs),
			BoundGCPServiceAccounts: cleanSorted(r.BoundGCPServiceAccounts),
			BoundAudiences:          cleanSorted(r.BoundAudiences),
			BoundClaimsKeys:         cleanSorted(r.BoundClaimsKeys),
			AliasNameSource:         deref(r.AliasNameSource),
		},
	}, nil
}

func aclPolicy(env facts.Envelope) (pgvault.Entry, error) {
	p, err := schemadecode.DecodeVaultACLPolicy(env)
	if err != nil {
		return pgvault.Entry{}, err
	}
	key, err := requireKey(env, "policy_join_key", p.PolicyJoinKey)
	if err != nil {
		return pgvault.Entry{}, err
	}
	rules := make([]pgvault.Rule, 0, len(p.Rules))
	capabilities := []string{}
	for _, r := range p.Rules {
		caps := cleanSorted(r.Capabilities)
		capabilities = append(capabilities, caps...)
		rules = append(rules, pgvault.Rule{
			Path: deref(r.Path), PathFingerprint: deref(r.PathFingerprint), PathDepth: derefInt(r.PathDepth),
			Capabilities: caps, DeniedParametersPresent: r.DeniedParametersPresent != nil && *r.DeniedParametersPresent,
			AllowedParametersKeys: cleanSorted(r.AllowedParametersKeys),
		})
	}
	sort.SliceStable(rules, func(a, b int) bool {
		return rules[a].Path+"\x00"+rules[a].PathFingerprint < rules[b].Path+"\x00"+rules[b].PathFingerprint
	})
	ruleCount := len(rules)
	if p.RuleCount != nil {
		ruleCount = *p.RuleCount
	}
	return pgvault.Entry{
		Key:            pgvault.Key{EntityKind: pgvault.KindACLPolicy, EntityKey: key},
		VaultClusterID: deref(p.VaultClusterID), Namespace: deref(p.Namespace), PolicyName: deref(p.PolicyName),
		Capabilities: cleanSorted(capabilities), Rules: rules, RuleCount: ruleCount,
	}, nil
}

func secretEngineMount(env facts.Envelope) (pgvault.Entry, error) {
	m, err := schemadecode.DecodeVaultSecretEngineMount(env)
	if err != nil {
		return pgvault.Entry{}, err
	}
	key, err := requireKey(env, "mount_join_key", m.MountJoinKey)
	if err != nil {
		return pgvault.Entry{}, err
	}
	return pgvault.Entry{
		Key:            pgvault.Key{EntityKind: pgvault.KindSecretEngineMount, EntityKey: key},
		VaultClusterID: strings.TrimSpace(m.VaultClusterID), Namespace: deref(m.Namespace),
		MountPath: deref(m.MountPath), EngineType: firstNonBlank(deref(m.EngineType), m.MountType),
		ConfiguredRoles: cleanSorted(m.ConfiguredRoles),
		Metadata: pgvault.Metadata{
			MountType: strings.TrimSpace(m.MountType), KVVersion: deref(m.KVVersion),
			EngineVersion: deref(m.EngineVersion), Local: m.Local, PathDepth: derefInt(m.MountPathDepth),
		},
	}, nil
}

func kvMetadata(env facts.Envelope) (pgvault.Entry, error) {
	k, err := schemadecode.DecodeVaultKVMetadata(env)
	if err != nil {
		return pgvault.Entry{}, err
	}
	mount, err := requireKey(env, "mount_join_key", k.MountJoinKey)
	if err != nil {
		return pgvault.Entry{}, err
	}
	path, err := requireKey(env, "kv_path_fingerprint", k.KVPathFingerprint)
	if err != nil {
		return pgvault.Entry{}, err
	}
	return pgvault.Entry{
		Key:            pgvault.Key{EntityKind: pgvault.KindKVMetadata, EntityKey: mount + "|" + path},
		VaultClusterID: deref(k.VaultClusterID), Namespace: deref(k.Namespace),
		MountPath: deref(k.MountPath), KVPath: deref(k.KVPath),
		Metadata: pgvault.Metadata{
			MountJoinKey: mount, KVPathFingerprint: path, PathDepth: derefInt(k.PathDepth),
			CurrentVersion: k.CurrentVersion, MaxVersions: k.MaxVersions, CASRequired: k.CASRequired,
			CustomMetadataKeys: cleanSorted(k.CustomMetadataKeys),
		},
	}, nil
}

func identityEntity(env facts.Envelope) (pgvault.Entry, error) {
	e, err := schemadecode.DecodeVaultIdentityEntity(env)
	if err != nil {
		return pgvault.Entry{}, err
	}
	key, err := requireKey(env, "entity_join_key", e.EntityJoinKey)
	if err != nil {
		return pgvault.Entry{}, err
	}
	return pgvault.Entry{
		Key:            pgvault.Key{EntityKind: pgvault.KindIdentityEntity, EntityKey: key},
		VaultClusterID: strings.TrimSpace(e.VaultClusterID), Namespace: deref(e.Namespace),
		EntityName: deref(e.EntityName), PolicyNames: cleanSorted(e.PolicyNames),
		Metadata: pgvault.Metadata{
			EntityID: deref(e.EntityID), Disabled: e.Disabled, AliasCount: int64Ptr(e.AliasCount),
			GroupCount: int64Ptr(e.GroupCount), GroupIDs: cleanSorted(e.GroupIDs),
		},
	}, nil
}

func identityAlias(env facts.Envelope) (pgvault.Entry, error) {
	a, err := schemadecode.DecodeVaultIdentityAlias(env)
	if err != nil {
		return pgvault.Entry{}, err
	}
	key, err := requireKey(env, "alias_id_fingerprint", a.AliasIDFingerprint)
	if err != nil {
		return pgvault.Entry{}, err
	}
	return pgvault.Entry{
		Key:            pgvault.Key{EntityKind: pgvault.KindIdentityAlias, EntityKey: key},
		VaultClusterID: strings.TrimSpace(a.VaultClusterID), Namespace: deref(a.Namespace),
		MountPath: deref(a.MountPath), AliasName: deref(a.AliasName),
		Metadata: pgvault.Metadata{MountJoinKey: strings.TrimSpace(a.MountJoinKey), EntityJoinKey: strings.TrimSpace(a.EntityJoinKey)},
	}, nil
}

func identityGroup(env facts.Envelope) (pgvault.Entry, error) {
	g, err := schemadecode.DecodeVaultIdentityGroup(env)
	if err != nil {
		return pgvault.Entry{}, err
	}
	key, err := requireKey(env, "group_join_key", g.GroupJoinKey)
	if err != nil {
		return pgvault.Entry{}, err
	}
	return pgvault.Entry{
		Key:            pgvault.Key{EntityKind: pgvault.KindIdentityGroup, EntityKey: key},
		VaultClusterID: deref(g.VaultClusterID), Namespace: deref(g.Namespace),
		GroupName: deref(g.GroupName), AliasName: deref(g.AliasName), PolicyNames: cleanSorted(g.PolicyNames),
		Metadata: pgvault.Metadata{
			GroupID: deref(g.GroupID), GroupType: deref(g.GroupType), PolicyJoinKeys: cleanSorted(g.PolicyJoinKeys),
			MemberEntityIDs: cleanSorted(g.MemberEntityIDs), MemberGroupIDs: cleanSorted(g.MemberGroupIDs),
		},
	}, nil
}

func cleanSorted(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func deref(v *string) string {
	if v == nil {
		return ""
	}
	return strings.TrimSpace(*v)
}

func derefInt(v *int) int {
	if v == nil {
		return 0
	}
	return *v
}

func int64Ptr(v *int) *int64 {
	if v == nil {
		return nil
	}
	n := int64(*v)
	return &n
}

func firstNonBlank(values ...string) string {
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}
