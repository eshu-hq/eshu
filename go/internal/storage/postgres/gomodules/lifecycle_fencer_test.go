// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gomodules

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/scannercomponent"
	"github.com/eshu-hq/eshu/go/internal/coordinator/reachability"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const (
	lifecycleRepoID     = "repository:r_1234abcd"
	lifecycleCommitOld  = "1111111111111111111111111111111111111111"
	lifecycleCommitNew  = "2222222222222222222222222222222222222222"
	lifecycleEvidenceID = "gen-reach-old"
)

type fakeLifecycleLookup struct {
	mu    sync.Mutex
	calls []string
	read  GoModuleRepositoryRead
	err   error
}

func (f *fakeLifecycleLookup) GetGoModuleRepository(_ context.Context, repositoryID string) (GoModuleRepositoryRead, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, repositoryID)
	return f.read, f.err
}

type fakeLifecyclePages struct {
	mu      sync.Mutex
	filters []scannercomponent.GoModuleRepositoryFilter
	page    scannercomponent.GoModuleRepositoryPage
	err     error
}

func (f *fakeLifecyclePages) ListGoModuleRepositories(
	_ context.Context,
	filter scannercomponent.GoModuleRepositoryFilter,
) (scannercomponent.GoModuleRepositoryPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.filters = append(f.filters, filter)
	return f.page, f.err
}

type fakeLifecycleWriter struct {
	mu     sync.Mutex
	fences [][]scannercomponent.StaleEvidenceFence
	result scannercomponent.StaleEvidenceFenceResult
	err    error
	fn     func([]scannercomponent.StaleEvidenceFence) (scannercomponent.StaleEvidenceFenceResult, error)
}

func (f *fakeLifecycleWriter) FenceStaleGoEvidence(
	_ context.Context,
	fences []scannercomponent.StaleEvidenceFence,
	_ time.Time,
) (scannercomponent.StaleEvidenceFenceResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	copied := append([]scannercomponent.StaleEvidenceFence(nil), fences...)
	f.fences = append(f.fences, copied)
	if f.fn != nil {
		return f.fn(copied)
	}
	return f.result, f.err
}

func TestStaleEvidenceLifecycleFencerRepositoryCases(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)

	t.Run("retracts stale skewed evidence beyond two rotations and observes count", func(t *testing.T) {
		t.Parallel()
		lookup := &fakeLifecycleLookup{
			read: GoModuleRepositoryRead{
				TotalCandidates: 10, // 1 slot -> bound = 2 * 1 * 24h = 48h
				HasGoModule:     true,
				Repository: scannercomponent.GoModuleRepository{
					RepositoryID:         lifecycleRepoID,
					SourceCommitSHA:      lifecycleCommitNew,
					HasGoEvidence:        true,
					EvidenceGenerationID: lifecycleEvidenceID,
					EvidenceCommitSHA:    lifecycleCommitOld,
					EvidenceLeftAt:       now.Add(-49 * time.Hour),
				},
			},
		}
		writer := &fakeLifecycleWriter{
			result: scannercomponent.StaleEvidenceFenceResult{Fenced: 1, HoldersReopened: 3},
		}
		var observed int
		fencer := StaleEvidenceLifecycleFencer{
			Lookup:       lookup,
			Writer:       writer,
			ScanInterval: reachability.DefaultScanInterval,
			Observer:     func(_ context.Context, fenced int) { observed += fenced },
		}

		res, err := fencer.FenceRepository(t.Context(), lifecycleRepoID, now)
		if err != nil {
			t.Fatalf("FenceRepository() error = %v", err)
		}
		if res.Evaluated != 1 || res.FencesRequested != 1 || res.Fenced != 1 || res.HoldersReopened != 3 {
			t.Fatalf("result = %+v, want evaluated=1 requested=1 fenced=1 holders=3", res)
		}
		if observed != 1 {
			t.Fatalf("observed = %d, want 1", observed)
		}
		if len(writer.fences) != 1 || len(writer.fences[0]) != 1 {
			t.Fatalf("writer fences = %+v, want 1 fence", writer.fences)
		}
		gotFence := writer.fences[0][0]
		if gotFence.ScopeID != "go-reachability://"+lifecycleRepoID || gotFence.GenerationID != lifecycleEvidenceID {
			t.Fatalf("fence = %+v, want go-reachability://%s %s", gotFence, lifecycleRepoID, lifecycleEvidenceID)
		}
	})

	t.Run("retracts immediately when retention pruned superseded commit history", func(t *testing.T) {
		t.Parallel()
		lookup := &fakeLifecycleLookup{
			read: GoModuleRepositoryRead{
				TotalCandidates: 1000,
				Repository: scannercomponent.GoModuleRepository{
					RepositoryID:         lifecycleRepoID,
					SourceCommitSHA:      lifecycleCommitNew,
					HasGoEvidence:        true,
					EvidenceGenerationID: lifecycleEvidenceID,
					EvidenceCommitSHA:    lifecycleCommitOld,
					// Zero EvidenceLeftAt with commit skew means retention pruned history.
				},
			},
		}
		writer := &fakeLifecycleWriter{
			result: scannercomponent.StaleEvidenceFenceResult{Fenced: 1, HoldersReopened: 1},
		}
		fencer := StaleEvidenceLifecycleFencer{Lookup: lookup, Writer: writer}

		res, err := fencer.FenceRepository(t.Context(), lifecycleRepoID, now)
		if err != nil {
			t.Fatalf("FenceRepository() error = %v", err)
		}
		if res.HistoryPruned != 1 || res.Fenced != 1 {
			t.Fatalf("result = %+v, want history_pruned=1 fenced=1", res)
		}
	})

	t.Run("skips retraction when skew is within threshold or commit matches", func(t *testing.T) {
		t.Parallel()
		for name, repo := range map[string]scannercomponent.GoModuleRepository{
			"fresh skew within two rotations": {
				RepositoryID:         lifecycleRepoID,
				SourceCommitSHA:      lifecycleCommitNew,
				HasGoEvidence:        true,
				EvidenceGenerationID: lifecycleEvidenceID,
				EvidenceCommitSHA:    lifecycleCommitOld,
				EvidenceLeftAt:       now.Add(-48 * time.Hour), // boundary <= bound
			},
			"matching commit": {
				RepositoryID:         lifecycleRepoID,
				SourceCommitSHA:      lifecycleCommitOld,
				HasGoEvidence:        true,
				EvidenceGenerationID: lifecycleEvidenceID,
				EvidenceCommitSHA:    lifecycleCommitOld,
			},
			"no go evidence": {
				RepositoryID:    lifecycleRepoID,
				SourceCommitSHA: lifecycleCommitNew,
				HasGoEvidence:   false,
			},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				lookup := &fakeLifecycleLookup{read: GoModuleRepositoryRead{TotalCandidates: 10, Repository: repo}}
				writer := &fakeLifecycleWriter{}
				fencer := StaleEvidenceLifecycleFencer{Lookup: lookup, Writer: writer}
				res, err := fencer.FenceRepository(t.Context(), lifecycleRepoID, now)
				if err != nil {
					t.Fatalf("FenceRepository() error = %v", err)
				}
				if res.FencesRequested != 0 || res.Fenced != 0 || len(writer.fences) != 0 {
					t.Fatalf("result = %+v, writer calls = %d, want zero retractions", res, len(writer.fences))
				}
			})
		}
	})

	t.Run("not found, no active generation, and non-canonical id are safe no-ops", func(t *testing.T) {
		t.Parallel()
		for name, tc := range map[string]struct {
			repoID string
			err    error
		}{
			"not found":            {repoID: lifecycleRepoID, err: ErrGoModuleRepositoryNotFound},
			"no active generation": {repoID: lifecycleRepoID, err: ErrGoModuleRepositoryNoActiveGeneration},
			"non-canonical id":     {repoID: "not-a-repo"},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				lookup := &fakeLifecycleLookup{err: tc.err}
				writer := &fakeLifecycleWriter{}
				fencer := StaleEvidenceLifecycleFencer{Lookup: lookup, Writer: writer}
				res, err := fencer.FenceRepository(t.Context(), tc.repoID, now)
				if err != nil {
					t.Fatalf("FenceRepository() error = %v", err)
				}
				if res.Fenced != 0 || len(writer.fences) != 0 {
					t.Fatalf("result = %+v, writer calls = %d, want no-op", res, len(writer.fences))
				}
			})
		}
	})

	t.Run("preserves partial fenced count and invokes observer on write error", func(t *testing.T) {
		t.Parallel()
		writeBoom := errors.New("lock timeout")
		lookup := &fakeLifecycleLookup{
			read: GoModuleRepositoryRead{
				TotalCandidates: 1,
				Repository: scannercomponent.GoModuleRepository{
					RepositoryID:         lifecycleRepoID,
					SourceCommitSHA:      lifecycleCommitNew,
					HasGoEvidence:        true,
					EvidenceGenerationID: lifecycleEvidenceID,
					EvidenceCommitSHA:    lifecycleCommitOld,
				},
			},
		}
		writer := &fakeLifecycleWriter{
			result: scannercomponent.StaleEvidenceFenceResult{Fenced: 1, HoldersReopened: 2},
			err:    writeBoom,
		}
		var observed int
		fencer := StaleEvidenceLifecycleFencer{
			Lookup:   lookup,
			Writer:   writer,
			Observer: func(_ context.Context, fenced int) { observed += fenced },
		}
		res, err := fencer.FenceStaleGoEvidenceForRepository(t.Context(), lifecycleRepoID, now)
		if !errors.Is(err, writeBoom) {
			t.Fatalf("err = %v, want wrapped %v", err, writeBoom)
		}
		if res.Fenced != 1 || res.HoldersReopened != 2 || observed != 1 {
			t.Fatalf("res = %+v observed = %d, want fenced=1 holders=2 observed=1", res, observed)
		}
	})

	t.Run("fails closed without required dependencies", func(t *testing.T) {
		t.Parallel()
		if _, err := (StaleEvidenceLifecycleFencer{}).FenceRepository(t.Context(), lifecycleRepoID, now); err == nil {
			t.Fatal("expected error when Lookup is nil")
		}
		if _, err := (StaleEvidenceLifecycleFencer{Lookup: &fakeLifecycleLookup{}}).FenceRepository(t.Context(), lifecycleRepoID, now); err == nil {
			t.Fatal("expected error when Writer is nil")
		}
		if _, err := (StaleEvidenceLifecycleFencer{}).SweepRotationPage(t.Context(), 0, now); err == nil {
			t.Fatal("expected error when Pages is nil")
		}
		if _, err := (StaleEvidenceLifecycleFencer{Pages: &fakeLifecyclePages{}}).SweepRotationPage(t.Context(), 0, now); err == nil {
			t.Fatal("expected error when Writer is nil")
		}
	})

	t.Run("lookup error and page error propagate wrapped, and sweep retracts stale rows", func(t *testing.T) {
		t.Parallel()
		boom := errors.New("postgres down")
		fencerLookupErr := StaleEvidenceLifecycleFencer{
			Lookup: &fakeLifecycleLookup{err: boom},
			Writer: &fakeLifecycleWriter{},
		}
		if _, err := fencerLookupErr.FenceRepository(t.Context(), lifecycleRepoID, time.Time{}); !errors.Is(err, boom) {
			t.Fatalf("lookup err = %v, want wrapped %v", err, boom)
		}

		fencerPageErr := StaleEvidenceLifecycleFencer{
			Pages:  &fakeLifecyclePages{err: boom},
			Writer: &fakeLifecycleWriter{},
		}
		if _, err := fencerPageErr.SweepRotationPage(t.Context(), -2, now); !errors.Is(err, boom) {
			t.Fatalf("page err = %v, want wrapped %v", err, boom)
		}

		pages := &fakeLifecyclePages{
			page: scannercomponent.GoModuleRepositoryPage{
				SlotCount: 1,
				Repositories: []scannercomponent.GoModuleRepository{{
					RepositoryID:         lifecycleRepoID,
					SourceCommitSHA:      lifecycleCommitNew,
					HasGoEvidence:        true,
					EvidenceGenerationID: lifecycleEvidenceID,
					EvidenceCommitSHA:    lifecycleCommitOld,
					EvidenceLeftAt:       now.Add(-5 * time.Hour),
				}},
			},
		}
		writer := &fakeLifecycleWriter{
			result: scannercomponent.StaleEvidenceFenceResult{Fenced: 1, HoldersReopened: 1},
		}
		// 2h scanInterval -> 2*1*2h = 4h bound -> 5h skew is stale!
		fencerSweep := StaleEvidenceLifecycleFencer{
			Pages:  pages,
			Writer: writer,
		}.WithScanInterval(2 * time.Hour)
		res, err := fencerSweep.SweepRotationPage(t.Context(), -1, now)
		if err != nil {
			t.Fatalf("SweepRotationPage() error = %v", err)
		}
		if res.Fenced != 1 || res.HoldersReopened != 1 {
			t.Fatalf("sweep res = %+v, want fenced=1 holders=1", res)
		}
		if len(pages.filters) != 1 || pages.filters[0].RotationBucket != 0 || pages.filters[0].RunID != "" {
			t.Fatalf("filters = %+v, want bucket=0 RunID=\"\"", pages.filters)
		}
	})
}

func TestStaleEvidenceLifecycleFencerSweepNeverQueriesWorkflowRuns(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	var recordedQueries []string
	queryer := &recordingLifecycleQueryer{
		onQuery: func(query string) {
			recordedQueries = append(recordedQueries, query)
		},
	}
	fencer := NewStaleEvidenceLifecycleFencer(NewStore(queryer)).WithScanInterval(12 * time.Hour)
	if _, err := fencer.SweepRotationPage(t.Context(), 3, now); err != nil {
		t.Fatalf("SweepRotationPage() error = %v", err)
	}
	if len(recordedQueries) == 0 {
		t.Fatal("expected pageQuery to execute")
	}
	for _, query := range recordedQueries {
		lower := strings.ToLower(query)
		for _, forbidden := range []string{"workflow_runs", "workflow_work_items", "workflow_claims"} {
			if strings.Contains(lower, forbidden) {
				t.Fatalf("SweepRotationPage executed forbidden %s query: %s", forbidden, query)
			}
		}
	}
}

func TestStaleEvidenceLifecycleFencerConcurrentIdempotency(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	lookup := &fakeLifecycleLookup{
		read: GoModuleRepositoryRead{
			TotalCandidates: 10,
			Repository: scannercomponent.GoModuleRepository{
				RepositoryID:         lifecycleRepoID,
				SourceCommitSHA:      lifecycleCommitNew,
				HasGoEvidence:        true,
				EvidenceGenerationID: lifecycleEvidenceID,
				EvidenceCommitSHA:    lifecycleCommitOld,
				EvidenceLeftAt:       now.Add(-72 * time.Hour),
			},
		},
	}
	var retracted atomic.Bool
	writer := &fakeLifecycleWriter{
		fn: func([]scannercomponent.StaleEvidenceFence) (scannercomponent.StaleEvidenceFenceResult, error) {
			if retracted.CompareAndSwap(false, true) {
				return scannercomponent.StaleEvidenceFenceResult{Fenced: 1, HoldersReopened: 2}, nil
			}
			// Second concurrent caller loses the CAS pointer predicate and becomes a no-op.
			return scannercomponent.StaleEvidenceFenceResult{}, nil
		},
	}
	var observedTotal atomic.Int64
	fencer := StaleEvidenceLifecycleFencer{
		Lookup:   lookup,
		Writer:   writer,
		Observer: func(_ context.Context, fenced int) { observedTotal.Add(int64(fenced)) },
	}

	const workers = 8
	var wg sync.WaitGroup
	var totalFenced atomic.Int64
	errs := make(chan error, workers)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := fencer.FenceRepository(t.Context(), lifecycleRepoID, now)
			if err != nil {
				errs <- err
				return
			}
			totalFenced.Add(int64(res.Fenced))
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent FenceRepository() error = %v", err)
	}
	if totalFenced.Load() != 1 || observedTotal.Load() != 1 {
		t.Fatalf("totalFenced=%d observedTotal=%d, want 1 and 1", totalFenced.Load(), observedTotal.Load())
	}
}

func TestStaleEvidenceCatchUpBucketWallClockProgressionAndPhaseOffset(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	interval := 15 * time.Minute
	b0 := StaleEvidenceCatchUpBucket(base, interval, 0)
	b1 := StaleEvidenceCatchUpBucket(base.Add(interval), interval, 0)
	b0Restart := StaleEvidenceCatchUpBucket(base, interval, 0)
	if b0 <= 0 || b0 != b0Restart || b1 != b0+1 {
		t.Fatalf("buckets = (%d, %d, restart=%d), want positive, restart-stable, and +1 per interval", b0, b1, b0Restart)
	}
	// Phase-offset caller (projector) advances monotonically by +997 and visits
	// a distinct slot across typical fleet sizes.
	projB0 := StaleEvidenceCatchUpBucket(base, interval, 997)
	if projB0 != b0+997 {
		t.Fatalf("projector bucket = %d, want %d (b0 + 997)", projB0, b0+997)
	}
	for _, slotCount := range []int64{2, 4, 8, 16, 100} {
		if b0%slotCount == projB0%slotCount {
			t.Fatalf("slotCount=%d collided between offset 0 (%d) and offset 997 (%d)", slotCount, b0, projB0)
		}
	}
	// Non-positive interval falls back safely to 15m default.
	if got := StaleEvidenceCatchUpBucket(base, 0, 0); got != b0 {
		t.Fatalf("zero-interval fallback = %d, want %d", got, b0)
	}
}

type recordingLifecycleQueryer struct {
	onQuery func(string)
}

func (q *recordingLifecycleQueryer) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	if q.onQuery != nil {
		q.onQuery(query)
	}
	return &emptyLifecycleRows{}, nil
}

type emptyLifecycleRows struct{}

func (*emptyLifecycleRows) Next() bool        { return false }
func (*emptyLifecycleRows) Scan(...any) error { return nil }
func (*emptyLifecycleRows) Err() error        { return nil }
func (*emptyLifecycleRows) Close() error      { return nil }
