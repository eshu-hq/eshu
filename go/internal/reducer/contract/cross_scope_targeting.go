// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import contractdomain "github.com/eshu-hq/eshu/go/internal/contract/domain"

// MaxCrossScopeTargetingKeys caps each key dimension (digests, image_refs,
// repository_ids) stored on cross_scope_completion_events and fact_work_items
// (#11920). Any set or union exceeding this cap fails open to unbounded rather
// than growing Postgres arrays unboundedly.
const MaxCrossScopeTargetingKeys = contractdomain.MaxCrossScopeTargetingKeys

// CrossScopeCompletionMergeKeysSQL is the shared Postgres ON CONFLICT DO UPDATE
// SET fragment that deduplicates and unions changed key arrays across coalesced
// cross_scope_completion_events rows, failing open to changed_keys_unbounded
// with empty arrays whenever either side is unbounded or any merged dimension
// exceeds MaxCrossScopeTargetingKeys (#11920).
const CrossScopeCompletionMergeKeysSQL = contractdomain.CrossScopeCompletionMergeKeysSQL

// CrossScopeChangedKeys carries the normalized keys a producer pass changed
// for targeted cross-scope completion fanout (#11920). A nil pointer on Result
// fails open to unbounded.
type CrossScopeChangedKeys = contractdomain.CrossScopeChangedKeys

// CrossScopeInterestMode controls how ReducerQueue.Ack persists consumer
// interest onto fact_work_items (#11920).
type CrossScopeInterestMode = contractdomain.CrossScopeInterestMode

const (
	// CrossScopeInterestModeReplace replaces stored interest keys after a full
	// complete supply_chain_impact pass.
	CrossScopeInterestModeReplace = contractdomain.CrossScopeInterestModeReplace
	// CrossScopeInterestModeUnion atomically unions new keys into existing
	// stored interest keys after a #9779 scoped complete pass.
	CrossScopeInterestModeUnion = contractdomain.CrossScopeInterestModeUnion
)

// CrossScopeInterest carries the normalized producer-join keys a consumer pass
// observed so FanoutCrossScopeCompletionQuery can skip unaffected consumers
// (#11920).
type CrossScopeInterest = contractdomain.CrossScopeInterest

// NormalizeCrossScopeKeys trims, lowercases, deduplicates, and sorts targeting
// keys. It always returns a non-nil slice so Postgres TEXT[] NOT NULL binds
// cleanly as '{}'.
var NormalizeCrossScopeKeys = contractdomain.NormalizeCrossScopeKeys

// NormalizeCrossScopeRepositoryIDs trims, lowercases, strips any leading
// "repository:" scope prefix (when followed by a non-empty repository id),
// deduplicates, and sorts repository targeting keys so producer repository_ids,
// producer scope_ids, and consumer repository filters always intersect.
var NormalizeCrossScopeRepositoryIDs = contractdomain.NormalizeCrossScopeRepositoryIDs

// BuildCrossScopeChangedKeys normalizes and caps one producer's changed keys,
// failing open to unbounded with empty arrays if unbounded is set or any
// dimension exceeds MaxCrossScopeTargetingKeys.
var BuildCrossScopeChangedKeys = contractdomain.BuildCrossScopeChangedKeys

// MergeCrossScopeChangedKeys unions changed keys across a batch of emitting
// producer items. Any nil or unbounded entry (or any merged dimension above
// MaxCrossScopeTargetingKeys) fails open to unbounded with empty arrays.
var MergeCrossScopeChangedKeys = contractdomain.MergeCrossScopeChangedKeys

// BuildCrossScopeInterest normalizes and caps one consumer pass's interest
// keys, failing open to unbounded when unbounded is set or any dimension
// exceeds MaxCrossScopeTargetingKeys.
var BuildCrossScopeInterest = contractdomain.BuildCrossScopeInterest
