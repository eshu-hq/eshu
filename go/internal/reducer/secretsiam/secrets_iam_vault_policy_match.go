// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secretsiam

import (
	"math"
	"strings"
)

// Bounded match_basis values on a secret access path (#12263).
const (
	// secretsIAMVaultMatchPlaintextGlob marks a path admitted because the ACL
	// rule's plaintext path pattern matched the KV v2 mount and secret path
	// under Vault's "+" and trailing "*" glob semantics.
	secretsIAMVaultMatchPlaintextGlob = "plaintext_glob" // #nosec G101 -- match_basis label string, not a credential
	// secretsIAMVaultMatchFingerprintExact marks the legacy join: the rule's
	// path fingerprint equals the KV path fingerprint. It is used only when
	// either side lacks a plaintext path.
	secretsIAMVaultMatchFingerprintExact = "fingerprint_exact"
)

// Bounded access_segment values: the KV v2 API segment a rule governs.
const (
	secretsIAMVaultAccessData     = "data"
	secretsIAMVaultAccessMetadata = "metadata"
)

// vaultKVMatch is one KV metadata entry an ACL rule governs.
type vaultKVMatch struct {
	kv      secretsIAMVaultKV
	basis   string
	segment string
}

// vaultPathSegments canonicalizes a Vault path: split on "/" and drop empty
// segments, so "secret/", "/secret" and "secret" are the same mount.
func vaultPathSegments(path string) []string {
	parts := strings.Split(strings.TrimSpace(path), "/")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// vaultScopeKey is the (cluster, namespace) scope a policy and a KV entry must
// share. An empty namespace is the root namespace.
func vaultScopeKey(clusterID, namespace string) string {
	return strings.TrimSpace(clusterID) + "\x00" + strings.Join(vaultPathSegments(namespace), "/")
}

func vaultKVScope(kv secretsIAMVaultKV) string {
	return vaultScopeKey(stringOrEmpty(kv.decoded.VaultClusterID), stringOrEmpty(kv.decoded.Namespace))
}

func vaultPolicyScope(policy secretsIAMVaultPolicy) string {
	return vaultScopeKey(stringOrEmpty(policy.decoded.VaultClusterID), stringOrEmpty(policy.decoded.Namespace))
}

// vaultKVPlain is a KV entry that carries plaintext paths, pre-split for the
// ACL glob matcher.
type vaultKVPlain struct {
	kv        secretsIAMVaultKV
	namespace []string
	mount     []string
	path      []string
}

// vaultKVHasPlaintext reports whether the KV entry carries both a plaintext
// mount and a plaintext secret path.
func vaultKVHasPlaintext(kv secretsIAMVaultKV) bool {
	return len(vaultPathSegments(stringOrEmpty(kv.decoded.MountPath))) > 0 &&
		len(vaultPathSegments(stringOrEmpty(kv.decoded.KVPath))) > 0
}

// vaultMatchRulePath returns the canonical path used for Vault ACL precedence
// comparisons on match. For fingerprint_exact matches, a plaintext KV entry
// maps to its exact canonical KV v2 data path so fingerprint-only and plaintext
// exact rules union cleanly across policies; a non-plaintext KV entry maps all
// fingerprint_exact rules to "" so mixed plaintext/fingerprint-only rules union
// instead of comparing unequal lengths.
func vaultMatchRulePath(rule vaultPolicyRule, match vaultKVMatch) string {
	if match.basis == secretsIAMVaultMatchFingerprintExact {
		if !vaultKVHasPlaintext(match.kv) {
			return ""
		}
		mount := vaultPathSegments(stringOrEmpty(match.kv.decoded.MountPath))
		path := vaultPathSegments(stringOrEmpty(match.kv.decoded.KVPath))
		full := make([]string, 0, len(mount)+1+len(path))
		full = append(full, mount...)
		full = append(full, secretsIAMVaultAccessData)
		full = append(full, path...)
		return strings.Join(full, "/")
	}
	return vaultCanonicalRulePath(rule.path)
}

// indexVaultKVByCluster adds a plaintext KV entry to the per-cluster list the
// glob matcher reads. Entries without plaintext stay reachable only through
// the fingerprint index.
func indexVaultKVByCluster(index *secretsIAMIndex, kv secretsIAMVaultKV) {
	if !vaultKVHasPlaintext(kv) {
		return
	}
	cluster := strings.TrimSpace(stringOrEmpty(kv.decoded.VaultClusterID))
	index.vaultKVByCluster[cluster] = append(index.vaultKVByCluster[cluster], vaultKVPlain{
		kv:        kv,
		namespace: vaultPathSegments(stringOrEmpty(kv.decoded.Namespace)),
		mount:     vaultPathSegments(stringOrEmpty(kv.decoded.MountPath)),
		path:      vaultPathSegments(stringOrEmpty(kv.decoded.KVPath)),
	})
}

// vaultRequestPath is the KV v2 request path a policy in policyNamespace
// writes for entry: the entry's namespace relative to the policy's, the
// mount, the access segment, then the secret path. A policy reaches its own
// namespace and its descendants only, so ok is false for any other entry.
func vaultRequestPath(entry vaultKVPlain, policyNamespace []string, segment string) ([]string, bool) {
	if len(entry.namespace) < len(policyNamespace) {
		return nil, false
	}
	for i, part := range policyNamespace {
		if entry.namespace[i] != part {
			return nil, false
		}
	}
	full := make([]string, 0, len(entry.namespace)-len(policyNamespace)+len(entry.mount)+1+len(entry.path))
	full = append(full, entry.namespace[len(policyNamespace):]...)
	full = append(full, entry.mount...)
	full = append(full, segment)
	return append(full, entry.path...), true
}

// vaultRuleKVMatches returns every KV metadata entry the rule governs. A
// plaintext rule is globbed against each entry's full KV v2 request paths
// (<child namespaces>/<mount>/data/<path> and .../metadata/<path>) on the
// policy's cluster, so a "+" or "*" may cover the mount, the access segment,
// or a child namespace. The fingerprint join applies only when the rule or
// the KV entry lacks plaintext, and only inside the policy's own cluster and
// namespace; when both carry plaintext, plaintext decides.
func vaultRuleKVMatches(rule vaultPolicyRule, policy secretsIAMVaultPolicy, index secretsIAMIndex) []vaultKVMatch {
	var out []vaultKVMatch
	segments := vaultPathSegments(rule.path)
	if len(segments) > 0 {
		cluster := strings.TrimSpace(stringOrEmpty(policy.decoded.VaultClusterID))
		namespace := vaultPathSegments(stringOrEmpty(policy.decoded.Namespace))
		for _, entry := range index.vaultKVByCluster[cluster] {
			for _, segment := range []string{secretsIAMVaultAccessData, secretsIAMVaultAccessMetadata} {
				full, ok := vaultRequestPath(entry, namespace, segment)
				if ok && vaultGlobMatch(segments, full) {
					out = append(out, vaultKVMatch{kv: entry.kv, basis: secretsIAMVaultMatchPlaintextGlob, segment: segment})
				}
			}
		}
	}
	fingerprint := strings.TrimSpace(rule.pathFingerprint)
	if fingerprint == "" {
		return out
	}
	scope := vaultPolicyScope(policy)
	for _, kv := range index.vaultKV[fingerprint] {
		if vaultKVScope(kv) != scope {
			continue
		}
		if len(segments) > 0 && vaultKVHasPlaintext(kv) {
			continue
		}
		out = append(out, vaultKVMatch{kv: kv, basis: secretsIAMVaultMatchFingerprintExact})
	}
	return out
}

// vaultGlobMatch matches rule segments against request-path segments.
// "+" matches exactly one segment. A "*" is a glob only as the last character
// of the rule: it matches any string with the preceding prefix, including one
// that continues mid-segment or across further segments, but never an empty
// remainder.
func vaultGlobMatch(rule, kv []string) bool {
	for i, segment := range rule {
		if i >= len(kv) {
			return false
		}
		if i == len(rule)-1 && strings.HasSuffix(segment, "*") {
			return strings.HasPrefix(strings.Join(kv[i:], "/"), strings.TrimSuffix(segment, "*"))
		}
		if segment != "+" && segment != kv[i] {
			return false
		}
	}
	return len(rule) == len(kv)
}

// vaultRuleOutranks reports whether rule path a has higher priority than b
// when both match the same request path, following Vault's ACL precedence:
//  1. the rule whose first "+" or "*" appears later wins;
//  2. a rule that does not end in "*" beats one that does;
//  3. the rule with fewer "+" segments wins;
//  4. the longer rule wins;
//  5. the lexicographically larger rule wins.
func vaultRuleOutranks(a, b string) bool {
	if wa, wb := vaultFirstWildcard(a), vaultFirstWildcard(b); wa != wb {
		return wa > wb
	}
	if sa, sb := strings.HasSuffix(a, "*"), strings.HasSuffix(b, "*"); sa != sb {
		return !sa
	}
	if pa, pb := vaultPlusSegments(a), vaultPlusSegments(b); pa != pb {
		return pa < pb
	}
	if len(a) != len(b) {
		return len(a) > len(b)
	}
	return a > b
}

func vaultFirstWildcard(path string) int {
	if i := strings.IndexAny(path, "+*"); i >= 0 {
		return i
	}
	return math.MaxInt
}

func vaultPlusSegments(path string) int {
	count := 0
	for _, segment := range strings.Split(path, "/") {
		if segment == "+" {
			count++
		}
	}
	return count
}

// vaultAccessGroup folds a match's access segment into the request path it
// governs: metadata rules govern the metadata endpoint; data rules and
// fingerprint-only matches (legacy, segment unknown) govern the data endpoint.
func vaultAccessGroup(segment string) string {
	if segment == secretsIAMVaultAccessMetadata {
		return secretsIAMVaultAccessMetadata
	}
	return secretsIAMVaultAccessData
}
