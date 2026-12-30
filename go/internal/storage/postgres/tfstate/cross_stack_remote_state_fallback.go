// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"

	tfstatecloud "github.com/eshu-hq/eshu/go/internal/contract/cloud/tfstate"
	tfstatebackend "github.com/eshu-hq/eshu/go/internal/tfstate/resolver"
)

// anchoredReadIndexes flattens the pending-by-commit grouping into the set
// of read indexes that have a usable config-commit anchor.
func anchoredReadIndexes[K comparable](pendingByCommit map[K][]int) map[int]struct{} {
	anchored := make(map[int]struct{})
	for _, indices := range pendingByCommit {
		for _, idx := range indices {
			anchored[idx] = struct{}{}
		}
	}
	return anchored
}

// applyKeyFallbackWithCorpus runs the active-git-corpus fallback for reads
// that never had a usable config-commit anchor, then the shared state-key
// fallback (#13585 Wave 1A).
func (s CrossStackStore) applyKeyFallbackWithCorpus(
	ctx context.Context,
	anchored map[int]struct{},
	scopeContexts map[string]stateSnapshotScopeContext,
	requests map[int]tfstatebackend.StateKeyRequest,
	reads []tfstatecloud.RemoteStateReadEvidence,
) error {
	if err := s.appendCorpusKeyFallbackRequests(ctx, anchored, scopeContexts, requests, reads); err != nil {
		return err
	}
	if len(requests) == 0 {
		return nil
	}
	return s.applyRemoteStateKeyFallback(ctx, requests, scopeContexts, reads)
}

// appendCorpusKeyFallbackRequests resolves still-unanchored redacted reads
// through the active-git-corpus remote-state reader index
// (listActiveTerraformRemoteStateReads, the same index the deferred
// READS_CONFIG_FROM backfill builds). A state read joins a corpus
// declaration only by data source name, so the join is deliberately
// fail-closed: exactly one distinct (reader repo, request) candidate may
// survive after dropping candidates whose known reader account/environment
// conflicts with the live state scope context. Zero or several survivors
// leave the read unresolved. Anchored reads never reach here: their own
// repo's HCL is authoritative.
func (s CrossStackStore) appendCorpusKeyFallbackRequests(
	ctx context.Context,
	anchored map[int]struct{},
	scopeContexts map[string]stateSnapshotScopeContext,
	dst map[int]tfstatebackend.StateKeyRequest,
	reads []tfstatecloud.RemoteStateReadEvidence,
) error {
	var pending []int
	for i, rr := range reads {
		if _, ok := anchored[i]; ok {
			continue
		}
		if _, ok := dst[i]; ok {
			continue
		}
		if rr.Ambiguous || strings.TrimSpace(rr.TargetBackendUID) != "" {
			continue
		}
		if rr.BackendKind != "" && rr.LocatorHash != "" {
			continue
		}
		if remoteStateDataName(rr.Address) == "" {
			continue
		}
		pending = append(pending, i)
	}
	if len(pending) == 0 || s.DB == nil {
		return nil
	}

	corpus, err := PostgresTerraformBackendQuery{DB: s.DB, Instruments: s.Instruments}.listActiveTerraformRemoteStateReads(ctx)
	if err != nil {
		return fmt.Errorf("list active terraform_remote_state readers for cross-stack corpus fallback: %w", err)
	}
	if len(corpus) == 0 {
		return nil
	}

	var missingScopes []string
	missingScopeSet := make(map[string]struct{})
	for _, idx := range pending {
		sc := strings.TrimSpace(reads[idx].StateScopeID)
		if sc == "" {
			continue
		}
		if _, cached := scopeContexts[sc]; cached {
			continue
		}
		if _, seen := missingScopeSet[sc]; !seen {
			missingScopeSet[sc] = struct{}{}
			missingScopes = append(missingScopes, sc)
		}
	}
	if len(missingScopes) > 0 {
		sort.Strings(missingScopes)
		loaded, loadErr := s.loadStateScopeContexts(ctx, missingScopes)
		if loadErr != nil {
			return fmt.Errorf("load reader state scope contexts for corpus fallback: %w", loadErr)
		}
		for sc, scCtx := range loaded {
			scopeContexts[sc] = scCtx
		}
	}

	type candidateKey struct {
		repo string
		req  tfstatebackend.StateKeyRequest
	}
	for _, idx := range pending {
		name := remoteStateDataName(reads[idx].Address)
		scCtx := scopeContexts[reads[idx].StateScopeID]
		seen := make(map[candidateKey]struct{})
		var chosen *tfstatebackend.StateKeyRequest
		filteredByEnv := false
		filteredByAcct := false
		for _, cr := range corpus {
			if strings.TrimSpace(cr.DataName) != name {
				continue
			}
			if scCtx.environment != "" && cr.Request.ReaderEnvironment != "" &&
				!strings.EqualFold(scCtx.environment, cr.Request.ReaderEnvironment) {
				filteredByEnv = true
				continue
			}
			if scCtx.account != "" && cr.Request.ReaderAccount != "" &&
				!strings.EqualFold(scCtx.account, cr.Request.ReaderAccount) {
				filteredByAcct = true
				continue
			}
			k := candidateKey{repo: cr.ReaderRepoID, req: cr.Request}
			if _, dup := seen[k]; dup {
				continue
			}
			seen[k] = struct{}{}
			req := cr.Request
			chosen = &req
		}
		if len(seen) != 1 || chosen == nil {
			continue
		}
		// Fail closed when context filtering dropped a conflicting peer and
		// the lone survivor carries no matching context of its own.
		if filteredByEnv && chosen.ReaderEnvironment == "" {
			continue
		}
		if filteredByAcct && chosen.ReaderAccount == "" {
			continue
		}
		reads[idx].BackendKind = strings.TrimSpace(chosen.Key.BackendKind)
		dst[idx] = *chosen
	}
	return nil
}

// remoteStateDataName extracts the data source name from a
// data.terraform_remote_state state address, ignoring module prefixes and
// instance indexes. It returns "" for any other address shape.
func remoteStateDataName(addr string) string {
	normalized, ok := normalizeHCLRemoteStateAddress(addr)
	if !ok {
		return ""
	}
	const marker = "data.terraform_remote_state."
	i := strings.LastIndex(normalized, marker)
	if i < 0 {
		return ""
	}
	rest := normalized[i+len(marker):]
	if dot := strings.Index(rest, "."); dot >= 0 {
		rest = rest[:dot]
	}
	return strings.TrimSpace(rest)
}

// remoteStateKeyTemplate returns the S3 state key template from a
// terraform_data_sources row's remote_state_locator when the key is not a
// literal but every interpolation in it is exactly ${each.key} or
// ${count.index} — the two placeholders a state address instance key can
// safely supply. Any other interpolation yields "" (fail closed).
func remoteStateKeyTemplate(backendKind string, entry map[string]any) string {
	if backendKind != "s3" {
		return ""
	}
	locator, _ := entry["remote_state_locator"].(map[string]any)
	if literal, _ := locator["key_is_literal"].(bool); literal {
		return ""
	}
	key := strings.TrimSpace(CoerceJSONString(locator["key"]))
	if key == "" || strings.HasSuffix(key, "/") || strings.Contains(key, "{{") {
		return ""
	}
	rest := key
	found := false
	for {
		i := strings.Index(rest, "${")
		if i < 0 {
			break
		}
		switch {
		case strings.HasPrefix(rest[i:], "${each.key}"):
			rest = rest[i+len("${each.key}"):]
		case strings.HasPrefix(rest[i:], "${count.index}"):
			rest = rest[i+len("${count.index}"):]
		default:
			return ""
		}
		found = true
	}
	if !found {
		return ""
	}
	return key
}

// remoteStateInstanceKey extracts the instance key from the trailing
// data.terraform_remote_state segment of a state address: a quoted string
// (`["qa"]`, from for_each) or a bare integer (`[0]`, from count). Any other
// shape fails closed.
func remoteStateInstanceKey(addr string) (string, bool) {
	addr = strings.TrimSpace(addr)
	const marker = "data.terraform_remote_state."
	i := strings.LastIndex(addr, marker)
	if i < 0 {
		return "", false
	}
	rest := addr[i+len(marker):]
	open := strings.Index(rest, "[")
	if open < 0 || !strings.HasSuffix(rest, "]") {
		return "", false
	}
	inner := strings.TrimSpace(rest[open+1 : len(rest)-1])
	if inner == "" {
		return "", false
	}
	if strings.HasPrefix(inner, `"`) {
		unquoted, err := strconv.Unquote(inner)
		if err != nil || unquoted == "" {
			return "", false
		}
		return unquoted, true
	}
	for _, c := range inner {
		if c < '0' || c > '9' {
			return "", false
		}
	}
	return inner, true
}

// resolveHCLKeyTemplate substitutes a for_each/count key template on cand
// from the read's state address instance key. It reports false when cand
// carries a template the address cannot key, leaving the read unresolved
// (counted as unresolved by the reducer's Phase 2 telemetry) with a WARN log
// naming the address. A template-free candidate is returned unchanged.
func (s CrossStackStore) resolveHCLKeyTemplate(
	ctx context.Context,
	cand hclRemoteStateLocator,
	rr tfstatecloud.RemoteStateReadEvidence,
) (hclRemoteStateLocator, bool) {
	if cand.stateKey != "" || cand.stateKeyTemplate == "" {
		return cand, true
	}
	instance, ok := remoteStateInstanceKey(rr.Address)
	if ok && strings.Contains(cand.stateKeyTemplate, "${count.index}") {
		if _, err := strconv.Atoi(instance); err != nil {
			ok = false
		}
	}
	if !ok {
		s.logger().WarnContext(ctx, "tfstate remote_state for_each key template unresolved without instance key",
			slog.String("address", rr.Address),
			slog.String("state_scope_id", rr.StateScopeID),
		)
		return cand, false
	}
	resolved := strings.NewReplacer("${each.key}", instance, "${count.index}", instance).Replace(cand.stateKeyTemplate)
	cand.stateKey = resolved
	if cand.bucketExact && cand.bucket != "" {
		cand.locatorHash = remoteStateLocatorHash(
			cand.backendKind,
			map[string]any{"bucket": cand.bucket, "key": resolved},
		)
	}
	return cand, true
}
