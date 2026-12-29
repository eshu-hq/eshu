// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import (
	"context"
	"database/sql"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type stubExecQueryer struct{}

func (stubExecQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, nil
}

func (stubExecQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, nil
}

type stubQueryWrapper struct {
	stubExecQueryer
	calls int
}

func (w *stubQueryWrapper) WrapTxQueryer(tx db.ExecQueryer) db.ExecQueryer {
	w.calls++
	return tx
}

func TestQueryInstrumentWrapperContract(t *testing.T) {
	t.Parallel()

	inner := stubExecQueryer{}
	var wrapper QueryInstrumentWrapper = &stubQueryWrapper{}
	got := wrapper.WrapTxQueryer(inner)
	if got != inner {
		t.Fatalf("WrapTxQueryer returned %T, want inner stubExecQueryer", got)
	}
	if wrapper.(*stubQueryWrapper).calls != 1 {
		t.Fatalf("WrapTxQueryer calls = %d, want 1", wrapper.(*stubQueryWrapper).calls)
	}
}
