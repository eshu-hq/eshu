// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// Advisory-group member-set helpers (#10408): the alias-connected component
// a finding's record belongs to, read from
// payload.provenance.advisory_group_members and unioned into the changed and
// recovery CVE sets that feed the holder fan-out. The touched set stays
// keyed by coalesced group id per the #10411 contract the graph projection
// consumes verbatim; rows that replaced a stored row under a different group
// id or member set additionally contribute old and new member ids as
// candidate prior groups (D2, see touchedGroupIDs in writer_changed.go).
// Member ids are valid group keys, so the extra candidates only over-enqueue
// holder reconciles that converge as no-ops.

// ParseAdvisoryGroupMembers decodes the advisory-group member set the
// stored-finding and recovery selects project from
// payload.provenance.advisory_group_members (#10408). A missing, null, or
// empty array reads as nil. Malformed JSON fails the pass so a corrupt row
// can never silently narrow the fan-out.
func ParseAdvisoryGroupMembers(raw string) ([]string, error) {
	return parseStringIDSet(raw, "advisory group members")
}

// parseEvidenceFactIDs decodes the evidence fact id set the stored-finding
// select projects from payload.evidence_fact_ids (#10880 ruling decision
// 4). It takes the same missing/null/empty and malformed-JSON stance as
// parseAdvisoryGroupMembers: a corrupt row fails the pass rather than
// reading as an empty set that would stage a spurious capture.
func parseEvidenceFactIDs(raw string) ([]string, error) {
	return parseStringIDSet(raw, "evidence fact ids")
}

// parseStringIDSet decodes a JSON array of ids projected as text, trimming
// entries and dropping blanks. what names the set in the decode error.
func parseStringIDSet(raw string, what string) ([]string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "[]" || trimmed == "null" {
		return nil, nil
	}
	var members []string
	if err := json.Unmarshal([]byte(trimmed), &members); err != nil {
		return nil, fmt.Errorf("decode %s: %w", what, err)
	}
	out := make([]string, 0, len(members))
	for _, member := range members {
		if member = strings.TrimSpace(member); member != "" {
			out = append(out, member)
		}
	}
	return out, nil
}

// addMemberIDs contributes a row's group id and advisory-group member ids to
// a set (#10408), blanks dropped. A member-less row falls back to its
// singleton id, so ungrouped findings keep per-record keys.
func addMemberIDs(set map[string]struct{}, cveID string, members []string) {
	if id := strings.TrimSpace(cveID); id != "" {
		set[id] = struct{}{}
	}
	for _, member := range members {
		if id := strings.TrimSpace(member); id != "" {
			set[id] = struct{}{}
		}
	}
}

// memberSetsEqual reports whether two member id sets name the same members,
// order-insensitive; nil and empty both read as empty.
func memberSetsEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	seen := make(map[string]int, len(a))
	for _, id := range a {
		seen[strings.TrimSpace(id)]++
	}
	for _, id := range b {
		key := strings.TrimSpace(id)
		seen[key]--
		if seen[key] < 0 {
			return false
		}
	}
	return true
}

// sortedSetKeys returns a string set's keys in sorted order, nil when empty.
func sortedSetKeys(set map[string]struct{}) []string {
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for key := range set {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

// coalescedFindingGroupID returns the advisory-group id (#10411) a finding
// row belongs to: its CVE id when it names one, else its advisory id, each
// trimmed. Standalone lifecycle/EOL findings carry no CVE id and a synthetic
// "eol:*" advisory id; they are not vulnerability advisories and name no
// AdvisoryGroup. An empty result names no group.
func coalescedFindingGroupID(cveID string, advisoryID string) string {
	if id := strings.TrimSpace(cveID); id != "" {
		return id
	}
	id := strings.TrimSpace(advisoryID)
	if len(id) >= len("eol:") && strings.EqualFold(id[:len("eol:")], "eol:") {
		return ""
	}
	return id
}
