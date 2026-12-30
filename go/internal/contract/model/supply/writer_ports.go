// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supply

import (
	"context"

	writecontract "github.com/eshu-hq/eshu/go/internal/contract/fact/write"
)

// FanOutOwedRecorder records, inside the writer's transaction, that the commit
// owes a fan-out. Recording it in the same transaction as the rows makes "an
// attempt committed" and "the rows are there" one fact: a crash cannot leave one
// without the other. A lost lease fails the record, and the writer rolls back.
type FanOutOwedRecorder interface {
	RecordFanOutOwed(ctx context.Context, exec writecontract.Execer) error
}

// SupplyChainImpactSupportsWrite counts what one supports upsert did: rows
// inserted, rows updated because a derived column changed, and rows left alone
// because the stored support already matched (the write-on-change guard).
type SupplyChainImpactSupportsWrite struct {
	Inserted  int64
	Updated   int64
	Unchanged int64
}

// SupplyChainImpactRows is the row cursor the write transaction's reads return.
type SupplyChainImpactRows interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
	Close() error
}

// SupplyChainImpactTx is the transaction surface one impact write runs in.
// The conflict-domain lock, the finding upsert, and the retraction of
// superseded findings must commit or roll back together (#6831).
type SupplyChainImpactTx interface {
	writecontract.Execer
	// QueryContext runs a read inside the write transaction: the changed-row
	// read and the recovery CVE read (#9695).
	QueryContext(ctx context.Context, query string, args ...any) (SupplyChainImpactRows, error)
	Commit() error
	Rollback() error
}

// SupplyChainImpactStoredKeyFallbackRecorder is implemented by a writer
// transaction that counts the stored rows whose support carried no stable key, so
// the read took the fact_records primary-key fallback, once per read (#11415). A
// row counts whether or not the fact twin supplied a key: the probe is the cost.
// It is the meter for the cold pre-350 reads the owner accepted instead of a
// one-shot fill. A transaction without it reads the same rows and records
// nothing.
type SupplyChainImpactStoredKeyFallbackRecorder interface {
	RecordStoredKeyFallback(ctx context.Context, rows int64)
}

// SupplyChainImpactStoredKeyRecorder is implemented by a writer transaction that
// counts the stored rows whose stable key was missing on both the support and its
// fact twin, once per read, so an operator sees how many findings the pass had to
// treat as changed for want of a key. A transaction without it reads the same rows
// and records nothing.
type SupplyChainImpactStoredKeyRecorder interface {
	RecordStoredKeyMissing(ctx context.Context, rows int64)
}

// SupplyChainImpactSupportsMaintainer is the optional surface a write
// transaction offers for keeping the per-support table current (#10880 PR-B1,
// migration 338). supplywinners.SupplyChainImpactBeginner's transaction implements
// it. WriteSupplyChainImpactFindingRows refuses a transaction without it.
//
// The upsert runs in the pass's transaction, under the conflict-domain lock the
// writer already holds, so a support row is never visible without its pass and never
// outlives its retraction. It derives the rows from the writer's own in-memory rows
// (#10880 PR-C2 h), with the same column expressions the fact-derived backfill uses,
// so the support is the finding payload verbatim.
type SupplyChainImpactSupportsMaintainer interface {
	// UpsertImpactSupportRows writes one support row per distinct fact id in rows,
	// in fact id order, rewriting a row only when a derived column changed.
	UpsertImpactSupportRows(ctx context.Context, rows []writecontract.VersionedRow) (SupplyChainImpactSupportsWrite, error)
	// RecordRetractedImpactSupports counts the supports the pass's retraction
	// statement deleted (the statement deletes them itself, #10880 PR-C2 i), with
	// the pass's other support rows once the transaction commits.
	RecordRetractedImpactSupports(ctx context.Context, rows int64)
}
