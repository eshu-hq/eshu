// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// FanOutReadTimeout bounds one holder-read statement. Ten seconds stops a
// regressed plan from pinning a connection and a snapshot, and the pass
// fails (and is retried) rather than proceeding without its holders.
const FanOutReadTimeout = 10 * time.Second

// SetFanOutReadTimeoutQuery scopes the statement timeout to the read
// transaction, so a pooled connection never carries it away.
const SetFanOutReadTimeoutQuery = `SELECT set_config('statement_timeout', $1, true)`

// FanOutHandles carries the connection handles a supply-chain holder read
// runs on, so the fanout and evidence leaves can share the read helpers
// without importing each other or the postgres root package.
type FanOutHandles struct {
	// Beginner opens the short read-only transaction a holder read runs in.
	Beginner db.Beginner
	// DB runs the autocommit statements.
	DB db.ExecQueryer
	// Instruments records the supports reads on
	// eshu_dp_supply_chain_impact_supports_reads_total. Nil records nothing.
	Instruments *telemetry.Instruments
	// ReadTimeout overrides the holder-read statement timeout; zero uses
	// FanOutReadTimeout. Tests shorten it.
	ReadTimeout time.Duration
	// LSNReader, when set, routes bounded holder reads to an LSN-fenced
	// streaming standby with transparent primary fallback.
	LSNReader db.LSNFencedReader
	// LeaseOwner is the reducer worker's lease owner.
	LeaseOwner string
	// Now supplies timestamps; nil uses time.Now in UTC.
	Now func() time.Time
}

// ScopeIDReader runs one bounded scope-id read for the supports holder
// queries. The fanout store implements it; the evidence leaf consumes it
// through this interface so the two leaves never import each other.
type ScopeIDReader interface {
	// ReadScopeIDs returns the scope ids one statement returns.
	ReadScopeIDs(ctx context.Context, query string, args ...any) ([]string, error)
	// ReadScopeIDsFromSupports is ReadScopeIDs for a read that answers from
	// the supports table under one repeatable-read snapshot, counted on
	// the supports reads counter under reader.
	ReadScopeIDsFromSupports(ctx context.Context, reader, query string, args ...any) ([]string, error)
}

// BeginBoundedFanOutRead opens a read-only transaction on h.Beginner with
// the holder-read statement timeout scoped to it. The caller rolls the
// transaction back when done.
func BeginBoundedFanOutRead(ctx context.Context, h FanOutHandles) (db.Transaction, error) {
	if h.Beginner == nil {
		return nil, errors.New("supply chain impact fan-out beginner is required")
	}
	timeout := h.ReadTimeout
	if timeout <= 0 {
		timeout = FanOutReadTimeout
	}
	tx, err := h.Beginner.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin supply chain impact fan-out read: %w", err)
	}
	if _, err := tx.ExecContext(ctx, "SET TRANSACTION READ ONLY"); err != nil {
		_ = tx.Rollback()
		return nil, fmt.Errorf("set supply chain impact fan-out read read-only: %w", err)
	}
	rows, err := tx.QueryContext(ctx, SetFanOutReadTimeoutQuery, fmt.Sprintf("%dms", timeout.Milliseconds()))
	if err != nil {
		_ = tx.Rollback()
		return nil, fmt.Errorf("set supply chain impact fan-out read timeout: %w", err)
	}
	_ = rows.Close()
	return tx, nil
}
