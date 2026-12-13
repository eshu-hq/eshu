// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel_test

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/readmodel"
)

// writeCounts is the comparable outcome of one contended SBOM write.
type writeCounts struct {
	superseded                     bool
	upserted, pruned, staleSkipped int64
}

type writeOutcome struct {
	res readmodel.WriteResult
	err error
}

// startWrite runs write on its own goroutine once start closes, after the
// optional before step.
func startWrite(
	ctx context.Context,
	store *readmodel.Store,
	start <-chan struct{},
	before func(context.Context) error,
	write readmodel.SBOMComponentWrite,
) <-chan writeOutcome {
	out := make(chan writeOutcome, 1)
	go func() {
		<-start
		if before != nil {
			if err := before(ctx); err != nil {
				out <- writeOutcome{err: err}
				return
			}
		}
		res, err := store.ReplaceSBOMComponents(ctx, write)
		out <- writeOutcome{res: res, err: err}
	}()
	return out
}

// awaitWrite fails on any write error, a deadlock (40P01) included.
func awaitWrite(t *testing.T, ch <-chan writeOutcome) writeCounts {
	t.Helper()
	select {
	case got := <-ch:
		if got.err != nil {
			t.Fatalf("contended write: %v", got.err)
		}
		table := got.res.Tables[readmodel.TableSBOMComponents]
		return writeCounts{
			superseded: got.res.Superseded, upserted: table.Upserted,
			pruned: table.Pruned, staleSkipped: table.StaleSkipped,
		}
	case <-time.After(30 * time.Second):
		t.Fatal("contended write did not finish within 30s")
		return writeCounts{}
	}
}

// seedContendedScope creates a scope with two recorded generations and the
// first one active. It returns the scope and generation ids.
func seedContendedScope(ctx context.Context, t *testing.T, db *sql.DB, name string, at time.Time) (string, string, string) {
	t.Helper()
	scope := "scope-contend-" + name
	g1, g2 := scope+"/gen-1", scope+"/gen-2"
	seedScope(ctx, t, db, scope, g2, g2, at)
	seedScope(ctx, t, db, scope, g1, g1, at)
	return scope, g1, g2
}

func activateGeneration(db *sql.DB, scopeID, generationID string) func(context.Context) error {
	return func(ctx context.Context) error {
		if _, err := db.ExecContext(ctx,
			`UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`,
			scopeID, generationID); err != nil {
			return fmt.Errorf("activate generation %s: %w", generationID, err)
		}
		return nil
	}
}

func mustActivate(ctx context.Context, t *testing.T, db *sql.DB, scopeID, generationID string) {
	t.Helper()
	if err := activateGeneration(db, scopeID, generationID)(ctx); err != nil {
		t.Fatal(err)
	}
}

// contendedWrite replaces doc-a with the given component keys. The purl
// version carries the token, so a stored purl names the winning writer.
func contendedWrite(scopeID, generationID string, token int64, observed time.Time, keys ...string) readmodel.SBOMComponentWrite {
	write := readmodel.SBOMComponentWrite{
		ScopeID: scopeID, GenerationID: generationID,
		Documents: []readmodel.SBOMDocumentReplace{{Fence: fence(token, observed), DocumentID: "doc-a"}},
	}
	for _, key := range keys {
		write.Components = append(write.Components,
			sbomComponent("doc-a", key, contendedPURL(key, token), fence(token, observed)))
	}
	return write
}

func contendedPURL(key string, token int64) string {
	return fmt.Sprintf("pkg:npm/lib-%s@%d.0.0", key, token)
}

// storedRow renders the expected durable form of one component.
func storedRow(key, generationID string, token int64) string {
	return fmt.Sprintf("%s %s %s %d", key, contendedPURL(key, token), generationID, token)
}

func assertStored(ctx context.Context, t *testing.T, db *sql.DB, scopeID string, want ...string) {
	t.Helper()
	var got string
	if err := db.QueryRowContext(ctx, `
SELECT COALESCE(string_agg(concat_ws(' ', component_key, purl, generation_id, fencing_token), ',' ORDER BY component_key), '')
FROM sbom_components_current WHERE scope_id = $1`, scopeID).Scan(&got); err != nil {
		t.Fatalf("read stored components: %v", err)
	}
	if got != strings.Join(want, ",") {
		t.Fatalf("stored components = %q, want %q", got, strings.Join(want, ","))
	}
}

// lockComponentRow holds a row lock on one stored component until the
// returned transaction ends.
func lockComponentRow(ctx context.Context, t *testing.T, db *sql.DB, scopeID, key string) *sql.Tx {
	t.Helper()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin row gate: %v", err)
	}
	var one int
	if err := tx.QueryRowContext(ctx,
		`SELECT 1 FROM sbom_components_current WHERE scope_id = $1 AND component_key = $2 FOR UPDATE`,
		scopeID, key).Scan(&one); err != nil {
		_ = tx.Rollback()
		t.Fatalf("lock component row: %v", err)
	}
	return tx
}

// waitBlockedOn waits until exactly one backend of this database waits on an
// ungranted lock of lockType.
func waitBlockedOn(ctx context.Context, t *testing.T, db *sql.DB, lockType string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		n := countRows(ctx, t, db, `
SELECT count(*) FROM pg_locks l JOIN pg_stat_activity a ON a.pid = l.pid
WHERE NOT l.granted AND l.locktype = $1 AND a.datname = current_database()`, lockType)
		if n == 1 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("waiting %s locks = %d after 10s, want 1", lockType, n)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
