// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"encoding/json"
	"sort"
	"sync"
	"testing"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
)

// supplyChainImpactOracleRow is one row of the retired statement in the
// projection the differential compares.
type supplyChainImpactOracleRow struct {
	FactID, ScopeID, GenerationID, FactKind, StableFactKey string
	Payload                                                string
}

// supplyChainImpactOracleResult is the full retired-statement answer for one
// call: core rows, identity rows, and suppression rows in load order.
type supplyChainImpactOracleResult struct {
	Rows      []supplyChainImpactOracleRow
	Truncated bool
}

// supplyChainImpactRetiredOracleArgs binds the 19 retired placeholders the
// way loadActiveSupplyChainImpactFactPagePair bound them at eb62fa3056.

// normalizeSupplyChainImpactFactFilter aliases activefacts' normalizer for
// staying root supply-chain impact tests.

// walkSupplyChainImpactRetiredOracle walks the frozen retired statement to
// exhaustion with the retired cursor and sentinel-cap semantics
// (acceptLegacyFact at eb62fa3056), then pages the identity function. Every
// statement it runs is returned for buffer replay.

// supplyChainImpactRecordedStatement is one statement the loader sent.
type supplyChainImpactRecordedStatement struct {
	Query string
	Args  []any
}

// supplyChainImpactRecordingDB wraps SQLDB and records every statement run on
// the read-only snapshot transactions it opens, so a test can replay the
// production loader's exact statements under EXPLAIN.
type supplyChainImpactRecordingDB struct {
	SQLDB
	mu         sync.Mutex
	statements []supplyChainImpactRecordedStatement
}

// BeginReadOnlyRepeatableRead opens the real snapshot and wraps it.
func (database *supplyChainImpactRecordingDB) BeginReadOnlyRepeatableRead(ctx context.Context) (db.Transaction, error) {
	tx, err := database.SQLDB.BeginReadOnlyRepeatableRead(ctx)
	if err != nil {
		return nil, err
	}
	return &supplyChainImpactRecordingTx{Transaction: tx, recorder: database}, nil
}

func (database *supplyChainImpactRecordingDB) record(query string, args []any) {
	database.mu.Lock()
	defer database.mu.Unlock()
	database.statements = append(database.statements, supplyChainImpactRecordedStatement{Query: query, Args: append([]any(nil), args...)})
}

func (database *supplyChainImpactRecordingDB) take() []supplyChainImpactRecordedStatement {
	database.mu.Lock()
	defer database.mu.Unlock()
	out := database.statements
	database.statements = nil
	return out
}

type supplyChainImpactRecordingTx struct {
	db.Transaction
	recorder *supplyChainImpactRecordingDB
}

// QueryContext records the statement before running it on the snapshot.
func (tx *supplyChainImpactRecordingTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	tx.recorder.record(query, args)
	return tx.Transaction.QueryContext(ctx, query, args...)
}

// supplyChainImpactReplay is one replayed statement: its warm shared buffers
// and its JSON plan.

// supplyChainImpactStatementBuffers replays every statement under
// PREPARE + EXPLAIN (ANALYZE, BUFFERS) EXECUTE with the given plan_cache_mode
// and returns the summed shared buffers (hit + read) of the warm second run,
// plus each statement's replay for shape assertions.

// supplyChainImpactSQLLiteral renders one bound argument as a SQL literal for
// EXECUTE. Only the argument types the supply-chain loaders bind are accepted.

// supplyChainImpactProductionRows loads one call through the production
// factstore.FactStore and projects it the same way as the oracle.
func supplyChainImpactProductionRows(
	t *testing.T,
	ctx context.Context,
	recorder *supplyChainImpactRecordingDB,
	filter supplychaincore.SupplyChainImpactFactFilter,
) (supplyChainImpactOracleResult, []supplyChainImpactRecordedStatement) {
	t.Helper()
	recorder.take()
	envelopes, truncated, err := factstore.NewFactStore(recorder).ListActiveSupplyChainImpactFacts(ctx, filter)
	if err != nil {
		t.Fatalf("ListActiveSupplyChainImpactFacts(): %v", err)
	}
	result := supplyChainImpactOracleResult{Truncated: truncated}
	seen := make(map[string]struct{}, len(envelopes))
	for _, envelope := range envelopes {
		if _, duplicate := seen[envelope.FactID]; duplicate {
			t.Fatalf("production loader returned fact %q twice", envelope.FactID)
		}
		seen[envelope.FactID] = struct{}{}
		payload, err := json.Marshal(envelope.Payload)
		if err != nil {
			t.Fatalf("marshal payload for %s: %v", envelope.FactID, err)
		}
		result.Rows = append(result.Rows, supplyChainImpactOracleRow{
			FactID: envelope.FactID, ScopeID: envelope.ScopeID, GenerationID: envelope.GenerationID,
			FactKind: envelope.FactKind, StableFactKey: envelope.StableFactKey, Payload: string(payload),
		})
	}
	return result, recorder.take()
}

// canonicalSupplyChainImpactPayload re-encodes a JSON document so jsonb::text
// and encoding/json renderings compare equal.

// supplyChainImpactRowLines renders a result for a readable diff.

// sortedSupplyChainImpactFactIDs returns the fact IDs of a result, sorted.
func sortedSupplyChainImpactFactIDs(result supplyChainImpactOracleResult) []string {
	ids := make([]string, 0, len(result.Rows))
	for _, row := range result.Rows {
		ids = append(ids, row.FactID)
	}
	sort.Strings(ids)
	return ids
}

// supplyChainImpactDefinitionsWithAnchors returns the non-PublicOnly v1
// baseline definitions, so an isolated proof schema carries every table,
// function, and index a #8880 branch anchors on. Wave 2A squash: the
// baseline is the only definition set left to hand-pick from.
func supplyChainImpactDefinitionsWithAnchors(t *testing.T) []Definition {
	t.Helper()
	var definitions []Definition
	for _, definition := range BootstrapDefinitions() {
		if !definition.PublicOnly {
			definitions = append(definitions, definition)
		}
	}
	if len(definitions) == 0 {
		t.Fatal("no baseline definitions found")
	}
	return definitions
}
