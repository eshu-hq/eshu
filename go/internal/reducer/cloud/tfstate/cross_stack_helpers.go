// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"sort"
	"strings"
)

func resolveStateUID(explicitUID, scopeID, lineage, address string) string {
	if trimmed := strings.TrimSpace(explicitUID); trimmed != "" {
		return trimmed
	}
	if strings.TrimSpace(scopeID) == "" || strings.TrimSpace(lineage) == "" || strings.TrimSpace(address) == "" {
		return ""
	}
	return terraformStateResourceUID(scopeID, lineage, address)
}

func extractModuleAddress(resourceAddress, explicit string) string {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		return trimmed
	}
	addr := strings.TrimSpace(resourceAddress)
	if !strings.HasPrefix(addr, "module.") {
		return ""
	}
	parts := strings.Split(addr, ".")
	lastMod := -1
	for i := 0; i+1 < len(parts); i += 2 {
		if parts[i] == "module" {
			lastMod = i + 1
			continue
		}
		break
	}
	if lastMod < 1 {
		return ""
	}
	return strings.Join(parts[:lastMod+1], ".")
}

func collectSourceUIDs(batches ...[]map[string]any) []string {
	seen := make(map[string]struct{})
	for _, rows := range batches {
		for _, r := range rows {
			if uid, ok := r["source_uid"].(string); ok && uid != "" {
				seen[uid] = struct{}{}
			}
		}
	}
	return sortedSetKeys(seen)
}

func collectTargetUIDs(rows []map[string]any) []string {
	seen := make(map[string]struct{}, len(rows))
	for _, r := range rows {
		if uid, ok := r["target_uid"].(string); ok && uid != "" {
			seen[uid] = struct{}{}
		}
	}
	return sortedSetKeys(seen)
}

func filterRowsByEndpointKey(
	rows []map[string]any,
	key string,
	existing map[string]struct{},
	skipped int,
) ([]map[string]any, int) {
	if len(rows) == 0 {
		return rows, skipped
	}
	kept := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		uid, _ := r[key].(string)
		if _, ok := existing[uid]; !ok {
			skipped++
			continue
		}
		kept = append(kept, r)
	}
	return kept, skipped
}

func hasAnchorOverlap(set map[string]struct{}, hashes []string) bool {
	for _, h := range hashes {
		if _, ok := set[h]; ok {
			return true
		}
	}
	return false
}

func sortedSetKeys(m map[string]struct{}) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func uniqueSorted(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(items))
	for _, v := range items {
		if v != "" {
			seen[v] = struct{}{}
		}
	}
	return sortedSetKeys(seen)
}

func slicesCloneStrings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
