// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"time"

	factwrite "github.com/eshu-hq/eshu/go/internal/contract/fact/write"
	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
)

// Root adapters for the fanout leaf. The winners transaction type stays in
// this package (its home file is owned by the winners lane), so its
// supports and first-seen writes convert to a fanout view over the shared
// pending maps, run there, and copy the held counters back.

// fanoutView builds the fanout transaction view over t's shared pending
// state.
func (t *supplyChainImpactTx) fanoutView() *fanoutSupplyView {
	return &fanoutSupplyView{
		view: fanout.ViewSupplyChainImpactTx(t.tx, t.instruments, t.captureCtx, t.pendingSupports, t.pendingStoredKeyMissing, t.pendingStoredKeyFallback),
		tx:   t,
	}
}

// fanoutSupplyView is the fanout transaction view plus the root transaction
// it converts back into.
type fanoutSupplyView struct {
	view *fanout.TxView
	tx   *supplyChainImpactTx
}

// writeback copies the held counters back into the root transaction.
func (v *fanoutSupplyView) writeback() {
	captureCtx, pendingSupports, missing, fallback := v.view.PendingState()
	v.tx.captureCtx = captureCtx
	v.tx.pendingSupports = pendingSupports
	v.tx.pendingStoredKeyMissing = missing
	v.tx.pendingStoredKeyFallback = fallback
}

// UpsertImpactSupports delegates to the fanout leaf over the shared view.
func (t *supplyChainImpactTx) UpsertImpactSupports(
	ctx context.Context,
	factIDs []string,
) (contractsupply.SupplyChainImpactSupportsWrite, error) {
	v := t.fanoutView()
	result, err := v.view.UpsertImpactSupports(ctx, factIDs)
	v.writeback()
	return result, err
}

// UpsertImpactSupportRows delegates to the fanout leaf over the shared
// view.
func (t *supplyChainImpactTx) UpsertImpactSupportRows(
	ctx context.Context,
	rows []factwrite.VersionedRow,
) (contractsupply.SupplyChainImpactSupportsWrite, error) {
	v := t.fanoutView()
	result, err := v.view.UpsertImpactSupportRows(ctx, rows)
	v.writeback()
	return result, err
}

// RecordRetractedImpactSupports delegates to the fanout leaf over the
// shared view.
func (t *supplyChainImpactTx) RecordRetractedImpactSupports(ctx context.Context, rows int64) {
	v := t.fanoutView()
	v.view.RecordRetractedImpactSupports(ctx, rows)
	v.writeback()
}

// DeleteRetractedImpactSupports delegates to the fanout leaf over the
// shared view.
func (t *supplyChainImpactTx) DeleteRetractedImpactSupports(
	ctx context.Context,
	scopeID, generationID string,
) (int64, error) {
	v := t.fanoutView()
	deleted, err := v.view.DeleteRetractedImpactSupports(ctx, scopeID, generationID)
	v.writeback()
	return deleted, err
}

// RecordStoredKeyMissing delegates to the fanout leaf over the shared
// view.
func (t *supplyChainImpactTx) RecordStoredKeyMissing(ctx context.Context, rows int64) {
	v := t.fanoutView()
	v.view.RecordStoredKeyMissing(ctx, rows)
	v.writeback()
}

// RecordStoredKeyFallback delegates to the fanout leaf over the shared
// view.
func (t *supplyChainImpactTx) RecordStoredKeyFallback(ctx context.Context, rows int64) {
	v := t.fanoutView()
	v.view.RecordStoredKeyFallback(ctx, rows)
	v.writeback()
}

// ClaimSupplyChainImpactFirstSeen delegates to the fanout leaf over a
// value view, mirroring the original value-receiver semantics.
func (t supplyChainImpactTx) ClaimSupplyChainImpactFirstSeen(
	ctx context.Context,
	claims []contractsupply.SupplyChainImpactFirstSeenClaim,
	now time.Time,
) (map[string]contractsupply.FirstSeenStamp, error) {
	view := fanout.ViewSupplyChainImpactTx(t.tx, t.instruments, t.captureCtx, t.pendingSupports, t.pendingStoredKeyMissing, t.pendingStoredKeyFallback)
	return view.ClaimSupplyChainImpactFirstSeen(ctx, claims, now)
}

// flushSupports counts the held support rows through the fanout leaf and
// clears them.
func (t *supplyChainImpactTx) flushSupports() {
	v := t.fanoutView()
	v.view.FlushSupports()
	v.writeback()
}

// flushStoredKeyMissing counts the held stored-key-missing rows through
// the fanout leaf and clears them.
func (t *supplyChainImpactTx) flushStoredKeyMissing() {
	v := t.fanoutView()
	v.view.FlushStoredKeyMissing()
	v.writeback()
}

// flushStoredKeyFallback counts the held fallback rows through the fanout
// leaf and clears them.
func (t *supplyChainImpactTx) flushStoredKeyFallback() {
	v := t.fanoutView()
	v.view.FlushStoredKeyFallback()
	v.writeback()
}

// BeginSupplyChainImpactTx opens a transaction wrapped in the reducer's
// supply-chain impact writer surface through the fanout leaf, then
// re-wraps it in the root winners transaction type.
func (b SupplyChainImpactBeginner) BeginSupplyChainImpactTx(
	ctx context.Context,
) (contractsupply.SupplyChainImpactTx, error) {
	beginner := fanout.SupplyChainImpactBeginner{Beginner: b.Beginner, Instruments: b.Instruments}
	ftx, err := beginner.BeginSupplyChainImpactTx(ctx)
	if err != nil {
		return nil, err
	}
	captureCtx, pendingSupports, missing, fallback := ftx.PendingState()
	return &supplyChainImpactTx{
		tx:                       ftx.TX(),
		instruments:              ftx.Instruments(),
		captureCtx:               captureCtx,
		pendingSupports:          pendingSupports,
		pendingStoredKeyMissing:  missing,
		pendingStoredKeyFallback: fallback,
	}, nil
}
