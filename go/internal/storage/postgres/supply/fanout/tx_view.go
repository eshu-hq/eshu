// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout

import (
	"context"
	"database/sql"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/evidence"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TxView is the fanout writer transaction under its exported name, so
// the root package can hold a converted view without naming the leaf's
// unexported transaction type.
type TxView = supplyChainImpactTx

// ViewSupplyChainImpactTx builds a fanout writer transaction over shared
// pending state, so the postgres root winners transaction can delegate its
// supports writes here and read the held counts back. The pending map is
// shared by reference; the scalar counters round-trip through PendingState.
func ViewSupplyChainImpactTx(
	tx db.Transaction,
	instruments *telemetry.Instruments,
	captureCtx context.Context,
	pendingSupports map[string]int64,
	pendingStoredKeyMissing, pendingStoredKeyFallback int64,
) *supplyChainImpactTx {
	return &supplyChainImpactTx{
		tx:                       tx,
		instruments:              instruments,
		captureCtx:               captureCtx,
		pendingSupports:          pendingSupports,
		pendingStoredKeyMissing:  pendingStoredKeyMissing,
		pendingStoredKeyFallback: pendingStoredKeyFallback,
	}
}

// TX returns the underlying transaction.
func (t *supplyChainImpactTx) TX() db.Transaction { return t.tx }

// Instruments returns the transaction instruments.
func (t *supplyChainImpactTx) Instruments() *telemetry.Instruments { return t.instruments }

// PendingState returns the held telemetry state for copy-back into the
// caller's transaction view.
func (t *supplyChainImpactTx) PendingState() (context.Context, map[string]int64, int64, int64) {
	return t.captureCtx, t.pendingSupports, t.pendingStoredKeyMissing, t.pendingStoredKeyFallback
}

// FlushSupports counts the held support rows and clears them.
func (t *supplyChainImpactTx) FlushSupports() { t.flushSupports() }

// FlushStoredKeyMissing counts the held stored-key-missing rows and clears
// them.
func (t *supplyChainImpactTx) FlushStoredKeyMissing() { t.flushStoredKeyMissing() }

// FlushStoredKeyFallback counts the held fallback rows and clears them.
func (t *supplyChainImpactTx) FlushStoredKeyFallback() { t.flushStoredKeyFallback() }

// ExecContext runs a statement inside the writer transaction, classifying
// a fact-write-stop or go-evidence-lock refusal like the root winners
// transaction does.
func (t supplyChainImpactTx) ExecContext(
	ctx context.Context,
	query string,
	args ...any,
) (sql.Result, error) {
	result, err := t.tx.ExecContext(ctx, query, args...)
	return result, evidence.ClassifyGoEvidenceLockTimeout(query, evidence.ClassifyFactWriteStopped(ctx, t.instruments, err))
}

// QueryContext runs a read inside the writer transaction.
func (t supplyChainImpactTx) QueryContext(
	ctx context.Context,
	query string,
	args ...any,
) (contractsupply.SupplyChainImpactRows, error) {
	rows, err := t.tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, evidence.ClassifyFactWriteStopped(ctx, t.instruments, err)
	}
	return rows, nil
}

// Commit commits the transaction and, only if the commit succeeds, counts
// the held support rows. A failed commit clears the held counts.
func (t *supplyChainImpactTx) Commit() error {
	err := t.tx.Commit()
	if err == nil {
		t.flushSupports()
		t.flushStoredKeyMissing()
		t.flushStoredKeyFallback()
	} else {
		t.pendingSupports = nil
		t.pendingStoredKeyMissing = 0
		t.pendingStoredKeyFallback = 0
	}
	return err
}

// Rollback rolls the transaction back.
func (t *supplyChainImpactTx) Rollback() error { return t.tx.Rollback() }
