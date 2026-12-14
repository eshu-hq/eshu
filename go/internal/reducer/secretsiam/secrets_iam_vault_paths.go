// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secretsiam

import (
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

// vaultRuleWinner is one policy's rule on a KV target's winning path: the
// capabilities of every rule that policy holds on that canonical path.
type vaultRuleWinner struct {
	path         string
	capabilities []string
	basis        string
	segment      string
}

// vaultPolicyWinner is one policy's contribution to a KV target's winning
// path.
type vaultPolicyWinner struct {
	policyKey string
	policy    secretsIAMVaultPolicy
	winner    vaultRuleWinner
}

// vaultTargetWinner is the role's effective ACL rule for one KV target. Vault
// compiles a token's policies into one ACL: across different rule paths only
// the highest-priority match applies, and one path held by several policies
// unions their capabilities. path is that winning canonical path,
// capabilities is the union, and contributors are the policies holding it.
type vaultTargetWinner struct {
	path         string
	capabilities []string
	contributors []vaultPolicyWinner
}

// vaultGrant is one policy's read grant on one KV entry, independent of the
// chain that reaches the policy.
type vaultGrant struct {
	policyKey string
	policy    secretsIAMVaultPolicy
	metadata  secretsIAMVaultKV
	winner    vaultRuleWinner
}

// vaultGapTemplate is a posture gap waiting for the chain's ServiceAccount key.
type vaultGapTemplate struct {
	gapType  string
	state    SecretsIAMTrustChainState
	reason   string
	evidence []string
	missing  []string
}

// vaultGrantSet is the chain-independent resolution of one Vault auth role's
// token policies against the collected KV metadata.
type vaultGrantSet struct {
	grants []vaultGrant
	gaps   []vaultGapTemplate
}

// vaultTargetKey groups matches by KV identity and the KV v2 endpoint the
// request hits, because Vault precedence applies per request path.
type vaultTargetKey struct {
	kvID  string
	group string
}

// secretsIAMVaultPaths maps a Vault auth role's grants onto one chain. Each
// grant becomes a secret access path keyed by the chain, the policy, and the
// KV path fingerprint; gaps are stamped with the chain's ServiceAccount key.
func secretsIAMVaultPaths(
	chain SecretsIAMIdentityTrustChain,
	vaultRole secretsIAMVaultRole,
	index secretsIAMIndex,
) ([]SecretsIAMSecretAccessPath, []SecretsIAMPostureGap) {
	set := secretsIAMVaultGrants(vaultRole, index)
	paths := make([]SecretsIAMSecretAccessPath, 0, len(set.grants))
	for _, grant := range set.grants {
		paths = append(paths, SecretsIAMSecretAccessPath{
			PathID:             vaultSecretAccessPathID(chain.ChainID, grant),
			ChainID:            chain.ChainID,
			State:              SecretsIAMTrustChainStateExact,
			Confidence:         "exact",
			KVPathFingerprint:  grant.metadata.decoded.KVPathFingerprint,
			VaultMountJoinKey:  grant.metadata.decoded.MountJoinKey,
			VaultPolicyJoinKey: grant.policyKey,
			Capabilities:       payloadcore.UniqueSortedStrings(grant.winner.capabilities),
			MatchBasis:         grant.winner.basis,
			AccessSegment:      grant.winner.segment,
			EvidenceFactIDs:    secretsIAMPathEvidence(chain, vaultRole, grant.policy, grant.metadata),
		})
	}
	gaps := make([]SecretsIAMPostureGap, 0, len(set.gaps))
	for _, gap := range set.gaps {
		gaps = append(gaps, secretsIAMGap(gap.gapType, gap.state, gap.reason, chain.ServiceAccountJoinKey, gap.evidence, gap.missing, nil))
	}
	return paths, gaps
}

// vaultSecretAccessPathID keys a secret access path by the chain, the policy,
// and the KV path fingerprint. A metadata-endpoint grant also carries its
// access segment, so a policy that reads both the data and the metadata
// endpoint of one secret yields two distinct paths; data paths keep the
// original identity.
func vaultSecretAccessPathID(chainID string, grant vaultGrant) string {
	if vaultAccessGroup(grant.winner.segment) == secretsIAMVaultAccessMetadata {
		return secretsIAMID("secret_access_path", chainID, grant.policyKey, grant.metadata.decoded.KVPathFingerprint, secretsIAMVaultAccessMetadata)
	}
	return secretsIAMID("secret_access_path", chainID, grant.policyKey, grant.metadata.decoded.KVPathFingerprint)
}

// secretsIAMVaultGrants resolves the role's token policies once per role and
// memoizes the result in index.vaultGrants, because every workload chain that
// reaches the same role sees the same grants. It follows Vault's ACL
// compilation across all of the role's policies
// (https://developer.hashicorp.com/vault/docs/concepts/policies, "Priority
// matching"): per KV entry and endpoint, the single highest-priority rule path
// applies, and one path held by several policies unions their capabilities.
// A deny in that union records a vault_policy_denied gap and no path;
// otherwise each contributing policy whose own rule carries read yields a
// grant.
func secretsIAMVaultGrants(vaultRole secretsIAMVaultRole, index secretsIAMIndex) vaultGrantSet {
	cacheKey := vaultRole.env.FactID + "\x00" + vaultRole.decoded.RoleJoinKey
	if set, ok := index.vaultGrants[cacheKey]; ok {
		return set
	}
	var set vaultGrantSet
	targets := map[vaultTargetKey]*vaultTargetWinner{}
	entries := map[vaultTargetKey]map[string]secretsIAMVaultKV{}
	for _, policyKey := range vaultRole.decoded.TokenPolicyJoinKeys {
		policies := index.vaultPolicies[policyKey]
		if len(policies) == 0 {
			set.gaps = append(set.gaps, vaultGapTemplate{
				gapType:  "missing_vault_policy",
				state:    SecretsIAMTrustChainStateUnresolved,
				reason:   "Vault auth role references a policy that was not collected",
				evidence: []string{vaultRole.env.FactID},
				missing:  []string{"vault_acl_policy"},
			})
			continue
		}
		for _, policy := range policies {
			for _, rule := range vaultPolicyRules(policy) {
				matches := vaultRuleKVMatches(rule, policy, index)
				if len(matches) == 0 {
					if secretsIAMContainsLower(rule.capabilities, "read") && !secretsIAMContainsLower(rule.capabilities, "deny") {
						set.gaps = append(set.gaps, vaultGapTemplate{
							gapType:  "missing_vault_kv_metadata",
							state:    SecretsIAMTrustChainStateUnresolved,
							reason:   "Vault ACL policy rule has no matching KV metadata path",
							evidence: []string{policy.env.FactID},
							missing:  []string{"vault_kv_metadata"},
						})
					}
					continue
				}
				for _, match := range matches {
					key := vaultTargetKey{
						kvID:  match.kv.decoded.MountJoinKey + "\x00" + match.kv.decoded.KVPathFingerprint,
						group: vaultAccessGroup(match.segment),
					}
					if entries[key] == nil {
						entries[key] = map[string]secretsIAMVaultKV{}
					}
					entries[key][match.kv.env.FactID] = match.kv
					if targets[key] == nil {
						targets[key] = &vaultTargetWinner{}
					}
					targets[key].contribute(policyKey, policy, vaultRuleWinner{
						path:         vaultCanonicalRulePath(rule.path),
						capabilities: rule.capabilities,
						basis:        match.basis,
						segment:      match.segment,
					})
				}
			}
		}
	}
	for _, key := range sortedVaultTargetKeys(targets) {
		target := targets[key]
		metadata := sortedVaultKVEntries(entries[key])
		if secretsIAMContainsLower(target.capabilities, "deny") {
			set.gaps = append(set.gaps, vaultGapTemplate{
				gapType:  "vault_policy_denied",
				state:    SecretsIAMTrustChainStateExact,
				reason:   "a Vault ACL deny rule wins for the KV path, so the role grants no read",
				evidence: vaultDenyEvidence(vaultRole, target.contributors, metadata),
			})
			continue
		}
		for _, w := range target.contributors {
			if !secretsIAMContainsLower(w.winner.capabilities, "read") {
				continue
			}
			for _, entry := range metadata {
				set.grants = append(set.grants, vaultGrant{policyKey: w.policyKey, policy: w.policy, metadata: entry, winner: w.winner})
			}
		}
	}
	index.vaultGrants[cacheKey] = set
	return set
}

// contribute folds one policy's matching rule into the target's effective
// rule. A higher-priority path replaces every earlier contributor; the same
// canonical path unions capabilities, per policy and across policies; a
// lower-priority path changes nothing.
func (t *vaultTargetWinner) contribute(policyKey string, policy secretsIAMVaultPolicy, candidate vaultRuleWinner) {
	switch {
	case len(t.contributors) == 0 || vaultRuleOutranks(candidate.path, t.path):
		t.path = candidate.path
		t.capabilities = payloadcore.UniqueSortedStrings(append([]string{}, candidate.capabilities...))
		t.contributors = []vaultPolicyWinner{{policyKey: policyKey, policy: policy, winner: candidate}}
	case candidate.path == t.path:
		t.capabilities = payloadcore.UniqueSortedStrings(append(append([]string{}, t.capabilities...), candidate.capabilities...))
		for i := range t.contributors {
			c := &t.contributors[i]
			if c.policyKey == policyKey && c.policy.env.FactID == policy.env.FactID {
				c.winner.capabilities = payloadcore.UniqueSortedStrings(append(append([]string{}, c.winner.capabilities...), candidate.capabilities...))
				return
			}
		}
		t.contributors = append(t.contributors, vaultPolicyWinner{policyKey: policyKey, policy: policy, winner: candidate})
	}
}

// vaultCanonicalRulePath joins the canonical segments so precedence compares
// "secret/data/x" and "/secret//data/x" as one path.
func vaultCanonicalRulePath(path string) string {
	return strings.Join(vaultPathSegments(path), "/")
}

// vaultDenyEvidence names the role, every policy whose rule on the winning
// path carries deny, and the KV facts.
func vaultDenyEvidence(vaultRole secretsIAMVaultRole, contributors []vaultPolicyWinner, metadata []secretsIAMVaultKV) []string {
	evidence := []string{vaultRole.env.FactID}
	for _, w := range contributors {
		if secretsIAMContainsLower(w.winner.capabilities, "deny") {
			evidence = append(evidence, w.policy.env.FactID)
		}
	}
	for _, entry := range metadata {
		evidence = append(evidence, entry.env.FactID)
	}
	return payloadcore.UniqueSortedStrings(evidence)
}

func sortedVaultTargetKeys[V any](set map[vaultTargetKey]V) []vaultTargetKey {
	keys := make([]vaultTargetKey, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].kvID != keys[j].kvID {
			return keys[i].kvID < keys[j].kvID
		}
		return keys[i].group < keys[j].group
	})
	return keys
}

func sortedVaultKVEntries(set map[string]secretsIAMVaultKV) []secretsIAMVaultKV {
	ids := make([]string, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]secretsIAMVaultKV, 0, len(ids))
	for _, id := range ids {
		out = append(out, set[id])
	}
	return out
}

func secretsIAMPathEvidence(
	chain SecretsIAMIdentityTrustChain,
	vaultRole secretsIAMVaultRole,
	policy secretsIAMVaultPolicy,
	metadata secretsIAMVaultKV,
) []string {
	evidence := append([]string{}, chain.EvidenceFactIDs...)
	evidence = append(evidence, vaultRole.env.FactID, policy.env.FactID, metadata.env.FactID)
	return payloadcore.UniqueSortedStrings(evidence)
}
