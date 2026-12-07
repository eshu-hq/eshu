// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/collector/terraformstate"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/redact"
	tfstatecloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/tfstate"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func (s CrossStackStore) queryStateRows(ctx context.Context, sqlText string, args ...any) ([]rawStateFactRow, error) {
	rows, err := s.DB.QueryContext(ctx, sqlText, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []rawStateFactRow
	for rows.Next() {
		var scopeID, genID string
		var rawDoc []byte
		if scanErr := rows.Scan(&scopeID, &genID, &rawDoc); scanErr != nil {
			return nil, fmt.Errorf("scan state fact row: %w", scanErr)
		}
		var doc stateResourcePayloadJSON
		if unmarshalErr := json.Unmarshal(rawDoc, &doc); unmarshalErr != nil {
			return nil, fmt.Errorf("decode state fact body: %w", unmarshalErr)
		}
		out = append(out, rawStateFactRow{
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

type rawTagObservationRow struct {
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
		var scopeID, genID string
		var rawDoc []byte
		if scanErr := rows.Scan(&scopeID, &genID, &rawDoc); scanErr != nil {
			return nil, fmt.Errorf("scan tag observation row: %w", scanErr)
		}
		var doc tagObservationPayloadJSON
		if unmarshalErr := json.Unmarshal(rawDoc, &doc); unmarshalErr != nil {
			return nil, fmt.Errorf("decode tag observation body: %w", unmarshalErr)
		}
		out = append(out, rawTagObservationRow{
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

func (s CrossStackStore) loadTagStateCandidates(
	ctx context.Context,
	resourceTypes []string,
	limit int,
) ([]tfstatecloud.TagStateCandidateEvidence, error) {
	resourceRows, err := s.queryStateRows(
		db.WithQuerySummary(ctx, "tfstate_cross_stack_tag_resources"),
		crossStackTagStateResourcesSQL,
		array.StringArray(resourceTypes),
		limit,
	)
	if err != nil {
		return nil, fmt.Errorf("load cross-stack tag resource candidates: %w", err)
	}
	if len(resourceRows) == 0 {
		return nil, nil
	}

	genSet := make(map[string]string, len(resourceRows))
	for _, r := range resourceRows {
		if r.ScopeID != "" && r.GenerationID != "" {
			genSet[r.ScopeID] = r.GenerationID
		}
	}
	obsScopeIDs := sortedMapKeys(genSetAsSet(genSet))
	obsGenIDs := make([]string, len(obsScopeIDs))
	for i, sc := range obsScopeIDs {
		obsGenIDs[i] = genSet[sc]
	}

	obsTagsByResource := make(map[string]map[string]any)
	if len(obsScopeIDs) > 0 {
		obsRows, err := s.queryTagObservationRows(
			db.WithQuerySummary(ctx, "tfstate_cross_stack_tag_observations"),
			crossStackTagObservationsSQL,
			array.StringArray(obsScopeIDs),
			array.StringArray(obsGenIDs),
		)
		if err != nil {
			return nil, fmt.Errorf("load cross-stack tag observations: %w", err)
		}
		for _, obs := range obsRows {
			addr := strings.TrimSpace(obs.Decoded.ResourceAddress)
			tagKey := strings.TrimSpace(obs.Decoded.TagKey)
			tagVal := obs.Decoded.TagValue
			if addr == "" || tagKey == "" || redact.IsRedactedValue(tagVal) {
				continue
			}
			strVal, ok := tagVal.(string)
			if !ok || strings.TrimSpace(strVal) == "" {
				continue
			}
			key := obs.ScopeID + "\x00" + addr
			if obsTagsByResource[key] == nil {
				obsTagsByResource[key] = make(map[string]any)
			}
			obsTagsByResource[key][tagKey] = strVal
		}
	}

	out := make([]tfstatecloud.TagStateCandidateEvidence, 0, len(resourceRows))
	for _, r := range resourceRows {
		doc := r.Decoded
		addr := strings.TrimSpace(doc.Address)
		resType := strings.TrimSpace(doc.Type)
		if addr == "" || resType == "" {
			continue
		}
		lineage := strings.TrimSpace(doc.Lineage)
		uid := strings.TrimSpace(doc.UID)
		if uid == "" && r.ScopeID != "" && lineage != "" {
			uid = facts.StableID("TerraformStateCanonicalNode", map[string]any{
				"kind":    "resource",
				"scope":   r.ScopeID,
				"lineage": lineage,
				"key":     addr,
			})
		}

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
	return out, nil
}

func (s CrossStackStore) resolveBackendsAndModules(
	ctx context.Context,
	scopeList []string,
	evidence *tfstatecloud.CrossStackEvidence,
) error {
	if s.BackendResolver == nil || (len(scopeList) == 0 && len(evidence.RemoteStateReads) == 0) {
		return nil
	}
	keysSet := make(map[tfstatebackend.BackendLocatorKey]struct{})
	scopeKeys := make(map[string]tfstatebackend.BackendLocatorKey, len(scopeList))
	for _, sc := range scopeList {
		if k, ok := parseStateSnapshotScopeLocator(sc); ok {
			keysSet[k] = struct{}{}
			scopeKeys[sc] = k
		}
	}
	for _, rr := range evidence.RemoteStateReads {
		if rr.BackendKind != "" && rr.LocatorHash != "" {
			keysSet[tfstatebackend.BackendLocatorKey{
				BackendKind: rr.BackendKind,
				LocatorHash: rr.LocatorHash,
			}] = struct{}{}
		}
	}
	if len(keysSet) == 0 {
		return nil
	}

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

	resolutions, err := s.BackendResolver.ResolveConfigCommitsForBackends(ctx, keys)
	if err != nil {
		return fmt.Errorf("resolve cross-stack backend commits: %w", err)
	}

	for i := range evidence.RemoteStateReads {
		rr := &evidence.RemoteStateReads[i]
		key := tfstatebackend.BackendLocatorKey{BackendKind: rr.BackendKind, LocatorHash: rr.LocatorHash}
		res, ok := resolutions[key]
		if !ok {
			continue
		}
		if errors.Is(res.Err, tfstatebackend.ErrAmbiguousBackendOwner) || (res.Err == nil && strings.TrimSpace(res.Anchor.BackendUID) == "") {
			rr.Ambiguous = true
			continue
		}
		if res.Err == nil {
			rr.TargetBackendUID = strings.TrimSpace(res.Anchor.BackendUID)
		}
	}

	for sc, key := range scopeKeys {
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

func parseRemoteStateReads(rows []rawStateFactRow) []tfstatecloud.RemoteStateReadEvidence {
	out := make([]tfstatecloud.RemoteStateReadEvidence, 0, len(rows))
	for _, r := range rows {
		doc := r.Decoded
		addr := strings.TrimSpace(doc.Address)
		if addr == "" {
			continue
		}
		lineage := strings.TrimSpace(doc.Lineage)
		uid := strings.TrimSpace(doc.UID)
		if uid == "" && r.ScopeID != "" && lineage != "" {
			uid = facts.StableID("TerraformStateCanonicalNode", map[string]any{
				"kind":    "resource",
				"scope":   r.ScopeID,
				"lineage": lineage,
				"key":     addr,
			})
		}
		backendKind := strings.ToLower(strings.TrimSpace(doc.Attributes.Backend))
		locatorHash := remoteStateLocatorHash(backendKind, doc.Attributes.Config)

		var outputNames []string
		if len(doc.Attributes.Outputs) > 0 {
			outputNames = make([]string, 0, len(doc.Attributes.Outputs))
			for k := range doc.Attributes.Outputs {
				if trimmed := strings.TrimSpace(k); trimmed != "" {
					outputNames = append(outputNames, trimmed)
				}
			}
			sort.Strings(outputNames)
		}

		out = append(out, tfstatecloud.RemoteStateReadEvidence{
			StateScopeID:     r.ScopeID,
			Lineage:          lineage,
			Address:          addr,
			ModuleAddress:    extractModuleAddressFromPayload(addr, doc.Module),
			StateResourceUID: uid,
			BackendKind:      backendKind,
			LocatorHash:      locatorHash,
			OutputNames:      outputNames,
		})
	}
	return out
}

func remoteStateLocatorHash(backendKind string, cfg map[string]any) string {
	if backendKind == "" || len(cfg) == 0 {
		return ""
	}
	var locator string
	switch backendKind {
	case string(terraformstate.BackendS3):
		bucket := strings.TrimSpace(CoerceJSONString(cfg["bucket"]))
		key := strings.TrimSpace(CoerceJSONString(cfg["key"]))
		if bucket != "" && key != "" {
			locator = "s3://" + bucket + "/" + key
		}
	case string(terraformstate.BackendLocal):
		p := strings.TrimSpace(CoerceJSONString(cfg["path"]))
		if p != "" {
			locator = p
		}
	case "gcs":
		bucket := strings.TrimSpace(CoerceJSONString(cfg["bucket"]))
		prefix := strings.TrimLeft(strings.TrimSpace(CoerceJSONString(cfg["prefix"])), "/")
		if bucket != "" && prefix != "" {
			locator = "gs://" + bucket + "/" + prefix
		}
	case "azurerm":
		acct := strings.TrimSpace(CoerceJSONString(cfg["storage_account_name"]))
		container := strings.TrimSpace(CoerceJSONString(cfg["container_name"]))
		key := strings.TrimSpace(CoerceJSONString(cfg["key"]))
		if acct != "" && container != "" && key != "" {
			locator = "azurerm://" + acct + "/" + container + "/" + key
		}
	}
	if locator == "" {
		return ""
	}
	return terraformstate.ScopeLocatorHash(terraformstate.BackendKind(backendKind), locator)
}

func extractCorrelationAnchorHashes(items []stateCorrelationAnchorJSON) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(items))
	for _, m := range items {
		kind := strings.TrimSpace(m.AnchorKind)
		if kind != "arn" && kind != "id" && kind != "name" {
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
		if redact.IsRedactedValue(v) {
			continue
		}
		strVal, ok := v.(string)
		if !ok || strings.TrimSpace(strVal) == "" {
			continue
		}
		dst[k] = strVal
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

func genSetAsSet(m map[string]string) map[string]struct{} {
	out := make(map[string]struct{}, len(m))
	for k := range m {
		out[k] = struct{}{}
	}
	return out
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
