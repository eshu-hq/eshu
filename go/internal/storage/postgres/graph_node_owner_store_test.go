// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/graph/owner"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/lock"
)

// TestGraphNodeOwnerUpsertKeepsMaxOrderKey proves the upsert SQL only overwrites
// when the incoming order key is strictly greater — the atomic max resolution.
func TestGraphNodeOwnerUpsertKeepsMaxOrderKey(t *testing.T) {
	t.Parallel()

	if !strings.Contains(ownerstore.GraphNodeOwnerUpsertSuffix, "ON CONFLICT (uid) DO UPDATE") {
		t.Fatalf("upsert must be keyed on uid:\n%s", ownerstore.GraphNodeOwnerUpsertSuffix)
	}
	if !strings.Contains(ownerstore.GraphNodeOwnerUpsertSuffix, "WHERE EXCLUDED.source_order_key > graph_node_owner.source_order_key") {
		t.Fatalf("upsert must keep the strictly-greater order key:\n%s", ownerstore.GraphNodeOwnerUpsertSuffix)
	}
}

// TestGraphNodeOwnerAcquireLocksSortsBeforeLocking proves the lock statement
// materializes the sorted DISTINCT key set before applying the lock function, so
// concurrent overlapping batches acquire shared locks in the same order and
// cannot deadlock (concurrency-deadlock-rigor: consistent lock ordering).
func TestGraphNodeOwnerAcquireLocksSortsBeforeLocking(t *testing.T) {
	t.Parallel()

	sql := ownerstore.GraphNodeOwnerAcquireLocksSQL
	if !containsSQLForTest(sql, "pg_advisory_xact_lock(k)") {
		t.Fatalf("must use transaction-scoped advisory locks:\n%s", sql)
	}
	// The ORDER BY must sit inside the subquery feeding the lock function, not
	// after it, so the lock function is applied in sorted order.
	inner := sql[strings.Index(sql, "FROM (")+len("FROM ("):]
	if !strings.Contains(inner, "ORDER BY k") {
		t.Fatalf("ORDER BY k must be inside the subquery so locks acquire in sorted order:\n%s", sql)
	}
	if !strings.Contains(inner, "DISTINCT k") {
		t.Fatalf("keys must be de-duplicated before locking:\n%s", sql)
	}
}

func TestGraphNodeOwnerAdvisoryKeyIsDeterministicAndNamespaced(t *testing.T) {
	t.Parallel()

	a := ownerstore.GraphNodeOwnerAdvisoryKey("cloud:aws:vpc-1")
	b := ownerstore.GraphNodeOwnerAdvisoryKey("cloud:aws:vpc-1")
	c := ownerstore.GraphNodeOwnerAdvisoryKey("cloud:aws:vpc-2")
	if a != b {
		t.Fatalf("advisory key not deterministic: %d != %d", a, b)
	}
	if a == c {
		t.Fatalf("distinct uids collided on advisory key %d", a)
	}
	if a < 0 {
		t.Fatalf("advisory key must be non-negative (63-bit), got %d", a)
	}
	// A different subsystem prefix must produce a different key for the same id.
	if ownerstore.GraphNodeOwnerAdvisoryKey("x") == lockstore.PackageRegistryIdentityAdvisoryLockKey("x") {
		t.Fatal("graph node owner advisory key collides with package registry identity namespace")
	}
}

// TestDedupeOwnerEntriesCollapsesToMaxOrderKeyAndSorts proves the within-batch
// dedup keeps the max order key per uid, drops blanks, and returns entries
// sorted by uid (so lock/upsert order is deterministic).
func TestDedupeOwnerEntriesCollapsesToMaxOrderKeyAndSorts(t *testing.T) {
	t.Parallel()

	entries := []ownerstore.GraphNodeOwnerEntry{
		{UID: "b", SourceOrderKey: "1000"},
		{UID: "a", SourceOrderKey: "1000"},
		{UID: "b", SourceOrderKey: "3000"}, // higher — must win for b
		{UID: "b", SourceOrderKey: "2000"},
		{UID: "  ", SourceOrderKey: "9999"}, // blank — dropped
		{UID: "a", SourceOrderKey: "0500"},
	}
	got := ownerstore.DedupeOwnerEntries(entries)
	if len(got) != 2 {
		t.Fatalf("len(got) = %d, want 2 (a, b)", len(got))
	}
	if got[0].UID != "a" || got[1].UID != "b" {
		t.Fatalf("entries not sorted by uid: %v", got)
	}
	if got[1].SourceOrderKey != "3000" {
		t.Fatalf("b did not collapse to max order key: got %q, want 3000", got[1].SourceOrderKey)
	}
	if got[0].SourceOrderKey != "1000" {
		t.Fatalf("a did not collapse to max order key: got %q, want 1000", got[0].SourceOrderKey)
	}
}

func TestDedupeOwnerEntriesEmptyReturnsNil(t *testing.T) {
	t.Parallel()

	if got := ownerstore.DedupeOwnerEntries(nil); got != nil {
		t.Fatalf("ownerstore.DedupeOwnerEntries(nil) = %v, want nil", got)
	}
	if got := ownerstore.DedupeOwnerEntries([]ownerstore.GraphNodeOwnerEntry{{UID: "  "}}); got != nil {
		t.Fatalf("ownerstore.DedupeOwnerEntries(blank) = %v, want nil", got)
	}
}

// TestResolveOwnedUIDsRejectsNilTxAndZeroTime proves the fail-closed guards.
func TestResolveOwnedUIDsRejectsNilTxAndZeroTime(t *testing.T) {
	t.Parallel()

	store := ownerstore.NewGraphNodeOwnerStore()
	if _, _, err := store.ResolveOwnedUIDs(t.Context(), nil, []ownerstore.GraphNodeOwnerEntry{{UID: "a", SourceOrderKey: "1"}}, time.Now().UTC()); err == nil {
		t.Fatal("ResolveOwnedUIDs(nil tx) = nil error, want error")
	}
	rec := &recordingExecQueryer{}
	if _, _, err := store.ResolveOwnedUIDs(t.Context(), rec, []ownerstore.GraphNodeOwnerEntry{{UID: "a", SourceOrderKey: "1"}}, time.Time{}); err == nil {
		t.Fatal("ResolveOwnedUIDs(zero time) = nil error, want error")
	}
}

// TestResolveOwnedUIDsEmptyEntriesIsNoOp proves an empty/blank batch touches the
// database not at all and owns nothing.
func TestResolveOwnedUIDsEmptyEntriesIsNoOp(t *testing.T) {
	t.Parallel()

	store := ownerstore.NewGraphNodeOwnerStore()
	rec := &recordingExecQueryer{}
	owned, lost, err := store.ResolveOwnedUIDs(t.Context(), rec, nil, time.Now().UTC())
	if err != nil {
		t.Fatalf("ResolveOwnedUIDs(empty) error = %v", err)
	}
	if len(owned) != 0 || lost != 0 {
		t.Fatalf("empty batch owned=%v lost=%d, want none", owned, lost)
	}
	if len(rec.execs) != 0 || len(rec.queries) != 0 {
		t.Fatalf("empty batch touched the database: execs=%d queries=%d", len(rec.execs), len(rec.queries))
	}
}

// TestLockUIDsUsesSameAdvisoryKeyAsResolveOwnedUIDs proves LockUIDs (the
// #5062 lock-only path for posture/exposure writers) acquires the identical
// pg_advisory_xact_lock keyspace ResolveOwnedUIDs uses: it must issue the same
// ownerstore.GraphNodeOwnerAcquireLocksSQL statement, keyed by the same
// ownerstore.GraphNodeOwnerAdvisoryKey derivation, so a lock-only caller genuinely
// serializes against a concurrent ResolveOwnedUIDs critical section on the same
// uid rather than acquiring an unrelated lock that provides no coordination.
func TestLockUIDsUsesSameAdvisoryKeyAsResolveOwnedUIDs(t *testing.T) {
	t.Parallel()

	store := ownerstore.NewGraphNodeOwnerStore()
	rec := &recordingExecQueryer{}
	if err := store.LockUIDs(t.Context(), rec, []string{"cloud:aws:vpc-1", "cloud:aws:vpc-2"}); err != nil {
		t.Fatalf("LockUIDs error = %v", err)
	}
	if len(rec.execs) != 1 {
		t.Fatalf("LockUIDs issued %d exec statements, want 1 (one round-trip)", len(rec.execs))
	}
	call := rec.execs[0]
	if call.query != ownerstore.GraphNodeOwnerAcquireLocksSQL {
		t.Fatalf("LockUIDs query = %q, want the SAME acquire-locks statement ResolveOwnedUIDs uses:\n%s", call.query, ownerstore.GraphNodeOwnerAcquireLocksSQL)
	}
	if len(call.args) != 1 {
		t.Fatalf("LockUIDs args = %v, want exactly one []int64 key slice", call.args)
	}
	keys, ok := call.args[0].([]int64)
	if !ok {
		t.Fatalf("LockUIDs key arg type = %T, want []int64", call.args[0])
	}
	want := []int64{
		ownerstore.GraphNodeOwnerAdvisoryKey("cloud:aws:vpc-1"),
		ownerstore.GraphNodeOwnerAdvisoryKey("cloud:aws:vpc-2"),
	}
	if len(keys) != len(want) || keys[0] != want[0] || keys[1] != want[1] {
		t.Fatalf("LockUIDs keys = %v, want %v (ownerstore.GraphNodeOwnerAdvisoryKey per uid, same derivation as acquireLocks)", keys, want)
	}
}

// TestLockUIDsEmptyOrBlankIsNoOp proves an empty or all-blank uid set never
// touches the database, matching ResolveOwnedUIDs's empty-batch behavior.
func TestLockUIDsEmptyOrBlankIsNoOp(t *testing.T) {
	t.Parallel()

	store := ownerstore.NewGraphNodeOwnerStore()
	rec := &recordingExecQueryer{}
	if err := store.LockUIDs(t.Context(), rec, nil); err != nil {
		t.Fatalf("LockUIDs(nil) error = %v", err)
	}
	if err := store.LockUIDs(t.Context(), rec, []string{"  ", ""}); err != nil {
		t.Fatalf("LockUIDs(blank) error = %v", err)
	}
	if len(rec.execs) != 0 {
		t.Fatalf("LockUIDs touched the database for an empty/blank uid set: %d execs", len(rec.execs))
	}
}

// TestLockUIDsRejectsNilTx proves the fail-closed guard matches
// ResolveOwnedUIDs's nil-tx rejection.
func TestLockUIDsRejectsNilTx(t *testing.T) {
	t.Parallel()

	store := ownerstore.NewGraphNodeOwnerStore()
	if err := store.LockUIDs(t.Context(), nil, []string{"a"}); err == nil {
		t.Fatal("LockUIDs(nil tx) = nil error, want error")
	}
}

// TestGraphNodeOwnerSchemaSQLMatchesMigration proves GraphNodeOwnerSchemaSQL
// resolves the graph_node_owner DDL (table plus primary key) from the v1
// baseline after the Wave 2A squash retired the per-file graph_node_owner
// migration definition it used to look up by name.
func TestGraphNodeOwnerSchemaSQLMatchesMigration(t *testing.T) {
	t.Parallel()

	ddl, err := ownerstore.GraphNodeOwnerSchemaSQL()
	if err != nil {
		t.Fatalf("GraphNodeOwnerSchemaSQL() error = %v, want nil", err)
	}
	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS graph_node_owner (",
		"uid text NOT NULL",
		"source_order_key text NOT NULL",
		"winning_row jsonb NOT NULL",
		"updated_at timestamp with time zone NOT NULL",
		"ADD CONSTRAINT graph_node_owner_pkey PRIMARY KEY (uid)",
	} {
		if !strings.Contains(ddl, want) {
			t.Fatalf("GraphNodeOwnerSchemaSQL() missing %q:\n%s", want, ddl)
		}
	}
	var baseline string
	for _, def := range BootstrapDefinitions() {
		if strings.HasSuffix(def.Path, "001_baseline.sql") {
			baseline = def.SQL
		}
	}
	if baseline == "" {
		t.Fatal("001 baseline missing from BootstrapDefinitions()")
	}
	createStart := strings.Index(baseline, "CREATE TABLE IF NOT EXISTS graph_node_owner (")
	createEnd := strings.Index(baseline[createStart:], "\n);\n")
	wantCreate := baseline[createStart : createStart+createEnd+len("\n);")]
	if !strings.Contains(baseline, ddl[:len(wantCreate)]) || !strings.HasPrefix(ddl, wantCreate) {
		t.Fatalf("GraphNodeOwnerSchemaSQL() CREATE TABLE differs from 001_baseline.sql:\n%s", ddl)
	}
}

// TestGraphNodeOwnerEntryWinningRowIsJSON proves the entry carries JSON-encoded
// rows (the Stage 2 foundation) without the store needing to interpret them.
func TestGraphNodeOwnerEntryWinningRowIsJSON(t *testing.T) {
	t.Parallel()

	row := map[string]any{"uid": "a", "name": "main", "state": "available"}
	raw, err := json.Marshal(row)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	entry := ownerstore.GraphNodeOwnerEntry{UID: "a", SourceOrderKey: "1", WinningRow: raw}
	if !json.Valid(entry.WinningRow) {
		t.Fatal("WinningRow is not valid JSON")
	}
}
