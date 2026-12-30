// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	tfstatecloud "github.com/eshu-hq/eshu/go/internal/contract/cloud/tfstate"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/security/redact"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	tfstatebackend "github.com/eshu-hq/eshu/go/internal/tfstate/resolver"
)

func (s CrossStackStore) queryStateRows(ctx context.Context, sqlText string, args ...any) ([]rawStateFactRow, error) {
	rows, err := s.DB.QueryContext(ctx, sqlText, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []rawStateFactRow
	for rows.Next() {
		var factID, scopeID, genID, lineage string
		var rawDoc []byte
		if scanErr := rows.Scan(&factID, &scopeID, &genID, &lineage, &rawDoc); scanErr != nil {
			return nil, fmt.Errorf("scan state fact row: %w", scanErr)
		}
		var doc stateResourcePayloadJSON
		if unmarshalErr := json.Unmarshal(rawDoc, &doc); unmarshalErr != nil {
			return nil, fmt.Errorf("decode state fact body: %w", unmarshalErr)
		}
		out = append(out, rawStateFactRow{
			FactID:       strings.TrimSpace(factID),
			ScopeID:      strings.TrimSpace(scopeID),
			GenerationID: strings.TrimSpace(genID),
			Lineage:      strings.TrimSpace(lineage),
			Decoded:      doc,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

type rawTagObservationRow struct {
	FactID       string
	ScopeID      string
	GenerationID string
	Decoded      tagObservationPayloadJSON
}

func (s CrossStackStore) queryTagObservationRows(ctx context.Context, sqlText string, args ...any) ([]rawTagObservationRow, error) {
	rows, err := s.DB.QueryContext(ctx, sqlText, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []rawTagObservationRow
	for rows.Next() {
		var factID, scopeID, genID string
		var rawDoc []byte
		if scanErr := rows.Scan(&factID, &scopeID, &genID, &rawDoc); scanErr != nil {
			return nil, fmt.Errorf("scan tag observation row: %w", scanErr)
		}
		var doc tagObservationPayloadJSON
		if unmarshalErr := json.Unmarshal(rawDoc, &doc); unmarshalErr != nil {
			return nil, fmt.Errorf("decode tag observation body: %w", unmarshalErr)
		}
		out = append(out, rawTagObservationRow{
			FactID:       strings.TrimSpace(factID),
			ScopeID:      strings.TrimSpace(scopeID),
			GenerationID: strings.TrimSpace(genID),
			Decoded:      doc,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s CrossStackStore) queryPaginatedTagObservationRows(
	ctx context.Context,
	scopeIDs []string,
	genIDs []string,
	addresses []string,
	limit int,
	maxRows int,
) ([]rawTagObservationRow, bool, error) {
	return queryKeysetPages(
		ctx,
		s.logger(),
		"tfstate_cross_stack_tag_observations",
		limit,
		maxRows,
		func(queryCtx context.Context, pageLimit int, cursorScope, cursorFact string) ([]rawTagObservationRow, error) {
			return s.queryTagObservationRows(
				queryCtx,
				crossStackTagObservationsSQL,
				array.StringArray(scopeIDs),
				array.StringArray(genIDs),
				array.StringArray(addresses),
				pageLimit,
				cursorScope,
				cursorFact,
			)
		},
		func(row rawTagObservationRow) (string, string) {
			return row.ScopeID, row.FactID
		},
	)
}

func (s CrossStackStore) loadTagStateCandidates(
	ctx context.Context,
	resourceTypes []string,
	limit int,
	maxRows int,
) ([]tfstatecloud.TagStateCandidateEvidence, bool, error) {
	resourceRows, resTruncated, err := s.queryPaginatedStateRowsWithTruncated(
		ctx,
		"tfstate_cross_stack_tag_resources",
		crossStackTagStateResourcesSQL,
		limit,
		maxRows,
		func(pageLimit int, cursorScope, cursorFact string) []any {
			return []any{array.StringArray(resourceTypes), pageLimit, cursorScope, cursorFact}
		},
	)
	if err != nil {
		return nil, false, fmt.Errorf("load cross-stack tag resource candidates: %w", err)
	}
	if len(resourceRows) == 0 {
		return nil, resTruncated, nil
	}

	type tagObsTarget struct {
		scopeID    string
		genID      string
		resAddress string
	}
	seenTargets := make(map[tagObsTarget]struct{}, len(resourceRows))
	targets := make([]tagObsTarget, 0, len(resourceRows))
	for _, r := range resourceRows {
		addr := strings.TrimSpace(r.Decoded.Address)
		if r.ScopeID == "" || r.GenerationID == "" || addr == "" {
			continue
		}
		target := tagObsTarget{
			scopeID:    r.ScopeID,
			genID:      r.GenerationID,
			resAddress: addr,
		}
		if _, dup := seenTargets[target]; dup {
			continue
		}
		seenTargets[target] = struct{}{}
		targets = append(targets, target)
	}
	sort.Slice(targets, func(i, j int) bool {
		if targets[i].scopeID != targets[j].scopeID {
			return targets[i].scopeID < targets[j].scopeID
		}
		if targets[i].genID != targets[j].genID {
			return targets[i].genID < targets[j].genID
		}
		return targets[i].resAddress < targets[j].resAddress
	})

	obsScopeIDs := make([]string, len(targets))
	obsGenIDs := make([]string, len(targets))
	obsAddrs := make([]string, len(targets))
	for i, t := range targets {
		obsScopeIDs[i] = t.scopeID
		obsGenIDs[i] = t.genID
		obsAddrs[i] = t.resAddress
	}

	obsTruncated := false
	obsTagsByResource := make(map[string]map[string]any)
	if len(targets) > 0 {
		var obsRows []rawTagObservationRow
		obsRows, obsTruncated, err = s.queryPaginatedTagObservationRows(
			ctx,
			obsScopeIDs,
			obsGenIDs,
			obsAddrs,
			limit,
			maxRows,
		)
		if err != nil {
			return nil, false, fmt.Errorf("load cross-stack tag observations: %w", err)
		}
		for _, obs := range obsRows {
			addr := strings.TrimSpace(obs.Decoded.ResourceAddress)
			tagKey, keyOK := extractUnredactedTagString(obs.Decoded.TagKey)
			tagVal, valOK := extractUnredactedTagString(obs.Decoded.TagValue)
			if addr == "" || !keyOK || !valOK {
				continue
			}
			key := obs.ScopeID + "\x00" + addr
			if obsTagsByResource[key] == nil {
				obsTagsByResource[key] = make(map[string]any)
			}
			obsTagsByResource[key][tagKey] = tagVal
		}
	}
	if resTruncated || obsTruncated {
		s.recordTagCorrelationTruncated(ctx)
	}

	out := make([]tfstatecloud.TagStateCandidateEvidence, 0, len(resourceRows))
	for _, r := range resourceRows {
		doc := r.Decoded
		addr := strings.TrimSpace(doc.Address)
		resType := strings.TrimSpace(doc.Type)
		if addr == "" || resType == "" {
			continue
		}
		lineage := strings.TrimSpace(r.Lineage)
		uid := deriveStateResourceUID(r.ScopeID, lineage, addr)

		mergedTags := make(map[string]any)
		copyUnredactedTags(mergedTags, doc.Attributes.TagsAll)
		copyUnredactedTags(mergedTags, doc.Attributes.Tags)
		for k, v := range obsTagsByResource[r.ScopeID+"\x00"+addr] {
			mergedTags[k] = v
		}
		if len(mergedTags) == 0 {
			continue
		}
		out = append(out, tfstatecloud.TagStateCandidateEvidence{
			StateResourceUID: uid,
			StateScopeID:     r.ScopeID,
			Lineage:          lineage,
			Address:          addr,
			ModuleAddress:    extractModuleAddressFromPayload(addr, doc.Module),
			ResourceType:     resType,
			RawTags:          mergedTags,
		})
	}
	return out, resTruncated || obsTruncated, nil
}

func (s CrossStackStore) resolveBackendsAndModules(
	ctx context.Context,
	scopeList []string,
	unredactedCoords map[int]unredactedRemoteStateCoords,
	evidence *tfstatecloud.CrossStackEvidence,
) error {
	if s.BackendResolver == nil || (len(scopeList) == 0 && len(evidence.RemoteStateReads) == 0) {
		return nil
	}
	keysSet := make(map[tfstatebackend.BackendLocatorKey]struct{})
	scopeKeys := make(map[string]tfstatebackend.BackendLocatorKey, len(scopeList)+len(evidence.RemoteStateReads))
	for _, sc := range scopeList {
		if k, ok := parseStateSnapshotScopeLocator(sc); ok {
			keysSet[k] = struct{}{}
			scopeKeys[sc] = k
		}
	}
	for _, rr := range evidence.RemoteStateReads {
		if sc := strings.TrimSpace(rr.StateScopeID); sc != "" {
			if _, exists := scopeKeys[sc]; !exists {
				if k, ok := parseStateSnapshotScopeLocator(sc); ok {
					keysSet[k] = struct{}{}
					scopeKeys[sc] = k
				}
			}
		}
		if rr.BackendKind != "" && rr.LocatorHash != "" {
			keysSet[tfstatebackend.BackendLocatorKey{
				BackendKind: rr.BackendKind,
				LocatorHash: rr.LocatorHash,
			}] = struct{}{}
		}
	}
	// No locator keys at all (every read redacted and no parseable scope
	// locator) must still reach HCL/state-key enrichment, which recovers
	// reader anchors from live state scope context (#13585 Wave 1A).
	resolutions := make(map[tfstatebackend.BackendLocatorKey]tfstatebackend.BackendCommitResolution, len(keysSet))
	if len(keysSet) > 0 {
		keys := sortedLocatorKeys(keysSet)
		resolved, err := s.BackendResolver.ResolveConfigCommitsForBackends(ctx, keys)
		if err != nil {
			return fmt.Errorf("resolve cross-stack backend commits: %w", err)
		}
		if resolved != nil {
			resolutions = resolved
		}
	}

	applyRemoteStateBackendResolutions(resolutions, evidence.RemoteStateReads)

	if err := s.enrichRemoteStateFromHCLAndStateKeys(ctx, scopeKeys, resolutions, unredactedCoords, evidence); err != nil {
		return err
	}

	for _, sc := range scopeList {
		key, ok := scopeKeys[sc]
		if !ok {
			continue
		}
		res, ok := resolutions[key]
		if !ok || res.Err != nil {
			continue
		}
		calls, err := s.DriftLoader.LoadExternalModuleCalls(ctx, res.Anchor)
		if err != nil {
			return fmt.Errorf("load external module calls for scope %q: %w", sc, err)
		}
		if len(calls) == 0 {
			continue
		}
		byAddr := make(map[string]tfstatecloud.ExternalModuleCallMeta, len(calls))
		for _, c := range calls {
			byAddr[c.ModuleAddress] = tfstatecloud.ExternalModuleCallMeta{
				ModuleAddress:  c.ModuleAddress,
				ModuleSource:   c.ModuleSource,
				Classification: c.Classification,
				OwningRepoID:   c.OwningRepoID,
				ModuleUID:      c.ModuleUID,
				ResolutionMode: "module_address_exact",
				Ambiguous:      c.Ambiguous,
			}
		}
		evidence.ExternalModulesByStateScope[sc] = byAddr
	}
	return nil
}

func deriveStateResourceUID(scopeID, lineage, addr string) string {
	if scopeID == "" || lineage == "" || addr == "" {
		return ""
	}
	return facts.StableID("TerraformStateCanonicalNode", map[string]any{
		"kind":    "resource",
		"scope":   scopeID,
		"lineage": lineage,
		"key":     addr,
	})
}

func extractUnredactedAttrString(raw any) string {
	val, ok := extractUnredactedTagString(raw)
	if !ok {
		return ""
	}
	return val
}

func extractUnredactedTagString(raw any) (string, bool) {
	if raw == nil || redact.IsRedactedValue(raw) {
		return "", false
	}
	s, ok := raw.(string)
	if !ok {
		return "", false
	}
	trimmed := strings.TrimSpace(s)
	if trimmed == "" || strings.HasPrefix(strings.ToLower(trimmed), "redacted:") {
		return "", false
	}
	return trimmed, true
}

func extractCorrelationAnchorHashes(items []stateCorrelationAnchorJSON) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(items))
	for _, m := range items {
		kind := strings.TrimSpace(m.AnchorKind)
		switch kind {
		case "arn", "id", "name":
		default:
			continue
		}
		if h := strings.TrimSpace(m.ValueHash); h != "" {
			seen[h] = struct{}{}
		}
	}
	return sortedMapKeys(seen)
}

func copyUnredactedTags(dst map[string]any, raw map[string]any) {
	if len(raw) == 0 {
		return
	}
	for k, v := range raw {
		trimmedKey := strings.TrimSpace(k)
		if trimmedKey == "" || strings.HasPrefix(strings.ToLower(trimmedKey), "redacted:") {
			continue
		}
		strVal, ok := extractUnredactedTagString(v)
		if !ok {
			continue
		}
		dst[trimmedKey] = strVal
	}
}

func extractModuleAddressFromPayload(address, explicit string) string {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		return trimmed
	}
	addr := strings.TrimSpace(address)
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

func parseStateSnapshotScopeLocator(scopeID string) (tfstatebackend.BackendLocatorKey, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(scopeID), "state_snapshot:")
	if !ok {
		return tfstatebackend.BackendLocatorKey{}, false
	}
	kind, hash, ok := strings.Cut(rest, ":")
	if !ok || strings.TrimSpace(kind) == "" || strings.TrimSpace(hash) == "" || strings.Contains(hash, ":") {
		return tfstatebackend.BackendLocatorKey{}, false
	}
	return tfstatebackend.BackendLocatorKey{
		BackendKind: strings.TrimSpace(kind),
		LocatorHash: strings.TrimSpace(hash),
	}, true
}

func sortedLocatorKeys(keysSet map[tfstatebackend.BackendLocatorKey]struct{}) []tfstatebackend.BackendLocatorKey {
	keys := make([]tfstatebackend.BackendLocatorKey, 0, len(keysSet))
	for k := range keysSet {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].BackendKind != keys[j].BackendKind {
			return keys[i].BackendKind < keys[j].BackendKind
		}
		return keys[i].LocatorHash < keys[j].LocatorHash
	})
	return keys
}

func sortedMapKeys(m map[string]struct{}) []string {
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
