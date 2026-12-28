// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workloadid

import (
	"slices"
	"strings"
)

// WorkloadRef names the identity fields PreferCanonicalWorkloads inspects on
// each candidate without tying callers to a concrete query or reducer type.
type WorkloadRef struct {
	ID     string
	Name   string
	RepoID string
}

// IsCanonicalWorkloadID reports whether id has the exact byte-for-byte
// repository-scoped canonical Workload id shape emitted by NewWorkloadID
// (`workload:<repo_id>:<name>`).
//
// It requires the workload: prefix, a colon separating the repository segment
// from the workload name, and exact equality with NewWorkloadID(repoID, name)
// so surrounding whitespace, padded segments, blank segments, and legacy
// name-only ids all return false. It is mutually exclusive with
// IsLegacyWorkloadID.
func IsCanonicalWorkloadID(id string) bool {
	rest, ok := strings.CutPrefix(id, WorkloadHandlePrefix)
	if !ok {
		return false
	}
	idx := strings.LastIndex(rest, ":")
	if idx <= 0 {
		return false
	}
	repoID := rest[:idx]
	name := rest[idx+1:]
	return NewWorkloadID(repoID, name).String() == id
}

// IsLegacyWorkloadID reports whether id has the exact pre-#5385 name-only
// Workload id shape (`workload:<name>`) with a non-blank, untrimmed-free,
// colon-free name segment. It is mutually exclusive with
// IsCanonicalWorkloadID.
func IsLegacyWorkloadID(id string) bool {
	rest, ok := strings.CutPrefix(id, WorkloadHandlePrefix)
	if !ok {
		return false
	}
	trimmed := strings.TrimSpace(rest)
	return trimmed != "" && rest == trimmed && !strings.Contains(rest, ":")
}

type canonicalTwinKey struct {
	id     string
	repoID string
}

// PreferCanonicalWorkloads drops legacy name-only Workload candidates whose
// repository-scoped canonical twin for the same repository is also present in
// candidates, preserving the relative order of all remaining candidates.
//
// A candidate c is dropped if and only if:
//  1. r.Name != "" and r.ID == WorkloadHandlePrefix + r.Name (exact legacy
//     node-id shape, including any whitespace carried by a padded leftover);
//  2. twinID := NewWorkloadID(r.RepoID, r.Name).String() is non-empty; and
//  3. another candidate t in candidates has t.ID == twinID and
//     strings.TrimSpace(t.RepoID) == strings.TrimSpace(r.RepoID).
//
// Orphan legacy workloads, cross-repository collisions, blank-repo legacy
// rows, and pairs of distinct canonical workloads are all preserved.
func PreferCanonicalWorkloads[T any](candidates []T, ref func(T) WorkloadRef) []T {
	if len(candidates) <= 1 || ref == nil {
		return slices.Clone(candidates)
	}
	refs := make([]WorkloadRef, len(candidates))
	present := make(map[canonicalTwinKey]struct{}, len(candidates))
	for i, c := range candidates {
		r := ref(c)
		refs[i] = r
		if r.ID != "" {
			present[canonicalTwinKey{id: r.ID, repoID: strings.TrimSpace(r.RepoID)}] = struct{}{}
		}
	}
	out := make([]T, 0, len(candidates))
	for i, c := range candidates {
		r := refs[i]
		if r.Name != "" && r.ID == WorkloadHandlePrefix+r.Name {
			if twinID := NewWorkloadID(r.RepoID, r.Name).String(); twinID != "" {
				if _, ok := present[canonicalTwinKey{id: twinID, repoID: strings.TrimSpace(r.RepoID)}]; ok {
					continue
				}
			}
		}
		out = append(out, c)
	}
	return out
}
