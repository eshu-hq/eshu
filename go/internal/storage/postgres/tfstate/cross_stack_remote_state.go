// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"sort"
	"strings"

	tfstatecloud "github.com/eshu-hq/eshu/go/internal/contract/cloud/tfstate"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	coretfstate "github.com/eshu-hq/eshu/go/internal/tfstate"
	tfstatebackend "github.com/eshu-hq/eshu/go/internal/tfstate/resolver"
)

func parseRemoteStateReadsWithCoords(rows []rawStateFactRow) ([]tfstatecloud.RemoteStateReadEvidence, map[int]unredactedRemoteStateCoords) {
	out := make([]tfstatecloud.RemoteStateReadEvidence, 0, len(rows))
	var coords map[int]unredactedRemoteStateCoords
	for _, r := range rows {
		doc := r.Decoded
		addr := strings.TrimSpace(doc.Address)
		if addr == "" {
			continue
		}
		lineage := strings.TrimSpace(r.Lineage)
		uid := deriveStateResourceUID(r.ScopeID, lineage, addr)
		backendKind := normalizeRemoteStateBackendKind(extractUnredactedAttrString(doc.Attributes.Backend))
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

		idx := len(out)
		if backendKind == string(coretfstate.BackendS3) && len(doc.Attributes.Config) > 0 {
			bucket := strings.TrimSpace(CoerceJSONString(doc.Attributes.Config["bucket"]))
			key := strings.TrimSpace(CoerceJSONString(doc.Attributes.Config["key"]))
			if bucket != "" && key != "" && !strings.HasSuffix(key, "/") {
				if coords == nil {
					coords = make(map[int]unredactedRemoteStateCoords)
				}
				coords[idx] = unredactedRemoteStateCoords{bucket: bucket, stateKey: key}
			}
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
	return out, coords
}

func remoteStateLocatorHash(backendKind string, cfg map[string]any) string {
	backendKind = normalizeRemoteStateBackendKind(backendKind)
	if backendKind == "" || len(cfg) == 0 {
		return ""
	}
	var locator string
	switch backendKind {
	case string(coretfstate.BackendS3):
		bucket := strings.TrimSpace(CoerceJSONString(cfg["bucket"]))
		key := strings.TrimSpace(CoerceJSONString(cfg["key"]))
		if bucket != "" && key != "" {
			locator = "s3://" + bucket + "/" + key
		}
	case string(coretfstate.BackendLocal):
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
	case remoteStateBackendRemote:
		locator = remoteStateTFELocator(cfg)
	}
	if locator == "" {
		return ""
	}
	return coretfstate.ScopeLocatorHash(coretfstate.BackendKind(backendKind), locator)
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

func (s CrossStackStore) enrichRemoteStateFromHCLAndStateKeys(
	ctx context.Context,
	scopeKeys map[string]tfstatebackend.BackendLocatorKey,
	resolutions map[tfstatebackend.BackendLocatorKey]tfstatebackend.BackendCommitResolution,
	unredactedCoords map[int]unredactedRemoteStateCoords,
	evidence *tfstatecloud.CrossStackEvidence,
) error {
	if s.DB == nil || len(evidence.RemoteStateReads) == 0 {
		return nil
	}

	type commitKey struct {
		scopeID  string
		commitID string
	}
	scopeContexts := make(map[string]stateSnapshotScopeContext)
	if err := s.recoverUnresolvedReaderScopesViaStateKeys(ctx, scopeKeys, resolutions, scopeContexts, unredactedCoords, evidence.RemoteStateReads); err != nil {
		return err
	}

	keyFallback := make(map[int]tfstatebackend.StateKeyRequest)
	appendUnredactedKeyFallbackRequests(keyFallback, scopeKeys, resolutions, unredactedCoords, evidence.RemoteStateReads)

	pendingByCommit := make(map[commitKey][]int)
	consumerRepoByCommit := make(map[commitKey]string)
	anchorDirByIdx := make(map[int]string)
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
		consumerRepoByCommit[ck] = strings.TrimSpace(res.Anchor.RepoID)
		anchorDirByIdx[i] = cleanStackDir(res.Anchor.BackendRelativePath)
	}
	anchored := anchoredReadIndexes(pendingByCommit)
	if len(pendingByCommit) == 0 {
		return s.applyKeyFallbackWithCorpus(ctx, anchored, scopeContexts, keyFallback, evidence.RemoteStateReads)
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
		if err := s.ensureScopeContextsForMultiCandidateHCL(ctx, indices, locatorsByAddr, anchorDirByIdx, scopeContexts, evidence.RemoteStateReads); err != nil {
			return err
		}
		for _, idx := range indices {
			rr := &evidence.RemoteStateReads[idx]
			cands, ok := lookupHCLRemoteStateLocators(locatorsByAddr, rr.Address)
			if !ok {
				continue
			}
			cand := selectHCLRemoteStateLocator(cands, anchorDirByIdx[idx], scopeContexts[rr.StateScopeID])
			if len(cands) > 1 {
				s.logger().LogAttrs(
					ctx,
					slog.LevelDebug,
					"tfstate anchored hcl multi-candidate remote_state evaluated",
					slog.String("state_scope_id", rr.StateScopeID),
					slog.String("address", rr.Address),
					slog.Int("candidate_count", len(cands)),
					slog.String("anchor_dir", anchorDirByIdx[idx]),
					slog.Bool("ambiguous", cand.ambiguous),
				)
			}
			if cand.ambiguous {
				rr.Ambiguous = true
				continue
			}
			rr.BackendKind = cand.backendKind
			cand, ok = s.resolveHCLKeyTemplate(ctx, cand, *rr)
			if !ok {
				continue
			}
			if cand.stateKey != "" {
				keyFallback[idx] = tfstatebackend.StateKeyRequest{
					Key:               tfstatebackend.BackendStateKey{BackendKind: cand.backendKind, StateKey: cand.stateKey},
					Bucket:            cand.bucket,
					BucketExact:       cand.bucketExact,
					ConsumerRepoID:    consumerRepoByCommit[ck],
					ReaderAccount:     cand.readerAccount,
					ReaderEnvironment: cand.readerEnv,
				}
			}
			if cand.locatorHash == "" {
				continue
			}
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
	return s.applyKeyFallbackWithCorpus(ctx, anchored, scopeContexts, keyFallback, evidence.RemoteStateReads)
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
) (map[string][]hclRemoteStateLocator, error) {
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

	out := make(map[string][]hclRemoteStateLocator)
	seenByAddr := make(map[string]map[hclRemoteStateLocator]struct{})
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
			backendKind := normalizeRemoteStateBackendKind(CoerceJSONString(entry["backend"]))
			cfg, _ := entry["remote_state_config"].(map[string]any)
			locatorHash := remoteStateLocatorHash(backendKind, cfg)
			stateKey, bucket, bucketExact := remoteStateKeyLocator(backendKind, entry)
			stateKeyTemplate := remoteStateKeyTemplate(backendKind, entry)
			if stateKeyTemplate != "" {
				locatorHash = "" // per-instance locator is computed at enrichment, never from the raw template
				bucket, bucketExact = remoteStateBucketLocator(entry)
			} else if strings.Contains(CoerceJSONString(cfg["bucket"]), "${") || strings.Contains(CoerceJSONString(cfg["key"]), "${") {
				locatorHash = "" // an interpolated cfg bucket/key hashes the raw expression, not a state object
			}
			if dataName == "" || backendKind == "" || (locatorHash == "" && stateKey == "" && stateKeyTemplate == "") {
				continue
			}
			filePath := strings.TrimSpace(CoerceJSONString(entry["path"]))
			var cfgVars map[string]string
			if len(cfg) > 0 {
				cfgVars = make(map[string]string, len(cfg))
				for _, keyName := range []string{"aws_account_id", "account_id", "role_arn", "environment", "env", "workspace", "profile", "aws_profile"} {
					if val := strings.TrimSpace(CoerceJSONString(cfg[keyName])); val != "" {
						cfgVars[keyName] = val
					}
				}
			}
			readerAccount, readerEnv := coretfstate.ExtractScopeContext(bucket, "", filePath, cfgVars)
			dir := path.Dir(filePath)
			if dir == "" {
				dir = "."
			}
			next := hclRemoteStateLocator{
				backendKind:      backendKind,
				locatorHash:      locatorHash,
				stateKey:         stateKey,
				stateKeyTemplate: stateKeyTemplate,
				bucket:           bucket,
				bucketExact:      bucketExact,
				readerAccount:    readerAccount,
				readerEnv:        readerEnv,
				stackDir:         cleanStackDir(filePath),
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
				seen := seenByAddr[addr]
				if seen == nil {
					seen = make(map[hclRemoteStateLocator]struct{}, 2)
					seenByAddr[addr] = seen
				}
				if _, dup := seen[next]; !dup {
					seen[next] = struct{}{}
					out[addr] = append(out[addr], next)
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
