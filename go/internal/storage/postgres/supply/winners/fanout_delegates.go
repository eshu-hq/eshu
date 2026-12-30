// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners

import (
	"context"
	"database/sql"
	"time"

	factwrite "github.com/eshu-hq/eshu/go/internal/contract/fact/write"
	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
)

var (
	_ contractsupply.SupplyChainImpactTx                        = (*supplyChainImpactTx)(nil)
	_ contractsupply.SupplyChainImpactSupportsMaintainer        = (*supplyChainImpactTx)(nil)
	_ contractsupply.SupplyChainImpactStoredKeyRecorder         = (*supplyChainImpactTx)(nil)
	_ contractsupply.SupplyChainImpactStoredKeyFallbackRecorder = (*supplyChainImpactTx)(nil)
)

// SupplyChainImpactTx aliases the winners writer transaction so root proofs
// can bind and inspect it without duplicating the transaction type.
type SupplyChainImpactTx = supplyChainImpactTx

// NewSupplyChainImpactTx wraps an opened fanout transaction view in the
// winners writer transaction surface.
func NewSupplyChainImpactTx(ftx *fanout.TxView) *SupplyChainImpactTx {
	return &SupplyChainImpactTx{
		tx:          ftx.TX(),
		instruments: ftx.Instruments(),
		fan:         ftx,
	}
}

// BeginSupplyChainImpactTx opens a transaction wrapped in the reducer's
// supply-chain impact writer surface through the fanout leaf, composing the
// supports/first-seen view into the winners transaction.
func (b SupplyChainImpactBeginner) BeginSupplyChainImpactTx(
	ctx context.Context,
) (contractsupply.SupplyChainImpactTx, error) {
	beginner := fanout.SupplyChainImpactBeginner{Beginner: b.Beginner, Instruments: b.Instruments}
	ftx, err := beginner.BeginSupplyChainImpactTx(ctx)
	if err != nil {
		return nil, err
	}
	return NewSupplyChainImpactTx(ftx), nil
}

// ensureFan returns the composed fanout transaction view, lazily binding one
// over t.tx and t.instruments when tests construct supplyChainImpactTx
// directly without BeginSupplyChainImpactTx.
func (t *supplyChainImpactTx) ensureFan() *fanout.TxView {
	if t.fan == nil {
		t.fan = fanout.ViewSupplyChainImpactTx(t.tx, t.instruments, t.captureCtx, nil, 0, 0)
	}
	return t.fan
}

// fanView returns a non-nil fanout transaction view for value-receiver methods.
func (t supplyChainImpactTx) fanView() *fanout.TxView {
	if t.fan != nil {
		return t.fan
	}
	return fanout.ViewSupplyChainImpactTx(t.tx, t.instruments, t.captureCtx, nil, 0, 0)
}

// ExecContext runs a statement inside the write transaction, delegating
// fact-write-stop and go-evidence-lock classification to the fanout view.
func (t supplyChainImpactTx) ExecContext(
	ctx context.Context,
	query string,
	args ...any,
) (sql.Result, error) {
	return t.fanView().ExecContext(ctx, query, args...)
}

// QueryContext runs a read inside the write transaction, delegating
// fact-write-stop classification to the fanout view.
func (t supplyChainImpactTx) QueryContext(
	ctx context.Context,
	query string,
	args ...any,
) (contractsupply.SupplyChainImpactRows, error) {
	return t.fanView().QueryContext(ctx, query, args...)
}

// QueryFactOwners lends the fact owner probe a raw db.Queryer read on this
// transaction. Its QueryContext returns SupplyChainImpactRows rather than
// db.Rows, so it satisfies factwrite.OwnerProbeQueryer explicitly.
func (t supplyChainImpactTx) QueryFactOwners(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return t.tx.QueryContext(ctx, query, args...)
}

// UpsertImpactSupports delegates to the composed fanout transaction view.
func (t *supplyChainImpactTx) UpsertImpactSupports(
	ctx context.Context,
	factIDs []string,
) (contractsupply.SupplyChainImpactSupportsWrite, error) {
	return t.ensureFan().UpsertImpactSupports(ctx, factIDs)
}

// UpsertImpactSupportRows delegates to the composed fanout transaction view.
func (t *supplyChainImpactTx) UpsertImpactSupportRows(
	ctx context.Context,
	rows []factwrite.VersionedRow,
) (contractsupply.SupplyChainImpactSupportsWrite, error) {
	return t.ensureFan().UpsertImpactSupportRows(ctx, rows)
}

// RecordRetractedImpactSupports delegates to the composed fanout transaction view.
func (t *supplyChainImpactTx) RecordRetractedImpactSupports(ctx context.Context, rows int64) {
	t.ensureFan().RecordRetractedImpactSupports(ctx, rows)
}

// DeleteRetractedImpactSupports delegates to the composed fanout transaction view.
func (t *supplyChainImpactTx) DeleteRetractedImpactSupports(
	ctx context.Context,
	scopeID, generationID string,
) (int64, error) {
	return t.ensureFan().DeleteRetractedImpactSupports(ctx, scopeID, generationID)
}

// RecordStoredKeyMissing delegates to the composed fanout transaction view.
func (t *supplyChainImpactTx) RecordStoredKeyMissing(ctx context.Context, rows int64) {
	t.ensureFan().RecordStoredKeyMissing(ctx, rows)
}

// RecordStoredKeyFallback delegates to the composed fanout transaction view.
func (t *supplyChainImpactTx) RecordStoredKeyFallback(ctx context.Context, rows int64) {
	t.ensureFan().RecordStoredKeyFallback(ctx, rows)
}

// ClaimSupplyChainImpactFirstSeen delegates to the fanout view with value-receiver
// semantics.
func (t supplyChainImpactTx) ClaimSupplyChainImpactFirstSeen(
	ctx context.Context,
	claims []contractsupply.SupplyChainImpactFirstSeenClaim,
	now time.Time,
) (map[string]contractsupply.FirstSeenStamp, error) {
	return t.fanView().ClaimSupplyChainImpactFirstSeen(ctx, claims, now)
}
