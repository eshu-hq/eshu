// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"encoding/hex"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func TestParseRelationshipFamilyBinaryProofPositiveInt(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		raw     string
		want    int64
		wantErr bool
	}{
		{name: "positive", raw: "896", want: 896},
		{name: "trimmed", raw: " 8 ", want: 8},
		{name: "missing", raw: "", wantErr: true},
		{name: "zero", raw: "0", wantErr: true},
		{name: "negative", raw: "-1", wantErr: true},
		{name: "invalid", raw: "eight", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := parseRelationshipFamilyBinaryProofPositiveInt(tc.raw)
			if (err != nil) != tc.wantErr {
				t.Fatalf("parse error = %v, wantErr %v", err, tc.wantErr)
			}
			if got != tc.want {
				t.Fatalf("parsed value = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestValidateRelationshipFamilyBinaryProofDatabase(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		database string
		schema   string
		mode     string
		confirm  string
		wantErr  bool
	}{
		{
			name:     "candidate proof",
			database: "ifa_relationship_family_retained_proof",
			schema:   "public",
			mode:     "candidate",
			confirm:  "isolated-write-proof",
		},
		{
			name:     "baseline proof",
			database: "ifa_relationship_family_retained_baseline",
			schema:   "public",
			mode:     "baseline",
			confirm:  "isolated-baseline-proof",
		},
		{name: "retained production database", database: "eshu", schema: "public", mode: "candidate", confirm: "isolated-write-proof", wantErr: true},
		{name: "wrong schema", database: "ifa_relationship_family_retained_proof", schema: "proof", mode: "candidate", confirm: "isolated-write-proof", wantErr: true},
		{name: "missing confirmation", database: "ifa_relationship_family_retained_proof", schema: "public", mode: "candidate", wantErr: true},
		{name: "unknown mode", database: "ifa_relationship_family_retained_proof", schema: "public", mode: "compare", confirm: "isolated-write-proof", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := validateRelationshipFamilyBinaryProofDatabase(tc.database, tc.schema, tc.mode, tc.confirm)
			if (err != nil) != tc.wantErr {
				t.Fatalf("validation error = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

func TestRelationshipFamilyBinaryProofFactIDsTrackDuplicates(t *testing.T) {
	t.Parallel()

	var factIDs relationshipFamilyBinaryProofFactIDs
	factIDs.add("fact-a")
	factIDs.add("fact-b")
	factIDs.add("fact-a")

	got, duplicates := factIDs.snapshot()
	if len(got) != 2 || duplicates != 1 {
		t.Fatalf("fact IDs=%v duplicates=%d, want two unique IDs and one duplicate", got, duplicates)
	}
}

func TestRelationshipFamilyBinaryProofDigestValuesUsesLengthBoundaries(t *testing.T) {
	t.Parallel()

	joined := relationshipFamilyBinaryProofDigestValues([]string{"ab", "c"})
	split := relationshipFamilyBinaryProofDigestValues([]string{"a", "bc"})
	if joined == split {
		t.Fatal("row digest ignored value boundaries")
	}
	if got := len(joined); got != hex.EncodedLen(32) {
		t.Fatalf("digest length = %d, want %d", got, hex.EncodedLen(32))
	}
}

func TestRelationshipFamilyBinaryProofIndexLookupIsSchemaExact(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"JOIN pg_namespace AS namespace",
		"namespace.nspname = current_schema()",
		"table_class.relname = 'fact_records'",
	} {
		if !strings.Contains(relationshipFamilyBinaryProofIndexStateQuery, want) {
			t.Fatalf("index state query missing schema-exact fragment %q", want)
		}
	}
}

func TestRelationshipFamilyBinaryProofOverlapTracker(t *testing.T) {
	t.Parallel()

	tracker := &relationshipFamilyBinaryProofOverlapTracker{}
	const workers = 8
	ready := make(chan struct{}, workers)
	release := make(chan struct{})
	var group sync.WaitGroup
	for range workers {
		group.Add(1)
		go func() {
			defer group.Done()
			tracker.begin()
			defer tracker.end()
			ready <- struct{}{}
			<-release
		}()
	}
	for range workers {
		<-ready
	}
	close(release)
	group.Wait()

	if got := tracker.peak(); got != workers {
		t.Fatalf("peak overlap = %d, want %d", got, workers)
	}
	if got := tracker.active(); got != 0 {
		t.Fatalf("active overlap = %d after completion, want 0", got)
	}
}

type relationshipFamilyBinaryProofEmptyRows struct{}

func (relationshipFamilyBinaryProofEmptyRows) Next() bool        { return false }
func (relationshipFamilyBinaryProofEmptyRows) Scan(...any) error { return nil }
func (relationshipFamilyBinaryProofEmptyRows) Err() error        { return nil }
func (relationshipFamilyBinaryProofEmptyRows) Close() error      { return nil }

func waitForRelationshipFamilyBarrierArrivals(
	t *testing.T,
	barrier *relationshipFamilyReadCallBarrier,
	want int64,
) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for barrier.arrived.Load() < want {
		if time.Now().After(deadline) {
			t.Fatalf("barrier arrivals = %d, want %d before deadline", barrier.arrived.Load(), want)
		}
		runtime.Gosched()
	}
}

func assertRelationshipFamilyBarrierOpen(t *testing.T, barrier *relationshipFamilyReadCallBarrier) {
	t.Helper()
	select {
	case <-barrier.release:
	default:
		t.Fatal("barrier release channel is still closed; expected permanently open")
	}
}

func TestRelationshipFamilyBinaryProofDBModeBarrierGating(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		mode      string
		wantArmed bool
	}{
		{mode: "local-baseline", wantArmed: true},
		{mode: "local-candidate", wantArmed: true},
		{mode: "baseline", wantArmed: false},
		{mode: "candidate", wantArmed: false},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			t.Parallel()
			proofDB := newRelationshipFamilyBinaryProofDB(nil, tc.mode, 8)
			if (proofDB.readCallBarrier != nil) != tc.wantArmed {
				t.Fatalf("mode %q readCallBarrier armed = %v, want %v", tc.mode, proofDB.readCallBarrier != nil, tc.wantArmed)
			}
			if tc.wantArmed {
				if proofDB.readCallBarrier.target != 8 {
					t.Fatalf("mode %q barrier target = %d, want 8", tc.mode, proofDB.readCallBarrier.target)
				}
				if proofDB.readCallBarrier.timeout != relationshipFamilyBinaryProofBarrierTimeout {
					t.Fatalf("mode %q barrier timeout = %s, want %s",
						tc.mode, proofDB.readCallBarrier.timeout, relationshipFamilyBinaryProofBarrierTimeout)
				}
			}
		})
	}
}

func TestRelationshipFamilyBinaryProofBarrierReleasesAtTargetAndPassesSubsequent(t *testing.T) {
	t.Parallel()

	barrier := newRelationshipFamilyReadCallBarrier(8, 5*time.Second)
	proofDB := &relationshipFamilyBinaryProofDB{readCallBarrier: barrier}
	var runCalls atomic.Int64
	run := func(context.Context, string, ...any) (db.Rows, error) {
		runCalls.Add(1)
		return relationshipFamilyBinaryProofEmptyRows{}, nil
	}

	var wg sync.WaitGroup
	for range 7 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rows, err := proofDB.queryDeferredFacts(context.Background(), run, "SELECT 1")
			if err != nil {
				t.Errorf("queryDeferredFacts() error = %v", err)
				return
			}
			_ = rows.Close()
		}()
	}

	waitForRelationshipFamilyBarrierArrivals(t, barrier, 7)
	if got := proofDB.readCalls.active(); got != 7 {
		t.Fatalf("active read calls while waiting at barrier = %d, want 7", got)
	}
	if got := runCalls.Load(); got != 0 {
		t.Fatalf("underlying query calls before barrier release = %d, want 0", got)
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		rows, err := proofDB.queryDeferredFacts(context.Background(), run, "SELECT 1")
		if err != nil {
			t.Errorf("queryDeferredFacts() 8th error = %v", err)
			return
		}
		_ = rows.Close()
	}()
	wg.Wait()

	assertRelationshipFamilyBarrierOpen(t, barrier)
	if got := proofDB.readCalls.peak(); got != 8 {
		t.Fatalf("read call peak = %d, want 8", got)
	}
	if got := proofDB.readCalls.active(); got != 0 {
		t.Fatalf("active read calls = %d, want 0", got)
	}

	started := time.Now()
	for range 3 {
		rows, err := proofDB.queryDeferredFacts(context.Background(), run, "SELECT 1")
		if err != nil {
			t.Fatalf("subsequent queryDeferredFacts() error = %v", err)
		}
		_ = rows.Close()
	}
	if elapsed := time.Since(started); elapsed >= time.Second {
		t.Fatalf("subsequent 9th..11th calls blocked for %s after barrier opened", elapsed)
	}
	if got := proofDB.queryTasks.Load(); got != 11 {
		t.Fatalf("query tasks = %d, want 11", got)
	}
	if got := runCalls.Load(); got != 11 {
		t.Fatalf("underlying query calls = %d, want 11", got)
	}
	if got := proofDB.readCalls.peak(); got != 8 || proofDB.readCalls.active() != 0 {
		t.Fatalf("after subsequent calls peak=%d active=%d, want 8/0", proofDB.readCalls.peak(), proofDB.readCalls.active())
	}
}

func TestRelationshipFamilyBinaryProofBarrierTimesOutUnderProvisioned(t *testing.T) {
	t.Parallel()

	barrier := newRelationshipFamilyReadCallBarrier(8, 50*time.Millisecond)
	proofDB := &relationshipFamilyBinaryProofDB{readCallBarrier: barrier}
	run := func(context.Context, string, ...any) (db.Rows, error) {
		return relationshipFamilyBinaryProofEmptyRows{}, nil
	}

	const workers = 7
	ready := make(chan struct{}, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ready <- struct{}{}
			<-start
			rows, err := proofDB.queryDeferredFacts(context.Background(), run, "SELECT 1")
			if err != nil {
				t.Errorf("queryDeferredFacts() error = %v", err)
				return
			}
			_ = rows.Close()
		}()
	}
	for range workers {
		<-ready
	}
	close(start)
	wg.Wait()

	assertRelationshipFamilyBarrierOpen(t, barrier)
	if got := proofDB.readCalls.peak(); got != workers {
		t.Fatalf("under-provisioned read call peak = %d, want %d", got, workers)
	}
	if got := proofDB.readCalls.active(); got != 0 {
		t.Fatalf("active read calls = %d, want 0", got)
	}
}

func TestRelationshipFamilyBinaryProofBarrierTimesOutSerialized(t *testing.T) {
	t.Parallel()

	barrier := newRelationshipFamilyReadCallBarrier(8, 50*time.Millisecond)
	proofDB := &relationshipFamilyBinaryProofDB{readCallBarrier: barrier}
	run := func(context.Context, string, ...any) (db.Rows, error) {
		return relationshipFamilyBinaryProofEmptyRows{}, nil
	}

	rows, err := proofDB.queryDeferredFacts(context.Background(), run, "SELECT 1")
	if err != nil {
		t.Fatalf("first serialized queryDeferredFacts() error = %v", err)
	}
	_ = rows.Close()
	assertRelationshipFamilyBarrierOpen(t, barrier)

	for range 10 {
		rows, err := proofDB.queryDeferredFacts(context.Background(), run, "SELECT 1")
		if err != nil {
			t.Fatalf("serialized queryDeferredFacts() error = %v", err)
		}
		_ = rows.Close()
	}

	if got := proofDB.readCalls.peak(); got != 1 {
		t.Fatalf("serialized read call peak = %d, want 1", got)
	}
	if got := proofDB.readCalls.active(); got != 0 {
		t.Fatalf("active read calls = %d, want 0", got)
	}
	if got := proofDB.queryTasks.Load(); got != 11 {
		t.Fatalf("query tasks = %d, want 11", got)
	}
}

func TestRelationshipFamilyBinaryProofBarrierUnblocksOnContextCancel(t *testing.T) {
	t.Parallel()

	barrier := newRelationshipFamilyReadCallBarrier(8, 5*time.Second)
	proofDB := &relationshipFamilyBinaryProofDB{readCallBarrier: barrier}
	run := func(context.Context, string, ...any) (db.Rows, error) {
		return relationshipFamilyBinaryProofEmptyRows{}, nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	const waiters = 3
	var wg sync.WaitGroup
	for range waiters {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rows, err := proofDB.queryDeferredFacts(ctx, run, "SELECT 1")
			if err != nil {
				t.Errorf("queryDeferredFacts() error = %v", err)
				return
			}
			_ = rows.Close()
		}()
	}

	waitForRelationshipFamilyBarrierArrivals(t, barrier, waiters)
	started := time.Now()
	cancel()
	wg.Wait()

	if elapsed := time.Since(started); elapsed >= time.Second {
		t.Fatalf("context cancel took %s to unblock waiting callers", elapsed)
	}
	assertRelationshipFamilyBarrierOpen(t, barrier)
	if got := proofDB.readCalls.peak(); got != waiters {
		t.Fatalf("cancelled read call peak = %d, want %d", got, waiters)
	}
	if got := proofDB.readCalls.active(); got != 0 {
		t.Fatalf("active read calls = %d, want 0", got)
	}

	rows, err := proofDB.queryDeferredFacts(context.Background(), run, "SELECT 1")
	if err != nil {
		t.Fatalf("post-cancel queryDeferredFacts() error = %v", err)
	}
	_ = rows.Close()
	if got := proofDB.queryTasks.Load(); got != waiters+1 {
		t.Fatalf("query tasks = %d, want %d", got, waiters+1)
	}
}
