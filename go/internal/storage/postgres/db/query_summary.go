// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package db

import "context"

// querySummaryKey carries a bounded name for the Postgres statement a caller
// is about to run.
type querySummaryKey struct{}

// WithQuerySummary labels ctx with a bounded statement name. InstrumentedDB
// stamps it as db.query.summary on the postgres.query span of a read, and gives
// a labeled statement executed inside its transaction a postgres.exec span
// carrying the same attribute.
func WithQuerySummary(ctx context.Context, summary string) context.Context {
	return context.WithValue(ctx, querySummaryKey{}, summary)
}

// QuerySummaryFromContext returns the read name WithQuerySummary set, or "".
func QuerySummaryFromContext(ctx context.Context) string {
	summary, _ := ctx.Value(querySummaryKey{}).(string)
	return summary
}
