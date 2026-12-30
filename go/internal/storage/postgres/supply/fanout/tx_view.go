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

// ViewSupplyChainImpactTx builds a fanout writer transaction view over an
// open db.Transaction and telemetry state, so supply/winners and live-proof
// harnesses can compose supports and first-seen writes without duplicating
// the transaction implementation.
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

// Rollback clears pending support and stored-key counts and rolls the
// transaction back.
func (t *supplyChainImpactTx) Rollback() error {
	t.pendingSupports = nil
	t.pendingStoredKeyMissing = 0
	t.pendingStoredKeyFallback = 0
	return t.tx.Rollback()
}
