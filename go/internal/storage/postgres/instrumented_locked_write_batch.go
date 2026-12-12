// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// lockWaitSecondsAttribute carries a locked write batch's server-measured lock
// wait on its postgres.exec span.
const lockWaitSecondsAttribute = "eshu.postgres.lock_wait_seconds"

// ExecLockedWriteBatch forwards db.LockedWriteBatcher to the inner database.
// It records one postgres.exec span per batch, carrying the batch's
// db.query.summary and, once the lock was granted, the server-measured lock
// wait as eshu.postgres.lock_wait_seconds; and one
// eshu_dp_postgres_query_duration_seconds observation (operation=write) that
// covers the batch through COMMIT. An inner database without the capability
// yields db.ErrLockedWriteBatchUnsupported and records nothing.
func (database *InstrumentedDB) ExecLockedWriteBatch(ctx context.Context, batch db.LockedWriteBatch) (db.LockedWriteResult, error) {
	batcher, ok := database.Inner.(db.LockedWriteBatcher)
	if !ok {
		return db.LockedWriteResult{}, fmt.Errorf("inner database %T: %w", database.Inner, db.ErrLockedWriteBatchUnsupported)
	}
	start := time.Now()
	var span trace.Span
	if database.Tracer != nil {
		ctx, span = database.Tracer.Start(
			ctx, telemetry.SpanPostgresExec,
			trace.WithAttributes(
				attribute.String("db.system", "postgresql"),
				attribute.String("db.operation", "exec"),
				attribute.String("eshu.store", database.StoreName),
				attribute.String("db.query.summary", batch.Summary),
			),
		)
		defer span.End()
	}
	result, err := batcher.ExecLockedWriteBatch(ctx, batch)
	if span != nil {
		if result.LockGranted {
			span.SetAttributes(attribute.Float64(lockWaitSecondsAttribute, result.LockWaitSeconds))
		}
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
		}
	}
	if database.Instruments != nil {
		database.Instruments.PostgresQueryDuration.Record(
			ctx, time.Since(start).Seconds(),
			metric.WithAttributes(
				attribute.String("operation", "write"),
				attribute.String("store", database.StoreName),
			),
		)
	}
	return result, err
}

// The production reducer wraps SQLDB in InstrumentedDB; both must send the
// partition lease batch.
var (
	_ db.LockedWriteBatcher = SQLDB{}
	_ db.LockedWriteBatcher = (*InstrumentedDB)(nil)
)
