// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package lines

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

// cancelPoisonConnector models pgx/v5/stdlib's mid-query cancellation behavior
// on a pinned *sql.Conn: if the context passed to an in-flight SELECT 1 is
// cancelled before the server replies, the underlying driver connection is
// poisoned and returns driver.ErrBadConn for subsequent calls on that conn.
type cancelPoisonConnector struct {
	pingStarted chan struct{}
	releasePing chan struct{}
	startOnce   sync.Once
}

func (c *cancelPoisonConnector) Connect(context.Context) (driver.Conn, error) {
	return &cancelPoisonConn{parent: c}, nil
}

func (c *cancelPoisonConnector) Driver() driver.Driver { return cancelPoisonDriver{} }

type cancelPoisonDriver struct{}

func (cancelPoisonDriver) Open(string) (driver.Conn, error) { return nil, driver.ErrSkip }

type cancelPoisonConn struct {
	parent   *cancelPoisonConnector
	mu       sync.Mutex
	poisoned bool
}

func (c *cancelPoisonConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (c *cancelPoisonConn) Close() error                        { return nil }
func (c *cancelPoisonConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }

func (c *cancelPoisonConn) ExecContext(ctx context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	c.mu.Lock()
	if c.poisoned {
		c.mu.Unlock()
		return nil, driver.ErrBadConn
	}
	c.mu.Unlock()

	if strings.TrimSpace(query) == "SELECT 1" {
		c.parent.startOnce.Do(func() { close(c.parent.pingStarted) })
		select {
		case <-ctx.Done():
			c.mu.Lock()
			c.poisoned = true
			c.mu.Unlock()
			return nil, driver.ErrBadConn
		case <-c.parent.releasePing:
			return driver.RowsAffected(0), nil
		}
	}
	return driver.RowsAffected(0), nil
}

func (c *cancelPoisonConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	c.mu.Lock()
	poisoned := c.poisoned
	c.mu.Unlock()
	if poisoned {
		return nil, driver.ErrBadConn
	}
	switch {
	case strings.Contains(query, "pg_backend_pid"):
		return &singleValueRows{val: int64(118)}, nil
	case strings.Contains(query, "pg_try_advisory_lock"), strings.Contains(query, "pg_advisory_unlock"):
		return &singleValueRows{val: true}, nil
	default:
		return &singleValueRows{val: ""}, nil
	}
}

type singleValueRows struct {
	val  driver.Value
	done bool
}

func (r *singleValueRows) Columns() []string { return []string{"v"} }
func (r *singleValueRows) Close() error      { return nil }
func (r *singleValueRows) Next(dest []driver.Value) error {
	if r.done {
		return io.EOF
	}
	r.done = true
	dest[0] = r.val
	return nil
}

// TestBulkLoadLockReleaseDoesNotCancelInFlightKeepAlive proves that Release
// waits for an already-started keep-alive SELECT 1 to complete rather than
// cancelling its context mid-flight (which poisons pgx/v5/stdlib's pinned
// *sql.Conn with driver.ErrBadConn and fails pg_advisory_unlock).
func TestBulkLoadLockReleaseDoesNotCancelInFlightKeepAlive(t *testing.T) {
	connector := &cancelPoisonConnector{
		pingStarted: make(chan struct{}),
		releasePing: make(chan struct{}),
	}
	db := sql.OpenDB(connector)
	t.Cleanup(func() { _ = db.Close() })

	ctx := context.Background()
	lock, err := AcquireBulkLoadLock(ctx, db, LockOptions{
		KeepAliveInterval: 5 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("AcquireBulkLoadLock: %v", err)
	}

	select {
	case <-connector.pingStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("keep-alive never started SELECT 1")
	}

	releaseErr := make(chan error, 1)
	go func() {
		releaseErr <- lock.Release(ctx)
	}()

	// Give Release time to invoke stopKeepAlive() while SELECT 1 is still in flight.
	time.Sleep(25 * time.Millisecond)
	close(connector.releasePing)

	select {
	case err := <-releaseErr:
		if err != nil {
			t.Fatalf("Release failed when overlapping an in-flight keep-alive ping: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Release timed out waiting for in-flight keep-alive")
	}
}
