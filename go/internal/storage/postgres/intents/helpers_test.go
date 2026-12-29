// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intents

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

func execLockedWriteBatchOver(ctx context.Context, e db.Executor, batch db.LockedWriteBatch) (db.LockedWriteResult, error) {
	if _, err := e.ExecContext(ctx, batch.LockSQL, batch.LockArgs...); err != nil {
		return db.LockedWriteResult{}, err
	}
	result, err := e.ExecContext(ctx, batch.WriteSQL, batch.WriteArgs...)
	if err != nil {
		return db.LockedWriteResult{LockGranted: true}, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return db.LockedWriteResult{LockGranted: true}, err
	}
	return db.LockedWriteResult{LockGranted: true, RowsAffected: affected}, nil
}

func isLeaseDomainLock(query string) bool { return query == lockPartitionLeaseDomainSQL }

type leaseClaimResult int64

func (leaseClaimResult) LastInsertId() (int64, error)   { return 0, nil }
func (r leaseClaimResult) RowsAffected() (int64, error) { return int64(r), nil }

type acceptanceWriterTestDB struct {
	intentWrites      int
	acceptanceWrites  int
	storedIntentIDs   []string
	storedAcceptances []string
	staleKeys         map[string]struct{}
}

func (database *acceptanceWriterTestDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	if strings.Contains(query, "INSERT INTO shared_projection_intents") {
		database.intentWrites++
		for i := 0; i < len(args); i += columnsPerSharedIntent {
			database.storedIntentIDs = append(database.storedIntentIDs, args[i].(string))
		}
		return sharedIntentResult{}, nil
	}
	return nil, fmt.Errorf("unexpected exec query: %s", query)
}

func (database *acceptanceWriterTestDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	if !strings.Contains(query, "INSERT INTO shared_projection_acceptance") {
		return nil, fmt.Errorf("unexpected query: %s", query)
	}
	database.acceptanceWrites++
	returned := &fake.Rows{}
	for i := 0; i < len(args); i += acceptanceColumnsPerRow {
		key := fmt.Sprintf("%s|%s|%s", args[i].(string), args[i+1].(string), args[i+2].(string))
		if _, stale := database.staleKeys[key]; stale {
			continue
		}
		database.storedAcceptances = append(database.storedAcceptances, key)
		returned.Data = append(returned.Data, []any{args[i], args[i+1], args[i+2]})
	}
	return returned, nil
}
