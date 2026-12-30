// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dependency

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/sharedintent"
)

// Fakes for the repo-dependency shutdown and lease-heartbeat tests (#6747
// shape A, #12508): readers and a gate that cancel the runner mid-cycle, and a
// lease manager that records the context each release ran under.

// cancelingRepoDependencyIntentReader cancels the runner's parent context on
// the first pending-intent list and reports that cancellation, the same
// interruption point the pre-drain reducer logged.
type cancelingRepoDependencyIntentReader struct {
	inner  RepoDependencyProjectionIntentReader
	cancel context.CancelFunc
}

func (r cancelingRepoDependencyIntentReader) ListPendingDomainIntents(
	ctx context.Context, _ string, _ int,
) ([]sharedintent.Row, error) {
	r.cancel()
	<-ctx.Done()
	return nil, ctx.Err()
}

func (r cancelingRepoDependencyIntentReader) ListAcceptanceUnitDomainIntents(
	ctx context.Context, acceptanceUnitID, domain string, limit int,
) ([]sharedintent.Row, error) {
	return r.inner.ListAcceptanceUnitDomainIntents(ctx, acceptanceUnitID, domain, limit)
}

func (r cancelingRepoDependencyIntentReader) MarkIntentsCompleted(
	ctx context.Context, intentIDs []string, completedAt time.Time,
) (int64, error) {
	return r.inner.MarkIntentsCompleted(ctx, intentIDs, completedAt)
}

// cancelThenListRepoDependencyIntentReader cancels the parent context during
// selection but still returns the pending rows, so the cycle reaches the
// phase after selection with a cancelled context.
type cancelThenListRepoDependencyIntentReader struct {
	inner  RepoDependencyProjectionIntentReader
	cancel context.CancelFunc
}

func (r cancelThenListRepoDependencyIntentReader) ListPendingDomainIntents(
	ctx context.Context, domain string, limit int,
) ([]sharedintent.Row, error) {
	r.cancel()
	return r.inner.ListPendingDomainIntents(ctx, domain, limit)
}

func (r cancelThenListRepoDependencyIntentReader) ListAcceptanceUnitDomainIntents(
	ctx context.Context, acceptanceUnitID, domain string, limit int,
) ([]sharedintent.Row, error) {
	return r.inner.ListAcceptanceUnitDomainIntents(ctx, acceptanceUnitID, domain, limit)
}

func (r cancelThenListRepoDependencyIntentReader) MarkIntentsCompleted(
	ctx context.Context, intentIDs []string, completedAt time.Time,
) (int64, error) {
	return r.inner.MarkIntentsCompleted(ctx, intentIDs, completedAt)
}

// cancelingRepoDependencyAcceptanceUnitGate models a SIGTERM that overlaps
// the acceptance-unit transaction: the parent is cancelled after the gate
// opened and the commit outcome comes back unknown.
type cancelingRepoDependencyAcceptanceUnitGate struct {
	cancel context.CancelFunc
}

func (g cancelingRepoDependencyAcceptanceUnitGate) WithAcceptanceUnit(
	context.Context, RepoDependencyAcceptanceUnitGateKey,
	func(context.Context, RepoDependencyProjectionIntentReader) error,
) (bool, error) {
	g.cancel()
	return true, errors.New("commit repo dependency acceptance-unit gate: context canceled")
}

// shutdownRecordingRepoDependencyLeaseManager records the context state each
// release ran under, so a release attempted through the already-cancelled
// parent context (which Postgres would reject) is distinguishable from one
// that can actually reach the database.
type shutdownRecordingRepoDependencyLeaseManager struct {
	mu             sync.Mutex
	claimed        bool
	claimErr       error
	claims         int
	releaseCtxErrs []error
}

func (m *shutdownRecordingRepoDependencyLeaseManager) ClaimPartitionLease(
	context.Context, string, int, int, string, time.Duration,
) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.claims++
	return m.claimed, m.claimErr
}

func (m *shutdownRecordingRepoDependencyLeaseManager) ReleasePartitionLease(
	ctx context.Context, _ string, _, _ int, _ string,
) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.releaseCtxErrs = append(m.releaseCtxErrs, ctx.Err())
	return nil
}

func (m *shutdownRecordingRepoDependencyLeaseManager) releases() []error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]error(nil), m.releaseCtxErrs...)
}

func (m *shutdownRecordingRepoDependencyLeaseManager) claimCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.claims
}
