// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readcache

import (
	"context"
	"net/http"
	"runtime/debug"
	"sync"
	"time"
)

type flightRole int

const (
	flightRoleLeader flightRole = iota
	flightRoleJoiner
)

type capturedResponse struct {
	status   int
	header   http.Header
	body     []byte
	hijacked bool
}

type flightResult struct {
	resp      *capturedResponse
	cacheable bool
	etag      string
	storedAt  time.Time
	expiresAt time.Time
	panicked  bool
	panicVal  any
	panicStk  []byte
}

type inFlight struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	res     *flightResult
}

type flightKey struct {
	key   CacheKey
	epoch uint64
}

type flightTable struct {
	mu      sync.Mutex
	flights map[flightKey]*inFlight
}

func newFlightTable() *flightTable {
	return &flightTable{
		flights: make(map[flightKey]*inFlight),
	}
}

// do executes or joins a refcounted singleflight fetch for key.
//
// When bypassJoin is false and an identical flight is already active, the
// caller increments its waiter count and waits with role flightRoleJoiner.
// Otherwise the caller starts a leader goroutine running fn with a detached
// context bounded by backendTimeout (so one caller disconnecting does not
// abort sibling waiters).
//
// If ctx cancels before the flight finishes, do decrements the waiter count,
// cancels the detached backend fetch only when waiters reaches 0, and returns
// canceled=true immediately so the caller can answer 499.
//
// Panics inside fn are recovered cleanly, the flight entry is removed before
// done closes, and the error is surfaced to all waiters without caching.
func (t *flightTable) do(
	ctx context.Context,
	key flightKey,
	bypassJoin bool,
	backendTimeout time.Duration,
	fn func(fetchCtx context.Context) *flightResult,
) (res *flightResult, role flightRole, canceled bool) {
	var f *inFlight

	t.mu.Lock()
	if !bypassJoin {
		if existing, ok := t.flights[key]; ok {
			existing.waiters++
			f = existing
			role = flightRoleJoiner
		}
	}
	if f == nil {
		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), backendTimeout)
		f = &inFlight{
			done:    make(chan struct{}),
			cancel:  cancel,
			waiters: 1,
		}
		if !bypassJoin {
			t.flights[key] = f
		}
		role = flightRoleLeader
		t.mu.Unlock()

		go func() {
			var result *flightResult
			defer func() {
				if r := recover(); r != nil {
					result = &flightResult{
						panicked: true,
						panicVal: r,
						panicStk: debug.Stack(),
					}
				}
				f.res = result
				// Remove from active table BEFORE closing done so callers
				// arriving immediately after completion start a fresh flight.
				t.mu.Lock()
				if !bypassJoin && t.flights[key] == f {
					delete(t.flights, key)
				}
				t.mu.Unlock()
				cancel()
				close(f.done)
			}()
			result = fn(fetchCtx)
		}()
	} else {
		t.mu.Unlock()
	}

	select {
	case <-f.done:
		t.mu.Lock()
		f.waiters--
		t.mu.Unlock()
		return f.res, role, false
	case <-ctx.Done():
		t.mu.Lock()
		f.waiters--
		noWaitersLeft := f.waiters == 0
		if noWaitersLeft && !bypassJoin && t.flights[key] == f {
			delete(t.flights, key)
		}
		t.mu.Unlock()
		if noWaitersLeft {
			f.cancel()
		}
		return nil, role, true
	}
}
