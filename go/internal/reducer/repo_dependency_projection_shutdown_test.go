// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/sharedintent"
)

// #6747 shape A. The Ifa determinism matrix stops the pre-maintenance reducer
// with SIGTERM; when that cancellation lands after the repo-dependency
// partition lease claim, the old runner reported a 5m lease quarantine
// ("list pending repo dependency intents: context canceled") and never
// released the lease. The next reducer process carries a different
// process-unique lease owner, so its claim was refused silently for the whole
// TTL and the post-maintenance drain timed out with repo_dependency intents
// nonterminal (runs 35165747820 and 35200501470). Shutdown is not a partition
// fault: the lease must be released through a context that outlives the
// cancellation, and the refused claim must be visible to an operator.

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

func TestRepoDependencyProjectionRunnerReleasesLeaseOnShutdownCancel(t *testing.T) {
	t.Parallel()

	runner := validRepoDependencyQuarantineRunner(t)
	leases := &shutdownRecordingRepoDependencyLeaseManager{claimed: true}
	runner.LeaseManager = leases
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runner.IntentReader = cancelingRepoDependencyIntentReader{inner: runner.IntentReader, cancel: cancel}

	_, err := runner.processOnce(ctx, time.Now().UTC())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("processOnce() error = %v, want the shutdown cancellation", err)
	}
	var quarantineErr *repoDependencyLeaseQuarantineError
	if errors.As(err, &quarantineErr) {
		t.Fatalf("processOnce() error = %v: a shutdown must not quarantine the partition lease", err)
	}
	releases := leases.releases()
	if len(releases) != 1 {
		t.Fatalf("lease releases after shutdown cancel = %d, want 1 (the lease must not outlive the process for its TTL)", len(releases))
	}
	if releases[0] != nil {
		t.Fatalf("release ran under a context with err %v; it must use a context that survives the shutdown cancellation", releases[0])
	}
}

func TestRepoDependencyProjectionRunnerRunSerialStopsCleanlyOnShutdown(t *testing.T) {
	t.Parallel()

	runner := validRepoDependencyQuarantineRunner(t)
	leases := &shutdownRecordingRepoDependencyLeaseManager{claimed: true}
	runner.LeaseManager = leases
	var logs bytes.Buffer
	runner.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runner.IntentReader = cancelingRepoDependencyIntentReader{inner: runner.IntentReader, cancel: cancel}

	if err := runner.runSerial(ctx); err != nil {
		t.Fatalf("runSerial() error = %v, want nil on shutdown", err)
	}
	if got := len(leases.releases()); got != 1 {
		t.Fatalf("lease releases across shutdown = %d, want 1", got)
	}
	if strings.Contains(logs.String(), "repo dependency projection cycle failed") {
		t.Fatalf("shutdown was reported as a cycle failure (and a quarantine):\n%s", logs.String())
	}
}

// The prompt release is limited to phases that cannot have mutated anything.
// Once the acceptance-unit gate has opened, a cancelled cycle may have left
// an in-flight graph write or an ambiguous Postgres commit behind, and the
// safety proof (evidence-5122-repo-dependency-safety-proof.md) reserves the
// lease TTL for exactly that case, so shutdown there keeps the quarantine.
func TestRepoDependencyProjectionRunnerKeepsQuarantineWhenShutdownOverlapsAcceptanceUnit(t *testing.T) {
	t.Parallel()

	runner := validRepoDependencyQuarantineRunner(t)
	leases := &shutdownRecordingRepoDependencyLeaseManager{claimed: true}
	runner.LeaseManager = leases
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runner.AcceptanceUnitGate = cancelingRepoDependencyAcceptanceUnitGate{cancel: cancel}

	_, err := runner.processOnce(ctx, time.Now().UTC())
	var quarantineErr *repoDependencyLeaseQuarantineError
	if !errors.As(err, &quarantineErr) {
		t.Fatalf("processOnce() error = %v, want a lease quarantine: the gate may have begun mutation", err)
	}
	if got := len(leases.releases()); got != 0 {
		t.Fatalf("lease releases after a cancelled acceptance-unit gate = %d, want 0 (the TTL is the quiescence window)", got)
	}

	var logs bytes.Buffer
	runner.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	runner.AcceptanceUnitGate = cancelingRepoDependencyAcceptanceUnitGate{cancel: cancel2}
	if err := runner.runSerial(ctx2); err != nil {
		t.Fatalf("runSerial() error = %v, want nil on shutdown", err)
	}
	if !strings.Contains(logs.String(), `"lease_quarantined":true`) {
		t.Fatalf("a quarantine taken at shutdown must still be recorded for the operator:\n%s", logs.String())
	}
}

// The nil-gate exit sits after selection, so a shutdown that lands there
// has not mutated anything either and must release like its neighbours.
func TestRepoDependencyProjectionRunnerReleasesLeaseWhenShutdownHitsMissingGate(t *testing.T) {
	t.Parallel()

	runner := validRepoDependencyQuarantineRunner(t)
	leases := &shutdownRecordingRepoDependencyLeaseManager{claimed: true}
	runner.LeaseManager = leases
	runner.AcceptanceUnitGate = nil
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runner.IntentReader = cancelThenListRepoDependencyIntentReader{inner: runner.IntentReader, cancel: cancel}

	_, err := runner.processOnce(ctx, time.Now().UTC())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("processOnce() error = %v, want the shutdown cancellation", err)
	}
	if got := len(leases.releases()); got != 1 {
		t.Fatalf("lease releases after shutdown at the missing-gate exit = %d, want 1", got)
	}
}

// A refused claim used to return an empty cycle with no signal at all. An
// operator watching a stalled repo_dependency drain needs the reason on the
// runner's own log, once per contention episode rather than once per poll.
func TestRepoDependencyProjectionRunnerLogsContendedPartitionLease(t *testing.T) {
	t.Parallel()

	runner := validRepoDependencyQuarantineRunner(t)
	leases := &shutdownRecordingRepoDependencyLeaseManager{claimed: false}
	runner.LeaseManager = leases
	var logs bytes.Buffer
	runner.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	runner.Config.PollInterval = time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	waits := 0
	runner.Wait = func(ctx context.Context, _ time.Duration) error {
		waits++
		if waits >= 3 {
			cancel()
		}
		return ctx.Err()
	}

	if err := runner.runSerial(ctx); err != nil {
		t.Fatalf("runSerial() error = %v, want nil", err)
	}
	if got := leases.claimCount(); got < 3 {
		t.Fatalf("claims = %d, want at least 3 refused claims before the test stopped the runner", got)
	}
	const want = "repo dependency partition lease held by another owner"
	if got := strings.Count(logs.String(), want); got != 1 {
		t.Fatalf("contended-lease log lines = %d, want exactly 1 per contention episode:\n%s", got, logs.String())
	}
	for _, key := range []string{`"partition_id"`, `"partition_count"`, `"lease_owner"`} {
		if !strings.Contains(logs.String(), key) {
			t.Fatalf("contended-lease log must carry %s:\n%s", key, logs.String())
		}
	}
}

var errAmbiguousRepoDependencyClaim = errors.New("claim response lost after commit")

// #12508: a claim can commit in Postgres yet still report an error to the
// client (the store returns granted with a rows.Err, and a connection lost
// after commit reports only the error). Treating such an error as "never
// claimed" strands the lease until its TTL: an idle shard worker poll
// claiming during shutdown then exits holding a second live lease beside
// the quarantined fault lease. Every claim error must release.
func TestRepoDependencyProjectionRunnerReleasesAmbiguousClaimOnError(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		granted bool
	}{
		{name: "claim reports granted with error", granted: true},
		{name: "claim reports refused with error", granted: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			runner := validRepoDependencyQuarantineRunner(t)
			leases := &shutdownRecordingRepoDependencyLeaseManager{
				claimed:  tc.granted,
				claimErr: errAmbiguousRepoDependencyClaim,
			}
			runner.LeaseManager = leases

			_, err := runner.processOnce(context.Background(), time.Now().UTC())
			if !errors.Is(err, errAmbiguousRepoDependencyClaim) {
				t.Fatalf("processOnce() error = %v, want the claim error", err)
			}
			if errors.Is(err, errRepoDependencyShutdown) {
				t.Fatalf("processOnce() error = %v: a live parent must not read as shutdown", err)
			}
			var quarantineErr *repoDependencyLeaseQuarantineError
			if errors.As(err, &quarantineErr) {
				t.Fatalf("processOnce() error = %v: a claim error must not quarantine", err)
			}
			releases := leases.releases()
			if len(releases) != 1 {
				t.Fatalf("lease releases after ambiguous claim error = %d, want 1 (a committed claim must not outlive the worker)", len(releases))
			}
			if releases[0] != nil {
				t.Fatalf("release ran under a context with err %v; it must survive shutdown", releases[0])
			}
		})
	}
}

// cancelingRepoDependencyLeaseManager cancels the runner while its claim is in
// flight and then reports the claim as failed.
type cancelingRepoDependencyLeaseManager struct {
	*shutdownRecordingRepoDependencyLeaseManager
	cancel context.CancelFunc
}

func (m cancelingRepoDependencyLeaseManager) ClaimPartitionLease(
	ctx context.Context, domain string, partitionID, partitionCount int, owner string, ttl time.Duration,
) (bool, error) {
	m.cancel()
	return m.shutdownRecordingRepoDependencyLeaseManager.ClaimPartitionLease(
		ctx, domain, partitionID, partitionCount, owner, ttl)
}

// A claim that fails while shutdown arrives must release and report both the
// shutdown and the claim error, so neither classification is lost.
func TestRepoDependencyProjectionRunnerReleasesClaimErrorOnShutdown(t *testing.T) {
	t.Parallel()

	runner := validRepoDependencyQuarantineRunner(t)
	recorder := &shutdownRecordingRepoDependencyLeaseManager{claimErr: errAmbiguousRepoDependencyClaim}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runner.LeaseManager = cancelingRepoDependencyLeaseManager{recorder, cancel}

	_, err := runner.processOnce(ctx, time.Now().UTC())
	if !errors.Is(err, errRepoDependencyShutdown) || !errors.Is(err, context.Canceled) {
		t.Fatalf("processOnce() error = %v, want the shutdown cancellation", err)
	}
	if !errors.Is(err, errAmbiguousRepoDependencyClaim) {
		t.Fatalf("processOnce() error = %v, want the claim error kept", err)
	}
	if got := len(recorder.releases()); got != 1 {
		t.Fatalf("lease releases after claim error at shutdown = %d, want 1", got)
	}
}

// A cycle that starts after shutdown has nothing to claim: claiming would only
// spend the claim and release budgets on the way out.
func TestRepoDependencyProjectionRunnerDoesNotClaimAfterShutdown(t *testing.T) {
	t.Parallel()

	runner := validRepoDependencyQuarantineRunner(t)
	leases := &shutdownRecordingRepoDependencyLeaseManager{claimed: true}
	runner.LeaseManager = leases
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := runner.processOnce(ctx, time.Now().UTC())
	if !errors.Is(err, errRepoDependencyShutdown) || !errors.Is(err, context.Canceled) {
		t.Fatalf("processOnce() error = %v, want the shutdown cancellation", err)
	}
	if leases.claims != 0 || len(leases.releases()) != 0 {
		t.Fatalf("claims = %d, releases = %d after shutdown, want 0 and 0", leases.claims, len(leases.releases()))
	}
}

// lateCommitRepoDependencyLeaseManager models a claim whose Postgres commit
// lands after a cancelled client stops waiting: the claim checks its context
// at a test-controlled point, and commitLate applies the abandoned commit.
type lateCommitRepoDependencyLeaseManager struct {
	mu          sync.Mutex
	held        bool
	abandoned   bool
	releases    int
	startedOnce sync.Once
	started     chan struct{}
	proceed     chan struct{}
}

func newLateCommitRepoDependencyLeaseManager() *lateCommitRepoDependencyLeaseManager {
	return &lateCommitRepoDependencyLeaseManager{
		started: make(chan struct{}),
		proceed: make(chan struct{}),
	}
}

func (m *lateCommitRepoDependencyLeaseManager) ClaimPartitionLease(
	ctx context.Context, _ string, _, _ int, _ string, _ time.Duration,
) (bool, error) {
	m.startedOnce.Do(func() { close(m.started) })
	<-m.proceed
	select {
	case <-ctx.Done():
		m.mu.Lock()
		m.abandoned = true
		m.mu.Unlock()
		return false, ctx.Err()
	default:
	}
	m.mu.Lock()
	m.held = true
	m.mu.Unlock()
	return true, nil
}

func (m *lateCommitRepoDependencyLeaseManager) ReleasePartitionLease(
	context.Context, string, int, int, string,
) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.releases++
	m.held = false
	return nil
}

func (m *lateCommitRepoDependencyLeaseManager) commitLate() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.abandoned {
		m.held = true
	}
}

func (m *lateCommitRepoDependencyLeaseManager) leaseHeld() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.held
}

func (m *lateCommitRepoDependencyLeaseManager) releaseCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.releases
}

// #12508 late-commit shape, seen live as a second lease appearing after the
// runner stopped: releasing after an abandoned claim is not enough, because
// the abandoned commit can land after the release. The claim itself must
// finish with a definitive outcome even when shutdown cancels the parent.
func TestRepoDependencyProjectionRunnerClaimOutlivesShutdownCancel(t *testing.T) {
	t.Parallel()

	runner := validRepoDependencyQuarantineRunner(t)
	leases := newLateCommitRepoDependencyLeaseManager()
	runner.LeaseManager = leases
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runner.IntentReader = cancelingRepoDependencyIntentReader{inner: runner.IntentReader, cancel: cancel}

	done := make(chan error, 1)
	go func() {
		_, err := runner.processOnce(ctx, time.Now().UTC())
		done <- err
	}()
	<-leases.started
	cancel()
	close(leases.proceed)
	err := <-done
	leases.commitLate()

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("processOnce() error = %v, want the shutdown cancellation", err)
	}
	if leases.leaseHeld() {
		t.Fatal("lease held after shutdown: a late claim commit landed after the release")
	}
	if got := leases.releaseCount(); got != 1 {
		t.Fatalf("lease releases = %d, want 1", got)
	}
}
