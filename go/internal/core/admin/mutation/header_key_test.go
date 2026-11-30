// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
)

// headerKeyedOperations take the optional Idempotency-Key header, which core
// claims on the shared admin_replay_requests ledger when it is present.
var headerKeyedOperations = []mutation.OperationID{mutation.Backfill, mutation.DeadLetter, mutation.Skip, mutation.Reindex}

// TestHeaderKeyedOperationsEndWithTheLedgerRows pins the ledger rows of the
// four header-keyed manifests: each ends with exactly replay's three
// admin_replay_requests rows, holds no other ledger row, and names no
// Trigger or RetiredBy.
func TestHeaderKeyedOperationsEndWithTheLedgerRows(t *testing.T) {
	t.Parallel()
	var ledger []mutation.Grant
	for _, g := range operationGrants(t, mutation.Replay) {
		if g.Table == replayLedgerTable {
			ledger = append(ledger, g)
		}
	}
	if len(ledger) != 3 {
		t.Fatalf("replay has %d %s rows, want 3", len(ledger), replayLedgerTable)
	}
	for _, id := range headerKeyedOperations {
		grants := operationGrants(t, id)
		if len(grants) < len(ledger)+2 {
			t.Fatalf("%s has %d rows, want USAGE, its own rows and the ledger", id, len(grants))
		}
		head, tail := grants[:len(grants)-len(ledger)], grants[len(grants)-len(ledger):]
		if !slices.EqualFunc(tail, ledger, sameGrant) {
			t.Fatalf("%s ends with %+v, want the ledger rows %+v", id, tail, ledger)
		}
		for _, g := range grants {
			if g.Trigger != "" || g.RetiredBy != "" {
				t.Fatalf("%s row %s %s names Trigger %q RetiredBy %q; no trigger needs a privilege", id, g.Privilege, g.Table, g.Trigger, g.RetiredBy)
			}
		}
		for _, g := range head {
			if g.Table == replayLedgerTable {
				t.Fatalf("%s holds a second %s %s row", id, g.Privilege, replayLedgerTable)
			}
		}
	}
}

// TestOnlyCatalogMatchersReadAPayloadColumn keeps payload reads to the row
// core's repository catalog matcher needs: the ingestion_scopes SELECT of
// reindex and of repository_retirements, the two operations that resolve
// repository selectors. No other row may read a payload column.
func TestOnlyCatalogMatchersReadAPayloadColumn(t *testing.T) {
	t.Parallel()
	var readers []string
	for _, op := range mutation.Operations() {
		for _, g := range op.Grants {
			if g.Privilege == mutation.PrivilegeSelect && slices.Contains(g.Columns, payloadField) {
				readers = append(readers, string(op.ID)+":"+g.Table)
			}
		}
	}
	want := []string{string(mutation.Reindex) + ":ingestion_scopes", string(mutation.RepositoryRetirements) + ":ingestion_scopes"}
	if !slices.Equal(readers, want) {
		t.Fatalf("SELECT(%s) rows = %v, want exactly %v", payloadField, readers, want)
	}
}

// TestBackfillHoldsOnlyItsInsert pins backfill's reach: besides USAGE and
// the ledger, one INSERT on fact_backfill_requests and nothing else.
func TestBackfillHoldsOnlyItsInsert(t *testing.T) {
	t.Parallel()
	var own []mutation.Grant
	for _, g := range operationGrants(t, mutation.Backfill) {
		if g.Kind == mutation.ObjectTable && g.Table != replayLedgerTable {
			own = append(own, g)
		}
	}
	if len(own) != 1 || own[0].Table != "fact_backfill_requests" || own[0].Privilege != mutation.PrivilegeInsert {
		t.Fatalf("backfill's own rows = %+v, want one INSERT on fact_backfill_requests", own)
	}
}
