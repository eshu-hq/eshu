// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// TestInstrumentedDBExecLockedWriteBatchRequiresInnerCapability pins that the
// wrapper forwards the capability and never degrades it: an inner handle that
// cannot send the batch yields db.ErrLockedWriteBatchUnsupported.
func TestInstrumentedDBExecLockedWriteBatchRequiresInnerCapability(t *testing.T) {
	t.Parallel()

	inner := &instrumentedTestExecQueryer{}
	_, err := (&InstrumentedDB{Inner: inner, StoreName: "reducer"}).ExecLockedWriteBatch(
		context.Background(), db.LockedWriteBatch{Summary: "s"})
	if !errors.Is(err, db.ErrLockedWriteBatchUnsupported) {
		t.Fatalf("ExecLockedWriteBatch() error = %v, want db.ErrLockedWriteBatchUnsupported", err)
	}
	if inner.execCalled || inner.queryCalled {
		t.Fatal("ExecLockedWriteBatch() ran a statement on an unsupported inner handle")
	}
}
