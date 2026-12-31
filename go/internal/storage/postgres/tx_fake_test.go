// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	factstreaming "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/streaming"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion/reopen"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
)

type fakeTransactionalDB struct {
	tx             *fakeTx
	txs            []*fakeTx
	beginCalls     int
	beginErr       error
	queries        []fakeQueryCall
	queryResponses []queueFakeRows
	recheckRows    map[string]queueFakeRows
}

func (f *fakeTransactionalDB) Begin(context.Context) (db.Transaction, error) {
	f.beginCalls++
	if f.beginErr != nil {
		return nil, f.beginErr
	}
	if len(f.txs) > 0 {
		tx := f.txs[0]
		f.txs = f.txs[1:]
		return f.withRecheckRows(tx), nil
	}
	return f.withRecheckRows(f.tx), nil
}

func (f *fakeTransactionalDB) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	if query == insertMaintenanceReopenOwedQuery {
		return fakeResult{}, nil
	}
	return nil, errors.New("unexpected ExecContext on outer db")
}

func (f *fakeTransactionalDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	f.queries = append(f.queries, fakeQueryCall{query: query, args: args})
	if isTerraformRemoteStateReaderScan(query) {
		return &queueFakeRows{}, nil
	}
	if query == backfill.OpenRepositoryRetirementsCountQuery {
		return &queueFakeRows{rows: [][]any{{int64(0)}}}, nil
	}
	if len(f.queryResponses) == 0 {
		if strings.Contains(query, "FROM fact_records") && strings.Contains(query, "fact_kind = 'repository'") {
			return &queueFakeRows{}, nil
		}
		if query == backfill.ActiveScopeGenerationStateQuery ||
			query == backfill.LookupArgoCDManifestScopeIndexQuery ||
			query == backfill.ListArgoCDBearingPartitionsQuery {
			return &queueFakeRows{}, nil
		}
		return nil, errors.New("unexpected QueryContext on outer db")
	}
	rows := f.queryResponses[0]
	f.queryResponses = f.queryResponses[1:]
	f.rememberRecheckRead(query, rows)
	if rows.err != nil {
		return nil, rows.err
	}
	return &rows, nil
}

var guardRecheckQueries = map[string]bool{
	pgingestion.UnchangedGenerationCandidateQuery:   true,
	pgingestion.SuccessorGuardActiveGenerationQuery: true,
}

func (f *fakeTransactionalDB) rememberRecheckRead(query string, rows queueFakeRows) {
	if !guardRecheckQueries[query] {
		return
	}
	if f.recheckRows == nil {
		f.recheckRows = map[string]queueFakeRows{}
	}
	f.recheckRows[query] = queueFakeRows{rows: rows.rows, err: rows.err}
}

func (f *fakeTransactionalDB) withRecheckRows(tx *fakeTx) *fakeTx {
	if tx != nil && f.recheckRows != nil {
		tx.recheckRows = f.recheckRows
	}
	return tx
}

type fakeTx struct {
	execs          []fakeExecCall
	queries        []fakeQueryCall
	execErrors     map[int]error
	queryResponses []queueFakeRows
	committed      bool
	rolledBack     bool
	rollbackHook   func()
	recheckRows    map[string]queueFakeRows
}

func (f *fakeTx) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	callIndex := len(f.execs)
	f.execs = append(f.execs, fakeExecCall{query: query, args: args})
	if err := f.execErrors[callIndex]; err != nil {
		return nil, err
	}
	return fakeResult{}, nil
}

func (f *fakeTx) recheckRead(query string) (db.Rows, bool, error) {
	if !guardRecheckQueries[query] {
		return nil, false, nil
	}
	rows, ok := f.recheckRows[query]
	if !ok {
		return nil, true, errors.New("unexpected recheck query in transaction: no pre-tx read to mirror")
	}
	if rows.err != nil {
		return nil, true, rows.err
	}
	return &queueFakeRows{rows: rows.rows}, true, nil
}

func (f *fakeTx) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	f.queries = append(f.queries, fakeQueryCall{query: query, args: args})
	if rows, ok, err := f.recheckRead(query); ok {
		return rows, err
	}
	if strings.Contains(query, "reducer_waiting_items") && strings.Contains(query, "reopened") {
		return &queueFakeRows{rows: [][]any{{int64(0), int64(0)}}}, nil
	}
	if len(f.queryResponses) > 0 {
		rows := f.queryResponses[0]
		f.queryResponses = f.queryResponses[1:]
		if rows.err != nil {
			return nil, rows.err
		}
		return &rows, nil
	}
	if query == backfill.ActiveRepositoryGenerationsQuery || query == backfill.ActiveScopeGenerationPartitionsQuery {
		return &queueFakeRows{}, nil
	}
	if strings.Contains(query, "FROM fact_records") && strings.Contains(query, "fact_kind = 'repository'") {
		return &queueFakeRows{}, nil
	}
	if strings.Contains(query, "INSERT INTO fact_records") && strings.Contains(query, "RETURNING fact_id") {
		rows := make([][]any, 0, len(args)/factstreaming.ColumnsPerFactRow)
		for off := 0; off < len(args); off += factstreaming.ColumnsPerFactRow {
			rows = append(rows, []any{args[off].(string)})
		}
		return &queueFakeRows{rows: rows}, nil
	}
	if strings.Contains(query, "WITH gate AS") && strings.Contains(query, "INSERT INTO ingestion_scopes") {
		return &queueFakeRows{rows: [][]any{{sql.NullString{}, sql.NullString{}}}}, nil
	}
	if strings.Contains(query, "domain = 'code_import_repo_edge'") || strings.Contains(query, "domain = 'deployment_mapping'") {
		return &queueFakeRows{}, nil
	}
	if query == reopen.ListMaintenanceReopenOwedQuery ||
		query == reopen.ListMaintenanceReopenInFlightQuery {
		return &queueFakeRows{}, nil
	}
	if query == backfill.ListSucceededReducerWorkItemsByDomainQuery {
		return &queueFakeRows{}, nil
	}
	if query == backfill.ListDeployableUnitReopenCandidatesQuery ||
		query == backfill.ListAWSDriftReopenCandidatesQuery ||
		query == reopen.ListContainerIdentityReopenCandidatesQuery ||
		query == reopen.ListKubernetesCorrelationReopenCandidatesQuery ||
		query == reopen.ListKubernetesTopologyReopenCandidatesQuery ||
		query == backfill.ListCorpusReopenCandidatesQueries["workload_materialization"] ||
		query == backfill.ListCorpusReopenCandidatesQueries["service_catalog_correlation"] {
		return &queueFakeRows{}, nil
	}
	if query == reducerqueue.ReopenWaitingRowsQuery || query == reducerqueue.WakeNarrowedCorpusWaitsForScopeQuery {
		return &queueFakeRows{rows: [][]any{{int64(0), int64(0)}}}, nil
	}
	if strings.Contains(query, "FROM deferred_backfill_partition_memo") ||
		strings.HasPrefix(query, backfill.ActiveScopeGenerationQuery) ||
		strings.HasPrefix(query, backfill.ActiveScopeGenerationStateQuery) ||
		query == backfill.LookupArgoCDManifestScopeIndexQuery ||
		query == backfill.ListArgoCDBearingPartitionsQuery {
		return &queueFakeRows{}, nil
	}
	return nil, errors.New("unexpected query in transaction")
}

func (f *fakeTx) Commit() error {
	f.committed = true
	return nil
}

func (f *fakeTx) Rollback() error {
	if f.rollbackHook != nil {
		f.rollbackHook()
	}
	f.rolledBack = true
	return nil
}
