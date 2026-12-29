// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenance

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
)

// supportsLockProbe is a driver.Connector whose connections answer only the
// backfill's advisory-lock statements. lock and unlock decide each answer; a
// non-nil error is returned instead of a row. Every statement is recorded so a
// test can prove which ones ran.
type supportsLockProbe struct {
	mu        sync.Mutex
	statement []string
	lock      func() (bool, error)
	unlock    func() (bool, error)
	attempted chan struct{}
}

func (p *supportsLockProbe) Connect(context.Context) (driver.Conn, error) {
	return &supportsLockProbeConn{probe: p}, nil
}

func (p *supportsLockProbe) Driver() driver.Driver { return supportsLockProbeDriver{} }

func (p *supportsLockProbe) statements() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.statement...)
}

type supportsLockProbeDriver struct{}

func (supportsLockProbeDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("open through the connector")
}

type supportsLockProbeConn struct{ probe *supportsLockProbe }

func (c *supportsLockProbeConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("prepare not supported")
}

func (c *supportsLockProbeConn) Close() error { return nil }

func (c *supportsLockProbeConn) Begin() (driver.Tx, error) {
	return nil, errors.New("transaction not supported")
}

func (c *supportsLockProbeConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	p := c.probe
	p.mu.Lock()
	p.statement = append(p.statement, query)
	p.mu.Unlock()
	var reply func() (bool, error)
	switch {
	case strings.Contains(query, "pg_try_advisory_lock"):
		reply = p.lock
		if p.attempted != nil {
			defer func() {
				select {
				case p.attempted <- struct{}{}:
				default:
				}
			}()
		}
	case strings.Contains(query, "pg_advisory_unlock"):
		reply = p.unlock
	default:
		return nil, errors.New("unexpected statement: " + query)
	}
	granted, err := reply()
	if err != nil {
		return nil, err
	}
	return &supportsLockProbeRows{value: granted}, nil
}

var _ driver.QueryerContext = (*supportsLockProbeConn)(nil)

type supportsLockProbeRows struct {
	value bool
	done  bool
}

func (r *supportsLockProbeRows) Columns() []string { return []string{"granted"} }
func (r *supportsLockProbeRows) Close() error      { return nil }
func (r *supportsLockProbeRows) Next(dest []driver.Value) error {
	if r.done {
		return io.EOF
	}
	dest[0] = r.value
	r.done = true
	return nil
}

func lockReply(granted bool) func() (bool, error) {
	return func() (bool, error) { return granted, nil }
}

// TestWithAdvisoryLeadershipElectsOneRunner proves the election: the
// pass runs only for the session that gets the advisory lock, a contended
// session skips without running or unlocking, and a lock that cannot be
// released is reported with the pass result instead of being dropped.
func TestWithAdvisoryLeadershipElectsOneRunner(t *testing.T) {
	t.Parallel()
	passErr := errors.New("pass failed")
	for name, tc := range map[string]struct {
		probe      *supportsLockProbe
		fn         func(context.Context) error
		wantRan    bool
		wantErr    string
		wantIsErr  error
		wantUnlock bool
	}{
		"elected runs the pass and releases the lock": {
			probe: &supportsLockProbe{lock: lockReply(true), unlock: lockReply(true)}, wantRan: true, wantUnlock: true,
		},
		"contended skips the pass and never unlocks": {
			probe: &supportsLockProbe{lock: lockReply(false), unlock: lockReply(true)},
		},
		"a failed pass is returned and the lock is still released": {
			probe: &supportsLockProbe{lock: lockReply(true), unlock: lockReply(true)},
			fn:    func(context.Context) error { return passErr }, wantRan: true, wantIsErr: passErr, wantUnlock: true,
		},
		"an unconfirmed acquire is an error and runs nothing": {
			probe:   &supportsLockProbe{lock: func() (bool, error) { return false, errors.New("connection reset") }, unlock: lockReply(true)},
			wantErr: "acquire supports backfill lock",
		},
		"a lock the session no longer holds is reported": {
			probe: &supportsLockProbe{lock: lockReply(true), unlock: lockReply(false)}, wantRan: true,
			wantErr: "session did not hold lock", wantUnlock: true,
		},
		"an unlock failure is reported next to a pass failure": {
			probe: &supportsLockProbe{lock: lockReply(true), unlock: func() (bool, error) { return false, errors.New("unlock reset") }},
			fn:    func(context.Context) error { return passErr }, wantRan: true,
			wantIsErr: passErr, wantErr: "release supports backfill lock", wantUnlock: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			database := sql.OpenDB(tc.probe)
			defer database.Close()
			fnRan := false
			ran, err := withAdvisoryLeadership(context.Background(), database, supportsBackfillAdvisoryLockClass, 10880, func(ctx context.Context) error {
				fnRan = true
				if tc.fn != nil {
					return tc.fn(ctx)
				}
				return nil
			})
			if ran != tc.wantRan || fnRan != tc.wantRan {
				t.Fatalf("ran = %v, fn ran = %v, want both %v", ran, fnRan, tc.wantRan)
			}
			if tc.wantErr == "" && tc.wantIsErr == nil && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("error = %v, want it to contain %q", err, tc.wantErr)
			}
			if tc.wantIsErr != nil && !errors.Is(err, tc.wantIsErr) {
				t.Fatalf("error = %v, want it to wrap %v", err, tc.wantIsErr)
			}
			unlocked := false
			for _, statement := range tc.probe.statements() {
				if strings.Contains(statement, "pg_advisory_unlock") {
					unlocked = true
				}
			}
			if unlocked != tc.wantUnlock {
				t.Fatalf("unlock ran = %v, want %v (statements %q)", unlocked, tc.wantUnlock, tc.probe.statements())
			}
		})
	}
}

// syncBuffer is a bytes.Buffer safe for a logger written from a loop
// goroutine while the test reads it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *syncBuffer) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Len()
}
