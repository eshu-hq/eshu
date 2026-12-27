// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql/driver"
	"errors"
	"time"
)

// memberLocalTopology distinguishes a replaced physical member from a
// writer or shared configuration mismatch.
type memberLocalTopology struct{}

func (memberLocalTopology) Error() string { return "PostgreSQL physical reader member changed" }
func (memberLocalTopology) Unwrap() error { return ErrWrongTopology }

func fleetFailureClass(err error) readerFailureKind {
	if err == nil {
		return readerFailureNeutral
	}
	if _, ok := err.(memberLocalTopology); ok {
		return readerFailureNeutral
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		kind := readerFailureNeutral
		for _, cause := range joined.Unwrap() {
			child := fleetFailureClass(cause)
			if child == readerFailureFatal {
				return child
			}
			if child == readerFailureCanceled {
				kind = child
			} else if child == readerFailureTransient && kind == readerFailureNeutral {
				kind = child
			}
		}
		return kind
	}
	if wrapped, ok := err.(interface{ Unwrap() error }); ok {
		return fleetFailureClass(wrapped.Unwrap())
	}
	return readerFailureClass(err)
}

func sharedFleetFailure(parent context.Context, err error) bool {
	var local memberLocalTopology
	if errors.Is(err, ErrWrongTopology) {
		return !errors.As(err, &local) || fleetFailureClass(err) == readerFailureFatal
	}
	return !retryableFleetFailure(parent, err)
}

func retryableFleetFailure(parent context.Context, err error) bool {
	return parent.Err() == nil && fleetFailureClass(err) == readerFailureTransient
}

// fleetAttemptContext shares the remaining replay window across eligible
// members without extending the caller's deadline after a failed attempt.
func fleetAttemptContext(parent context.Context, eligible int) (context.Context, context.CancelFunc) {
	if eligible > 1 {
		deadline, ok := parent.Deadline()
		if !ok {
			return context.WithCancel(parent)
		}
		return context.WithTimeout(parent, time.Until(deadline)/time.Duration(eligible))
	}
	return context.WithCancel(parent)
}

// runFleet reserves a complete operation on one member, and retries only
// before returning a connection to the caller.
func runFleet[T any](access *Access, ctx context.Context, count int, attempt func(context.Context, *readerReservation) (T, error)) (T, error) {
	var zero T
	bounded, cancel := context.WithTimeout(ctx, access.replayTimeout)
	defer cancel()
	order := access.memberOrder(count)
	excluded := make(map[int]bool)
	tried := make(map[int]bool)
	var requalified map[int]bool
	var failures error
	for bounded.Err() == nil {
		eligible := make([]int, 0, len(order))
		for _, member := range order {
			if !excluded[member] && !tried[member] {
				eligible = append(eligible, member)
			}
		}
		if len(eligible) == 0 {
			if len(excluded) == len(order) {
				break
			}
			clear(tried)
			select {
			case <-bounded.Done():
			case <-time.After(20 * time.Millisecond):
			}
			continue
		}
		borrowed := time.Now()
		reservation, reserveErr := access.allocator.reserve(bounded, eligible, count)
		access.observe(ctx, "reader", StageReaderBorrow, borrowed, reserveErr)
		if reserveErr != nil {
			failures = errors.Join(failures, reserveErr)
			break
		}
		if bounded.Err() != nil {
			reservation.Release()
			break
		}
		tryCtx, stop := fleetAttemptContext(bounded, len(eligible))
		if tryCtx.Err() != nil {
			failures = errors.Join(failures, ErrReaderUnavailable, tryCtx.Err())
			stop()
			reservation.Release()
			tried[reservation.member] = true
			continue
		}
		result, attemptErr := attempt(tryCtx, reservation)
		stop()
		access.observeMemberAttempt(access.readerMembers[reservation.member].ordinal, attemptErr)
		if attemptErr == nil {
			return result, nil
		}
		reservation.Release()
		failures = errors.Join(failures, attemptErr)
		if sharedFleetFailure(bounded, attemptErr) {
			return zero, attemptErr
		}
		var local memberLocalTopology
		if errors.As(attemptErr, &local) {
			// A standby restart changes the member's postmaster incarnation
			// and possibly its addresses, which the frozen pinning rejects.
			// Reverify the member once per call: a member that still serves
			// the lined-up cluster refreshes its pinning and is retried,
			// while a genuinely replaced member stays excluded.
			if requalified == nil {
				requalified = make(map[int]bool)
			}
			if !requalified[reservation.member] && access.tryRequalifyMember(bounded, reservation.member) {
				requalified[reservation.member] = true
				delete(tried, reservation.member)
				continue
			}
			excluded[reservation.member] = true
			continue
		}
		if !retryableFleetFailure(bounded, attemptErr) {
			return zero, attemptErr
		}
		// Try every other member before revisiting a transiently failed one.
		tried[reservation.member] = true
	}
	if ctx.Err() != nil {
		return zero, ctx.Err()
	}
	if failures == nil {
		failures = ErrReaderUnavailable
	}
	if errors.Is(bounded.Err(), context.DeadlineExceeded) {
		failures = errors.Join(failures, replayContextError(bounded.Err()))
	}
	return zero, failures
}

func (a *Access) borrowReserved(ctx context.Context, reservation *readerReservation) (*readerConnection, error) {
	member := &a.readerMembers[reservation.member]
	borrowed := time.Now()
	conn, err := member.pool.Conn(ctx)
	a.observe(ctx, "reader", StageReaderBorrow, borrowed, err)
	if err != nil {
		reservation.ReleaseOne()
		return nil, privateFailure(failureReaderBorrow, errors.Join(ErrReaderUnavailable, err))
	}
	exportQualified, err := a.fenceReaderIdentity(ctx, conn, member)
	if err != nil {
		if errors.Is(err, ErrWrongTopology) {
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
		_ = conn.Close()
		reservation.ReleaseOne()
		return nil, err
	}
	return &readerConnection{Conn: conn, reservation: reservation, member: member, snapshotExportQualified: exportQualified}, nil
}

func (a *Access) borrowFleet(ctx context.Context) (*readerConnection, error) {
	conn, err := runFleet(a, ctx, 1, func(tryCtx context.Context, reservation *readerReservation) (*readerConnection, error) {
		return a.borrowReserved(tryCtx, reservation)
	})
	if err != nil {
		return nil, privateFailure(failureReaderBorrow, err)
	}
	return conn, nil
}
