// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"

	tfstatecloud "github.com/eshu-hq/eshu/go/internal/contract/cloud/tfstate"
	coretfstate "github.com/eshu-hq/eshu/go/internal/tfstate"
	tfremote "github.com/eshu-hq/eshu/go/internal/tfstate/remote"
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
	excludedConsumers, err := s.appendCorpusKeyFallbackRequests(ctx, anchored, scopeContexts, requests, reads)
	if err != nil {
		return err
	}
	if len(requests) == 0 {
		return nil
	}
	return s.applyRemoteStateKeyFallback(ctx, requests, excludedConsumers, scopeContexts, reads)
}

type corpusTargetKey struct {
	backendKind       string
	stateKey          string
	bucket            string
	bucketExact       bool
	readerBucket      string
	readerAccount     string
	readerEnvironment string
}

func makeCorpusTargetKey(req tfstatebackend.StateKeyRequest) corpusTargetKey {
	return corpusTargetKey{
		backendKind:       strings.ToLower(strings.TrimSpace(req.Key.BackendKind)),
		stateKey:          strings.TrimSpace(req.Key.StateKey),
		bucket:            strings.TrimSpace(req.Bucket),
		bucketExact:       req.BucketExact,
		readerBucket:      strings.ToLower(strings.TrimSpace(req.ReaderBucket)),
		readerAccount:     strings.ToLower(strings.TrimSpace(req.ReaderAccount)),
		readerEnvironment: normalizeCorpusEnvironment(req.ReaderEnvironment),
	}
}

func normalizeCorpusEnvironment(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if canon := coretfstate.CanonicalEnvironment(trimmed); canon != "" {
		return canon
	}
	return strings.ToLower(trimmed)
}

func selectCorpusKeyCandidate(
	corpus []tfremote.TerraformRemoteStateRead,
	name string,
	scCtx stateSnapshotScopeContext,
) (tfstatebackend.StateKeyRequest, map[string]struct{}, bool) {
	scEnv := normalizeCorpusEnvironment(scCtx.environment)
	seen := make(map[corpusTargetKey]struct{})
	consumerRepos := make(map[string]struct{})
	var chosen *tfstatebackend.StateKeyRequest
	filteredByEnv := false
	filteredByAcct := false
	for _, cr := range corpus {
		if strings.TrimSpace(cr.DataName) != name {
			continue
		}
		candEnv := normalizeCorpusEnvironment(cr.Request.ReaderEnvironment)
		if scEnv != "" && candEnv != "" && scEnv != candEnv {
			filteredByEnv = true
			continue
		}
		if scCtx.account != "" && cr.Request.ReaderAccount != "" &&
			!strings.EqualFold(scCtx.account, cr.Request.ReaderAccount) {
			filteredByAcct = true
			continue
		}
		repo := strings.TrimSpace(cr.ReaderRepoID)
		if repo == "" {
			repo = strings.TrimSpace(cr.Request.ConsumerRepoID)
		}
		if repo != "" {
			consumerRepos[repo] = struct{}{}
		}
		k := makeCorpusTargetKey(cr.Request)
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		if len(seen) > 1 {
			return tfstatebackend.StateKeyRequest{}, nil, false
		}
		req := cr.Request
		chosen = &req
	}
	if len(seen) != 1 {
		return tfstatebackend.StateKeyRequest{}, nil, false
	}
	// Fail closed when context filtering dropped a conflicting peer and
	// the lone surviving target carries no matching context of its own.
	if filteredByEnv && strings.TrimSpace(chosen.ReaderEnvironment) == "" {
		return tfstatebackend.StateKeyRequest{}, nil, false
	}
	if filteredByAcct && strings.TrimSpace(chosen.ReaderAccount) == "" {
		return tfstatebackend.StateKeyRequest{}, nil, false
	}
	req := *chosen
	req.Key.BackendKind = strings.ToLower(strings.TrimSpace(req.Key.BackendKind))
	if len(consumerRepos) == 1 {
		for repo := range consumerRepos {
			req.ConsumerRepoID = repo
		}
		return req, nil, true
	}
	// Multiple consumer repos converged on the exact same target coordinates:
	// clear ConsumerRepoID so owner resolution stays order-independent and
	// return every candidate consumer repo for fail-closed self-ownership
	// exclusion after ResolveStateKeyOwners (#13621).
	req.ConsumerRepoID = ""
	return req, consumerRepos, true
}

// appendCorpusKeyFallbackRequests resolves still-unanchored redacted reads
// through the active-git-corpus remote-state reader index
// (listActiveTerraformRemoteStateReads, the same index the deferred
// READS_CONFIG_FROM backfill builds). A state read joins a corpus
// declaration only by data source name, so the join is deliberately
// fail-closed: all surviving candidates after dropping peers whose known
// reader account/environment conflicts with the live state scope context must
// agree on the exact same normalized target coordinates: when BucketExact is
// false (interpolated bucket expressions are discarded during evidence
// extraction), convergence compares (BackendKind, StateKey, ReaderBucket,
// ReaderAccount, ReaderEnvironment) without the raw uninterpolated bucket
// expression and relies on MatchStateKeyOwners to fail closed if competing
// owners exist. Multiple consumer repos targeting the matching coordinates
// converge onto one lookup while returning all candidate consumer repo IDs so
// self-ownership exclusion still refuses the read fail-closed if any candidate
// consumer owns the resolved backend. Zero or disagreeing survivors leave the
// read unresolved. Anchored reads never reach here: their own repo's HCL is
// authoritative.
func (s CrossStackStore) appendCorpusKeyFallbackRequests(
	ctx context.Context,
	anchored map[int]struct{},
	scopeContexts map[string]stateSnapshotScopeContext,
	dst map[int]tfstatebackend.StateKeyRequest,
	reads []tfstatecloud.RemoteStateReadEvidence,
) (map[int]map[string]struct{}, error) {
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
		return nil, nil
	}

	corpus, err := PostgresTerraformBackendQuery{DB: s.DB, Instruments: s.Instruments}.listActiveTerraformRemoteStateReads(ctx)
	if err != nil {
		return nil, fmt.Errorf("list active terraform_remote_state readers for cross-stack corpus fallback: %w", err)
	}
	if len(corpus) == 0 {
		return nil, nil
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
			return nil, fmt.Errorf("load reader state scope contexts for corpus fallback: %w", loadErr)
		}
		for sc, scCtx := range loaded {
			scopeContexts[sc] = scCtx
		}
	}

	var excludedConsumers map[int]map[string]struct{}
	for _, idx := range pending {
		name := remoteStateDataName(reads[idx].Address)
		scCtx := scopeContexts[reads[idx].StateScopeID]
		chosen, consumers, ok := selectCorpusKeyCandidate(corpus, name, scCtx)
		if !ok {
			continue
		}
		reads[idx].BackendKind = strings.TrimSpace(chosen.Key.BackendKind)
		dst[idx] = chosen
		if len(consumers) > 0 {
			if excludedConsumers == nil {
				excludedConsumers = make(map[int]map[string]struct{})
			}
			excludedConsumers[idx] = consumers
		}
	}
	return excludedConsumers, nil
}

func isExcludedConsumerOwner(excluded map[string]struct{}, ownerRepoID string) bool {
	if len(excluded) == 0 {
		return false
	}
	_, ok := excluded[strings.TrimSpace(ownerRepoID)]
	return ok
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
// target buckets preserve their own target-bucket context. When multiple corpus
// consumer repos converged on a shared target, excludedConsumers holds every
// candidate consumer repo ID and refuses the read fail-closed if any candidate
// consumer owns the resolved backend.
func (s CrossStackStore) applyRemoteStateKeyFallback(
	ctx context.Context,
	requests map[int]tfstatebackend.StateKeyRequest,
	excludedConsumers map[int]map[string]struct{},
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
		case isExcludedConsumerOwner(excludedConsumers[idx], res.Anchor.RepoID):
			s.logger().DebugContext(ctx, "tfstate corpus fallback rejected converged self-owned backend",
				slog.String("state_scope_id", rr.StateScopeID),
				slog.String("address", rr.Address),
				slog.String("owner_repo_id", strings.TrimSpace(res.Anchor.RepoID)),
				slog.Int("converged_consumer_count", len(excludedConsumers[idx])),
			)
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
