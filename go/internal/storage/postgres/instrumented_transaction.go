// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// InstrumentedDB must keep offering the snapshot capability: the rule-pack
// fact reader asserts it at runtime and silently loses its single-snapshot read
// if the method is ever removed.
var _ db.ReadOnlyRepeatableReadBeginner = (*InstrumentedDB)(nil)

// Begin proxies to the inner database if it implements Beginner, wrapping the
// returned transaction so its ExecContext/QueryContext calls still record
// eshu_dp_postgres_query_duration_seconds (#5848 adjacent fix).
//
// Before this, InstrumentedDB.Begin returned the RAW inner transaction
// unwrapped: every statement issued inside it bypassed InstrumentedDB's
// instrumentation entirely, silently. That was latent as long as no
// production writer used a transaction over an InstrumentedDB-wrapped
// connection; aws_cloud_runtime_drift's insert-admission/insert/retire
// transaction (#5848) is the first to route real per-write Postgres
// statements through Begin, and go/internal/replay/costcounting's committed
// cost budget for that domain caught the resulting silent drop to zero
// observations before this shipped (a false-green histogram is the exact
// shape the cost-counting gate's "observations == 0" guard exists to catch).
// PostgresServiceMaterializationWriter (#1943) already routes its commits
// through this same unwrapped path in production; this fix closes the gap for
// it too, though no committed cost budget exercises it today.
func (database *InstrumentedDB) Begin(ctx context.Context) (db.Transaction, error) {
	beginner, ok := database.Inner.(db.Beginner)
	if !ok {
		return nil, fmt.Errorf("inner database does not support transactions")
	}
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return database.instrumentTransaction(tx), nil
}

// BeginReadOnlyRepeatableRead proxies the snapshot transaction capability and
// preserves query instrumentation inside the returned transaction.
func (database *InstrumentedDB) BeginReadOnlyRepeatableRead(ctx context.Context) (db.Transaction, error) {
	beginner, ok := database.Inner.(db.ReadOnlyRepeatableReadBeginner)
	if !ok {
		return nil, fmt.Errorf("inner database does not support read-only repeatable-read transactions")
	}
	tx, err := beginner.BeginReadOnlyRepeatableRead(ctx)
	if err != nil {
		return nil, err
	}
	return database.instrumentTransaction(tx), nil
}

// OpenBackfillPageConn forwards the bounded-backfill dedicated-connection
// capability to the inner database when it offers one (issue #11470). The
// production ingester wraps postgres.SQLDB in *InstrumentedDB, and the
// backfill page runner only stamps its SET LOCAL statement_timeout and
// application_name guards on the provider leg: without this forward the
// runner silently fell back to unguarded pooled queries. An inner handle
// without the capability fails loudly so the mis-wiring surfaces instead of
// degrading to unguarded reads.
func (database *InstrumentedDB) OpenBackfillPageConn(ctx context.Context) (backfill.PageConn, error) {
	provider, ok := database.Inner.(backfill.PageConnProvider)
	if !ok {
		return nil, fmt.Errorf("inner database %T does not support backfill page connections", database.Inner)
	}
	return provider.OpenBackfillPageConn(ctx)
}

// Conn forwards dedicated-connection acquisition to the inner database when
// supported, preserving session-scoped advisory lock ownership across
// InstrumentedDB wrappers.
func (database *InstrumentedDB) Conn(ctx context.Context) (*sql.Conn, error) {
	provider, ok := database.Inner.(interface {
		Conn(context.Context) (*sql.Conn, error)
	})
	if !ok {
		return nil, fmt.Errorf("inner database %T does not support dedicated connections", database.Inner)
	}
	return provider.Conn(ctx)
}

func (database *InstrumentedDB) instrumentTransaction(tx db.Transaction) db.Transaction {
	return &instrumentedTransaction{
		tx:          tx,
		instruments: database.Instruments,
		storeName:   database.StoreName,
	}
}

// WrapTxQueryer returns an *InstrumentedDB wrapping tx with this handle's
// Tracer, Instruments, and StoreName so leaf packages running a query-local
// transaction preserve postgres.query spans without importing the root package.
func (database *InstrumentedDB) WrapTxQueryer(tx db.ExecQueryer) db.ExecQueryer {
	return &InstrumentedDB{
		Inner:       tx,
		Tracer:      database.Tracer,
		Instruments: database.Instruments,
		StoreName:   database.StoreName,
	}
}

// Compile-time proof that the production wrapper stays on the guarded
// provider leg of runGuardedBackfillQuery (issue #11470) and satisfies the
// leaf transaction instrumentation seam.
var (
	_ backfill.PageConnProvider       = (*InstrumentedDB)(nil)
	_ pgshared.QueryInstrumentWrapper = (*InstrumentedDB)(nil)
)

// instrumentedTransaction wraps a Transaction so its ExecContext/QueryContext
// calls record the same eshu_dp_postgres_query_duration_seconds histogram
// InstrumentedDB records for non-transactional calls. Transactional statements
// get no span: bulk writers label a transaction once with db.WithQuerySummary
// and exec once per batch, and would emit a span per batch.
type instrumentedTransaction struct {
	tx          db.Transaction
	instruments *telemetry.Instruments
	storeName   string
}

// ExecContext wraps the inner transaction's ExecContext with the same
// duration metric InstrumentedDB.ExecContext records.
func (t *instrumentedTransaction) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	start := time.Now()
	result, err := t.tx.ExecContext(ctx, query, args...)
	t.record(ctx, "write", start)
	return result, err
}

// QueryContext wraps the inner transaction's QueryContext with the same
// duration metric InstrumentedDB.QueryContext records.
func (t *instrumentedTransaction) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	start := time.Now()
	rows, err := t.tx.QueryContext(ctx, query, args...)
	t.record(ctx, "read", start)
	return rows, err
}

func (t *instrumentedTransaction) record(ctx context.Context, operation string, start time.Time) {
	if t.instruments == nil {
		return
	}
	t.instruments.PostgresQueryDuration.Record(
		ctx, time.Since(start).Seconds(),
		metric.WithAttributes(
			attribute.String("operation", operation),
			attribute.String("store", t.storeName),
		),
	)
}

// Commit commits the wrapped transaction.
func (t *instrumentedTransaction) Commit() error { return t.tx.Commit() }

// Rollback rolls back the wrapped transaction.
func (t *instrumentedTransaction) Rollback() error { return t.tx.Rollback() }
