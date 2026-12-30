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
		for _, idx := range indices {
			rr := &evidence.RemoteStateReads[idx]
			cand, ok := lookupHCLRemoteStateLocator(locatorsByAddr, rr.Address)
			if !ok || cand.ambiguous {
				if ok && cand.ambiguous {
					rr.Ambiguous = true
				}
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

// hclRemoteStateLocator is the HCL-side locator for one remote-state address:
// locatorHash set when bucket and key are both literal, stateKey (with
// bucket/bucketExact) whenever the key is literal, stateKeyTemplate for an
// each.key/count.index key resolved per instance at enrichment.
type hclRemoteStateLocator struct {
	backendKind      string
	locatorHash      string
	stateKey         string
	stateKeyTemplate string
	bucket           string
	bucketExact      bool
	readerAccount    string
	readerEnv        string
	ambiguous        bool
}

// applyRemoteStateKeyFallback resolves reads the exact locator left without a
// target through the unique (backend_kind, key) owner rule
// (tfstatebackend.MatchStateKeyOwners, issue #12701): one non-self owner
// resolves with resolution_mode=unique_key_fallback, more than one marks the
// read ambiguous, none leaves it unresolved. For unresolved-bucket reads
// (BucketExact == false), it loads the reader's live state_snapshot scope
// context from ingestion_scopes so MatchStateKeyOwners can disambiguate shared
// state keys across environments while failing closed on genuine ambiguity;
// live context takes precedence over HCL-path heuristics, while exact literal
// target buckets preserve their own target-bucket context.
func (s CrossStackStore) applyRemoteStateKeyFallback(
	ctx context.Context,
	requests map[int]tfstatebackend.StateKeyRequest,
	scopeContexts map[string]stateSnapshotScopeContext,
	reads []tfstatecloud.RemoteStateReadEvidence,
) error {
	pending := make([]int, 0, len(requests))
	var missingContextScopes []string
	missingScopeSet := make(map[string]struct{})
	for idx, req := range requests {
		rr := reads[idx]
		if rr.Ambiguous || strings.TrimSpace(rr.TargetBackendUID) != "" {
			continue
		}
		pending = append(pending, idx)
		if !req.BucketExact && strings.TrimSpace(rr.StateScopeID) != "" {
			if _, cached := scopeContexts[rr.StateScopeID]; !cached {
				if _, seen := missingScopeSet[rr.StateScopeID]; !seen {
					missingScopeSet[rr.StateScopeID] = struct{}{}
					missingContextScopes = append(missingContextScopes, rr.StateScopeID)
				}
			}
		}
	}
	if len(pending) == 0 || s.BackendResolver == nil {
		return nil
	}
	sort.Ints(pending)

	if len(missingContextScopes) > 0 && s.DB != nil {
		sort.Strings(missingContextScopes)
		loaded, err := s.loadStateScopeContexts(ctx, missingContextScopes)
		if err != nil {
			return fmt.Errorf("load reader state scope contexts for remote_state key fallback: %w", err)
		}
		for sc, scCtx := range loaded {
			scopeContexts[sc] = scCtx
		}
	}

	reqs := make([]tfstatebackend.StateKeyRequest, 0, len(pending))
	enrichedReqByIdx := make(map[int]tfstatebackend.StateKeyRequest, len(pending))
	for _, idx := range pending {
		req := requests[idx]
		if !req.BucketExact {
			if scCtx, ok := scopeContexts[reads[idx].StateScopeID]; ok {
				// Prefer live state_snapshot scope context over HCL file-path
				// heuristics when the target bucket is unresolved, so shared
				// module paths (e.g. modules/shared/data.tf) never shadow the
				// live snapshot's environment or account while exact literal
				// target buckets keep their own target context.
				if scCtx.bucket != "" {
					req.ReaderBucket = scCtx.bucket
				}
				if scCtx.account != "" {
					req.ReaderAccount = scCtx.account
				}
				if scCtx.environment != "" {
					req.ReaderEnvironment = scCtx.environment
				}
			}
		}
		enrichedReqByIdx[idx] = req
		reqs = append(reqs, req)
	}
	resolved, err := s.BackendResolver.ResolveStateKeyOwners(ctx, reqs)
	if err != nil {
		return fmt.Errorf("resolve hcl remote_state state-key owners: %w", err)
	}
	for _, idx := range pending {
		rr := &reads[idx]
		res := resolved[enrichedReqByIdx[idx]]
		switch {
		case errors.Is(res.Err, tfstatebackend.ErrAmbiguousBackendOwner):
			rr.Ambiguous = true
		case res.Err != nil:
			continue
		case strings.TrimSpace(res.Anchor.BackendUID) == "":
			rr.Ambiguous = true
		default:
			rr.LocatorHash = strings.TrimSpace(res.Anchor.LocatorHash)
			rr.TargetBackendUID = strings.TrimSpace(res.Anchor.BackendUID)
			switch res.Mode {
			case tfstatebackend.StateKeyModeUniqueKeyFallback:
				rr.ResolutionMode = string(res.Mode)
			case tfstatebackend.StateKeyModeExactLocator:
				rr.ResolutionMode = "backend_config_exact"
			}
		}
	}
	return nil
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
			next := hclRemoteStateLocator{
				backendKind:      backendKind,
				locatorHash:      locatorHash,
				stateKey:         stateKey,
				stateKeyTemplate: stateKeyTemplate,
				bucket:           bucket,
				bucketExact:      bucketExact,
				readerAccount:    readerAccount,
				readerEnv:        readerEnv,
			}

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
				if prev, exists := out[addr]; exists && prev != next {
					out[addr] = hclRemoteStateLocator{ambiguous: true}
					continue
				}
				out[addr] = next
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
