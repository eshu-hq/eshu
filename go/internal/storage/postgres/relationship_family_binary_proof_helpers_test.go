// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const (
	relationshipFamilyBinaryProofCandidateDatabase = "ifa_relationship_family_retained_proof"
	relationshipFamilyBinaryProofBaselineDatabase  = "ifa_relationship_family_retained_baseline"
	relationshipFamilyBinaryProofCandidateConfirm  = "isolated-write-proof"
	relationshipFamilyBinaryProofBaselineConfirm   = "isolated-baseline-proof"
	relationshipFamilyBinaryProofBarrierTimeout    = 5 * time.Second
)

type relationshipFamilyReadCallBarrier struct {
	target      int64
	timeout     time.Duration
	arrived     atomic.Int64
	release     chan struct{}
	releaseOnce sync.Once
}

func newRelationshipFamilyReadCallBarrier(target int, timeout time.Duration) *relationshipFamilyReadCallBarrier {
	if target <= 1 {
		return nil
	}
	if timeout <= 0 {
		timeout = relationshipFamilyBinaryProofBarrierTimeout
	}
	return &relationshipFamilyReadCallBarrier{
		target:  int64(target),
		timeout: timeout,
		release: make(chan struct{}),
	}
}

func (b *relationshipFamilyReadCallBarrier) open() {
	b.releaseOnce.Do(func() {
		close(b.release)
	})
}

func (b *relationshipFamilyReadCallBarrier) wait(ctx context.Context) {
	if b == nil || b.target <= 1 {
		return
	}
	select {
	case <-b.release:
		return
	default:
	}

	if b.arrived.Add(1) >= b.target {
		b.open()
		return
	}

	timer := time.NewTimer(b.timeout)
	defer timer.Stop()

	select {
	case <-b.release:
	case <-timer.C:
		b.open()
	case <-ctx.Done():
		b.open()
	}
}

func newRelationshipFamilyBinaryProofDB(
	sqlDB *sql.DB,
	mode string,
	minReadCalls int,
) *relationshipFamilyBinaryProofDB {
	instrumented := &relationshipFamilyBinaryProofDB{SQLDB: SQLDB{DB: sqlDB}}
	if mode == "local-baseline" || mode == "local-candidate" {
		instrumented.readCallBarrier = newRelationshipFamilyReadCallBarrier(
			minReadCalls,
			relationshipFamilyBinaryProofBarrierTimeout,
		)
	}
	return instrumented
}

type relationshipFamilyBinaryProofOverlapTracker struct {
	current atomic.Int64
	maximum atomic.Int64
}

func (t *relationshipFamilyBinaryProofOverlapTracker) begin() {
	active := t.current.Add(1)
	for {
		peak := t.maximum.Load()
		if active <= peak || t.maximum.CompareAndSwap(peak, active) {
			return
		}
	}
}

func (t *relationshipFamilyBinaryProofOverlapTracker) end() {
	t.current.Add(-1)
}

func (t *relationshipFamilyBinaryProofOverlapTracker) active() int {
	return int(t.current.Load())
}

func (t *relationshipFamilyBinaryProofOverlapTracker) peak() int {
	return int(t.maximum.Load())
}

type relationshipFamilyBinaryProofDB struct {
	SQLDB
	queryOverride   string
	readCallBarrier *relationshipFamilyReadCallBarrier
	readCalls       relationshipFamilyBinaryProofOverlapTracker
	readCursors     relationshipFamilyBinaryProofOverlapTracker
	writeTx         relationshipFamilyBinaryProofOverlapTracker
	writeCalls      relationshipFamilyBinaryProofOverlapTracker
	queryTasks      atomic.Int64
	loadedFacts     atomic.Int64
	loadedIDs       relationshipFamilyBinaryProofFactIDs
}

func (database *relationshipFamilyBinaryProofDB) QueryContext(
	ctx context.Context,
	query string,
	args ...any,
) (db.Rows, error) {
	if query != backfill.ListDeferredScopedRelationshipFactRecordsQuery {
		return database.SQLDB.QueryContext(ctx, query, args...)
	}
	return database.queryDeferredFacts(ctx, database.SQLDB.QueryContext, query, args...)
}

func (database *relationshipFamilyBinaryProofDB) queryDeferredFacts(
	ctx context.Context,
	run func(context.Context, string, ...any) (db.Rows, error),
	query string,
	args ...any,
) (db.Rows, error) {
	database.queryTasks.Add(1)
	database.readCalls.begin()
	if database.readCallBarrier != nil {
		database.readCallBarrier.wait(ctx)
	}
	delegatedQuery := query
	if database.queryOverride != "" {
		delegatedQuery = database.queryOverride
	}
	rows, err := run(ctx, delegatedQuery, args...)
	database.readCalls.end()
	if err != nil {
		return nil, err
	}

	database.readCursors.begin()
	return &relationshipFamilyBinaryProofRows{
		Rows: rows,
		onScan: func(factID string) error {
			if strings.TrimSpace(factID) == "" {
				return fmt.Errorf("deferred proof query returned an empty fact_id")
			}
			database.loadedFacts.Add(1)
			database.loadedIDs.add(factID)
			return nil
		},
		onClose: database.readCursors.end,
	}, nil
}

type relationshipFamilyBinaryProofFactIDs struct {
	mu         sync.Mutex
	ids        map[string]struct{}
	duplicates int64
}

func (s *relationshipFamilyBinaryProofFactIDs) add(factID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ids == nil {
		s.ids = make(map[string]struct{})
	}
	if _, exists := s.ids[factID]; exists {
		s.duplicates++
		return
	}
	s.ids[factID] = struct{}{}
}

func (s *relationshipFamilyBinaryProofFactIDs) snapshot() (map[string]struct{}, int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := make(map[string]struct{}, len(s.ids))
	for factID := range s.ids {
		result[factID] = struct{}{}
	}
	return result, s.duplicates
}

func (database *relationshipFamilyBinaryProofDB) OpenBackfillPageConn(
	ctx context.Context,
) (backfill.PageConn, error) {
	conn, err := database.SQLDB.OpenBackfillPageConn(ctx)
	if err != nil {
		return nil, err
	}
	return &relationshipFamilyBinaryProofPageConn{
		PageConn: conn,
		owner:    database,
	}, nil
}

type relationshipFamilyBinaryProofPageConn struct {
	backfill.PageConn
	owner *relationshipFamilyBinaryProofDB
}

func (c *relationshipFamilyBinaryProofPageConn) QueryContext(
	ctx context.Context,
	query string,
	args ...any,
) (db.Rows, error) {
	if query != backfill.ListDeferredScopedRelationshipFactRecordsQuery {
		return c.PageConn.QueryContext(ctx, query, args...)
	}
	return c.owner.queryDeferredFacts(ctx, c.PageConn.QueryContext, query, args...)
}

func (c *relationshipFamilyBinaryProofPageConn) Begin(ctx context.Context) (db.Transaction, error) {
	tx, err := c.PageConn.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &relationshipFamilyBinaryProofPageTx{
		Transaction: tx,
		owner:       c.owner,
	}, nil
}

type relationshipFamilyBinaryProofPageTx struct {
	db.Transaction
	owner *relationshipFamilyBinaryProofDB
}

func (tx *relationshipFamilyBinaryProofPageTx) QueryContext(
	ctx context.Context,
	query string,
	args ...any,
) (db.Rows, error) {
	if query != backfill.ListDeferredScopedRelationshipFactRecordsQuery {
		return tx.Transaction.QueryContext(ctx, query, args...)
	}
	return tx.owner.queryDeferredFacts(ctx, tx.Transaction.QueryContext, query, args...)
}

func (database *relationshipFamilyBinaryProofDB) Begin(ctx context.Context) (db.Transaction, error) {
	tx, err := database.SQLDB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	database.writeTx.begin()
	return &relationshipFamilyBinaryProofTx{
		Transaction: tx,
		onDone:      database.writeTx.end,
		writeCalls:  &database.writeCalls,
	}, nil
}

type relationshipFamilyBinaryProofRows struct {
	db.Rows
	once    sync.Once
	onScan  func(string) error
	onClose func()
}

func (r *relationshipFamilyBinaryProofRows) Scan(dest ...any) error {
	if err := r.Rows.Scan(dest...); err != nil {
		return err
	}
	if len(dest) == 0 {
		return fmt.Errorf("deferred proof query scan has no fact_id destination")
	}
	factID, ok := dest[0].(*string)
	if !ok {
		return fmt.Errorf("deferred proof query fact_id destination has type %T, want *string", dest[0])
	}
	return r.onScan(*factID)
}

func (r *relationshipFamilyBinaryProofRows) Close() error {
	err := r.Rows.Close()
	r.once.Do(r.onClose)
	return err
}

type relationshipFamilyBinaryProofTx struct {
	db.Transaction
	once       sync.Once
	onDone     func()
	writeCalls *relationshipFamilyBinaryProofOverlapTracker
}

func (tx *relationshipFamilyBinaryProofTx) ExecContext(
	ctx context.Context,
	query string,
	args ...any,
) (sql.Result, error) {
	tx.writeCalls.begin()
	defer tx.writeCalls.end()
	return tx.Transaction.ExecContext(ctx, query, args...)
}

func (tx *relationshipFamilyBinaryProofTx) QueryContext(
	ctx context.Context,
	query string,
	args ...any,
) (db.Rows, error) {
	tx.writeCalls.begin()
	defer tx.writeCalls.end()
	return tx.Transaction.QueryContext(ctx, query, args...)
}

func (tx *relationshipFamilyBinaryProofTx) Commit() error {
	err := tx.Transaction.Commit()
	tx.once.Do(tx.onDone)
	return err
}

func (tx *relationshipFamilyBinaryProofTx) Rollback() error {
	err := tx.Transaction.Rollback()
	tx.once.Do(tx.onDone)
	return err
}

func parseRelationshipFamilyBinaryProofPositiveInt(raw string) (int64, error) {
	value, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse positive integer %q: %w", raw, err)
	}
	if value <= 0 {
		return 0, fmt.Errorf("value must be positive, got %d", value)
	}
	return value, nil
}

func validateRelationshipFamilyBinaryProofDatabase(database, schema, mode, confirm string) error {
	var wantDatabase, wantConfirm string
	switch mode {
	case "baseline":
		wantDatabase = relationshipFamilyBinaryProofBaselineDatabase
		wantConfirm = relationshipFamilyBinaryProofBaselineConfirm
	case "candidate":
		wantDatabase = relationshipFamilyBinaryProofCandidateDatabase
		wantConfirm = relationshipFamilyBinaryProofCandidateConfirm
	default:
		return fmt.Errorf("binary proof mode = %q, want baseline or candidate", mode)
	}
	if database != wantDatabase {
		return fmt.Errorf("refusing %s binary proof against database %q; want %q", mode, database, wantDatabase)
	}
	if schema != "public" {
		return fmt.Errorf("refusing binary proof in schema %q; want public", schema)
	}
	if confirm != wantConfirm {
		return fmt.Errorf("refusing %s binary proof without confirmation %q", mode, wantConfirm)
	}
	return nil
}
