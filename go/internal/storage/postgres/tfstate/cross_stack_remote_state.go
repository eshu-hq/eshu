// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/collector/terraformstate"
	tfstatecloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/tfstate"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func parseRemoteStateReads(rows []rawStateFactRow) []tfstatecloud.RemoteStateReadEvidence {
	out := make([]tfstatecloud.RemoteStateReadEvidence, 0, len(rows))
	for _, r := range rows {
		doc := r.Decoded
		addr := strings.TrimSpace(doc.Address)
		if addr == "" {
			continue
		}
		lineage := strings.TrimSpace(r.Lineage)
		uid := deriveStateResourceUID(r.ScopeID, lineage, addr)
		backendKind := strings.ToLower(extractUnredactedAttrString(doc.Attributes.Backend))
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

func applyRemoteStateBackendResolutions(
	resolutions map[tfstatebackend.BackendLocatorKey]tfstatebackend.BackendCommitResolution,
	reads []tfstatecloud.RemoteStateReadEvidence,
) {
	for i := range reads {
		rr := &reads[i]
		if rr.BackendKind == "" || rr.LocatorHash == "" {
			continue
		}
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
}

func (s CrossStackStore) enrichRedactedRemoteStateFromHCL(
	ctx context.Context,
	scopeKeys map[string]tfstatebackend.BackendLocatorKey,
	resolutions map[tfstatebackend.BackendLocatorKey]tfstatebackend.BackendCommitResolution,
	evidence *tfstatecloud.CrossStackEvidence,
) error {
	if s.DB == nil || len(evidence.RemoteStateReads) == 0 {
		return nil
	}

	type commitKey struct {
		scopeID  string
		commitID string
	}
	pendingByCommit := make(map[commitKey][]int)
	for i, rr := range evidence.RemoteStateReads {
		if rr.BackendKind != "" && rr.LocatorHash != "" {
			continue
		}
		bKey, ok := scopeKeys[rr.StateScopeID]
		if !ok {
			continue
		}
		res, ok := resolutions[bKey]
		if !ok || res.Err != nil {
			continue
		}
		sc := strings.TrimSpace(res.Anchor.ScopeID)
		cm := strings.TrimSpace(res.Anchor.CommitID)
		if sc == "" || cm == "" {
			continue
		}
		ck := commitKey{scopeID: sc, commitID: cm}
		pendingByCommit[ck] = append(pendingByCommit[ck], i)
	}
	if len(pendingByCommit) == 0 {
		return nil
	}

	commits := make([]commitKey, 0, len(pendingByCommit))
	for ck := range pendingByCommit {
		commits = append(commits, ck)
	}
	sort.Slice(commits, func(i, j int) bool {
		if commits[i].scopeID != commits[j].scopeID {
			return commits[i].scopeID < commits[j].scopeID
		}
		return commits[i].commitID < commits[j].commitID
	})

	extraKeys := make(map[tfstatebackend.BackendLocatorKey]struct{})
	for _, ck := range commits {
		indices := pendingByCommit[ck]
		needsPrefix := false
		for _, idx := range indices {
			if evidence.RemoteStateReads[idx].ModuleAddress != "" {
				needsPrefix = true
				break
			}
		}
		var prefixMap modulePrefixMap
		if needsPrefix {
			var err error
			prefixMap, err = s.loadPrefixMapForCommit(ctx, ck.scopeID, ck.commitID)
			if err != nil {
				return fmt.Errorf("load module prefixes for remote_state HCL fallback (%s/%s): %w", ck.scopeID, ck.commitID, err)
			}
		}
		locatorsByAddr, err := s.loadHCLRemoteStateLocators(ctx, ck.scopeID, ck.commitID, prefixMap)
		if err != nil {
			return fmt.Errorf("load hcl remote_state locators (%s/%s): %w", ck.scopeID, ck.commitID, err)
		}
		for _, idx := range indices {
			rr := &evidence.RemoteStateReads[idx]
			cand, ok := locatorsByAddr[rr.Address]
			if !ok || cand.ambiguous {
				if ok && cand.ambiguous {
					rr.Ambiguous = true
				}
				continue
			}
			rr.BackendKind = cand.backendKind
			rr.LocatorHash = cand.locatorHash
			bKey := tfstatebackend.BackendLocatorKey{BackendKind: cand.backendKind, LocatorHash: cand.locatorHash}
			if _, exists := resolutions[bKey]; !exists {
				extraKeys[bKey] = struct{}{}
			}
		}
	}

	if len(extraKeys) > 0 && s.BackendResolver != nil {
		extraResolutions, err := s.BackendResolver.ResolveConfigCommitsForBackends(ctx, sortedLocatorKeys(extraKeys))
		if err != nil {
			return fmt.Errorf("resolve hcl fallback remote_state backend commits: %w", err)
		}
		for k, v := range extraResolutions {
			resolutions[k] = v
		}
	}
	applyRemoteStateBackendResolutions(resolutions, evidence.RemoteStateReads)
	return nil
}

type hclRemoteStateLocator struct {
	backendKind string
	locatorHash string
	ambiguous   bool
}

func (s CrossStackStore) loadPrefixMapForCommit(
	ctx context.Context,
	scopeID string,
	commitID string,
) (modulePrefixMap, error) {
	if s.DriftLoader.OverlaidConfig != nil {
		overlaid, err := s.DriftLoader.OverlaidConfig(ctx, scopeID, commitID)
		if err != nil {
			return nil, err
		}
		if overlaid.prefixMap != nil {
			return overlaid.prefixMap, nil
		}
	}
	prefixes, _, err := s.DriftLoader.BuildModulePrefixMap(ctx, scopeID, commitID, s.DriftLoader.UnresolvedRecorder())
	return prefixes, err
}

func (s CrossStackStore) loadHCLRemoteStateLocators(
	ctx context.Context,
	scopeID string,
	commitID string,
	prefixMap modulePrefixMap,
) (map[string]hclRemoteStateLocator, error) {
	rows, err := s.DB.QueryContext(
		db.WithQuerySummary(ctx, "tfstate_cross_stack_hcl_remote_state"),
		listRemoteStateDataSourcesForCommitQuery,
		scopeID,
		commitID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make(map[string]hclRemoteStateLocator)
	for rows.Next() {
		var raw []byte
		if scanErr := rows.Scan(&raw); scanErr != nil {
			return nil, fmt.Errorf("scan hcl terraform_data_sources: %w", scanErr)
		}
		entries, decErr := decodeJSONArray(raw, "terraform_data_sources")
		if decErr != nil {
			return nil, decErr
		}
		for _, entry := range entries {
			if strings.TrimSpace(CoerceJSONString(entry["data_type"])) != "terraform_remote_state" {
				continue
			}
			dataName := strings.TrimSpace(CoerceJSONString(entry["data_name"]))
			backendKind := strings.ToLower(strings.TrimSpace(CoerceJSONString(entry["backend"])))
			cfg, _ := entry["remote_state_config"].(map[string]any)
			locatorHash := remoteStateLocatorHash(backendKind, cfg)
			if dataName == "" || backendKind == "" || locatorHash == "" {
				continue
			}

			filePath := strings.TrimSpace(CoerceJSONString(entry["path"]))
			dir := path.Dir(filePath)
			if dir == "" {
				dir = "."
			}
			prefixes := prefixMap[dir]
			if len(prefixes) == 0 {
				prefixes = []string{""}
			}
			for _, prefix := range prefixes {
				addr := "data.terraform_remote_state." + dataName
				if prefix != "" {
					addr = prefix + "." + addr
				}
				if prev, exists := out[addr]; exists && (prev.backendKind != backendKind || prev.locatorHash != locatorHash) {
					out[addr] = hclRemoteStateLocator{ambiguous: true}
					continue
				}
				out[addr] = hclRemoteStateLocator{
					backendKind: backendKind,
					locatorHash: locatorHash,
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
