// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced"
)

// Table is the read-model table this package writes.
const Table = "gcp_iam_bindings_current"

// Member is one IAM binding member as the collector emits it: a member class
// and a keyed fingerprint. The raw member string is never stored.
type Member struct {
	MemberClass       string `json:"member_class"`
	MemberFingerprint string `json:"member_fingerprint"`
}

// Binding is one gcp_iam_policy_observation fact: one role granted on one
// Cloud Asset Inventory resource, optionally under one IAM condition.
// MemberPrincipals holds only non-personal plaintext principals (service
// accounts, principal sets, special groups); a "user:" or "group:" member is
// rejected by the store.
type Binding struct {
	fenced.Fence
	// BindingKey identifies the row inside a scope; build it with KeyFor.
	BindingKey           string
	FactID               string
	FullResourceName     string
	AssetType            string
	ProjectID            string
	Role                 string
	ConditionPresent     *bool
	ConditionFingerprint string
	EtagFingerprint      string
	Members              []Member
	MemberPrincipals     []string
}

// Deletion removes the row a tombstoned binding fact names, under the fence.
type Deletion struct {
	fenced.Fence
	BindingKey string
}

// Write is one scope generation's IAM bindings. Snapshot, when set, marks the
// write as a complete snapshot (no collection warning, no quarantined fact):
// rows of the scope that Bindings no longer lists are pruned when Snapshot's
// fence strictly outranks them. A partial generation leaves Snapshot nil and
// only upserts and deletes on tombstones.
type Write struct {
	ScopeID      string
	GenerationID string
	Bindings     []Binding
	Deletions    []Deletion
	Snapshot     *fenced.Fence
}

// Result reports what one Write changed. Superseded means the scope's active
// generation moved on, so nothing was written.
type Result struct {
	Superseded   bool
	Upserted     int64
	StaleSkipped int64
	Deleted      int64
	Pruned       int64
}

// KeyFor derives a binding's row key from the collector's stable-key inputs
// (full resource name, asset type, role, condition fingerprint). The inputs
// are length-prefixed before hashing, so no two distinct tuples collide by
// concatenation.
func KeyFor(fullResourceName, assetType, role, conditionFingerprint string) string {
	h := sha256.New()
	for _, part := range []string{fullResourceName, assetType, role, conditionFingerprint} {
		part = strings.TrimSpace(part)
		var size [8]byte
		n := uint64(len(part))
		for i := range size {
			size[i] = byte(n >> (8 * i))
		}
		h.Write(size[:])
		h.Write([]byte(part))
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// PersonalPrincipal reports whether principal names a person or a personal
// group ("user:" or "group:", case-insensitive, also behind any number of
// "deleted:" prefixes). Such a principal must never be stored in plaintext.
func PersonalPrincipal(principal string) bool {
	p := strings.ToLower(strings.TrimSpace(principal))
	for strings.HasPrefix(p, "deleted:") {
		p = strings.TrimPrefix(p, "deleted:")
	}
	return strings.HasPrefix(p, "user:") || strings.HasPrefix(p, "group:")
}
