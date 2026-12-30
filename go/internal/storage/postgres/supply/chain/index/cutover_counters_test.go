// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package index_test

import (
	"context"
	"sync/atomic"
	"testing"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	supplyfanout "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
)

// countingFanOutStore counts every holder read and holder reopen the handler
// can issue. It embeds the concrete store so the handler still discovers the
// optional ports by type assertion, and it wraps every holder port among
// them: a holder port left unwrapped would let a cutover pass do holder work
// the counter never sees. A new holder port on the store must be wrapped here.
//
// The store's other ports stay unwrapped on purpose, because they read or
// write the pass's own scope rather than fan out to holders: the readiness
// check RequireSupportsReady (it runs on every cutover pass), the manifest
// trigger generation reader and recorder, and the own-item fan-out state
// writes. A regression that adds one of those to the cutover branch is not
// what this counter catches.
type countingFanOutStore struct {
	supplyfanout.SupplyChainImpactFanOutStore
	calls atomic.Int64
}

func (s *countingFanOutStore) FindHolderScopes(ctx context.Context, ownScopeID string, lookupIDs []string) ([]string, error) {
	s.calls.Add(1)
	return s.SupplyChainImpactFanOutStore.FindHolderScopes(ctx, ownScopeID, lookupIDs)
}

func (s *countingFanOutStore) EstimateHolderMasses(ctx context.Context, lookupIDs []string) (map[string]int64, error) {
	s.calls.Add(1)
	return s.SupplyChainImpactFanOutStore.EstimateHolderMasses(ctx, lookupIDs)
}

func (s *countingFanOutStore) FindSBOMProductHolderCandidates(ctx context.Context, ownScopeID string, productKeys []string) ([]supplychaincore.SBOMProductHolderCandidate, error) {
	s.calls.Add(1)
	return s.SupplyChainImpactFanOutStore.FindSBOMProductHolderCandidates(ctx, ownScopeID, productKeys)
}

func (s *countingFanOutStore) FindPackageHolderCandidates(ctx context.Context, ownScopeID string, query supplychaincore.PackageHolderQuery) ([]supplychaincore.PackageHolderCandidate, error) {
	s.calls.Add(1)
	return s.SupplyChainImpactFanOutStore.FindPackageHolderCandidates(ctx, ownScopeID, query)
}

func (s *countingFanOutStore) FindRepositoryFindingHolders(ctx context.Context, ownScopeID string, repositoryIDs []string) ([]string, error) {
	s.calls.Add(1)
	return s.SupplyChainImpactFanOutStore.FindRepositoryFindingHolders(ctx, ownScopeID, repositoryIDs)
}

func (s *countingFanOutStore) ReopenHolderDetailed(ctx context.Context, holderScopeID string, origin supplychaincore.FanOutOrigin) (supplychaincore.FanOutReopen, error) {
	s.calls.Add(1)
	return s.SupplyChainImpactFanOutStore.ReopenHolderDetailed(ctx, holderScopeID, origin)
}

func (s *countingFanOutStore) FindHolderScopesByKeyRange(ctx context.Context, ownScopeID string, lookupIDs []string, ranges []supplychaincore.HolderKeyRange) (supplychaincore.HolderKeyRangeRead, error) {
	s.calls.Add(1)
	return s.SupplyChainImpactFanOutStore.FindHolderScopesByKeyRange(ctx, ownScopeID, lookupIDs, ranges)
}

func (s *countingFanOutStore) EstimateHolderRoutingMasses(ctx context.Context, lookupIDs []string) (map[string]int64, error) {
	s.calls.Add(1)
	return s.SupplyChainImpactFanOutStore.EstimateHolderRoutingMasses(ctx, lookupIDs)
}

func (s *countingFanOutStore) FindQueuedHolderScopes(ctx context.Context, holders, stampOut []string) ([]string, error) {
	s.calls.Add(1)
	return s.SupplyChainImpactFanOutStore.FindQueuedHolderScopes(ctx, holders, stampOut)
}

func (s *countingFanOutStore) FindInFlightNonMarkerClaims(ctx context.Context, ownScopeID string) ([]supplychaincore.InFlightClaim, error) {
	s.calls.Add(1)
	return s.SupplyChainImpactFanOutStore.FindInFlightNonMarkerClaims(ctx, ownScopeID)
}

func (s *countingFanOutStore) SnapshotInFlightNonMarkerClaims(ctx context.Context, ownScopeID string) ([]supplychaincore.InFlightClaim, error) {
	s.calls.Add(1)
	return s.SupplyChainImpactFanOutStore.SnapshotInFlightNonMarkerClaims(ctx, ownScopeID)
}

func (s *countingFanOutStore) FindInFlightNonMarkerScopes(ctx context.Context, ownScopeID string) ([]string, error) {
	s.calls.Add(1)
	return s.SupplyChainImpactFanOutStore.FindInFlightNonMarkerScopes(ctx, ownScopeID)
}

func (s *countingFanOutStore) ReopenHolder(ctx context.Context, holderScopeID string, origin supplychaincore.FanOutOrigin) (supplychaincore.FanOutOutcome, error) {
	s.calls.Add(1)
	return s.SupplyChainImpactFanOutStore.ReopenHolder(ctx, holderScopeID, origin)
}

// countingEvidenceLoader counts the cross-scope authorized evidence loads, the
// work a cutover pass exists to avoid.
type countingEvidenceLoader struct {
	supplychaincore.AuthorizedSupplyChainImpactEvidenceLoader
	calls atomic.Int64
}

func (l *countingEvidenceLoader) ListAuthorizedSupplyChainImpactEvidence(
	ctx context.Context,
	intent reducercontract.Intent,
	static supplychaincore.AuthorizedStaticSupplyChainImpactExpansion,
) (supplychaincore.AuthorizedSupplyChainImpactLoad, error) {
	l.calls.Add(1)
	return l.AuthorizedSupplyChainImpactEvidenceLoader.ListAuthorizedSupplyChainImpactEvidence(ctx, intent, static)
}

// passWork is the work one handler pass did, read from port call counts and the
// handler result. None of it depends on host speed.
type passWork struct {
	fanOutCalls     int64
	evidenceLoads   int64
	cutoverMode     float64
	derivedFindings int
}

// instrumentImpactHandler wraps the handler's fan-out and evidence ports with
// counters and returns a reader that takes one pass's work and resets the
// counters.
func instrumentImpactHandler(
	tb testing.TB,
	handler *supplychaincore.SupplyChainImpactHandler,
	store supplyfanout.SupplyChainImpactFanOutStore,
) func(reducercontract.Result) passWork {
	tb.Helper()
	fanOut := &countingFanOutStore{SupplyChainImpactFanOutStore: store}
	loader := &countingEvidenceLoader{AuthorizedSupplyChainImpactEvidenceLoader: handler.AuthorizedEvidenceLoader}
	handler.FanOut = fanOut
	handler.AuthorizedEvidenceLoader = loader
	return func(res reducercontract.Result) passWork {
		return passWork{
			fanOutCalls:     fanOut.calls.Swap(0),
			evidenceLoads:   loader.calls.Swap(0),
			cutoverMode:     res.SubSignals["eval_mode_vuln_intel_cutover"],
			derivedFindings: res.CanonicalWrites,
		}
	}
}
