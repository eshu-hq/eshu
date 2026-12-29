// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The schema Job (bootstrap-data-plane, or bootstrap-index locally) runs
// ApplyBootstrap, which applies only the numbered migrations. Some stores
// also carry their own DDL in Go and apply it from an EnsureSchema call that
// only their owning binaries run (webhook-intake, workflow-coordinator). A
// column, index, or table that exists only in that Go DDL is missing on every
// database the schema Job built until an owner starts, and every other binary
// that reads or writes it fails (#7777, #7792). This guard fails the build when Go DDL
// declares schema the numbered migrations do not.

// ddlParityScanRoots are the Go trees, relative to the module root, whose
// non-test string literals the guard scans for DDL.
var ddlParityScanRoots = []string{"internal/storage/postgres", "cmd"}

// ddlParityGoOnlyTables names tables that Go DDL may create without a
// numbered migration. Each entry needs a reason and an issue link, and an
// entry that matches nothing fails the guard. It is empty: every table Go DDL
// creates today is also created by a migration.
var ddlParityGoOnlyTables = map[string]string{}

// ddlParityGoOnlyObjects names non-table objects (indexes, functions,
// triggers) that Go EnsureSchema DDL creates at runtime but the v1
// baselines deliberately do not install. Keyed "<kind>:<name>". Each
// entry needs a reason; a stale entry fails the guard. Wave 2A: these
// container-image legacy cutover guards were dropped from the final
// catalog by the scaffolding retirement (pre-squash migration 531), so
// the baseline dump legitimately lacks them while owner binaries still
// recreate them from EnsureSchema. The deferred-partition testfixture
// builds the retired pre-cutover heap shape on purpose.
var ddlParityGoOnlyObjects = map[string]string{
	"function:advance_container_image_identity_claim_epoch":                               "runtime-only claim-epoch advancer (schema_container_image_identity_claim_epoch.go); dropped from the final catalog, recreated by owner EnsureSchema",
	"function:guard_legacy_container_image_identity_statement":                            "runtime-only legacy cutover statement guard (schema_container_image_identity_cutover.go); dropped from the final catalog, recreated by owner EnsureSchema",
	"trigger:fact_work_items_container_image_identity_claim_epoch_advance":                "runtime-only claim-epoch advance trigger paired with advance_container_image_identity_claim_epoch",
	"trigger:fact_records_legacy_container_image_identity_cutover_guard_update_statement": "runtime-only legacy cutover guard trigger (update arm)",
	"trigger:fact_records_legacy_container_image_identity_cutover_guard_insert_statement": "runtime-only legacy cutover guard trigger (insert arm)",
	"index:fact_records_container_image_identity_legacy_cleanup_idx":                      "runtime-only legacy cleanup index paired with the cutover guard triggers",
	"index:fact_records_domain_family_fact_id_uniq":                                       "testfixtures/deferred_partition.go builds the retired pre-cutover heap shape; the baseline replaces it with PRIMARY KEY (domain_family, fact_id)",
}

// ddlParityDynamicDDL names Go DDL whose target the scan cannot read because
// the name or a clause is formatted or joined at runtime, keyed by
// "<file relative to go/>|<top-level declaration>|<statement head>". Each
// entry needs a reason. A new dynamic statement fails the guard until it is
// listed here, and an entry that matches nothing fails until it is removed.
var ddlParityDynamicDDL = map[string]string{
	"internal/storage/postgres/schema_bootstrap_lock.go|schemaMigrationsTableSQL|CREATE TABLE IF NOT EXISTS %s": "the " +
		"eshu_schema_migrations ledger, schema-qualified at runtime; ApplyBootstrap creates it " +
		"itself before it applies any numbered migration, so the schema Job always has it (#7792)",
	// #8880, #12011: the supply-chain impact anchors are generated from one Go
	// table so the branch statements and the index predicates cannot disagree;
	// the numbered migrations 217-229 and 405 hold the same text, which
	// factimpact.TestNewIndexStatementsMatchMigrations pins byte for byte.
	"internal/storage/postgres/facts/impact/indexes.go|NewIndexes|CREATE INDEX IF NOT EXISTS": "generated #8880/#12011 " +
		"index statements; migrations 217-229 and 405 carry them and TestNewIndexStatementsMatchMigrations pins the text",
	"internal/storage/postgres/facts/impact/indexes.go|keyIndex|CREATE INDEX IF NOT EXISTS": "generated #8880 " +
		"key-index statement builder; migrations 217-225 carry its output and TestNewIndexStatementsMatchMigrations pins it",
	"internal/storage/postgres/facts/impact/indexes.go|scanIndex|CREATE INDEX IF NOT EXISTS": "generated #8880 " +
		"kind-partial anchor builder; migrations 226-227 carry its output and TestNewIndexStatementsMatchMigrations pins it",
	// #9805 v3-full: the chunked full rebuild derives per-chunk INSERT builds
	// from the existing CREATE builds by swapping only the head, so the
	// probe and the live-generation set cannot drift between chunks. The
	// heads are fragments on purpose; the full table definitions live in the
	// CREATE builds they derive from, and TestWinnersFullChunkInsertDerivationsRoundTrip
	// pins the swap byte-for-byte.
	"internal/storage/postgres/supply_chain_impact_winners_full_chunked.go|winnersFullChunkNarrowCreateHead|CREATE TEMP TABLE":      "head-swap derivation anchor for the chunked-full probe INSERTs",
	"internal/storage/postgres/supply_chain_impact_winners_full_chunked.go|winnersFullChunkActiveFactsCreateHead|CREATE TEMP TABLE": "head-swap derivation anchor for the chunked-full active-facts INSERT",
	// Wave 2A NF-01: GraphNodeOwnerSchemaSQL extracts the graph_node_owner
	// CREATE TABLE (plus its PK guard block) from 001_baseline.sql at
	// runtime, so the literal head is a search needle, not DDL the scanner
	// can inventory. TestGraphNodeOwnerSchemaSQLMatchesMigration pins the
	// extracted bytes against the baseline statement.
	"internal/storage/postgres/graph/owner/store.go|GraphNodeOwnerSchemaSQL|CREATE TABLE IF NOT EXISTS graph_node_owner": "baseline extraction needle; extracted DDL pinned against 001_baseline.sql by TestGraphNodeOwnerSchemaSQLMatchesMigration",
}

// TestDDLMigrationParity checks Go DDL in non-test files under
// go/internal/storage/postgres and go/cmd against the embedded numbered
// migrations the schema Job applies. It fails when Go DDL declares:
//
//  1. a column (CREATE TABLE column list or ALTER TABLE ADD [COLUMN]) on a
//     migration-created table that no migration declares;
//  2. an index name no migration creates, or one a migration puts on
//     another table;
//  3. a table no migration creates, unless ddlParityGoOnlyTables lists it;
//  4. a named constraint (table-level or inline on a column) or trigger on a
//     migration-created table, or a function, sequence, view, materialized
//     view, procedure, type, or domain, that no migration declares under the
//     same name and kind;
//  5. a statement the scan cannot read, including an ALTER TABLE action that
//     matches no form in ddlAlterForms, unless ddlParityDynamicDDL lists it.
//     Every ALTER INDEX, ALTER SEQUENCE, ALTER TYPE, ALTER DOMAIN, and ALTER
//     [MATERIALIZED] VIEW counts as unreadable, since none is compared.
//
// A stale entry in either allowlist also fails. The guard compares names
// only. It parses ALTER TABLE ... ALTER COLUMN (and fails on a truncated
// one) but does not compare it, and it does not compare definitions: column
// types and defaults, index columns and predicates, or constraint, trigger,
// function, view, and type bodies. It does not read any other statement
// kind, such as CREATE EXTENSION, CREATE SCHEMA, CREATE POLICY, ALTER
// FUNCTION, DROP, or GRANT. It also misses a trailing clause kept in a
// separate constant or strings.Join element after a first literal that is
// complete on its own, and it does not apply a later DROP or RENAME in the
// migrations, so a name a migration drops still counts as declared.
func TestDDLMigrationParity(t *testing.T) {
	t.Parallel()

	migInv, goInv := ddlParityRealTree(t)
	assertDDLParityFloor(t, migInv, goInv)
	for _, gap := range ddlParityGaps(goInv, migInv, ddlParityGoOnlyTables, ddlParityDynamicDDL, ddlParityGoOnlyObjects) {
		t.Errorf("%s\n  The schema Job applies only go/internal/storage/postgres/migrations/*.sql; add a numbered migration that declares the same schema.", gap)
	}
}

// ddlParityRealTree builds the migration inventory from the embedded
// bootstrap definitions the schema Job applies, and the Go inventory from
// string literals under ddlParityScanRoots.
func ddlParityRealTree(t *testing.T) (ddlInventory, ddlInventory) {
	t.Helper()

	var migSources []ddlSource
	for _, def := range BootstrapDefinitions() {
		migSources = append(migSources, ddlSource{file: def.Path, line: 1, sql: def.SQL})
	}
	goSources, err := goStringLiteralSources(filepath.Join("..", "..", ".."), ddlParityScanRoots)
	if err != nil {
		t.Fatalf("scan Go string literals: %v", err)
	}
	return extractDDLInventory(migSources), extractDDLInventory(goSources)
}

// assertDDLParityFloor fails when the extractor reads implausibly little, so
// a broken extractor cannot turn the guard silently green.
func assertDDLParityFloor(t *testing.T, migInv, goInv ddlInventory) {
	t.Helper()

	migKinds, goKinds := ddlObjectKinds(migInv), ddlObjectKinds(goInv)
	t.Logf("migrations: %d tables, %d columns, %d indexes, objects %v; Go DDL: %d tables, %d columns, %d indexes, objects %v, %d unresolved",
		len(migInv.tables), len(migInv.columns), len(migInv.indexes), migKinds,
		len(goInv.tables), len(goInv.columns), len(goInv.indexes), goKinds, len(goInv.unresolved))
	floors := []struct {
		name      string
		got, want int
	}{
		{"migration tables", len(migInv.tables), 100},
		{"migration columns", len(migInv.columns), 1000},
		{"migration indexes", len(migInv.indexes), 300},
		{"Go DDL tables", len(goInv.tables), 20},
		{"Go DDL columns", len(goInv.columns), 200},
		{"Go DDL indexes", len(goInv.indexes), 50},
		{"migration constraints", migKinds["constraint"], 10},
		{"migration triggers", migKinds["trigger"], 3},
		{"migration functions", migKinds["function"], 3},
		// Migrations 089, 092, and 154 create one sequence each and 092a
		// one view. No Go DDL creates either kind today, so there is no
		// Go-side floor for them.
		{"migration sequences", migKinds["sequence"], 3},
		{"migration views", migKinds["view"], 1},
		// The Go-side object floors sit just under today's counts (6
		// constraints, 4 triggers, 3 functions). Every trigger and function
		// comes from the container image identity DDL
		// (schema_container_image_identity_*.go). Lower a floor only when
		// that DDL leaves Go, never to silence a broken extractor.
		{"Go DDL constraints", goKinds["constraint"], 3},
		{"Go DDL triggers", goKinds["trigger"], 3},
		{"Go DDL functions", goKinds["function"], 2},
	}
	for _, f := range floors {
		if f.got < f.want {
			t.Errorf("extracted %d %s, want at least %d; the DDL extractor is likely broken", f.got, f.name, f.want)
		}
	}
	if _, ok := goInv.columns[ddlColumn{table: "webhook_refresh_triggers", column: "claim_fencing_token"}]; !ok {
		t.Error("Go DDL scan missed webhook_refresh_triggers.claim_fencing_token from the webhook store EnsureSchema")
	}
}

// ddlObjectKinds counts an inventory's named objects by kind.
func ddlObjectKinds(inv ddlInventory) map[string]int {
	counts := map[string]int{}
	for obj := range inv.objects {
		counts[obj.kind]++
	}
	return counts
}

// goStringLiteralSources parses every non-test .go file under roots
// (relative to goRoot), skipping the migrations directory, and returns each
// string literal as a ddlSource. The migrations are read from the embedded
// definitions instead, and testdata trees are not compiled. A chain of string
// literals joined with + is folded into one source. Comments are never read, so DDL in a doc comment
// does not count.
func goStringLiteralSources(goRoot string, roots []string) ([]ddlSource, error) {
	var sources []ddlSource
	fset := token.NewFileSet()
	migrationsDir := filepath.Join(goRoot, "internal", "storage", "postgres", "migrations")
	for _, root := range roots {
		err := filepath.WalkDir(filepath.Join(goRoot, root), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if path == migrationsDir || d.Name() == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			fileSources, err := goFileStringLiterals(fset, goRoot, path)
			sources = append(sources, fileSources...)
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	sort.SliceStable(sources, func(i, j int) bool {
		if sources[i].file != sources[j].file {
			return sources[i].file < sources[j].file
		}
		return sources[i].line < sources[j].line
	})
	return sources, nil
}

// goFileStringLiterals returns the string literals of one Go file, with
// literal-only + chains folded and each tagged with the top-level
// declaration that holds it. Every file is parsed: a keyword prefilter on
// the raw bytes would skip a file whose only DDL is a kind the prefilter
// does not name, or a statement split across a + chain or an escape such
// as "CREATE\tSEQUENCE".
func goFileStringLiterals(fset *token.FileSet, goRoot, path string) ([]ddlSource, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	file, err := parser.ParseFile(fset, path, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(goRoot, path)
	if err != nil {
		return nil, err
	}
	rel = filepath.ToSlash(rel)
	var sources []ddlSource
	visit := func(scope string, root ast.Node) {
		ast.Inspect(root, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.BinaryExpr:
				if text, ok := foldStringConcat(node); ok {
					sources = append(sources, ddlSource{file: rel, scope: scope, line: fset.Position(node.Pos()).Line, sql: text})
					return false
				}
			case *ast.BasicLit:
				if node.Kind == token.STRING {
					if text, err := strconv.Unquote(node.Value); err == nil {
						sources = append(sources, ddlSource{file: rel, scope: scope, line: fset.Position(node.Pos()).Line, sql: text})
					}
				}
			}
			return true
		})
	}
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			visit(goFuncScope(d), d)
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				visit(goSpecScope(spec), spec)
			}
		}
	}
	return sources, nil
}

// foldStringConcat returns the value of an expression made only of string
// literals joined with +, and false for anything else.
func foldStringConcat(expr ast.Expr) (string, bool) {
	switch e := expr.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return "", false
		}
		text, err := strconv.Unquote(e.Value)
		return text, err == nil
	case *ast.ParenExpr:
		return foldStringConcat(e.X)
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			return "", false
		}
		left, ok := foldStringConcat(e.X)
		if !ok {
			return "", false
		}
		right, ok := foldStringConcat(e.Y)
		return left + right, ok
	}
	return "", false
}

// goFuncScope names a function or method declaration, such as "T.Method".
func goFuncScope(d *ast.FuncDecl) string {
	if d.Recv == nil || len(d.Recv.List) == 0 {
		return d.Name.Name
	}
	recv := d.Recv.List[0].Type
	if star, ok := recv.(*ast.StarExpr); ok {
		recv = star.X
	}
	if index, ok := recv.(*ast.IndexExpr); ok {
		recv = index.X
	}
	if ident, ok := recv.(*ast.Ident); ok {
		return ident.Name + "." + d.Name.Name
	}
	return d.Name.Name
}

// goSpecScope names a const, var, or type spec by its identifiers.
func goSpecScope(spec ast.Spec) string {
	switch s := spec.(type) {
	case *ast.ValueSpec:
		names := make([]string, 0, len(s.Names))
		for _, name := range s.Names {
			names = append(names, name.Name)
		}
		return strings.Join(names, ",")
	case *ast.TypeSpec:
		return s.Name.Name
	}
	return ""
}
