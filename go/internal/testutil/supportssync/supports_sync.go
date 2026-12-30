// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supportssync

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/write"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	supplywinners "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
)

// supportsSyncChunk bounds the supports one sync transaction writes.
const supportsSyncChunk = 500

// SyncSupportsFromFacts brings supply_chain_impact_finding_supports to what
// the impact writer's maintainer would hold for the finding facts currently in
// fact_records, for live proofs that seed finding facts with raw SQL. It is
// the cross-package form of the postgres package's proof sync: it reads the
// live finding facts, upserts their supports through the production writer
// transaction surface (SupplyChainImpactBeginner), and deletes the supports
// of tombstoned facts. Since #12921 retired the Gen-1 supports backfill, this
// sync is how a raw-SQL seed reaches the supports table the readers serve;
// no readiness marker is involved because supports are unconditionally ready.
func SyncSupportsFromFacts(t testing.TB, ctx context.Context, database *sql.DB) {
	t.Helper()
	store := storagepostgres.SQLDB{DB: database}
	syncSupportsFromFacts(t, ctx, store, supplywinners.SupplyChainImpactBeginner{Beginner: store})
}

// SyncSupportsFromFactsTx is SyncSupportsFromFacts inside a proof's own open
// transaction, the only place its seeded facts are visible. The outer
// transaction's commit and rollback stay in charge. Note the writer
// transaction surface sets the eshu.supply_chain_impact_supports_writer GUC
// with set_config(..., true) (transaction-local); through this wrapper that
// setting lands on the caller's open transaction and persists until that
// transaction ends, so later statements in the same proof transaction run
// under the supports-writer setting.
func SyncSupportsFromFactsTx(t testing.TB, ctx context.Context, tx *sql.Tx) {
	t.Helper()
	own := supportsSyncOwnTx{storagepostgres.SQLTx{Tx: tx}}
	syncSupportsFromFacts(t, ctx, own, supplywinners.SupplyChainImpactBeginner{Beginner: own})
}

// supportsSyncOwnTx hands an open proof transaction to a beginner that begins
// and commits its own, so the sync runs inside the proof's transaction.
type supportsSyncOwnTx struct{ storagepostgres.SQLTx }

func (tx supportsSyncOwnTx) Begin(context.Context) (db.Transaction, error) { return tx, nil }
func (supportsSyncOwnTx) Commit() error                                    { return nil }
func (supportsSyncOwnTx) Rollback() error                                  { return nil }

func syncSupportsFromFacts(t testing.TB, ctx context.Context, queryer db.ExecQueryer, beginner supplywinners.SupplyChainImpactBeginner) {
	t.Helper()
	rows, err := queryer.QueryContext(ctx, `
SELECT fact_id, scope_id, generation_id, fact_kind, COALESCE(stable_fact_key, ''),
       COALESCE(schema_version, ''), COALESCE(collector_kind, ''), COALESCE(source_confidence, ''),
       COALESCE(source_system, ''), COALESCE(source_fact_key, ''), source_uri, source_record_id,
       observed_at, ingested_at, COALESCE(fencing_token, 0), payload::text
FROM fact_records
WHERE fact_kind = $1 AND is_tombstone = FALSE
ORDER BY fact_id`, facts.ReducerSupplyChainImpactFindingFactKind)
	if err != nil {
		t.Fatalf("list seeded finding facts for supports sync: %v", err)
	}
	var seeded []write.VersionedRow
	for rows.Next() {
		var row write.VersionedRow
		if err := rows.Scan(&row.FactID, &row.ScopeID, &row.GenerationID, &row.FactKind, &row.StableFactKey,
			&row.SchemaVersion, &row.CollectorKind, &row.SourceConfidence, &row.SourceSystem, &row.SourceFactKey,
			&row.SourceURI, &row.SourceRecordID, &row.ObservedAt, &row.IngestedAt, &row.FencingToken, &row.Payload); err != nil {
			_ = rows.Close()
			t.Fatalf("scan seeded finding fact for supports sync: %v", err)
		}
		seeded = append(seeded, row)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		t.Fatalf("list seeded finding facts for supports sync: %v", err)
	}
	_ = rows.Close()

	for start := 0; start < len(seeded); start += supportsSyncChunk {
		chunk := seeded[start:min(start+supportsSyncChunk, len(seeded))]
		if err := syncSupportsChunk(ctx, beginner, chunk); err != nil {
			t.Fatalf("sync supports from seeded facts: %v", err)
		}
	}
	if _, err := queryer.ExecContext(ctx, `
DELETE FROM supply_chain_impact_finding_supports AS s
USING fact_records AS f
WHERE f.fact_id = s.fact_id AND f.is_tombstone = TRUE`); err != nil {
		t.Fatalf("delete supports of tombstoned seeded facts: %v", err)
	}
}

// syncSupportsChunk upserts one chunk of supports in one writer transaction.
func syncSupportsChunk(ctx context.Context, beginner supplywinners.SupplyChainImpactBeginner, chunk []write.VersionedRow) error {
	tx, err := beginner.BeginSupplyChainImpactTx(ctx)
	if err != nil {
		return fmt.Errorf("begin supports sync transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	maintainer, ok := tx.(supplychaincore.SupplyChainImpactSupportsMaintainer)
	if !ok {
		return fmt.Errorf("supports sync transaction cannot maintain the supports table")
	}
	if _, err := maintainer.UpsertImpactSupportRows(ctx, chunk); err != nil {
		return fmt.Errorf("upsert supports from seeded facts: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit supports sync transaction: %w", err)
	}
	return nil
}
