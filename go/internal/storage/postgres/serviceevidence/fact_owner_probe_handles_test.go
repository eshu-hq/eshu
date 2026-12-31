// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package serviceevidence

import (
	"context"
	"database/sql"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// factOwnerProbeQueryer mirrors factwrite.OwnerProbeQueryer without introducing
// an upward import from this storage leaf into internal/reducer/factwrite.
type factOwnerProbeQueryer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryFactOwners(ctx context.Context, query string, args ...any) (db.Rows, error)
}

func factOwnerWriteHandles() map[string]factOwnerProbeQueryer {
	return map[string]factOwnerProbeQueryer{
		"serviceMaterializationTx": serviceMaterializationTx{},
	}
}

type probeRecordingTx struct {
	query string
	args  []any
}

func (p *probeRecordingTx) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, nil
}

func (p *probeRecordingTx) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	p.query = query
	p.args = append([]any(nil), args...)
	return nil, nil
}

func (p *probeRecordingTx) Commit() error   { return nil }
func (p *probeRecordingTx) Rollback() error { return nil }

// TestFactOwnerWriteHandlesCanProbe pins that every serviceevidence transaction
// wrapper satisfies the fact-owner probe surface and forwards QueryFactOwners
// to its underlying transaction.
func TestFactOwnerWriteHandlesCanProbe(t *testing.T) {
	t.Parallel()
	if len(factOwnerWriteHandles()) == 0 {
		t.Fatal("factOwnerWriteHandles is empty")
	}
	tx := &probeRecordingTx{}
	handle := serviceMaterializationTx{tx: tx}
	if _, err := handle.QueryFactOwners(context.Background(), "SELECT fact_id FROM fact_records WHERE fact_id = $1", "f-1"); err != nil {
		t.Fatalf("QueryFactOwners() error = %v", err)
	}
	if tx.query != "SELECT fact_id FROM fact_records WHERE fact_id = $1" || len(tx.args) != 1 || tx.args[0] != "f-1" {
		t.Fatalf("QueryFactOwners did not forward query/args: got query=%q args=%v", tx.query, tx.args)
	}
}

// TestEveryTransactionWrapperIsAFactOwnerWriteHandle mirrors the root
// storage/postgres scanner for go/internal/storage/postgres/serviceevidence:
// every non-test struct holding db.Transaction, *sql.Tx, or *sql.Conn with an
// ExecContext method must be listed in factOwnerWriteHandles and declare
// QueryFactOwners so foreign-held fact IDs cannot be silently skipped.
func TestEveryTransactionWrapperIsAFactOwnerWriteHandle(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}
	var files []*ast.File
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, entry.Name(), nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", entry.Name(), err)
		}
		files = append(files, file)
	}
	if missing := unlistedOrUnprobedWriteHandleWrappers(files, factOwnerWriteHandles()); len(missing) > 0 {
		t.Fatalf("serviceevidence transaction wrappers %v are unlisted or missing QueryFactOwners", missing)
	}
}

func unlistedOrUnprobedWriteHandleWrappers(files []*ast.File, known map[string]factOwnerProbeQueryer) []string {
	wrappers := map[string]bool{}
	execs := map[string]bool{}
	probers := map[string]bool{}
	for _, file := range files {
		for _, decl := range file.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if d.Recv == nil || len(d.Recv.List) == 0 {
					continue
				}
				recv := receiverTypeName(d.Recv.List[0].Type)
				switch d.Name.Name {
				case "ExecContext":
					execs[recv] = true
				case "QueryFactOwners":
					probers[recv] = true
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					ts, ok := spec.(*ast.TypeSpec)
					if !ok {
						continue
					}
					st, ok := ts.Type.(*ast.StructType)
					if !ok {
						continue
					}
					for _, field := range st.Fields.List {
						if holdsTransactionField(field.Type) {
							wrappers[ts.Name.Name] = true
						}
					}
				}
			}
		}
	}
	var missing []string
	for name := range wrappers {
		if !execs[name] {
			continue
		}
		if _, ok := known[name]; ok && probers[name] {
			continue
		}
		missing = append(missing, name)
	}
	sort.Strings(missing)
	return missing
}

func receiverTypeName(expr ast.Expr) string {
	if star, ok := expr.(*ast.StarExpr); ok {
		expr = star.X
	}
	if ident, ok := expr.(*ast.Ident); ok {
		return ident.Name
	}
	return ""
}

func holdsTransactionField(expr ast.Expr) bool {
	if star, ok := expr.(*ast.StarExpr); ok {
		expr = star.X
	}
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	switch sel.Sel.Name {
	case "Transaction", "Tx", "Conn":
		return true
	}
	return false
}

// TestTransactionWrapperScanSeededViolations proves the scanner fails when a
// wrapper is unlisted or drops QueryFactOwners.
func TestTransactionWrapperScanSeededViolations(t *testing.T) {
	t.Parallel()
	src := `package serviceevidence
import ("database/sql"; "context")
type plantedUnlisted struct{ tx db.Transaction }
func (plantedUnlisted) ExecContext(context.Context, string, ...any) (sql.Result, error) { return nil, nil }
func (plantedUnlisted) QueryFactOwners(context.Context, string, ...any) (db.Rows, error) { return nil, nil }
type plantedNoProbe struct{ tx *sql.Tx }
func (plantedNoProbe) ExecContext(context.Context, string, ...any) (sql.Result, error) { return nil, nil }
type plantedNoExec struct{ tx *sql.Conn }
type plantedGood struct{ tx db.Transaction }
func (plantedGood) ExecContext(context.Context, string, ...any) (sql.Result, error) { return nil, nil }
func (plantedGood) QueryFactOwners(context.Context, string, ...any) (db.Rows, error) { return nil, nil }
`
	file, err := parser.ParseFile(token.NewFileSet(), "planted.go", src, 0)
	if err != nil {
		t.Fatalf("parse seeded source: %v", err)
	}
	known := map[string]factOwnerProbeQueryer{
		"plantedNoProbe": nil,
		"plantedGood":    nil,
	}
	got := unlistedOrUnprobedWriteHandleWrappers([]*ast.File{file}, known)
	want := []string{"plantedNoProbe", "plantedUnlisted"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("unlistedOrUnprobedWriteHandleWrappers() = %v, want %v", got, want)
	}
}
