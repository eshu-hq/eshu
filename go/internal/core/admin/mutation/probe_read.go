// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

import (
	"context"
	"database/sql"
)

// schemaState is what the catalog says about one probed schema.
type schemaState struct {
	Present bool
	Usage   bool
}

// catalogColumn is one row of probeRelationsQuery. Type is canonical (see
// canonicalType). A NULL privilege answer reads as not held.
type catalogColumn struct {
	Schema   string
	Relation string
	Column   string
	Type     string
	Required bool
	Select   bool
	Insert   bool
	Update   bool
}

// ledgerRow is one row of the migration ledger.
type ledgerRow struct {
	Path     string
	Variant  string
	Checksum string
}

// catalog is everything one probe read.
type catalog struct {
	Schemas    map[string]schemaState
	Columns    []catalogColumn
	LedgerRead bool
	Ledger     []ledgerRow
}

// queryer is the read side of *sql.DB and *sql.Tx.
type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// readCatalog is not implemented yet.
func readCatalog(context.Context, *sql.DB, []Grant) (catalog, error) { return catalog{}, nil }

// readRelations is not implemented yet.
func readRelations(context.Context, queryer, string, []string) ([]catalogColumn, error) {
	return nil, nil
}
