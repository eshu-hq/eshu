// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloud/tags"
)

func phase1MatchedEndpointSets(phase1Rows []map[string]any) (map[string]struct{}, map[string]struct{}) {
	states := make(map[string]struct{}, len(phase1Rows))
	clouds := make(map[string]struct{}, len(phase1Rows))
	for _, r := range phase1Rows {
		if s, ok := r["source_uid"].(string); ok && s != "" {
			states[s] = struct{}{}
		}
		if t, ok := r["target_uid"].(string); ok && t != "" {
			clouds[t] = struct{}{}
		}
	}
	return states, clouds
}

func buildReadsCloudResourceRows(
	candidates []cloudCandidate,
	matches []DataCloudStateMatch,
) ([]map[string]any, int) {
	rows := make([]map[string]any, 0, len(matches))
	seenSource := make(map[string]struct{}, len(matches))
	ambiguous := 0

	for _, match := range matches {
		sourceUID := resolveStateUID(match.StateResourceUID, match.StateScopeID, match.Lineage, match.Address)
		dataType := strings.TrimSpace(match.DataSourceType)
		if sourceUID == "" || dataType == "" {
			continue
		}
		if _, dup := seenSource[sourceUID]; dup {
			continue
		}
		seenSource[sourceUID] = struct{}{}

		targetUID, mode, ok, isAmbig := matchDataSourceToCloud(match, candidates)
		if isAmbig {
			ambiguous++
			continue
		}
		if !ok {
			continue
		}
		rows = append(rows, map[string]any{
			"source_uid":       sourceUID,
			"target_uid":       targetUID,
			"data_source_type": dataType,
			"resolution_mode":  mode,
		})
	}
	return rows, ambiguous
}

func matchDataSourceToCloud(
	match DataCloudStateMatch,
	candidates []cloudCandidate,
) (string, string, bool, bool) {
	anchorSet := make(map[string]struct{}, len(match.AnchorHashes))
	for _, h := range match.AnchorHashes {
		if h != "" {
			anchorSet[h] = struct{}{}
		}
	}

	var arnTargets, idTargets, anchorTargets []string
	dataType := strings.ToLower(strings.TrimSpace(match.DataSourceType))

	for _, cand := range candidates {
		if dataType != "" && strings.ToLower(strings.TrimSpace(cand.ResourceType)) != dataType {
			continue
		}
		if match.ARN != "" && cand.ARN != "" && match.ARN == cand.ARN {
			arnTargets = append(arnTargets, cand.TargetUID)
			continue
		}
		if (match.ResourceID != "" && (match.ResourceID == cand.ResourceID || match.ResourceID == cand.Name)) ||
			(match.Name != "" && (match.Name == cand.Name || match.Name == cand.ResourceID)) {
			idTargets = append(idTargets, cand.TargetUID)
			continue
		}
		if len(anchorSet) > 0 && hasAnchorOverlap(anchorSet, cand.PhysicalAnchorHashes) {
			anchorTargets = append(anchorTargets, cand.TargetUID)
		}
	}

	for _, tier := range []struct {
		targets []string
		mode    string
	}{
		{targets: uniqueSorted(arnTargets), mode: "arn_exact"},
		{targets: uniqueSorted(idTargets), mode: "id_exact"},
		{targets: uniqueSorted(anchorTargets), mode: "anchor_exact"},
	} {
		if len(tier.targets) > 1 {
			return "", "", false, true
		}
		if len(tier.targets) == 1 {
			return tier.targets[0], tier.mode, true, false
		}
	}
	return "", "", false, false
}

type moduleTouch struct {
	stateResourceUID string
	stateScopeID     string
	lineage          string
	moduleAddress    string
}

func resolveManagedModuleAnchorTouches(
	candidates []cloudCandidate,
	matches []ManagedAnchorStateMatch,
) ([]moduleTouch, int) {
	touchesBySource := make(map[string]moduleTouch, len(matches))
	stateToCloud := make(map[string]map[string]struct{}, len(matches))
	cloudToState := make(map[string]map[string]struct{}, len(candidates))

	for _, match := range matches {
		modAddr := extractModuleAddress(match.Address, match.ModuleAddress)
		if modAddr == "" {
			continue
		}
		sourceUID := resolveStateUID(match.StateResourceUID, match.StateScopeID, match.Lineage, match.Address)
		if sourceUID == "" {
			continue
		}
		touchesBySource[sourceUID] = moduleTouch{
			stateResourceUID: sourceUID,
			stateScopeID:     match.StateScopeID,
			lineage:          match.Lineage,
			moduleAddress:    modAddr,
		}
		anchorSet := make(map[string]struct{}, len(match.AnchorHashes))
		for _, h := range match.AnchorHashes {
			if h != "" {
				anchorSet[h] = struct{}{}
			}
		}
		resType := strings.ToLower(strings.TrimSpace(match.ResourceType))
		for _, cand := range candidates {
			if resType != "" && strings.ToLower(strings.TrimSpace(cand.ResourceType)) != resType {
				continue
			}
			if (match.ARN != "" && match.ARN == cand.ARN) ||
				(match.ResourceID != "" && (match.ResourceID == cand.ResourceID || match.ResourceID == cand.Name)) ||
				(match.Name != "" && (match.Name == cand.Name || match.Name == cand.ResourceID)) ||
				hasAnchorOverlap(anchorSet, cand.PhysicalAnchorHashes) {
				if stateToCloud[sourceUID] == nil {
					stateToCloud[sourceUID] = make(map[string]struct{})
				}
				stateToCloud[sourceUID][cand.TargetUID] = struct{}{}
				if cloudToState[cand.TargetUID] == nil {
					cloudToState[cand.TargetUID] = make(map[string]struct{})
				}
				cloudToState[cand.TargetUID][sourceUID] = struct{}{}
			}
		}
	}

	sourceUIDs := make([]string, 0, len(stateToCloud))
	for sourceUID := range stateToCloud {
		sourceUIDs = append(sourceUIDs, sourceUID)
	}
	sort.Strings(sourceUIDs)

	out := make([]moduleTouch, 0, len(sourceUIDs))
	ambiguous := 0
	for _, sourceUID := range sourceUIDs {
		targets := stateToCloud[sourceUID]
		if len(targets) != 1 {
			ambiguous++
			continue
		}
		var onlyTarget string
		for targetUID := range targets {
			onlyTarget = targetUID
		}
		if len(cloudToState[onlyTarget]) != 1 {
			ambiguous++
			continue
		}
		out = append(out, touchesBySource[sourceUID])
	}
	return out, ambiguous
}

func buildAppliedFromModuleRows(
	matchesByARN map[string][]ActiveStateARNMatch,
	anchorTouches []moduleTouch,
	dataMatches []DataCloudStateMatch,
	extByScope map[string]map[string]ExternalModuleCallMeta,
) ([]map[string]any, int, int) {
	touched := make(map[string]moduleTouch)
	ambiguous := 0
	for _, matches := range matchesByARN {
		if len(matches) != 1 {
			for _, m := range matches {
				if extractModuleAddress(m.Address, "") != "" {
					ambiguous++
				}
			}
			continue
		}
		m := matches[0]
		modAddr := extractModuleAddress(m.Address, "")
		if modAddr == "" {
			continue
		}
		uid := terraformStateResourceUID(m.StateScopeID, m.Lineage, m.Address)
		if uid == "" {
			continue
		}
		touched[uid] = moduleTouch{
			stateResourceUID: uid,
			stateScopeID:     m.StateScopeID,
			lineage:          m.Lineage,
			moduleAddress:    modAddr,
		}
	}
	for _, t := range anchorTouches {
		touched[t.stateResourceUID] = t
	}
	for _, d := range dataMatches {
		modAddr := extractModuleAddress(d.Address, d.ModuleAddress)
		if modAddr == "" {
			continue
		}
		uid := resolveStateUID(d.StateResourceUID, d.StateScopeID, d.Lineage, d.Address)
		if uid != "" {
			touched[uid] = moduleTouch{
				stateResourceUID: uid,
				stateScopeID:     d.StateScopeID,
				lineage:          d.Lineage,
				moduleAddress:    modAddr,
			}
		}
	}

	keys := make([]string, 0, len(touched))
	for k := range touched {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	rows := make([]map[string]any, 0, len(keys))
	unresolved := 0
	for _, uid := range keys {
		item := touched[uid]
		scopeModules := extByScope[item.stateScopeID]
		meta, hasMeta := scopeModules[item.moduleAddress]
		if hasMeta && meta.Ambiguous {
			ambiguous++
			continue
		}

		targetUID := ""
		mode := "state_anchor"
		moduleSource := meta.ModuleSource
		if hasMeta && meta.ModuleUID != "" {
			targetUID = meta.ModuleUID
			mode = meta.ResolutionMode
			if mode == "" {
				mode = "module_address_exact"
			}
		} else if meta.StateModuleUID != "" {
			targetUID = meta.StateModuleUID
		} else if item.lineage != "" {
			targetUID = facts.StableID("TerraformStateCanonicalNode", map[string]any{
				"kind":    "module",
				"scope":   item.stateScopeID,
				"lineage": item.lineage,
				"key":     item.moduleAddress,
			})
		}
		if targetUID == "" {
			unresolved++
			continue
		}
		rows = append(rows, map[string]any{
			"source_uid":      item.stateResourceUID,
			"target_uid":      targetUID,
			"module_address":  item.moduleAddress,
			"module_source":   moduleSource,
			"resolution_mode": mode,
		})
	}
	return rows, ambiguous, unresolved
}

func buildReadsRemoteStateRows(reads []RemoteStateReadEvidence) ([]map[string]any, int, int) {
	rows := make([]map[string]any, 0, len(reads))
	ambiguous := 0
	unresolved := 0
	seen := make(map[string]struct{}, len(reads))

	for _, r := range reads {
		sourceUID := resolveStateUID(r.StateResourceUID, r.StateScopeID, r.Lineage, r.Address)
		if sourceUID == "" {
			continue
		}
		if _, dup := seen[sourceUID]; dup {
			continue
		}
		seen[sourceUID] = struct{}{}
		if r.Ambiguous {
			ambiguous++
			continue
		}
		if strings.TrimSpace(r.TargetBackendUID) == "" || strings.TrimSpace(r.BackendKind) == "" || strings.TrimSpace(r.LocatorHash) == "" {
			unresolved++
			continue
		}
		outputs := slicesCloneStrings(r.OutputNames)
		sort.Strings(outputs)
		mode := strings.TrimSpace(r.ResolutionMode)
		switch mode {
		case "":
			mode = "locator_hash_exact"
		case "exact_locator":
			mode = "backend_config_exact"
		}
		rows = append(rows, map[string]any{
			"source_uid":      sourceUID,
			"target_uid":      r.TargetBackendUID,
			"backend_kind":    r.BackendKind,
			"locator_hash":    r.LocatorHash,
			"output_names":    outputs,
			"resolution_mode": mode,
		})
	}
	return rows, ambiguous, unresolved
}

func buildTagCorrelatedRows(
	candidates []cloudCandidate,
	stateTags []TagStateCandidateEvidence,
	appliedStateUIDs map[string]struct{},
	appliedCloudUIDs map[string]struct{},
) ([]map[string]any, int, int64) {
	if len(candidates) == 0 || len(stateTags) == 0 {
		return nil, 0, 0
	}
	cloudInputs := make([]tags.CloudTagCandidate, 0, len(candidates))
	for _, c := range candidates {
		if _, matched := appliedCloudUIDs[c.TargetUID]; matched || len(c.Tags) == 0 {
			continue
		}
		cloudInputs = append(cloudInputs, tags.CloudTagCandidate{
			CloudResourceUID: c.TargetUID,
			ResourceType:     c.ResourceType,
			Tags:             c.Tags,
		})
	}
	stateInputs := make([]tags.StateTagCandidate, 0, len(stateTags))
	for _, st := range stateTags {
		uid := resolveStateUID(st.StateResourceUID, st.StateScopeID, st.Lineage, st.Address)
		if uid == "" || len(st.RawTags) == 0 {
			continue
		}
		if _, matched := appliedStateUIDs[uid]; matched {
			continue
		}
		stateInputs = append(stateInputs, tags.StateTagCandidate{
			StateResourceUID: uid,
			StateScopeID:     st.StateScopeID,
			Address:          st.Address,
			ResourceType:     st.ResourceType,
			RawTags:          st.RawTags,
		})
	}

	res := tags.MatchStateToCloudByTags(stateInputs, cloudInputs)
	rows := make([]map[string]any, 0, len(res.Matches))
	for _, m := range res.Matches {
		rows = append(rows, map[string]any{
			"source_uid":               m.StateResourceUID,
			"target_uid":               m.CloudResourceUID,
			"matched_tag_keys":         slicesCloneStrings(m.MatchedTagKeys),
			"normalized_tag_signature": m.NormalizedTagSignature,
			"match_cardinality":        m.MatchCardinality,
			"confidence":               m.Confidence,
			"resolution_mode":          m.ResolutionMode,
		})
	}
	return rows, int(res.MatchedUnambiguous), res.AmbiguousRefused
}
