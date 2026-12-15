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
		IsSample:          boolPtrValue(row["is_sample"]),
	}
	item.LinkedIncidents, item.IncidentCount = decodeLinkedIncidents(row["linked_incidents"])
	item.Paged = item.IncidentCount > 0
	if len(item.SourceServices) == 0 && item.SourceService != "" {
		item.SourceServices = []string{item.SourceService}
	} else if len(item.SourceServices) > 1 {
		sort.Strings(item.SourceServices)
	}
	return item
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

func mergeAndPaginateFindingRows(
	rows []map[string]any,
	offset, limit int,
	hitFetchCap bool,
	sortKey string,
	dedupDelegatedAdmin bool,
) ([]map[string]any, bool, int) {
	byUID := make(map[string]map[string]any, len(rows))
	ordered := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		uid := stringValue(row["uid"])
		if uid == "" {
			continue
		}
		if _, dup := byUID[uid]; dup {
			continue
		}
		byUID[uid] = row
		ordered = append(ordered, row)
	}
	if dedupDelegatedAdmin {
		ordered = dedupFindingRowsByDedupKey(ordered)
	}
	sort.Slice(ordered, func(i, j int) bool {
		ri, rj := intValue(ordered[i]["severity_rank"]), intValue(ordered[j]["severity_rank"])
		li := canonicalTimestampSortKey(stringValue(ordered[i]["last_seen_at"]))
		lj := canonicalTimestampSortKey(stringValue(ordered[j]["last_seen_at"]))
		switch sortKey {
		case "last_seen_desc":
			if li != lj {
				return li > lj
			}
			if ri != rj {
				return ri > rj
			}
		case "event_count_desc":
			ei, ej := intValue(ordered[i]["event_count"]), intValue(ordered[j]["event_count"])
			if ei != ej {
				return ei > ej
			}
			if ri != rj {
				return ri > rj
			}
			if li != lj {
				return li > lj
			}
		default:
			if ri != rj {
				return ri > rj
			}
			if li != lj {
				return li > lj
			}
		}
		return stringValue(ordered[i]["uid"]) < stringValue(ordered[j]["uid"])
	})
	totalMatched := len(ordered)
	if offset >= len(ordered) {
		return nil, hitFetchCap, totalMatched
	}
	window := ordered[offset:]
	truncated := hitFetchCap
	if len(window) > limit {
		truncated = true
		window = window[:limit]
	}
	return window, truncated, totalMatched
}

func findingRowHasAffectedResources(row map[string]any) bool {
	raw := strings.TrimSpace(stringValue(row["affected_resources_json"]))
	return raw != "" && raw != "[]"
}

func findingRowBeatsDedupWinner(candidate, winner map[string]any) bool {
	ch, wh := findingRowHasAffectedResources(candidate), findingRowHasAffectedResources(winner)
	if ch != wh {
		return ch
	}
	cr, wr := intValue(candidate["severity_rank"]), intValue(winner["severity_rank"])
	if cr != wr {
		return cr > wr
	}
	cl := canonicalTimestampSortKey(stringValue(candidate["last_seen_at"]))
	wl := canonicalTimestampSortKey(stringValue(winner["last_seen_at"]))
	if cl != wl {
		return cl > wl
	}
	return stringValue(candidate["uid"]) < stringValue(winner["uid"])
}

func dedupFindingRowsByDedupKey(rows []map[string]any) []map[string]any {
	if len(rows) <= 1 {
		return rows
	}
	winners := make(map[string]map[string]any, len(rows))
	services := make(map[string][]string, len(rows))
	order := make([]string, 0, len(rows))
	for _, row := range rows {
		key := strings.TrimSpace(stringValue(row["dedup_key"]))
		if key == "" {
			key = stringValue(row["uid"])
		}
		// Union every copy's feeds so dedup never loses a source_services
		// entry the Cypher clause would drop (#12853).
		rowServices := stringSliceValue(row["source_services"])
		if svc := stringValue(row["source_service"]); svc != "" {
			rowServices = append(rowServices, svc)
		}
		services[key] = mergeUniqueStrings(services[key], rowServices, 16)
		existing, exists := winners[key]
		if !exists {
			winners[key] = row
			order = append(order, key)
			continue
		}
		if findingRowBeatsDedupWinner(row, existing) {
			winners[key] = row
		}
	}
	for key, winner := range winners {
		if len(services[key]) > 0 {
			clone := make(map[string]any, len(winner))
			for k, v := range winner {
				clone[k] = v
			}
			clone["source_services"] = services[key]
			winners[key] = clone
		}
	}
	out := make([]map[string]any, 0, len(order))
	for _, key := range order {
		out = append(out, winners[key])
	}
	return out
}
