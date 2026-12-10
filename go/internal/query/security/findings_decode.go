// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"encoding/json"
	"sort"
	"strings"
)

func attachHydratedAffectedResources(rows []map[string]any, edgeRows []map[string]any) {
	byFindingUID := make(map[string][]map[string]any, len(rows))
	for _, er := range edgeRows {
		findingUID := stringValue(er["finding_uid"])
		if findingUID == "" {
			continue
		}
		byFindingUID[findingUID] = append(byFindingUID[findingUID], map[string]any{
			"uid":           stringValue(er["uid"]),
			"arn":           stringValue(er["arn"]),
			"resource_id":   stringValue(er["resource_id"]),
			"resource_type": stringValue(er["resource_type"]),
		})
	}
	for _, row := range rows {
		uid := stringValue(row["uid"])
		if linked := byFindingUID[uid]; len(linked) > 0 {
			row["linked_resources"] = linked
		}
	}
}

func decodeCloudSecurityFindingRow(row map[string]any) CloudSecurityFindingItem {
	item := CloudSecurityFindingItem{
		UID:               stringValue(row["uid"]),
		Provider:          stringValue(row["provider"]),
		SourceService:     stringValue(row["source_service"]),
		SourceServices:    capStringSlice(stringSliceValue(row["source_services"]), 16),
		AccountID:         stringValue(row["account_id"]),
		AccountName:       stringValue(row["account_name"]),
		Region:            stringValue(row["region"]),
		FindingID:         stringValue(row["finding_id"]),
		DedupKey:          stringValue(row["dedup_key"]),
		FindingType:       stringValue(row["finding_type"]),
		SeverityLabel:     stringValue(row["severity_label"]),
		SeverityRank:      intValue(row["severity_rank"]),
		RecordState:       stringValue(row["record_state"]),
		ProductName:       stringValue(row["product_name"]),
		FindingARN:        stringValue(row["finding_arn"]),
		DetectorID:        stringValue(row["detector_id"]),
		Category:          stringValue(row["category"]),
		Title:             truncateText(stringValue(row["title"]), maxSummaryBytes),
		SeverityScore:     floatPtrValue(row["severity_score"]),
		WorkflowStatus:    stringValue(row["workflow_status"]),
		FirstSeenAt:       stringValue(row["first_seen_at"]),
		LastSeenAt:        stringValue(row["last_seen_at"]),
		EventCount:        int64PtrValue(row["event_count"]),
		ActionType:        stringValue(row["action_type"]),
		ActionSummary:     decodeActionSummaryJSON(stringValue(row["action_summary_json"])),
		ActorSummary:      decodeActorSummaryJSON(stringValue(row["actor_summary_json"])),
		AffectedResources: decodeAffectedResources(row["linked_resources"], stringValue(row["affected_resources_json"])),
		ConsoleURL:        stringValue(row["console_url"]),
		CVEID:             stringValue(row["cve_id"]),
		ExploitAvailable:  boolPtrValue(row["exploit_available"]),
		FixAvailable:      boolPtrValue(row["fix_available"]),
	}
	if len(item.SourceServices) == 0 && item.SourceService != "" {
		item.SourceServices = []string{item.SourceService}
	}
	return item
}

// collapseDelegatedAdminFindings deduplicates identical non-empty dedup_key
// entries that can appear across delegated-admin and member-account collector
// scopes, preferring the copy carrying non-empty affected_resources.
func collapseDelegatedAdminFindings(items []CloudSecurityFindingItem) []CloudSecurityFindingItem {
	if len(items) < 2 {
		return items
	}
	out := make([]CloudSecurityFindingItem, 0, len(items))
	idxByKey := make(map[string]int, len(items))
	for _, item := range items {
		key := strings.TrimSpace(item.DedupKey)
		if key == "" {
			out = append(out, item)
			continue
		}
		existingIdx, dup := idxByKey[key]
		if !dup {
			idxByKey[key] = len(out)
			out = append(out, item)
			continue
		}
		existing := out[existingIdx]
		mergedServices := mergeUniqueStrings(existing.SourceServices, item.SourceServices, 16)
		if preferFindingCandidate(item, existing) {
			item.SourceServices = mergedServices
			if item.AccountName == "" {
				item.AccountName = existing.AccountName
			}
			out[existingIdx] = item
		} else {
			existing.SourceServices = mergedServices
			if existing.AccountName == "" {
				existing.AccountName = item.AccountName
			}
			out[existingIdx] = existing
		}
	}
	return out
}

func preferFindingCandidate(cand, cur CloudSecurityFindingItem) bool {
	candHasRes := len(cand.AffectedResources) > 0
	curHasRes := len(cur.AffectedResources) > 0
	if candHasRes != curHasRes {
		return candHasRes
	}
	if len(cand.AffectedResources) != len(cur.AffectedResources) {
		return len(cand.AffectedResources) > len(cur.AffectedResources)
	}
	if cand.SeverityRank != cur.SeverityRank {
		return cand.SeverityRank > cur.SeverityRank
	}
	if cand.LastSeenAt != cur.LastSeenAt {
		return cand.LastSeenAt > cur.LastSeenAt
	}
	return cand.UID < cur.UID
}

func mergeUniqueStrings(a, b []string, limit int) []string {
	seen := make(map[string]struct{}, len(a)+len(b))
	out := make([]string, 0, len(a)+len(b))
	for _, list := range [][]string{a, b} {
		for _, raw := range list {
			s := strings.TrimSpace(raw)
			if s == "" {
				continue
			}
			if _, dup := seen[s]; dup {
				continue
			}
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return capStringSlice(out, limit)
}

func decodeActionSummaryJSON(raw string) *ActionSummary {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var out ActionSummary
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	return &out
}

func decodeActorSummaryJSON(raw string) *ActorSummary {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var out ActorSummary
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	return &out
}

func decodeAffectedResources(linkedRaw any, fallbackJSON string) []AffectedResourceRef {
	seen := make(map[string]struct{})
	out := make([]AffectedResourceRef, 0, 4)

	addRef := func(ref AffectedResourceRef) {
		if ref.ResourceUID == "" && ref.ResourceARN == "" && ref.ResourceID == "" {
			return
		}
		key := ref.ResourceUID + "|" + ref.ResourceARN + "|" + ref.ResourceID
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		if len(out) < 25 {
			out = append(out, ref)
		}
	}

	switch typed := linkedRaw.(type) {
	case []map[string]any:
		for _, m := range typed {
			addRef(AffectedResourceRef{
				ResourceUID:  stringValue(m["uid"]),
				ResourceType: stringValue(m["resource_type"]),
				ResourceARN:  stringValue(m["arn"]),
				ResourceID:   stringValue(m["resource_id"]),
			})
		}
	case []any:
		for _, rawItem := range typed {
			if m, ok := rawItem.(map[string]any); ok {
				addRef(AffectedResourceRef{
					ResourceUID:  stringValue(m["uid"]),
					ResourceType: stringValue(m["resource_type"]),
					ResourceARN:  stringValue(m["arn"]),
					ResourceID:   stringValue(m["resource_id"]),
				})
			}
		}
	}

	if len(out) == 0 && strings.TrimSpace(fallbackJSON) != "" {
		var parsed []AffectedResourceRef
		if err := json.Unmarshal([]byte(fallbackJSON), &parsed); err == nil {
			for _, ref := range parsed {
				addRef(ref)
			}
		}
	}
	return out
}

func boolPtrValue(raw any) *bool {
	if v, ok := raw.(bool); ok {
		return &v
	}
	return nil
}
