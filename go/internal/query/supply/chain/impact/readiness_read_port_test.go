// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type rejectingReadinessSnapshotStore struct {
	begins  int
	queries int
	err     error
}

func (s *rejectingReadinessSnapshotStore) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	s.queries++
	return nil, errors.New("read bypassed snapshot")
}

func (*rejectingReadinessSnapshotStore) QueryRowContext(context.Context, string, ...any) db.Row {
	return nil
}

func (s *rejectingReadinessSnapshotStore) BeginReadOnlySnapshot(context.Context) (db.ReadTransaction, error) {
	s.begins++
	return nil, s.err
}

func TestReadinessGuardRejectsBeforeBusinessSQL(t *testing.T) {
	for _, query := range []ReadinessQuery{{CVEID: "CVE-2026-1234"}, {RepositoryID: "repo"}} {
		want := errors.New("reader is stale")
		guard := &rejectingReadinessSnapshotStore{err: want}
		store := NewPostgresReadinessStoreWithReadStore(guard)
		_, err := store.ReadSupplyChainImpactReadiness(t.Context(), query)
		if !errors.Is(err, want) || guard.begins != 1 || guard.queries != 0 {
			t.Fatalf("query %+v: error %v, begin %d, business queries %d; want stale reader before SQL", query, err, guard.begins, guard.queries)
		}
	}
}

type failingReadinessTransaction struct {
	queries   int
	sqls      []string
	rollbacks int
	err       error
}

func (tx *failingReadinessTransaction) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	tx.queries++
	tx.sqls = append(tx.sqls, query)
	if tx.queries == 1 {
		// The authority-layout probe runs first and reads present, so
		// the injected failure lands on Group 1 (source_health) as intended.
		return &cov8ImpactRows{rows: [][]any{{"present"}}}, nil
	}
	return nil, tx.err
}

type readinessJITOffStubRow struct{ query string }

func (r readinessJITOffStubRow) Scan(dest ...any) error {
	if len(dest) == 1 {
		if s, ok := dest[0].(*string); ok {
			switch r.query {
			case jitOffSQL:
				*s = "off"
			case readinessJoinCollapseLimitSQL:
				*s = "5"
			}
		}
	}
	return nil
}

func (*failingReadinessTransaction) QueryRowContext(_ context.Context, query string, _ ...any) db.Row {
	return readinessJITOffStubRow{query: query}
}

func (*failingReadinessTransaction) Commit() error { return nil }

func (tx *failingReadinessTransaction) Rollback() error {
	tx.rollbacks++
	return nil
}

type startedReadinessSnapshotStore struct {
	rejectingReadinessSnapshotStore
	transaction *failingReadinessTransaction
}

func (s *startedReadinessSnapshotStore) BeginReadOnlySnapshot(context.Context) (db.ReadTransaction, error) {
	s.begins++
	return s.transaction, nil
}

func TestReadinessQueriesOnlyWithinGuardedSnapshot(t *testing.T) {
	want := errors.New("snapshot query failed")
	transaction := &failingReadinessTransaction{err: want}
	guard := &startedReadinessSnapshotStore{transaction: transaction}
	store := NewPostgresReadinessStoreWithReadStore(guard)
	_, err := store.ReadSupplyChainImpactReadiness(t.Context(), ReadinessQuery{RepositoryID: "repo"})
	if !errors.Is(err, want) || guard.begins != 1 || guard.queries != 0 || transaction.queries != 2 || transaction.rollbacks != 1 {
		t.Fatalf("error %v, begins %d, direct queries %d, transaction queries %d, rollbacks %d; want authority probe plus Group 1 failure inside the snapshot", err, guard.begins, guard.queries, transaction.queries, transaction.rollbacks)
	}
	assertReadinessExecutedGroups(t, transaction.sqls[1:], []string{readinessGroupSourceHealth}, []string{
		"FROM vulnerability_advisory",
		"FROM package_manifest_dependency",
		"scanner_worker_analysis_in_scope",
	})
}
