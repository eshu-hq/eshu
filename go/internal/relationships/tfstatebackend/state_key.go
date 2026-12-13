// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstatebackend

import (
	"cmp"
	"context"
	"slices"
	"strings"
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
}

// StateKeyRequest is one terraform_remote_state read to resolve.
// ConsumerRepoID is the reading repository; it never owns its own read.
type StateKeyRequest struct {
	Key            BackendStateKey
	Bucket         string
	BucketExact    bool
	ConsumerRepoID string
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

	var exact, fallback []TerraformBackendRow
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
			fallback = append(fallback, owner.Row)
		}
	}
	if len(exact) > 0 {
		anchor, err := resolveCommitFromRows(exact)
		return anchor, StateKeyModeExactLocator, err
	}
	anchor, err := resolveCommitFromRows(fallback)
	return anchor, StateKeyModeUniqueKeyFallback, err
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
		return nil, err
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
