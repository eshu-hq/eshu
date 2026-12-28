// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"

	tfstatecloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/tfstate"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	coretfstate "github.com/eshu-hq/eshu/go/internal/tfstate"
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

// remoteStateBackendRemote is the HCP Terraform / Terraform Enterprise backend
// kind. The collector's owner-side scopes use it for both the "remote" backend
// and the "cloud" block, so the consumer side folds "cloud" into it too.
const remoteStateBackendRemote = "remote"

// remoteStateDefaultTFEHostname is the host HCP Terraform implies when a
// remote backend config omits hostname, matching the collector's default.
const remoteStateDefaultTFEHostname = "app.terraform.io"

func normalizeRemoteStateBackendKind(raw string) string {
	kind := strings.ToLower(strings.TrimSpace(raw))
	if kind == "cloud" {
		return remoteStateBackendRemote
	}
	return kind
}

// remoteStateTFELocator builds "tfe://<hostname>/<organization>/<workspace>",
// the collector's owner-side locator for one HCP Terraform or Terraform
// Enterprise workspace. The workspace comes from the parser's flat
// "workspace" / "workspaces.name" keys or a state config's nested
// workspaces.name. A workspaces.prefix names several states, so it, a missing
// organization, or a segment containing "/" yields no locator.
func remoteStateTFELocator(cfg map[string]any) string {
	hostname := strings.ToLower(strings.TrimSpace(CoerceJSONString(cfg["hostname"])))
	if hostname == "" {
		hostname = remoteStateDefaultTFEHostname
	}
	organization := strings.TrimSpace(CoerceJSONString(cfg["organization"]))
	workspace := strings.TrimSpace(CoerceJSONString(cfg["workspace"]))
	if workspace == "" {
		workspace = strings.TrimSpace(CoerceJSONString(cfg["workspaces.name"]))
	}
	if workspaces, ok := cfg["workspaces"].(map[string]any); ok && workspace == "" {
		workspace = strings.TrimSpace(CoerceJSONString(workspaces["name"]))
	}
	if organization == "" || workspace == "" || strings.Contains(hostname, "/") ||
		strings.Contains(organization, "/") || strings.Contains(workspace, "/") {
		return ""
	}
	return "tfe://" + hostname + "/" + organization + "/" + workspace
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
	scopeContexts := make(map[string]stateSnapshotScopeContext)

	// If a reader state scope's own backend used an interpolated bucket that
	// resolves via *.tfvars or Terragrunt inputs, recover its commit anchor
	// through ResolveStateKeyOwners before giving up on HCL enrichment.
	if s.BackendResolver != nil {
		var unresolvedReaderScopes []string
		unresolvedScopeSet := make(map[string]struct{})
		for _, rr := range evidence.RemoteStateReads {
			if rr.BackendKind != "" && rr.LocatorHash != "" {
				continue
			}
			bKey, ok := scopeKeys[rr.StateScopeID]
			if !ok {
				continue
			}
			res, ok := resolutions[bKey]
			if !ok || !errors.Is(res.Err, tfstatebackend.ErrNoConfigRepoOwnsBackend) {
				continue
			}
			if _, seen := unresolvedScopeSet[rr.StateScopeID]; !seen {
				unresolvedScopeSet[rr.StateScopeID] = struct{}{}
				unresolvedReaderScopes = append(unresolvedReaderScopes, rr.StateScopeID)
			}
		}
		if len(unresolvedReaderScopes) > 0 {
			sort.Strings(unresolvedReaderScopes)
			loaded, err := s.loadStateScopeContexts(ctx, unresolvedReaderScopes)
			if err != nil {
				return fmt.Errorf("load reader state scope contexts for HCL fallback: %w", err)
			}
			var ownerReqs []tfstatebackend.StateKeyRequest
			reqScopeByReq := make(map[tfstatebackend.StateKeyRequest]string)
			for sc, scCtx := range loaded {
				scopeContexts[sc] = scCtx
				if scCtx.bucket == "" || scCtx.stateKey == "" {
					continue
				}
				req := tfstatebackend.StateKeyRequest{
					Key:               tfstatebackend.BackendStateKey{BackendKind: string(coretfstate.BackendS3), StateKey: scCtx.stateKey},
					Bucket:            scCtx.bucket,
					BucketExact:       true,
					ReaderBucket:      scCtx.bucket,
					ReaderAccount:     scCtx.account,
					ReaderEnvironment: scCtx.environment,
				}
				ownerReqs = append(ownerReqs, req)
				reqScopeByReq[req] = sc
			}
			if len(ownerReqs) > 0 {
				ownerRes, err := s.BackendResolver.ResolveStateKeyOwners(ctx, ownerReqs)
				if err != nil {
					return fmt.Errorf("resolve reader state scope owner via state keys: %w", err)
				}
				for req, sc := range reqScopeByReq {
					res := ownerRes[req]
					if res.Err != nil {
						continue
					}
					if bKey, ok := scopeKeys[sc]; ok {
						resolutions[bKey] = tfstatebackend.BackendCommitResolution{Anchor: res.Anchor}
					}
				}
			}
		}
	}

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
	keyFallback := make(map[int]tfstatebackend.StateKeyRequest)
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
	return s.applyRemoteStateKeyFallback(ctx, keyFallback, scopeContexts, evidence.RemoteStateReads)
}

// hclRemoteStateLocator is the HCL-side locator for one remote-state address.
// locatorHash is set when bucket and key are both literal; stateKey (with
// bucket/bucketExact) is set whenever the key is a literal, so the
// unique-key fallback can run when the exact locator finds no owner.
type hclRemoteStateLocator struct {
	backendKind   string
	locatorHash   string
	stateKey      string
	bucket        string
	bucketExact   bool
	readerAccount string
	readerEnv     string
	ambiguous     bool
}

type stateSnapshotScopeContext struct {
	bucket      string
	stateKey    string
	account     string
	environment string
}

// applyRemoteStateKeyFallback resolves reads the exact locator left without a
// target through the unique (backend_kind, key) owner rule
// (tfstatebackend.MatchStateKeyOwners, issue #12701): one non-self owner
// resolves with resolution_mode=unique_key_fallback, more than one marks the
// read ambiguous, none leaves it unresolved. For reads with non-literal
// buckets, it loads the reader's state_snapshot scope context from
// ingestion_scopes so MatchStateKeyOwners can disambiguate shared state keys
// across environments while failing closed on genuine ambiguity.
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
		if !req.BucketExact && req.ReaderBucket == "" && strings.TrimSpace(rr.StateScopeID) != "" {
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
		if scCtx, ok := scopeContexts[reads[idx].StateScopeID]; ok {
			if req.ReaderBucket == "" {
				req.ReaderBucket = scCtx.bucket
			}
			if req.ReaderAccount == "" {
				req.ReaderAccount = scCtx.account
			}
			if req.ReaderEnvironment == "" {
				req.ReaderEnvironment = scCtx.environment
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

func (s CrossStackStore) loadStateScopeContexts(
	ctx context.Context,
	scopeIDs []string,
) (map[string]stateSnapshotScopeContext, error) {
	out := make(map[string]stateSnapshotScopeContext, len(scopeIDs))
	if s.DB == nil || len(scopeIDs) == 0 {
		return out, nil
	}
	rows, err := s.DB.QueryContext(
		db.WithQuerySummary(ctx, "tfstate_cross_stack_scope_context"),
		listStateSnapshotScopeContextSQL,
		array.StringArray(scopeIDs),
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var scopeID, sourceKey, partitionKey string
		var rawPayload []byte
		if scanErr := rows.Scan(&scopeID, &sourceKey, &partitionKey, &rawPayload); scanErr != nil {
			return nil, fmt.Errorf("scan state snapshot scope context: %w", scanErr)
		}
		scopeID = strings.TrimSpace(scopeID)
		if scopeID == "" {
			continue
		}
		out[scopeID] = parseStateSnapshotScopeContext(sourceKey, partitionKey, rawPayload)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func parseStateSnapshotScopeContext(sourceKey, partitionKey string, rawPayload []byte) stateSnapshotScopeContext {
	var payload map[string]any
	if trimmed := strings.TrimSpace(string(rawPayload)); trimmed != "" && trimmed != "{}" && trimmed != "null" {
		_ = json.Unmarshal(rawPayload, &payload)
	}

	vars := make(map[string]string)
	collectMap := func(m map[string]any) {
		for _, k := range []string{"aws_account_id", "account_id", "account", "environment", "env", "stage", "workspace", "aws_profile", "profile", "bucket", "locator", "source_uri", "key", "state_key"} {
			if val := strings.TrimSpace(CoerceJSONString(m[k])); val != "" {
				if _, exists := vars[k]; !exists {
					vars[k] = val
				}
			}
		}
	}
	if len(payload) > 0 {
		collectMap(payload)
		if meta, ok := payload["metadata"].(map[string]any); ok {
			collectMap(meta)
		}
	}

	locator := strings.TrimSpace(sourceKey)
	if coretfstate.ParseS3BucketFromLocator(locator) == "" {
		for _, candidate := range []string{vars["locator"], vars["source_uri"], partitionKey} {
			if coretfstate.ParseS3BucketFromLocator(candidate) != "" {
				locator = strings.TrimSpace(candidate)
				break
			}
		}
	}

	bucket := strings.TrimSpace(vars["bucket"])
	stateKey := strings.TrimSpace(vars["key"])
	if stateKey == "" {
		stateKey = strings.TrimSpace(vars["state_key"])
	}
	if rest, ok := strings.CutPrefix(locator, "s3://"); ok {
		b, k, hasSlash := strings.Cut(rest, "/")
		if bucket == "" {
			bucket = strings.TrimSpace(b)
		}
		if stateKey == "" && hasSlash {
			stateKey = strings.TrimSpace(k)
		}
	}

	account, env := coretfstate.ExtractScopeContext(bucket, locator, partitionKey, vars)
	return stateSnapshotScopeContext{
		bucket:      bucket,
		stateKey:    stateKey,
		account:     account,
		environment: env,
	}
}

func lookupHCLRemoteStateLocator(
	locatorsByAddr map[string]hclRemoteStateLocator,
	addr string,
) (hclRemoteStateLocator, bool) {
	if cand, ok := locatorsByAddr[addr]; ok {
		return cand, true
	}
	normalized, ok := normalizeHCLRemoteStateAddress(addr)
	if !ok || normalized == "" || normalized == addr {
		return hclRemoteStateLocator{}, false
	}
	cand, found := locatorsByAddr[normalized]
	return cand, found
}

// normalizeHCLRemoteStateAddress strips per-instance "[...]" index suffixes
// from both leading module segments and the trailing data.terraform_remote_state
// resource address (e.g. `module.app[0].data.terraform_remote_state.net["prod"]`
// -> `module.app.data.terraform_remote_state.net`). Unbalanced or unterminated
// brackets or quotes fail closed and return ("", false).
func normalizeHCLRemoteStateAddress(addr string) (string, bool) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return "", false
	}
	var out strings.Builder
	out.Grow(len(addr))
	depth := 0
	inQuotes := false
	for i := 0; i < len(addr); i++ {
		c := addr[i]
		switch {
		case c == '"' && depth > 0:
			inQuotes = !inQuotes
		case inQuotes:
			// Literal characters inside a quoted index key (e.g. ["a.b[0]"]).
		case c == '[':
			if depth == 0 && out.Len() == 0 {
				return "", false
			}
			depth++
		case c == ']':
			depth--
			if depth < 0 {
				return "", false
			}
		case depth == 0:
			out.WriteByte(c)
		}
	}
	if inQuotes || depth != 0 {
		return "", false
	}
	return out.String(), true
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
			if dataName == "" || backendKind == "" || (locatorHash == "" && stateKey == "") {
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
				backendKind:   backendKind,
				locatorHash:   locatorHash,
				stateKey:      stateKey,
				bucket:        bucket,
				bucketExact:   bucketExact,
				readerAccount: readerAccount,
				readerEnv:     readerEnv,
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

// remoteStateKeyLocator reads the S3 state key, and the bucket when literal,
// from a terraform_data_sources row's remote_state_locator map (issue
// #12701). It returns an empty key unless the key is a literal: the unique-key
// fallback never resolves an interpolated key. Only S3 is supported, matching
// coretfstate.EvaluateBackendStateKeys on the owner side.
func remoteStateKeyLocator(backendKind string, entry map[string]any) (stateKey, bucket string, bucketExact bool) {
	if backendKind != string(coretfstate.BackendS3) {
		return "", "", false
	}
	locator, _ := entry["remote_state_locator"].(map[string]any)
	if literal, _ := locator["key_is_literal"].(bool); !literal {
		return "", "", false
	}
	stateKey = strings.TrimSpace(CoerceJSONString(locator["key"]))
	if stateKey == "" || strings.HasSuffix(stateKey, "/") {
		return "", "", false
	}
	if literal, _ := locator["bucket_is_literal"].(bool); literal {
		bucket = strings.TrimSpace(CoerceJSONString(locator["bucket"]))
	}
	return stateKey, bucket, bucket != ""
}
