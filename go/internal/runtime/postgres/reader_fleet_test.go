// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"crypto/x509"
	"database/sql"
	"errors"
	"fmt"
	"syscall"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestFleetSharedFailuresDoNotRetryAnotherMember(t *testing.T) {
	for _, err := range []error{
		&pgconn.PgError{Code: "28P01"},
		x509.HostnameError{Host: "wrong-reader"},
		x509.UnknownAuthorityError{},
		ErrWrongTopology,
	} {
		if !sharedFleetFailure(context.Background(), err) {
			t.Fatalf("shared error %T was retryable", err)
		}
	}
	if sharedFleetFailure(context.Background(), memberLocalTopology{}) {
		t.Fatal("member-local topology mismatch was treated as global")
	}
}

func TestFleetWholeReadRetryMayRevisitMember(t *testing.T) {
	access := &Access{
		readerMembers: []physicalReaderMember{{ordinal: 0, maxOpen: 4}, {ordinal: 1, maxOpen: 4}},
		allocator:     newReaderAllocator([]int{4, 4}, 8),
		replayTimeout: time.Second,
		lineage:       newWriterLineage(physicalIdentity{systemID: "1", database: "postgres", incarnation: "1"}, lineageObservation{}, nil),
	}
	ctx := context.WithValue(t.Context(), checkpointKey{}, checkpoint{
		owner: access, lsn: "0/1", systemID: "1", database: "postgres", incarnation: "1",
	})
	selectMember := func(t *testing.T, failFirst bool) int {
		t.Helper()
		failed := false
		member, err := runFleet(access, ctx, 1, func(_ context.Context, _ context.Context, reservation *readerReservation, _ checkpoint) (int, error) {
			if failFirst && !failed {
				failed = true
				return 0, syscall.ECONNREFUSED
			}
			reservation.Release()
			return reservation.member, nil
		})
		if err != nil {
			t.Fatalf("fleet member selection: %v", err)
		}
		return member
	}

	t.Run("intervening selection", func(t *testing.T) {
		access.nextReader.Store(0)
		first := selectMember(t, false)
		intervening := selectMember(t, false)
		retry := selectMember(t, false)
		if first != 0 || intervening != 1 || retry != first {
			t.Fatalf("member choices first=%d intervening=%d retry=%d, want 0,1,0", first, intervening, retry)
		}
	})
	t.Run("setup fallback", func(t *testing.T) {
		access.nextReader.Store(0)
		first := selectMember(t, true)
		retry := selectMember(t, false)
		if first != 1 || retry != first {
			t.Fatalf("member choices after setup fallback first=%d retry=%d, want 1,1", first, retry)
		}
	})
}

// TestFleetWrappedDeferralTriesNextMember pins the wrapped-deferral
// invariant: a member that refuses with a probe-wrapped StaleDeferral must
// still hand the tick to the next member. Matching by type identity (==)
// instead of errors.As would strand the tick on the lagged member, so this
// test wraps the deferral exactly the way standby probes do.
func TestFleetWrappedDeferralTriesNextMember(t *testing.T) {
	access := &Access{
		readerMembers: []physicalReaderMember{{ordinal: 0, maxOpen: 4}, {ordinal: 1, maxOpen: 4}},
		allocator:     newReaderAllocator([]int{4, 4}, 8),
		replayTimeout: time.Second,
		lineage:       newWriterLineage(physicalIdentity{systemID: "1", database: "postgres", incarnation: "1"}, lineageObservation{}, nil),
	}
	ctx := context.WithValue(t.Context(), checkpointKey{}, checkpoint{
		owner: access, lsn: "0/1", systemID: "1", database: "postgres", incarnation: "1",
	})
	access.nextReader.Store(0)
	tried := map[int]int{}
	member, err := runFleet(access, ctx, 1, func(_ context.Context, _ context.Context, reservation *readerReservation, _ checkpoint) (int, error) {
		tried[reservation.member]++
		if reservation.member == 0 {
			return 0, fmt.Errorf("standby probe: %w", StaleDeferral{Family: StaleFamilyAudits, Reason: StaleDeferralBudgetExceeded})
		}
		reservation.Release()
		return reservation.member, nil
	})
	if err != nil {
		t.Fatalf("wrapped deferral: fleet error = %v, want the sibling to serve", err)
	}
	if member != 1 || tried[0] != 1 || tried[1] != 1 {
		t.Fatalf("wrapped deferral: member = %d tried = %v, want member 1 with one try per member", member, tried)
	}
}

func TestFleetHealthySetupGetsFairShareOfReplayWindow(t *testing.T) {
	for _, tc := range []struct {
		name  string
		steps int
		delay time.Duration
	}{
		{name: "one slow stage", steps: 1, delay: 150 * time.Millisecond},
		{name: "four sequential stages", steps: 4, delay: 40 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			access := &Access{
				readerMembers: []physicalReaderMember{{ordinal: 0, maxOpen: 4}, {ordinal: 1, maxOpen: 4}},
				allocator:     newReaderAllocator([]int{4, 4}, 8),
				replayTimeout: 450 * time.Millisecond,
				lineage:       newWriterLineage(physicalIdentity{systemID: "1", database: "postgres", incarnation: "1"}, lineageObservation{}, nil),
			}
			qualifySnapshotExport(access)
			ctx := context.WithValue(t.Context(), checkpointKey{}, checkpoint{
				owner: access, lsn: "0/1", systemID: "1", database: "postgres", incarnation: "1",
			})
			var attempts []int
			member, err := runFleet(access, ctx, 4, func(tryCtx, _ context.Context, reservation *readerReservation, _ checkpoint) (int, error) {
				attempts = append(attempts, reservation.member)
				if reservation.member == 0 {
					for range tc.steps {
						select {
						case <-time.After(tc.delay):
						case <-tryCtx.Done():
							return 0, tryCtx.Err()
						}
					}
				}
				reservation.Release()
				return reservation.member, nil
			})
			if err != nil || member != 0 || len(attempts) != 1 {
				t.Fatalf("healthy first member result=%d err=%v attempts=%v; want member 0 once", member, err, attempts)
			}
			reserved, waiting := access.allocator.pressure()
			for index := range reserved {
				if reserved[index] != 0 || waiting[index] != 0 {
					t.Fatalf("member %d reserved=%d waiting=%d after setup", index, reserved[index], waiting[index])
				}
			}
		})
	}
}

func TestFleetAttemptDeadlineSharesRemainingWindow(t *testing.T) {
	for _, tc := range []struct {
		name       string
		window     time.Duration
		members    int
		preReserve time.Duration
	}{
		{name: "two members", window: 450 * time.Millisecond, members: 2},
		{name: "three members", window: 900 * time.Millisecond, members: 3},
		{name: "last member", window: 450 * time.Millisecond, members: 1},
		{name: "after allocator wait", window: 450 * time.Millisecond, members: 2, preReserve: 50 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent, stopParent := context.WithTimeout(t.Context(), tc.window)
			defer stopParent()
			if tc.preReserve > 0 {
				time.Sleep(tc.preReserve)
			}
			started := time.Now()
			parentDeadline, ok := parent.Deadline()
			if !ok {
				t.Fatal("parent deadline is absent")
			}
			attempt, stopAttempt := fleetAttemptContext(parent, tc.members)
			defer stopAttempt()
			attemptDeadline, ok := attempt.Deadline()
			if !ok {
				t.Fatal("attempt deadline is absent")
			}
			want := parentDeadline.Sub(started) / time.Duration(tc.members)
			got := attemptDeadline.Sub(started)
			if got < want-30*time.Millisecond || got > want+30*time.Millisecond || attemptDeadline.After(parentDeadline) {
				t.Fatalf("attempt budget=%s parent remaining=%s members=%d; want near %s within parent", got, parentDeadline.Sub(started), tc.members, want)
			}
		})
	}

	caller, stopCaller := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer stopCaller()
	shared, stopShared := context.WithTimeout(caller, 2*time.Second)
	defer stopShared()
	attempt, stopAttempt := fleetAttemptContext(shared, 2)
	defer stopAttempt()
	deadline, ok := attempt.Deadline()
	if !ok || time.Until(deadline) > 200*time.Millisecond {
		t.Fatalf("short caller deadline was not shared: deadline=%v present=%t", deadline, ok)
	}
}

func TestFleetPingBoundsWriterSaturation(t *testing.T) {
	access := openFleetRegressionAccess(t, 400*time.Millisecond)
	access.pingTimeout = 120 * time.Millisecond
	access.writer.SetMaxOpenConns(1)
	held, err := access.writer.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	started := time.Now()
	err = access.Ping(ctx)
	elapsed := time.Since(started)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("writer saturation Ping error=%v, want bounded deadline", err)
	}
	if elapsed >= 300*time.Millisecond {
		t.Fatalf("writer saturation Ping took %s, want within PingTimeout", elapsed)
	}
}

func TestFleetSkipsLaggedReaderWithinOneReplayBudget(t *testing.T) {
	access := openFleetRegressionAccess(t, 450*time.Millisecond)
	ctx := t.Context()
	if _, err := access.readerMembers[0].pool.ExecContext(ctx, "SELECT pg_wal_replay_pause()"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := access.readerMembers[0].pool.ExecContext(context.Background(), "SELECT pg_wal_replay_resume()"); err != nil {
			t.Error(err)
		}
	})
	if _, err := access.writer.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS eshu_fleet_replay_proof (value integer)"); err != nil {
		t.Fatal(err)
	}
	if _, err := access.writer.ExecContext(ctx, "INSERT INTO eshu_fleet_replay_proof VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	checkpointCtx, err := access.ContextWithCheckpoint(ctx)
	if err != nil {
		t.Fatal(err)
	}
	access.nextReader.Store(0)
	started := time.Now()
	set, err := access.Reader().(db.ReadSnapshotSetBeginner).BeginReadOnlySnapshotSet(checkpointCtx, 4)
	elapsed := time.Since(started)
	if err != nil {
		t.Fatal(err)
	}
	defer set.Close()
	if elapsed >= 400*time.Millisecond {
		t.Fatalf("lagged A delayed healthy B for %s", elapsed)
	}
	if got := access.readerMembers[1].pool.Stats().InUse; got != 4 {
		t.Fatalf("healthy B holds %d snapshot connections, want 4", got)
	}
}

func TestReadAtOrAfterLSNFleetFailoverAndMemberAttempts(t *testing.T) {
	t.Parallel()
	t.Run("saturated member 0 fails over immediately to member 1", func(t *testing.T) {
		t.Parallel()
		primary := &lsnFencedFixtureConn{role: "primary", systemID: "7"}
		m0 := &lsnFencedFixtureConn{role: "standby-0", recovery: true, caughtUp: true, systemID: "7"}
		m1 := &lsnFencedFixtureConn{role: "standby-1", recovery: true, caughtUp: true, systemID: "7"}
		writerPool := sql.OpenDB(lsnFencedFixtureConnector{conn: primary})
		p0 := sql.OpenDB(lsnFencedFixtureConnector{conn: m0})
		p1 := sql.OpenDB(lsnFencedFixtureConnector{conn: m1})
		t.Cleanup(func() { _ = writerPool.Close(); _ = p0.Close(); _ = p1.Close() })

		alloc := newReaderAllocator([]int{1, 1}, 2)
		// Saturate member 0 so member 1 must be reserved without waiting for timeout.
		held, err := alloc.reserve(context.Background(), []int{0}, 1)
		if err != nil {
			t.Fatalf("reserve member 0: %v", err)
		}
		defer held.Release()

		obs := newLSNFencedSpyObserver()
		access := &Access{
			writer: writerPool,
			readerMembers: []physicalReaderMember{
				{ordinal: 1, pool: p0, maxOpen: 1},
				{ordinal: 2, pool: p1, maxOpen: 1},
			},
			allocator:               alloc,
			observer:                obs,
			replayTimeout:           time.Second,
			readRouting:             ReadRoutingLSNFenced,
			standbyStatementTimeout: 12 * time.Second,
			lsnWaitTimeout:          80 * time.Millisecond,
			lineage:                 newWriterLineage(physicalIdentity{systemID: "7", database: "eshu"}, lineageObservation{}, nil),
			snapshotExport:          newSnapshotExportQualification(nil),
		}

		var got string
		if err := access.ReadAtOrAfterLSN(context.Background(), "0/100", func(ctx context.Context, q db.Queryer) error {
			var qErr error
			got, qErr = queryFixtureRole(ctx, q)
			return qErr
		}); err != nil {
			t.Fatalf("ReadAtOrAfterLSN: %v", err)
		}
		if got != "standby-1" {
			t.Fatalf("served by %q, want standby-1", got)
		}
		if obs.count(LSNFencedDecisionStandbyHit) != 1 {
			t.Fatalf("standby_hit = %d, want 1", obs.count(LSNFencedDecisionStandbyHit))
		}
		attempts := obs.attempts()
		if len(attempts) != 1 || attempts[0].ordinal != 2 || attempts[0].outcome != OutcomeOK {
			t.Fatalf("member attempts = %+v, want [{ordinal:2 outcome:ok}]", attempts)
		}
	})

	t.Run("slow or failing member 0 splits wait budget and fails over to member 1", func(t *testing.T) {
		t.Parallel()
		primary := &lsnFencedFixtureConn{role: "primary", systemID: "7"}
		m0 := &lsnFencedFixtureConn{role: "standby-0", recovery: true, caughtUp: true, systemID: "7"}
		m1 := &lsnFencedFixtureConn{role: "standby-1", recovery: true, caughtUp: true, systemID: "7"}
		writerPool := sql.OpenDB(lsnFencedFixtureConnector{conn: primary})
		// Member 0 hangs longer than the full wait budget; fleetAttemptContext must
		// cap member 0's share so member 1 still succeeds inside the same wait window.
		p0 := sql.OpenDB(lsnFencedFixtureConnector{conn: m0, connectDelay: 250 * time.Millisecond})
		p1 := sql.OpenDB(lsnFencedFixtureConnector{conn: m1})
		t.Cleanup(func() { _ = writerPool.Close(); _ = p0.Close(); _ = p1.Close() })

		obs := newLSNFencedSpyObserver()
		access := &Access{
			writer: writerPool,
			readerMembers: []physicalReaderMember{
				{ordinal: 1, pool: p0, maxOpen: 2},
				{ordinal: 2, pool: p1, maxOpen: 2},
			},
			allocator:               newReaderAllocator([]int{2, 2}, 4),
			observer:                obs,
			replayTimeout:           time.Second,
			readRouting:             ReadRoutingLSNFenced,
			standbyStatementTimeout: 12 * time.Second,
			lsnWaitTimeout:          120 * time.Millisecond,
			lineage:                 newWriterLineage(physicalIdentity{systemID: "7", database: "eshu"}, lineageObservation{}, nil),
			snapshotExport:          newSnapshotExportQualification(nil),
		}

		var got string
		if err := access.ReadAtOrAfterLSN(context.Background(), "0/100", func(ctx context.Context, q db.Queryer) error {
			var qErr error
			got, qErr = queryFixtureRole(ctx, q)
			return qErr
		}); err != nil {
			t.Fatalf("ReadAtOrAfterLSN: %v", err)
		}
		if got != "standby-1" {
			t.Fatalf("served by %q, want standby-1", got)
		}
		if obs.count(LSNFencedDecisionStandbyHit) != 1 {
			t.Fatalf("standby_hit = %d, want 1", obs.count(LSNFencedDecisionStandbyHit))
		}
		attempts := obs.attempts()
		if len(attempts) != 2 ||
			attempts[0].ordinal != 1 || attempts[0].outcome != OutcomeDeadline ||
			attempts[1].ordinal != 2 || attempts[1].outcome != OutcomeOK {
			t.Fatalf("member attempts = %+v, want [{1 deadline} {2 ok}]", attempts)
		}
	})
}
