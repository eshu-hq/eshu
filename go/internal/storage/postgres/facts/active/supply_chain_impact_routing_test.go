// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package active

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"slices"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	factimpact "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/impact"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

// supplyChainImpactRoutedCall is one statement the hermetic routing fake saw.
type supplyChainImpactRoutedCall struct {
	// Label is the catalog branch name, or scope_resolution, payload_page,
	// identity.
	Label string
	Args  []any
}

// supplyChainImpactRoutingDB answers the active-evidence loader's statements
// by SQL text: catalog branches from branchRows, scope resolution from
// scopes, payload pages from facts, and identity pages from identity. It
// records every call so a test can assert which statements ran and what they
// bound. It is the hermetic stand-in for the live differential.
type supplyChainImpactRoutingDB struct {
	branchRows map[string][][2]string
	// branchRowsPerEntry maps a branch name to a fact kind: the branch then returns
	// one row per entry of its bound list, with the entry as the fact ID.
	branchRowsPerEntry map[string]string
	// scopes maps a repository list value to its (scope_id, generation_id).
	scopes map[string][2]string
	// facts maps a fact ID to its kind for payload pages; missing drops IDs.
	facts   map[string]string
	missing map[string]bool
	// payloads overrides the raw payload bytes for a fact ID (default {"id":..}).
	payloads map[string][]byte
	// misorderOrdered makes the ordered payload page return its rows reversed.
	misorderOrdered bool
	identity        []string
	calls           []supplyChainImpactRoutedCall
	commits         int
}

func (r *supplyChainImpactRoutingDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, fmt.Errorf("routing fake: query outside the snapshot transaction")
}

func (r *supplyChainImpactRoutingDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, fmt.Errorf("routing fake: unexpected exec")
}

// BeginReadOnlyRepeatableRead returns the routing transaction.
func (r *supplyChainImpactRoutingDB) BeginReadOnlyRepeatableRead(context.Context) (db.Transaction, error) {
	return &supplyChainImpactRoutingTx{db: r}, nil
}

type supplyChainImpactRoutingTx struct{ db *supplyChainImpactRoutingDB }

func (tx *supplyChainImpactRoutingTx) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, fmt.Errorf("routing fake: unexpected exec")
}

func (tx *supplyChainImpactRoutingTx) Commit() error   { tx.db.commits++; return nil }
func (tx *supplyChainImpactRoutingTx) Rollback() error { return nil }

func (tx *supplyChainImpactRoutingTx) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	r := tx.db
	if len(r.calls) >= 2000 {
		return nil, fmt.Errorf("routing fake: exceeded max query count (%d); aborting runaway loop", len(r.calls))
	}
	switch query {
	case factimpact.ScopeResolutionSQL:
		r.calls = append(r.calls, supplyChainImpactRoutedCall{Label: "scope_resolution", Args: args})
		var rows [][]any
		for _, value := range args[0].([]string) {
			if pair, ok := r.scopes[value]; ok {
				rows = append(rows, []any{pair[0], pair[1]})
			}
		}
		return &fake.Rows{Data: rows}, nil
	case factimpact.PayloadPageSQL:
		r.calls = append(r.calls, supplyChainImpactRoutedCall{Label: "payload_page", Args: args})
		var rows [][]any
		for _, id := range args[0].([]string) {
			if r.missing[id] {
				continue
			}
			rows = append(rows, r.factRow(id))
		}
		return &fake.Rows{Data: rows}, nil
	case factimpact.PayloadPageOrderedSQL:
		r.calls = append(r.calls, supplyChainImpactRoutedCall{Label: "payload_page_ordered", Args: args})
		ids := slices.Clone(args[0].([]string))
		slices.SortFunc(ids, func(a, b string) int { return bytes.Compare([]byte(a), []byte(b)) })
		if r.misorderOrdered {
			slices.Reverse(ids)
		}
		var rows [][]any
		for _, id := range ids {
			if r.missing[id] {
				continue
			}
			rows = append(rows, r.factRow(id))
		}
		return &fake.Rows{Data: rows}, nil
	case ListCurrentContainerImageIdentitySupportFactsQuery:
		r.calls = append(r.calls, supplyChainImpactRoutedCall{Label: "identity", Args: args})
		cursor, limit := args[5].(string), args[6].(int)
		var rows [][]any
		for _, id := range r.identity {
			if (cursor == "" || id > cursor) && len(rows) < limit {
				rows = append(rows, supplyChainImpactRoutedFactRow(id, supplyChainImpactContainerImageIdentityFactKind))
			}
		}
		return &fake.Rows{Data: rows}, nil
	}
	for _, branch := range factimpact.Branches() {
		if branch.SQL != query {
			continue
		}
		if len(args) != len(branch.Params) {
			return nil, fmt.Errorf("routing fake: branch %s bound %d args for %d params", branch.Name, len(args), len(branch.Params))
		}
		r.calls = append(r.calls, supplyChainImpactRoutedCall{Label: branch.Name, Args: args})
		var rows [][]any
		if kind, ok := r.branchRowsPerEntry[branch.Name]; ok {
			for _, entry := range args[0].([]string) {
				rows = append(rows, []any{entry, kind})
			}
		}
		for _, row := range r.branchRows[branch.Name] {
			rows = append(rows, []any{row[0], row[1]})
		}
		return &fake.Rows{Data: rows}, nil
	}
	return nil, fmt.Errorf("routing fake: unrouted statement:\n%s", query)
}

// factRow renders one payload-page row for a configured fact ID.
func (r *supplyChainImpactRoutingDB) factRow(id string) []any {
	row := supplyChainImpactRoutedFactRow(id, r.facts[id])
	if payload, ok := r.payloads[id]; ok {
		row[15] = payload
	}
	return row
}

// supplyChainImpactRoutedFactRow renders the sixteen loader columns.
func supplyChainImpactRoutedFactRow(id, kind string) []any {
	return []any{
		id, "scope:" + id, "generation:" + id, kind, "stable:" + id, "1.0.0", "synthetic",
		int64(1), "reported", "synthetic", "source:" + id, "", "",
		time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC), false, []byte(`{"id":"` + id + `"}`),
	}
}

// supplyChainImpactSupportID builds a parseable identity support fact ID.
func supplyChainImpactSupportID(n int) string {
	return fmt.Sprintf("%s%x:%x:%064x", ContainerImageIdentitySupportFactIDPrefix, "scope-a", fmt.Sprintf("%06d", n), n)
}

// callsFor returns the calls with one label.
func (r *supplyChainImpactRoutingDB) callsFor(label string) []supplyChainImpactRoutedCall {
	var out []supplyChainImpactRoutedCall
	for _, call := range r.calls {
		if call.Label == label {
			out = append(out, call)
		}
	}
	return out
}
