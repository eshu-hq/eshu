// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package resolver

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	coretfstate "github.com/eshu-hq/eshu/go/internal/tfstate"
)

// StateKeyResolutionMode names how a terraform_remote_state read was tied to
// its owning backend (issue #12701).
type StateKeyResolutionMode string

const (
	// StateKeyModeExactLocator means both sides named the same literal bucket
	// and key.
	StateKeyModeExactLocator StateKeyResolutionMode = "exact_locator"
	// StateKeyModeUniqueKeyFallback means at least one side's bucket was not a
	// resolved literal, and exactly one non-self repository owns the
	// (backend_kind, key) pair.
	StateKeyModeUniqueKeyFallback StateKeyResolutionMode = "unique_key_fallback"
)

// BackendStateKey identifies one (backend_kind, state key) lookup.
type BackendStateKey struct {
	BackendKind string
	StateKey    string
}

// StateKeyOwner is one config-side backend block that declares a state key.
// Row carries the owning repo/scope/commit exactly as the locator-hash path
// does; LocatorHash on it is the exact locator hash when BucketExact is true.
type StateKeyOwner struct {
	Row         TerraformBackendRow
	StateKey    string
	Bucket      string
	BucketExact bool
	// Account and Environment carry optional context from the owning backend's
	// tfvars, Terragrunt inputs, bucket, or path for cross-environment
	// disambiguation when multiple owners share a state key.
	Account     string
	Environment string
}

// StateKeyRequest is one terraform_remote_state read to resolve.
// ConsumerRepoID is the reading repository; it never owns its own read.
type StateKeyRequest struct {
	Key            BackendStateKey
	Bucket         string
	BucketExact    bool
	ConsumerRepoID string
	// ReaderBucket, ReaderAccount, and ReaderEnvironment carry optional
	// context from the reading state snapshot scope or HCL config used only
	// to disambiguate shared state keys across environments when BucketExact
	// is false.
	ReaderBucket      string
	ReaderAccount     string
	ReaderEnvironment string
}

// StateKeyResolution holds the outcome for one StateKeyRequest.
type StateKeyResolution struct {
	Anchor CommitAnchor
	Mode   StateKeyResolutionMode
	Err    error
}

// StateKeyBackendQuery is an optional extension of TerraformBackendQuery that
// returns every config-side backend declaring one of keys, including backends
// whose bucket did not resolve. Implementations MUST NOT pre-filter owners or
// drop self rows: MatchStateKeyOwners applies self-exclusion and ambiguity.
type StateKeyBackendQuery interface {
	ListTerraformBackendsByStateKeys(
		ctx context.Context,
		keys []BackendStateKey,
	) (map[BackendStateKey][]StateKeyOwner, error)
}

// MatchStateKeyOwners applies the terraform_remote_state ownership rule to
// owners for req:
//
//  1. Owners of another backend kind or key, and owners in the consumer's own
//     repository, never match.
//  2. Exact first: when the consumer's bucket is an exact literal, owners
//     whose bucket is the same exact literal are the candidates.
//  3. Fallback: with no exact candidate, owners match when either side's
//     bucket is not an exact literal. Two exact literals that disagree never
//     match.
//
// More than one distinct repository in the chosen candidate set returns an
// *AmbiguousBackendOwnerError; none returns ErrNoConfigRepoOwnsBackend. One
// repository returns its latest commit anchor, chosen as
// ResolveConfigCommitForBackend chooses.
func MatchStateKeyOwners(req StateKeyRequest, owners []StateKeyOwner) (CommitAnchor, StateKeyResolutionMode, error) {
	kind := strings.TrimSpace(req.Key.BackendKind)
	key := strings.TrimSpace(req.Key.StateKey)
	consumer := strings.TrimSpace(req.ConsumerRepoID)
	reqBucket := strings.TrimSpace(req.Bucket)
	reqExact := req.BucketExact && reqBucket != ""

	var exact []TerraformBackendRow
	var fallbackOwners []StateKeyOwner
	for _, owner := range owners {
		repoID := strings.TrimSpace(owner.Row.RepoID)
		if repoID == "" || repoID == consumer {
			continue
		}
		if strings.TrimSpace(owner.Row.BackendKind) != kind || strings.TrimSpace(owner.StateKey) != key {
			continue
		}
		ownerBucket := strings.TrimSpace(owner.Bucket)
		ownerExact := owner.BucketExact && ownerBucket != ""
		switch {
		case reqExact && ownerExact && ownerBucket == reqBucket:
			exact = append(exact, owner.Row)
		case reqExact && ownerExact:
			// Two literal buckets that disagree name different state objects.
		default:
			fallbackOwners = append(fallbackOwners, owner)
		}
	}
	if len(exact) > 0 {
		anchor, err := resolveCommitFromRows(exact)
		return anchor, StateKeyModeExactLocator, err
	}
	chosen := fallbackOwners
	if hasCompetingOwners(fallbackOwners) {
		chosen = disambiguateFallbackOwners(req, fallbackOwners)
		if hasCompetingOwners(chosen) {
			return CommitAnchor{}, StateKeyModeUniqueKeyFallback, &AmbiguousBackendOwnerError{
				Candidates: stateKeyOwnerRows(chosen),
			}
		}
	}
	if len(chosen) > 0 {
		_, readerAcct, readerEnv := readerDisambiguationContext(req)
		if readerAcct != "" || readerEnv != "" {
			compatible := make([]StateKeyOwner, 0, len(chosen))
			for _, owner := range chosen {
				if !ownerConflictsWithReader(owner, readerAcct, readerEnv) {
					compatible = append(compatible, owner)
				}
			}
			chosen = compatible
		}
	}
	anchor, err := resolveCommitFromRows(stateKeyOwnerRows(chosen))
	return anchor, StateKeyModeUniqueKeyFallback, err
}

func stateKeyOwnerRows(owners []StateKeyOwner) []TerraformBackendRow {
	rows := make([]TerraformBackendRow, len(owners))
	for i, owner := range owners {
		rows[i] = owner.Row
	}
	return rows
}

// HasCompetingOwners reports whether owners carry two distinct non-empty
// values for any identity or disambiguation field. The scan tracks the first
// non-empty value seen per field across all owners, so a leading owner with
// an empty field cannot mask divergence between later owners.
func HasCompetingOwners(owners []StateKeyOwner) bool {
	return hasCompetingOwners(owners)
}

func hasCompetingOwners(owners []StateKeyOwner) bool {
	if len(owners) <= 1 {
		return false
	}
	var seenRepo, seenUID, seenHash, seenAcct, seenEnv string
	diverges := func(seen *string, value string) bool {
		if value == "" {
			return false
		}
		if *seen == "" {
			*seen = value
			return false
		}
		return value != *seen
	}
	for _, owner := range owners {
		acct, env := ownerDisambiguationContext(owner)
		if diverges(&seenRepo, strings.TrimSpace(owner.Row.RepoID)) {
			return true
		}
		if diverges(&seenUID, strings.TrimSpace(owner.Row.BackendUID)) {
			return true
		}
		if diverges(&seenHash, strings.TrimSpace(owner.Row.LocatorHash)) {
			return true
		}
		if diverges(&seenAcct, acct) {
			return true
		}
		if diverges(&seenEnv, env) {
			return true
		}
	}
	return false
}

func readerDisambiguationContext(req StateKeyRequest) (readerBucket, readerAcct, readerEnv string) {
	readerBucket = strings.TrimSpace(req.ReaderBucket)
	contextBucket := readerBucket
	if contextBucket == "" && req.BucketExact {
		contextBucket = strings.TrimSpace(req.Bucket)
	}
	derivedAcct, derivedEnv := coretfstate.ExtractScopeContext(contextBucket, "", "", nil)
	readerAcct = strings.ToLower(strings.TrimSpace(req.ReaderAccount))
	if readerAcct == "" {
		readerAcct = derivedAcct
	}
	readerEnv = normalizeStateKeyEnv(req.ReaderEnvironment)
	if readerEnv == "" {
		readerEnv = derivedEnv
	}
	return readerBucket, readerAcct, readerEnv
}

func disambiguateFallbackOwners(req StateKeyRequest, owners []StateKeyOwner) []StateKeyOwner {
	readerBucket, readerAcct, readerEnv := readerDisambiguationContext(req)
	if readerBucket == "" && readerAcct == "" && readerEnv == "" {
		return owners
	}

	candidates := owners

	// Tier 1: Exact reader state bucket match.
	if readerBucket != "" {
		var matched, excluded []StateKeyOwner
		for _, owner := range candidates {
			if owner.BucketExact && strings.EqualFold(strings.TrimSpace(owner.Bucket), readerBucket) {
				matched = append(matched, owner)
			} else {
				excluded = append(excluded, owner)
			}
		}
		if len(matched) > 0 {
			for _, ex := range excluded {
				if !ownerDistinguishedInTier1(ex, readerBucket, readerAcct, readerEnv) {
					return owners
				}
			}
			return matched
		}
	}

	// Tier 2: Reader cloud account match. Because Tier 1 did not match on
	// bucket, an unknown-account competitor is only distinguished by a
	// conflicting non-empty environment, never by a differing bucket name.
	if readerAcct != "" {
		var matched, conflicting, unknown []StateKeyOwner
		for _, owner := range candidates {
			ownerAcct, _ := ownerDisambiguationContext(owner)
			switch ownerAcct {
			case "":
				unknown = append(unknown, owner)
			case readerAcct:
				matched = append(matched, owner)
			default:
				conflicting = append(conflicting, owner)
			}
		}
		if len(matched) > 0 {
			for _, unk := range unknown {
				_, unkEnv := ownerDisambiguationContext(unk)
				if unkEnv == "" || readerEnv == "" || unkEnv == readerEnv {
					return owners
				}
			}
			if !hasCompetingOwners(matched) {
				return matched
			}
			candidates = matched
		} else if len(conflicting) > 0 {
			// Every known owner explicitly belongs to a different account:
			// refuse to cross accounts on environment alone.
			return owners
		}
	}

	// Tier 3: Reader environment match.
	if readerEnv != "" {
		var matched, unknown []StateKeyOwner
		for _, owner := range candidates {
			_, ownerEnv := ownerDisambiguationContext(owner)
			switch ownerEnv {
			case "":
				unknown = append(unknown, owner)
			case readerEnv:
				matched = append(matched, owner)
			}
		}
		if len(matched) > 0 && len(unknown) == 0 {
			return matched
		}
	}

	return owners
}

func ownerDisambiguationContext(owner StateKeyOwner) (account, env string) {
	bucket := ""
	if owner.BucketExact {
		bucket = strings.TrimSpace(owner.Bucket)
	}
	derivedAcct, derivedEnv := coretfstate.ExtractScopeContext(bucket, "", "", nil)
	account = strings.ToLower(strings.TrimSpace(owner.Account))
	if account == "" {
		account = derivedAcct
	}
	env = normalizeStateKeyEnv(owner.Environment)
	if env == "" {
		env = derivedEnv
	}
	return account, env
}

func ownerConflictsWithReader(owner StateKeyOwner, readerAcct, readerEnv string) bool {
	ownerAcct, ownerEnv := ownerDisambiguationContext(owner)
	if ownerAcct != "" && readerAcct != "" && ownerAcct != readerAcct {
		return true
	}
	if ownerEnv != "" && readerEnv != "" && ownerEnv != readerEnv {
		return true
	}
	return false
}

func ownerDistinguishedInTier1(owner StateKeyOwner, readerBucket, readerAcct, readerEnv string) bool {
	if owner.BucketExact {
		b := strings.TrimSpace(owner.Bucket)
		if b != "" && readerBucket != "" && !strings.EqualFold(b, readerBucket) {
			return true
		}
	}
	return ownerConflictsWithReader(owner, readerAcct, readerEnv)
}

func normalizeStateKeyEnv(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if canon := coretfstate.CanonicalEnvironment(trimmed); canon != "" {
		return canon
	}
	return strings.ToLower(trimmed)
}

// ResolveStateKeyOwners resolves every request with one batched
// StateKeyBackendQuery read. A query port without that read resolves every
// request to ErrNoConfigRepoOwnsBackend, so an unwired port fails closed
// rather than guessing.
func (r *Resolver) ResolveStateKeyOwners(
	ctx context.Context,
	reqs []StateKeyRequest,
) (map[StateKeyRequest]StateKeyResolution, error) {
	out := make(map[StateKeyRequest]StateKeyResolution, len(reqs))
	if len(reqs) == 0 {
		return out, nil
	}
	keySet := make(map[BackendStateKey]struct{}, len(reqs))
	for _, req := range reqs {
		keySet[BackendStateKey{
			BackendKind: strings.TrimSpace(req.Key.BackendKind),
			StateKey:    strings.TrimSpace(req.Key.StateKey),
		}] = struct{}{}
	}
	var query StateKeyBackendQuery
	if r != nil {
		query, _ = r.query.(StateKeyBackendQuery)
	}
	if query == nil {
		for _, req := range reqs {
			out[req] = StateKeyResolution{Err: ErrNoConfigRepoOwnsBackend}
		}
		return out, nil
	}
	keys := make([]BackendStateKey, 0, len(keySet))
	for key := range keySet {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, func(a, b BackendStateKey) int {
		if a.BackendKind != b.BackendKind {
			return cmp.Compare(a.BackendKind, b.BackendKind)
		}
		return cmp.Compare(a.StateKey, b.StateKey)
	})
	grouped, err := query.ListTerraformBackendsByStateKeys(ctx, keys)
	if err != nil {
		return nil, fmt.Errorf("list terraform backends by state keys: %w", err)
	}
	for _, req := range reqs {
		owners := grouped[BackendStateKey{
			BackendKind: strings.TrimSpace(req.Key.BackendKind),
			StateKey:    strings.TrimSpace(req.Key.StateKey),
		}]
		anchor, mode, matchErr := MatchStateKeyOwners(req, owners)
		out[req] = StateKeyResolution{Anchor: anchor, Mode: mode, Err: matchErr}
	}
	return out, nil
}
