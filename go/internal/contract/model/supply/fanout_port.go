// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supply

import (
	"context"

	contractdomain "github.com/eshu-hq/eshu/go/internal/contract/domain"
)

// SupplyChainImpactFanOut is the queue-side port of the holder fan-out. The
// Postgres implementation lives in storage/postgres; the handler owns the
// decision of whether and whom to fan out to.
type SupplyChainImpactFanOut interface {
	// FindHolderScopes returns the scopes, other than ownScopeID, that hold an
	// active finding row matching any of the lookup ids: a CVE id, an advisory
	// id, or an advisory-group member id (#10408). A holder row matches on its
	// cve_id, its advisory_id, or its stored advisory-group member set. It is
	// one bounded statement per call and fails with ErrFanOutReadTimeout when
	// it exceeds its timeout.
	FindHolderScopes(ctx context.Context, ownScopeID string, lookupIDs []string) ([]string, error)
	// ReopenHolderDetailed reopens the holder's supply_chain_impact item at the
	// scope's current active generation, stamping origin, or enqueues one when
	// that generation has none. A dead letter there is reopened as a full
	// genuine pass, without the stamp, unless its failure class is unsafe to
	// replay (#11147); the result names the dead letter's prior class.
	ReopenHolderDetailed(ctx context.Context, holderScopeID string, origin FanOutOrigin) (FanOutReopen, error)
	// FindQueuedHolderScopes returns, from holders, those whose supply_chain_impact
	// items at the scope's active generation are all pending or retrying with a
	// next pass that covers stampOut, the fan-out's full stamp union: a full
	// pass, or a scoped one whose stamp names every id (#10972). The union is
	// a superset of the per-holder narrowed stamp a reopen writes (#11974), so
	// a holder dropped here covers that stamp too.
	// An empty or sentinel stampOut is unbounded, so only full next passes cover
	// it. One set read at one snapshot. Same bounded timeout and error contract
	// as FindHolderScopes.
	FindQueuedHolderScopes(ctx context.Context, holders, stampOut []string) ([]string, error)
	// FindInFlightNonMarkerScopes returns the scopes, other than ownScopeID,
	// whose findings item at the active generation is claimed or running; a
	// manifest marker is left out (#10972: it loads no evidence, so flagging it
	// only re-pends it). Such a pass may have loaded its evidence before the
	// asking pass's source facts were visible, and a scope whose new generation
	// has no finding rows yet is invisible to FindHolderScopes. Same timeout contract.
	FindInFlightNonMarkerScopes(ctx context.Context, ownScopeID string) ([]string, error)
	InFlightClaimReader // the two claim reads a findings fan-out narrows with (#10972 D4b)
	// FindPackageHolderCandidates returns active package-holder identities outside
	// ownScopeID for query (#9874, #10061; see manifest_trigger.go).
	FindPackageHolderCandidates(ctx context.Context, ownScopeID string, query PackageHolderQuery) ([]PackageHolderCandidate, error)
	// FindRepositoryFindingHolders returns the scopes, other than ownScopeID,
	// that hold an active finding row whose payload repository_id is one of
	// repositoryIDs. The #9874 marker calls it when its diff may have missed a
	// removal (an unreadable prior view, a walk over the depth cap, or a
	// skipped pruned intermediate), so a stale finding for a package the
	// repository no longer declares is re-derived (#10059). Same bounded
	// timeout and error contract as FindHolderScopes.
	FindRepositoryFindingHolders(ctx context.Context, ownScopeID string, repositoryIDs []string) ([]string, error)
	// OwedRecorder returns the recorder the writer runs inside its transaction for
	// the calling pass's own item.
	OwedRecorder(intent contractdomain.Intent) FanOutOwedRecorder
	// UpdateFanOutState applies state to the calling pass's own item, fenced on
	// its lease.
	UpdateFanOutState(ctx context.Context, intent contractdomain.Intent, state FanOutState) error
	// ClearReplayFlagIfStampSeen clears the calling pass's
	// cross_scope_replay_required when its fan-out stamp still equals the one
	// it saw at claim time (#9740): exactly, fencing token included, or
	// without the token when ignoreToken is set (#11757). The handler passes
	// the same ignoreToken as FanOutState.ExpectedOriginIgnoresToken. A newer
	// stamp turns the clear into a no-op (reported false) so the pass reruns
	// once under the newer change. It is fenced on the lease exactly like
	// UpdateFanOutState: a lost lease is an error, because another worker now
	// owns the item and will redo it.
	ClearReplayFlagIfStampSeen(ctx context.Context, intent contractdomain.Intent, seen map[string]any, ignoreToken bool) (bool, error)
}
