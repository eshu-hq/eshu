// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphowner

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"runtime"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type stubCloudSecurityFindingTarget struct {
	order         *[]string
	archivedCalls [][]secfinding.DetectorArchivedSummary
}

func (s *stubCloudSecurityFindingTarget) WriteCloudSecurityFindings(_ context.Context, _ []secfinding.Row, _, _ string) error {
	return nil
}

func (s *stubCloudSecurityFindingTarget) RetractSourceRecords(_ context.Context, _, _ []string, _, _ string, _ []string) error {
	return nil
}

func (s *stubCloudSecurityFindingTarget) ListScopeSourceServices(_ context.Context, _, _ []string) ([]string, error) {
	return []string{"guardduty"}, nil
}

func (s *stubCloudSecurityFindingTarget) WriteVulnerabilityPostures(_ context.Context, _ []secfinding.PostureRow, _, _ string) error {
	return nil
}

func (s *stubCloudSecurityFindingTarget) RetractVulnerabilityPostures(_ context.Context, _ []string, _ string, _ []string) error {
	return nil
}

func (s *stubCloudSecurityFindingTarget) WriteTrustedAdvisorChecks(_ context.Context, _ []secfinding.TrustedAdvisorCheckRow, _, _ string) error {
	return nil
}

func (s *stubCloudSecurityFindingTarget) RetractTrustedAdvisorChecks(_ context.Context, _ []string, _ string, _ []string) error {
	return nil
}

func (s *stubCloudSecurityFindingTarget) WriteGuardDutyDetectorArchivedSummaries(_ context.Context, rows []secfinding.DetectorArchivedSummary) error {
	if s.order != nil {
		*s.order = append(*s.order, "write")
	}
	s.archivedCalls = append(s.archivedCalls, rows)
	return nil
}

func TestCloudSecurityFindingLockedWriterSerializesDetectorArchivedWrites(t *testing.T) {
	t.Parallel()

	beginner := &fakeChunkBeginner{}
	store := &fakeLockOnlyStore{}
	var order []string
	gate := &LockOnlyGate{
		database: beginner,
		store:    &orderRecordingLockOnlyStore{inner: store, order: &order},
	}
	target := &stubCloudSecurityFindingTarget{order: &order}
	writer := NewCloudSecurityFindingLockedWriter(gate, target)

	detUID := "aws:123456789012:us-east-1:aws_guardduty_detector:det-1"
	if err := writer.WriteGuardDutyDetectorArchivedSummaries(context.Background(), []secfinding.DetectorArchivedSummary{
		{DetectorUID: detUID, GenerationID: "gen-1", ArchivedFindingCount: 4},
	}); err != nil {
		t.Fatalf("WriteGuardDutyDetectorArchivedSummaries() error = %v", err)
	}
	if !reflect.DeepEqual(order, []string{"lock", "write"}) {
		t.Fatalf("order = %v, want [lock write]", order)
	}
	if len(store.calls) != 1 || !reflect.DeepEqual(store.calls[0], []string{detUID}) {
		t.Fatalf("locked uids = %v, want [[%s]]", store.calls, detUID)
	}
	if len(target.archivedCalls) != 1 || len(target.archivedCalls[0]) != 1 || target.archivedCalls[0][0].ArchivedFindingCount != 4 {
		t.Fatalf("archivedCalls = %+v, want 1 call with count=4", target.archivedCalls)
	}
}

func TestCloudSecurityFindingLockedWriterDeduplicatesSameUIDToNewestSummary(t *testing.T) {
	t.Parallel()

	detUID := "aws:123456789012:us-east-1:aws_guardduty_detector:det-dedup"
	t1 := time.Date(2026, 4, 15, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(5 * time.Minute)
	staleToken := secfinding.DetectorArchivedSummary{
		DetectorUID:          detUID,
		GenerationID:         "gen-999",
		FencingToken:         1,
		ObservedAt:           t2,
		ArchivedFindingCount: 1,
	}
	olderObs := secfinding.DetectorArchivedSummary{
		DetectorUID:          detUID,
		GenerationID:         "gen-001",
		FencingToken:         2,
		ObservedAt:           t1,
		ArchivedFindingCount: 2,
	}
	newer := secfinding.DetectorArchivedSummary{
		DetectorUID:          detUID,
		GenerationID:         "gen-002",
		FencingToken:         2,
		ObservedAt:           t2,
		ArchivedFindingCount: 9,
	}

	for name, input := range map[string][]secfinding.DetectorArchivedSummary{
		"stale_older_newer": {staleToken, olderObs, newer},
		"newer_older_stale": {newer, olderObs, staleToken},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			gate := &LockOnlyGate{
				database: &fakeChunkBeginner{},
				store:    &fakeLockOnlyStore{},
			}
			target := &stubCloudSecurityFindingTarget{}
			writer := NewCloudSecurityFindingLockedWriter(gate, target)

			if err := writer.WriteGuardDutyDetectorArchivedSummaries(context.Background(), input); err != nil {
				t.Fatalf("WriteGuardDutyDetectorArchivedSummaries() error = %v", err)
			}
			if len(target.archivedCalls) != 1 || len(target.archivedCalls[0]) != 1 {
				t.Fatalf("archivedCalls = %+v, want 1 call with 1 deduplicated summary", target.archivedCalls)
			}
			got := target.archivedCalls[0][0]
			if got.FencingToken != 2 || !got.ObservedAt.Equal(t2) || got.GenerationID != "gen-002" || got.ArchivedFindingCount != 9 {
				t.Fatalf("winning summary = %+v, want token=2 obs=%v gen-002 count=9", got, t2)
			}
		})
	}
}

type detectorAdvisoryLockTx struct {
	store      *detectorAdvisoryLockStore
	once       sync.Once
	lockedUIDs []string
	lockedMus  []*sync.Mutex
	committed  atomic.Bool
	rolledBack atomic.Bool
}

func (tx *detectorAdvisoryLockTx) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, nil
}

func (tx *detectorAdvisoryLockTx) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, nil
}

func (tx *detectorAdvisoryLockTx) Commit() error { tx.release(); tx.committed.Store(true); return nil }

func (tx *detectorAdvisoryLockTx) Rollback() error {
	tx.release()
	tx.rolledBack.Store(true)
	return nil
}

func (tx *detectorAdvisoryLockTx) release() {
	tx.once.Do(func() {
		tx.store.stateMu.Lock()
		for _, uid := range tx.lockedUIDs {
			delete(tx.store.held, uid)
		}
		tx.store.stateMu.Unlock()
		for i := len(tx.lockedMus) - 1; i >= 0; i-- {
			tx.lockedMus[i].Unlock()
		}
	})
}

type detectorAdvisoryLockStore struct {
	mu       sync.Mutex
	uidLocks map[string]*sync.Mutex
	txs      []*detectorAdvisoryLockTx

	stateMu sync.Mutex
	held    map[string]*detectorAdvisoryLockTx
}

func newDetectorAdvisoryLockStore() *detectorAdvisoryLockStore {
	return &detectorAdvisoryLockStore{
		uidLocks: make(map[string]*sync.Mutex),
		held:     make(map[string]*detectorAdvisoryLockTx),
	}
}

func (s *detectorAdvisoryLockStore) Begin(context.Context) (db.Transaction, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx := &detectorAdvisoryLockTx{store: s}
	s.txs = append(s.txs, tx)
	return tx, nil
}

func (s *detectorAdvisoryLockStore) LockUIDs(_ context.Context, rawTx db.ExecQueryer, uids []string) error {
	tx, ok := rawTx.(*detectorAdvisoryLockTx)
	if !ok {
		return fmt.Errorf("unexpected tx type %T", rawTx)
	}
	unique := make([]string, 0, len(uids))
	seen := make(map[string]struct{}, len(uids))
	for _, uid := range uids {
		if _, dup := seen[uid]; dup {
			continue
		}
		seen[uid] = struct{}{}
		unique = append(unique, uid)
	}
	sort.Strings(unique)

	mus := make([]*sync.Mutex, len(unique))
	s.mu.Lock()
	for i, uid := range unique {
		m, exists := s.uidLocks[uid]
		if !exists {
			m = &sync.Mutex{}
			s.uidLocks[uid] = m
		}
		mus[i] = m
	}
	s.mu.Unlock()

	for i, m := range mus {
		m.Lock()
		tx.lockedUIDs = append(tx.lockedUIDs, unique[i])
		tx.lockedMus = append(tx.lockedMus, m)
	}

	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	for _, uid := range unique {
		if _, already := s.held[uid]; already {
			return fmt.Errorf("uid %q already held concurrently", uid)
		}
		s.held[uid] = tx
	}
	return nil
}

func (s *detectorAdvisoryLockStore) isLocked(uid string) bool {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	_, ok := s.held[uid]
	return ok
}

func (s *detectorAdvisoryLockStore) heldCount() int {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return len(s.held)
}

type concurrentCheckingFindingTarget struct {
	stubCloudSecurityFindingTarget
	locks    *detectorAdvisoryLockStore
	uidIndex map[string]int

	// Intentionally unguarded per-UID slots: only LockOnlyGate's per-UID
	// advisory locks synchronize access to slot[i], so any overlapping write
	// on the same UID fails immediately under -race and via maxSlot[i] > 1.
	inFlightSlots []int
	maxSlots      []int

	mu                 sync.Mutex
	unlockedViolations int
	overlapViolations  int
	recordedBatches    [][]secfinding.DetectorArchivedSummary
}

func (c *concurrentCheckingFindingTarget) WriteGuardDutyDetectorArchivedSummaries(_ context.Context, rows []secfinding.DetectorArchivedSummary) error {
	for _, row := range rows {
		if !c.locks.isLocked(row.DetectorUID) {
			c.mu.Lock()
			c.unlockedViolations++
			c.mu.Unlock()
		}
		idx := c.uidIndex[row.DetectorUID]
		c.inFlightSlots[idx]++
		if c.inFlightSlots[idx] > c.maxSlots[idx] {
			c.maxSlots[idx] = c.inFlightSlots[idx]
		}
		if c.inFlightSlots[idx] > 1 {
			c.mu.Lock()
			c.overlapViolations++
			c.mu.Unlock()
		}
	}

	runtime.Gosched()
	time.Sleep(100 * time.Microsecond)

	for _, row := range rows {
		idx := c.uidIndex[row.DetectorUID]
		c.inFlightSlots[idx]--
	}

	c.mu.Lock()
	c.recordedBatches = append(c.recordedBatches, slices.Clone(rows))
	c.mu.Unlock()
	return nil
}

func TestCloudSecurityFindingLockedWriterConcurrentOverlappingDetectorUIDs(t *testing.T) {
	t.Parallel()

	const (
		detA    = "aws:123456789012:us-east-1:aws_guardduty_detector:det-a"
		detB    = "aws:123456789012:us-east-1:aws_guardduty_detector:det-b"
		detC    = "aws:123456789012:us-east-1:aws_guardduty_detector:det-c"
		workers = 8
		iters   = 6
	)

	subsets := [][]string{
		{detA, detB},
		{detB, detC},
		{detC, detA},
		{detA, detB, detC},
	}

	type expectedBatch struct {
		uids         []string
		fencingToken int64
		observedAt   time.Time
		count        int64
	}
	type workItem struct {
		genID string
		rows  []secfinding.DetectorArchivedSummary
	}

	baseTime := time.Date(2026, 4, 15, 10, 0, 0, 0, time.UTC)
	expectedByGen := make(map[string]expectedBatch, workers*iters)
	workerBatches := make([][]workItem, workers)
	for w := range workers {
		workerBatches[w] = make([]workItem, 0, iters)
		for iter := range iters {
			subset := slices.Clone(subsets[(w+iter)%len(subsets)])
			sort.Strings(subset)
			winToken := int64(w*10 + iter + 10)
			winObs := baseTime.Add(time.Duration(w*10+iter) * time.Minute)
			winGen := fmt.Sprintf("gen-w%02d-i%02d", w, iter)
			winCount := int64(1000 + w*100 + iter)

			rows := make([]secfinding.DetectorArchivedSummary, 0, len(subset)*3)
			for _, uid := range subset {
				staleToken := secfinding.DetectorArchivedSummary{
					DetectorUID:          uid,
					GenerationID:         "gen-zzz",
					FencingToken:         winToken - 1,
					ObservedAt:           winObs.Add(time.Hour),
					ArchivedFindingCount: 1,
				}
				olderObs := secfinding.DetectorArchivedSummary{
					DetectorUID:          uid,
					GenerationID:         winGen,
					FencingToken:         winToken,
					ObservedAt:           winObs.Add(-time.Minute),
					ArchivedFindingCount: 2,
				}
				winner := secfinding.DetectorArchivedSummary{
					DetectorUID:          uid,
					GenerationID:         winGen,
					FencingToken:         winToken,
					ObservedAt:           winObs,
					ArchivedFindingCount: winCount,
				}
				if (w+iter)%2 == 0 {
					rows = append(rows, staleToken, olderObs, winner)
				} else {
					rows = append(rows, winner, olderObs, staleToken)
				}
			}
			expectedByGen[winGen] = expectedBatch{
				uids:         subset,
				fencingToken: winToken,
				observedAt:   winObs,
				count:        winCount,
			}
			workerBatches[w] = append(workerBatches[w], workItem{genID: winGen, rows: rows})
		}
	}

	lockStore := newDetectorAdvisoryLockStore()
	gate := &LockOnlyGate{database: lockStore, store: lockStore}
	allUIDs := []string{detA, detB, detC}
	uidIndex := map[string]int{detA: 0, detB: 1, detC: 2}
	target := &concurrentCheckingFindingTarget{
		locks:         lockStore,
		uidIndex:      uidIndex,
		inFlightSlots: make([]int, len(allUIDs)),
		maxSlots:      make([]int, len(allUIDs)),
	}
	writer := NewCloudSecurityFindingLockedWriter(gate, target)

	start := make(chan struct{})
	errCh := make(chan error, workers*iters)
	var wg sync.WaitGroup
	for w := range workers {
		wg.Add(1)
		go func(items []workItem) {
			defer wg.Done()
			<-start
			for _, item := range items {
				if err := writer.WriteGuardDutyDetectorArchivedSummaries(context.Background(), item.rows); err != nil {
					errCh <- fmt.Errorf("%s: %w", item.genID, err)
					return
				}
			}
		}(workerBatches[w])
	}
	close(start)
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("concurrent WriteGuardDutyDetectorArchivedSummaries() error = %v", err)
	}
	if target.unlockedViolations != 0 {
		t.Fatalf("unlockedViolations = %d, want 0 (every write must execute under LockOnlyGate)", target.unlockedViolations)
	}
	if target.overlapViolations != 0 {
		t.Fatalf("overlapViolations = %d, want 0 (overlapping detector UIDs must serialize cleanly)", target.overlapViolations)
	}
	for _, uid := range allUIDs {
		idx := uidIndex[uid]
		if got := target.maxSlots[idx]; got != 1 {
			t.Fatalf("maxInFlight[%q] = %d, want 1", uid, got)
		}
		if got := target.inFlightSlots[idx]; got != 0 {
			t.Fatalf("inFlight[%q] after completion = %d, want 0", uid, got)
		}
	}
	if held := lockStore.heldCount(); held != 0 {
		t.Fatalf("held locks after completion = %d, want 0", held)
	}
	if len(lockStore.txs) != workers*iters {
		t.Fatalf("tx count = %d, want %d", len(lockStore.txs), workers*iters)
	}
	for i, tx := range lockStore.txs {
		if !tx.committed.Load() || tx.rolledBack.Load() {
			t.Fatalf("tx[%d] committed=%v rolledBack=%v, want committed=true rolledBack=false", i, tx.committed.Load(), tx.rolledBack.Load())
		}
	}
	if len(target.recordedBatches) != workers*iters {
		t.Fatalf("recordedBatches = %d, want %d", len(target.recordedBatches), workers*iters)
	}

	seenGens := make(map[string]int, len(expectedByGen))
	for _, batch := range target.recordedBatches {
		if len(batch) == 0 {
			t.Fatal("recorded empty batch")
		}
		genID := batch[0].GenerationID
		want, ok := expectedByGen[genID]
		if !ok {
			t.Fatalf("unexpected generation %q in recorded batch %+v", genID, batch)
		}
		seenGens[genID]++
		gotUIDs := make([]string, 0, len(batch))
		for _, row := range batch {
			gotUIDs = append(gotUIDs, row.DetectorUID)
			if row.GenerationID != genID || row.FencingToken != want.fencingToken ||
				!row.ObservedAt.Equal(want.observedAt) || row.ArchivedFindingCount != want.count {
				t.Fatalf("batch %s row = %+v, want token=%d obs=%v count=%d", genID, row, want.fencingToken, want.observedAt, want.count)
			}
		}
		if !reflect.DeepEqual(gotUIDs, want.uids) {
			t.Fatalf("batch %s deduped uids = %v, want %v", genID, gotUIDs, want.uids)
		}
	}
	if len(seenGens) != len(expectedByGen) {
		t.Fatalf("observed %d distinct generations, want %d", len(seenGens), len(expectedByGen))
	}
	for genID, n := range seenGens {
		if n != 1 {
			t.Fatalf("generation %q observed %d times, want 1", genID, n)
		}
	}
}

// coalescingFindingTarget12853 mirrors GraphWriter's read-modify-write
// coalescing without its in-process mutex: it reads stored source_services,
// yields, then writes the union. The first call pauses between its first
// row's READ and WRITE (entered/release), holding the stale snapshot open so
// an unlocked second call that completes in that window is deterministically
// overwritten. Only the locked writer's advisory locks can keep two
// cross-pod calls from losing each other's contribution.
type coalescingFindingTarget12853 struct {
	stubCloudSecurityFindingTarget
	entered chan struct{}
	release chan struct{}
	calls   atomic.Int32
	stored  map[string][]string // uid -> source_services; guarded only by the gate lock in this test
}

func (c *coalescingFindingTarget12853) WriteCloudSecurityFindings(_ context.Context, rows []secfinding.Row, _, _ string) error {
	first := c.calls.Add(1) == 1
	for i, r := range rows {
		cur := slices.Clone(c.stored[r.UID])
		if first && i == 0 {
			close(c.entered)
			select {
			case <-c.release:
			case <-time.After(5 * time.Second):
			}
		}
		runtime.Gosched()
		if !slices.Contains(cur, r.SourceService) {
			cur = append(cur, r.SourceService)
		}
		sort.Strings(cur)
		c.stored[r.UID] = cur
	}
	return nil
}

// runCoalesceRace12853 drives the deterministic stale-read race shared by
// the locked and unlocked subtests. Batch B carries the same UIDs as batch A
// in opposite order but different region case and dedup_key spellings, so
// only exact-UID locking (the GraphWriter coalesceWithExisting conflict
// unit) serializes them. When locked is false the second call is awaited
// while the first still holds its stale snapshot, which loses a feed.
func runCoalesceRace12853(t *testing.T, locked bool) (*coalescingFindingTarget12853, *detectorAdvisoryLockStore) {
	t.Helper()
	lockStore := newDetectorAdvisoryLockStore()
	gate := &LockOnlyGate{database: lockStore, store: lockStore}
	target := &coalescingFindingTarget12853{
		entered: make(chan struct{}), release: make(chan struct{}),
		stored: map[string][]string{},
	}
	writer := NewCloudSecurityFindingLockedWriter(gate, target)
	write := func(rows []secfinding.Row, scope string) error {
		if locked {
			return writer.WriteCloudSecurityFindings(context.Background(), rows, scope, "gen-1")
		}
		return target.WriteCloudSecurityFindings(context.Background(), rows, scope, "gen-1")
	}
	mk := func(uid, svc, region, dedup string) secfinding.Row {
		return secfinding.Row{UID: uid, AccountID: "111122223333", Region: region, DedupKey: dedup, SourceService: svc}
	}
	batchA := []secfinding.Row{
		mk("uid-a", "guardduty", "us-east-1", "dk-a"),
		mk("uid-b", "guardduty", "us-east-1", "dk-b"),
	}
	batchB := []secfinding.Row{
		mk("uid-b", "securityhub", "US-EAST-1", "DK-B-ALT"),
		mk("uid-a", "securityhub", "US-EAST-1", "DK-A-ALT"),
	}
	firstErr := make(chan error, 1)
	secondErr := make(chan error, 1)
	go func() { firstErr <- write(batchA, "scope-a") }()
	<-target.entered // first call holds a stale read of uid-a between READ and WRITE
	secondStarted := make(chan struct{})
	go func() {
		close(secondStarted)
		secondErr <- write(batchB, "scope-b")
	}()
	await := func(ch <-chan error, what string) {
		t.Helper()
		select {
		case err := <-ch:
			if err != nil {
				t.Fatalf("%s: %v", what, err)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("deadlock: %s did not finish", what)
		}
	}
	if locked {
		// Wait until the contending goroutine has entered write(), then prove it
		// remains blocked on the advisory lock while the first call is paused mid-RMW.
		<-secondStarted
		select {
		case err := <-secondErr:
			t.Fatalf("second WriteCloudSecurityFindings completed before release (err=%v); expected advisory-lock contention", err)
		case <-time.After(50 * time.Millisecond):
		}
		close(target.release)
		await(firstErr, "first WriteCloudSecurityFindings")
		await(secondErr, "second WriteCloudSecurityFindings")
	} else {
		// Unlocked: let the second call finish against the still-unwritten
		// store, then release the first call's stale write over it.
		await(secondErr, "second unlocked WriteCloudSecurityFindings")
		close(target.release)
		await(firstErr, "first unlocked WriteCloudSecurityFindings")
	}
	return target, lockStore
}

// TestWriteCloudSecurityFindingsConcurrentCoalesce12853 is the #12853 A5
// regression: two concurrent cross-tool writes for overlapping findings in
// opposite batch order must serialize on the exact row UID, keep both
// source_services, and not deadlock. The unlocked subtest is the permanent
// mutation proof: the same interleaving without LockOnlyGate loses a feed,
// so this test cannot pass vacuously if the lock is removed.
func TestWriteCloudSecurityFindingsConcurrentCoalesce12853(t *testing.T) {
	t.Parallel()

	t.Run("locked_preserves_both_feeds", func(t *testing.T) {
		t.Parallel()
		target, lockStore := runCoalesceRace12853(t, true)
		for _, uid := range []string{"uid-a", "uid-b"} {
			if got := target.stored[uid]; !slices.Equal(got, []string{"guardduty", "securityhub"}) {
				t.Fatalf("stored[%s]=%v want both source_services preserved", uid, got)
			}
		}
		if held := lockStore.heldCount(); held != 0 {
			t.Fatalf("held locks=%d want 0", held)
		}
	})

	t.Run("unlocked_loses_a_feed_mutation_proof", func(t *testing.T) {
		t.Parallel()
		target, _ := runCoalesceRace12853(t, false)
		// uid-a was the row read before the pause: the first call's stale
		// snapshot overwrites the second call's securityhub entry.
		if got := target.stored["uid-a"]; slices.Contains(got, "securityhub") {
			t.Fatalf("unlocked stored[uid-a]=%v still has both feeds; race harness no longer proves the lock matters", got)
		}
		if got := target.stored["uid-a"]; !slices.Equal(got, []string{"guardduty"}) {
			t.Fatalf("unlocked stored[uid-a]=%v want [guardduty] (stale write lost securityhub)", got)
		}
	})
}

func TestWriteCloudSecurityFindingsEmptyUIDFailsLoud12853(t *testing.T) {
	t.Parallel()
	lockStore := newDetectorAdvisoryLockStore()
	gate := &LockOnlyGate{database: lockStore, store: lockStore}
	target := &coalescingFindingTarget12853{
		entered: make(chan struct{}), release: make(chan struct{}),
		stored: map[string][]string{},
	}
	writer := NewCloudSecurityFindingLockedWriter(gate, target)
	err := writer.WriteCloudSecurityFindings(context.Background(), []secfinding.Row{
		{UID: "", AccountID: "111122223333", Region: "us-east-1", DedupKey: "dk", SourceService: "guardduty"},
	}, "scope-a", "gen-1")
	if err == nil {
		t.Fatal("WriteCloudSecurityFindings(empty UID) error = nil, want loud failure from rowUIDs")
	}
	if got := target.calls.Load(); got != 0 {
		t.Fatalf("target calls=%d want 0 (no unlocked write may slip through)", got)
	}
}
