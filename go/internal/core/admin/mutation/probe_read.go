// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

import (
	"context"
	"database/sql"
	"fmt"
	"slices"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/boundederr"
)

// The probe's only SQL. Every relation and function is schema-qualified and
// every value is bound. The privilege functions take OIDs, never names: the
// name forms resolve through the schema and raise SQLSTATE 42501 for a role
// without USAGE, while the catalog joins below are readable by any role.
const (
	// probeSchemaQuery returns one row when schema $1 exists, carrying
	// whether the session role holds USAGE on it.
	probeSchemaQuery = `SELECT pg_catalog.has_schema_privilege(n.oid, 'USAGE') FROM pg_catalog.pg_namespace AS n WHERE n.nspname = $1`

	// probeRelationsQuery returns every live column of the ordinary or
	// partitioned tables named in $2 within schema $1: its qualified type
	// and modifier, whether an insert must supply it, whether the session
	// role holds SELECT, INSERT and UPDATE on it, and whether the role holds
	// DELETE on its table (the same answer on every column of a table).
	probeRelationsQuery = `SELECT c.relname::text, a.attname::text, tn.nspname::text || '.' || t.typname::text, a.atttypmod,
       a.attnotnull AND NOT a.atthasdef AND a.attidentity = '' AND a.attgenerated = '',
       pg_catalog.has_column_privilege(c.oid, a.attnum, 'SELECT'),
       pg_catalog.has_column_privilege(c.oid, a.attnum, 'INSERT'),
       pg_catalog.has_column_privilege(c.oid, a.attnum, 'UPDATE'),
       pg_catalog.has_table_privilege(c.oid, 'DELETE')
FROM pg_catalog.pg_namespace AS n
JOIN pg_catalog.pg_class AS c ON c.relnamespace = n.oid
JOIN pg_catalog.pg_attribute AS a ON a.attrelid = c.oid
JOIN pg_catalog.pg_type AS t ON t.oid = a.atttypid
JOIN pg_catalog.pg_namespace AS tn ON tn.oid = t.typnamespace
WHERE n.nspname = $1 AND c.relname = ANY($2::text[]) AND c.relkind IN ('r','p')
  AND a.attnum > 0 AND NOT a.attisdropped
ORDER BY c.relname, a.attnum`

	// probeLedgerQuery reads the migration ledger. It runs only after the
	// catalog shows the session role can read these three columns.
	probeLedgerQuery = `SELECT path, variant, checksum_sha256 FROM public.eshu_schema_migrations`
)

// schemaState is what the catalog says about one probed schema.
type schemaState struct {
	Present bool
	Usage   bool
}

// catalogColumn is one row of probeRelationsQuery. Type is canonical (see
// canonicalType). A NULL privilege answer reads as not held. Delete is the
// table-level DELETE answer, repeated on each column of the table.
type catalogColumn struct {
	Schema   string
	Relation string
	Column   string
	Type     string
	Required bool
	Select   bool
	Insert   bool
	Update   bool
	Delete   bool
}

// ledgerRow is one row of the migration ledger.
type ledgerRow struct {
	Path     string
	Variant  string
	Checksum string
}

// catalogSequence is a stub until the sequence read is implemented.
type catalogSequence struct {
	Schema string
	Name   string
	Usage  bool
}

// catalog is everything one probe read.
type catalog struct {
	Schemas    map[string]schemaState
	Columns    []catalogColumn
	Sequences  []catalogSequence
	LedgerRead bool
	Ledger     []ledgerRow
}

// queryer is the read side of *sql.DB and *sql.Tx.
type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// readCatalog runs the probe statements for grants in one read-only,
// repeatable-read transaction and always rolls it back.
func readCatalog(ctx context.Context, db *sql.DB, grants []Grant) (catalog, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return catalog{}, probeError("begin read-only transaction", err)
	}
	defer func() { _ = tx.Rollback() }()

	schemas, relations := probedObjects(grants)
	cat := catalog{Schemas: make(map[string]schemaState, len(schemas))}
	for _, schema := range schemas {
		state, err := readSchema(ctx, tx, schema)
		if err != nil {
			return catalog{}, err
		}
		cat.Schemas[schema] = state
		if len(relations[schema]) == 0 {
			continue
		}
		columns, err := readRelations(ctx, tx, schema, relations[schema])
		if err != nil {
			return catalog{}, err
		}
		cat.Columns = append(cat.Columns, columns...)
	}
	if ledgerReadable(cat) {
		ledger, err := readLedger(ctx, tx)
		if err != nil {
			return catalog{}, err
		}
		cat.Ledger, cat.LedgerRead = ledger, true
	}
	return cat, nil
}

// probedObjects returns the sorted schemas the rows name and, per schema,
// the sorted tables.
func probedObjects(grants []Grant) ([]string, map[string][]string) {
	var schemas []string
	relations := map[string][]string{}
	for _, g := range grants {
		if !slices.Contains(schemas, g.Schema) {
			schemas = append(schemas, g.Schema)
		}
		if g.Kind == ObjectTable && !slices.Contains(relations[g.Schema], g.Table) {
			relations[g.Schema] = append(relations[g.Schema], g.Table)
		}
	}
	slices.Sort(schemas)
	for _, tables := range relations {
		slices.Sort(tables)
	}
	return schemas, relations
}

// readSchema runs probeSchemaQuery for one schema.
func readSchema(ctx context.Context, q queryer, schema string) (schemaState, error) {
	rows, err := q.QueryContext(ctx, probeSchemaQuery, schema)
	if err != nil {
		return schemaState{}, probeError("read schema", err)
	}
	var state schemaState
	for rows.Next() {
		var usage sql.NullBool
		if err := rows.Scan(&usage); err != nil {
			_ = rows.Close()
			return schemaState{}, probeError("scan schema", err)
		}
		state = schemaState{Present: true, Usage: usage.Valid && usage.Bool}
	}
	if err := closeRows(rows, "read schema"); err != nil {
		return schemaState{}, err
	}
	return state, nil
}

// readRelations runs probeRelationsQuery for the tables of one schema.
func readRelations(ctx context.Context, q queryer, schema string, relations []string) ([]catalogColumn, error) {
	rows, err := q.QueryContext(ctx, probeRelationsQuery, schema, relations)
	if err != nil {
		return nil, probeError("read relations", err)
	}
	var columns []catalogColumn
	for rows.Next() {
		var (
			c                    catalogColumn
			qualified            string
			typmod               int
			canSelect, canInsert sql.NullBool
			canUpdate, required  sql.NullBool
			canDelete            sql.NullBool
		)
		if err := rows.Scan(&c.Relation, &c.Column, &qualified, &typmod, &required,
			&canSelect, &canInsert, &canUpdate, &canDelete); err != nil {
			_ = rows.Close()
			return nil, probeError("scan relations", err)
		}
		c.Schema = schema
		c.Type = canonicalType(qualified, typmod)
		c.Required = required.Valid && required.Bool
		c.Select = canSelect.Valid && canSelect.Bool
		c.Insert = canInsert.Valid && canInsert.Bool
		c.Update = canUpdate.Valid && canUpdate.Bool
		c.Delete = canDelete.Valid && canDelete.Bool
		columns = append(columns, c)
	}
	if err := closeRows(rows, "read relations"); err != nil {
		return nil, err
	}
	return columns, nil
}

// readLedger runs probeLedgerQuery.
func readLedger(ctx context.Context, q queryer) ([]ledgerRow, error) {
	rows, err := q.QueryContext(ctx, probeLedgerQuery)
	if err != nil {
		return nil, probeError("read migration ledger", err)
	}
	var ledger []ledgerRow
	for rows.Next() {
		var r ledgerRow
		if err := rows.Scan(&r.Path, &r.Variant, &r.Checksum); err != nil {
			_ = rows.Close()
			return nil, probeError("scan migration ledger", err)
		}
		ledger = append(ledger, r)
	}
	if err := closeRows(rows, "read migration ledger"); err != nil {
		return nil, err
	}
	return ledger, nil
}

// closeRows reports the iteration error, else the close error, as a probe
// error for stage.
func closeRows(rows *sql.Rows, stage string) error {
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return probeError(stage, err)
	}
	if err := rows.Close(); err != nil {
		return probeError(stage, err)
	}
	return nil
}

// probeError gives a driver failure fixed text naming the stage, and keeps
// the driver error reachable through Unwrap.
func probeError(stage string, err error) error {
	return fmt.Errorf("schema probe: %s: %w", stage, boundederr.Wrap(err))
}
