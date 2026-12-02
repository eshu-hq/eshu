// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// Privilege is one PostgreSQL privilege keyword a Grant row carries. Only
// the privileges a listed operation needs exist; a later operation adds its
// own with its live proof.
type Privilege string

// The privileges the current manifests use.
const (
	// PrivilegeUsage is schema USAGE (name lookup in the schema) or, on a
	// sequence row, sequence USAGE (nextval and currval).
	PrivilegeUsage Privilege = "USAGE"
	// PrivilegeSelect is column-level SELECT.
	PrivilegeSelect Privilege = "SELECT"
	// PrivilegeInsert is column-level INSERT.
	PrivilegeInsert Privilege = "INSERT"
	// PrivilegeUpdate is column-level UPDATE. It also satisfies the
	// row-lock check of SELECT ... FOR NO KEY UPDATE.
	PrivilegeUpdate Privilege = "UPDATE"
	// PrivilegeDelete is table-level DELETE, the one privilege PostgreSQL
	// has no column form of. A DELETE row names no columns. It also
	// satisfies LOCK TABLE in every mode, which no column privilege does.
	PrivilegeDelete Privilege = "DELETE"
	// PrivilegeExecute is function EXECUTE, the only privilege a function
	// row grants and the only row kind it applies to.
	PrivilegeExecute Privilege = "EXECUTE"
)

// ObjectKind is the kind of database object a Grant row targets.
type ObjectKind string

// The object kinds a Grant row may target.
const (
	// ObjectSchema targets a schema; the row carries no table and no columns.
	ObjectSchema ObjectKind = "schema"
	// ObjectTable targets a table; the row carries the table and, except
	// for a DELETE row, its columns.
	ObjectTable ObjectKind = "table"
	// ObjectSequence targets a sequence; the row carries the sequence name in
	// Table, grants only USAGE, and names no columns.
	ObjectSequence ObjectKind = "sequence"
	// ObjectFunction targets one function signature; the row carries the
	// function name in Table, grants only EXECUTE, and carries the argument
	// type names in Columns, in order. No columns means a zero-argument
	// function.
	ObjectFunction ObjectKind = "function"
)

// Grant is one privilege on one object, the unit a least-privilege role is
// built from. A manifest is a list of Grant rows; the package renders them
// as GRANT text and never executes them.
//
// Columns is sorted and unique, except on a function row, where it holds
// the argument type names in signature order and may repeat one. A table
// row must name columns: whole-table grants are refused, so a role cannot
// quietly gain every current and future column of a table. The one
// exception is a DELETE row, which must name no columns, because PostgreSQL
// grants DELETE only on a whole table. A schema row names no columns. A
// sequence row names the sequence in Table, grants only USAGE and names no
// columns. A function row names the function in Table, grants only EXECUTE,
// carries its argument type names in Columns (empty for a zero-argument
// function), and names no Trigger: a trigger's function runs inside the
// trigger machinery, never under the calling role's EXECUTE. Trigger names the table
// trigger whose SECURITY INVOKER function needs this row when the operation's
// own statements do not; empty means the operation's statements need it.
//
// RetiredBy names the migration file (base name, such as
// "372_scanner_public_advisory_completion_guard_when.sql") whose application
// makes this row unnecessary. The row stays in the manifest and renders as
// before, because a host whose database has not applied that migration still
// needs it. The live proof checks such a row in the inverse direction on a
// database that has applied the migration: the operation must succeed without
// it. Empty means no migration retires the row.
type Grant struct {
	Kind      ObjectKind
	Schema    string
	Table     string
	Privilege Privilege
	Columns   []string
	Trigger   string
	RetiredBy string
}

// Statement renders the row as one GRANT statement to role, with every
// identifier double-quoted. A function row renders its argument type names
// unquoted: they are validated to one identifier each, and PostgreSQL type
// names fold case only when unquoted, matching how a signature resolves.
// It returns an error, and no text, for an empty role or schema, an unknown
// kind or privilege, USAGE or EXECUTE on a table, EXECUTE off a function
// row or any other privilege on one, any other privilege on a schema or a
// sequence, a schema row that names a table or columns, a sequence row with
// no name or with columns, a function row with no name, with a Trigger, or
// with an argument type that is not one identifier, a table row with no
// table, a SELECT, INSERT or UPDATE table row with no columns, a DELETE row
// with columns, an empty column name, and a RetiredBy that is set but is
// not a bare ".sql" file name. Trigger and RetiredBy do not change the
// rendered text. Statement runs no SQL.
func (g Grant) Statement(role string) (string, error) {
	if err := g.validate(role); err != nil {
		return "", fmt.Errorf("grant %s on %s %q: %w", g.Privilege, g.Kind, g.objectName(), err)
	}
	switch g.Kind {
	case ObjectSchema:
		return fmt.Sprintf("GRANT %s ON SCHEMA %s TO %s", g.Privilege, quoteIdent(g.Schema), quoteIdent(role)), nil
	case ObjectSequence:
		return fmt.Sprintf("GRANT USAGE ON SEQUENCE %s.%s TO %s", quoteIdent(g.Schema), quoteIdent(g.Table), quoteIdent(role)), nil
	case ObjectFunction:
		return fmt.Sprintf("GRANT EXECUTE ON FUNCTION %s TO %s", qualifiedFunctionSignature(g), quoteIdent(role)), nil
	case ObjectTable:
		// Rendered below: a DELETE row or a column list.
	}
	if g.Privilege == PrivilegeDelete {
		return fmt.Sprintf("GRANT DELETE ON TABLE %s.%s TO %s", quoteIdent(g.Schema), quoteIdent(g.Table), quoteIdent(role)), nil
	}
	columns := make([]string, len(g.Columns))
	for i, c := range g.Columns {
		columns[i] = quoteIdent(c)
	}
	return fmt.Sprintf("GRANT %s (%s) ON TABLE %s.%s TO %s",
		g.Privilege, strings.Join(columns, ", "), quoteIdent(g.Schema), quoteIdent(g.Table), quoteIdent(role)), nil
}

func (g Grant) validate(role string) error {
	if strings.TrimSpace(role) == "" {
		return errors.New("role is empty")
	}
	if strings.TrimSpace(g.Schema) == "" {
		return errors.New("schema is empty")
	}
	switch g.Privilege {
	case PrivilegeUsage, PrivilegeSelect, PrivilegeInsert, PrivilegeUpdate, PrivilegeDelete, PrivilegeExecute:
	default:
		return fmt.Errorf("unknown privilege %q", g.Privilege)
	}
	switch g.Kind {
	case ObjectSchema:
		if g.Privilege != PrivilegeUsage {
			return errors.New("a schema row grants only USAGE")
		}
		if g.Table != "" || len(g.Columns) != 0 {
			return errors.New("a schema row names no table and no columns")
		}
	case ObjectSequence:
		if g.Privilege != PrivilegeUsage {
			return errors.New("a sequence row grants only USAGE")
		}
		if strings.TrimSpace(g.Table) == "" {
			return errors.New("sequence name is empty")
		}
		if len(g.Columns) != 0 {
			return errors.New("a sequence row names no columns")
		}
	case ObjectFunction:
		if g.Privilege != PrivilegeExecute {
			return errors.New("a function row grants only EXECUTE")
		}
		if strings.TrimSpace(g.Table) == "" {
			return errors.New("function name is empty")
		}
		if g.Trigger != "" {
			return errors.New("a function row names no trigger")
		}
		for _, arg := range g.Columns {
			if !isArgumentTypeName(arg) {
				return fmt.Errorf("argument type %q is not one identifier", arg)
			}
		}
	case ObjectTable:
		if g.Privilege == PrivilegeUsage {
			return errors.New("USAGE does not apply to a table")
		}
		if g.Privilege == PrivilegeExecute {
			return errors.New("EXECUTE does not apply to a table")
		}
		if strings.TrimSpace(g.Table) == "" {
			return errors.New("table is empty")
		}
		if g.Privilege == PrivilegeDelete {
			if len(g.Columns) != 0 {
				return errors.New("a DELETE row names no columns: PostgreSQL grants DELETE on a whole table")
			}
			break
		}
		if len(g.Columns) == 0 {
			return errors.New("a table row must name columns")
		}
		for _, c := range g.Columns {
			if strings.TrimSpace(c) == "" {
				return errors.New("a column name is empty")
			}
		}
	default:
		return fmt.Errorf("unknown object kind %q", g.Kind)
	}
	if g.RetiredBy != "" && !isMigrationFileName(g.RetiredBy) {
		return fmt.Errorf("retired by %q: want a bare migration file name ending in .sql", g.RetiredBy)
	}
	return nil
}

// isMigrationFileName reports whether name is a bare ".sql" file name: no
// directory, no surrounding space, and a stem before the extension.
func isMigrationFileName(name string) bool {
	return strings.TrimSpace(name) == name &&
		!strings.ContainsAny(name, `/\`) &&
		len(name) > len(".sql") && strings.HasSuffix(name, ".sql")
}

func (g Grant) objectName() string {
	if g.Kind == ObjectSchema {
		return g.Schema
	}
	if g.Kind == ObjectFunction {
		return g.Schema + "." + functionSignature(g)
	}
	return g.Schema + "." + g.Table
}

// functionSignature renders a function row as "name(arg, ...)", the text
// probe findings carry in Relation and the catalog keys functions by.
// Argument type names keep their manifest spelling.
func functionSignature(g Grant) string {
	return g.Table + "(" + strings.Join(g.Columns, ", ") + ")"
}

// qualifiedFunctionSignature renders a function row as
// `"schema"."name"(arg, ...)` for GRANT text and for the probe's
// to_regprocedure lookup. The argument type names stay unquoted (see
// Statement).
func qualifiedFunctionSignature(g Grant) string {
	return quoteIdent(g.Schema) + "." + quoteIdent(g.Table) + "(" + strings.Join(g.Columns, ", ") + ")"
}

// isArgumentTypeName reports whether name is one PostgreSQL identifier: a
// letter or underscore, then letters, digits, underscores or dollar signs.
// A function row names only such argument types, so a rendered signature
// can carry nothing but the types themselves: no array brackets, type
// modifiers, multiword or schema-qualified spellings. Name the canonical
// one-word type instead (float8 for double precision, timestamptz for
// timestamp with time zone); a function whose argument has no one-word
// name cannot be a manifest row yet.
func isArgumentTypeName(name string) bool {
	for i, r := range name {
		switch {
		case r == '_' || unicode.IsLetter(r):
		case i > 0 && (r == '$' || unicode.IsDigit(r)):
		default:
			return false
		}
	}
	return name != ""
}

// quoteIdent double-quotes a PostgreSQL identifier, doubling embedded quotes.
func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// cloneGrants deep-copies a manifest so callers cannot edit the package's
// rows through a returned slice.
func cloneGrants(grants []Grant) []Grant {
	out := make([]Grant, len(grants))
	for i, g := range grants {
		g.Columns = append([]string(nil), g.Columns...)
		out[i] = g
	}
	return out
}
