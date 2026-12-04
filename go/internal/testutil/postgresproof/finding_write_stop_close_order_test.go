// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgresproof

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

// earlyClosedDisarmedDatabases returns the database expressions that the Go file src passes
// to DisarmFindingWriteStopForTest and also closes before the re-arm can run.
// DisarmFindingWriteStopForTest re-arms the stop in a t.Cleanup, so a Close that runs first
// leaves the re-arm a closed pool: the test fails with "sql: database is closed" and the
// proof database keeps the stop disabled for later tests. Two shapes are reported:
//
//   - a Close inside a defer, as a direct deferred call or anywhere in a deferred closure,
//     anywhere in the file: every deferred call in the test body runs before any cleanup.
//   - a Close registered with Cleanup later in the source of the same function declaration
//     than the disarm, as a method value or anywhere in a closure: cleanups run last-in
//     first-out, so it runs before the re-arm.
//
// The match is by expression text within one file, so a file must not defer-close a disarmed
// expression anywhere. It does not see a Close in another file, a Close under another name
// (an alias, or a value a helper returned), a Close inside a function the defer or cleanup
// calls, a Cleanup Close in a different function declaration from the disarm (such as the
// caller of a helper that disarms), or a Close that is neither deferred nor registered with
// Cleanup.
func earlyClosedDisarmedDatabases(src []byte) ([]string, error) {
	file, err := parser.ParseFile(token.NewFileSet(), "", src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	disarmed := map[string]bool{}
	deferClosed := map[string]bool{}
	early := map[string]bool{}
	ast.Inspect(file, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.CallExpr:
			if name, ok := disarmedDatabase(n); ok {
				disarmed[name] = true
			}
		case *ast.DeferStmt:
			for _, name := range closedExpressions(n.Call) {
				deferClosed[name] = true
			}
		case *ast.FuncDecl:
			for _, name := range cleanupClosedAfterDisarm(n) {
				early[name] = true
			}
		}
		return true
	})
	for name := range disarmed {
		if deferClosed[name] {
			early[name] = true
		}
	}
	var names []string
	for name := range early {
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}

// cleanupClosedAfterDisarm returns the database expressions that decl disarms and then, later
// in its source, closes from a Cleanup registration.
func cleanupClosedAfterDisarm(decl *ast.FuncDecl) []string {
	firstDisarm := map[string]token.Pos{}
	var cleanups []*ast.CallExpr
	ast.Inspect(decl, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		if name, ok := disarmedDatabase(call); ok {
			// Inspect visits in source order, so the first hit is the earliest disarm.
			if _, seen := firstDisarm[name]; !seen {
				firstDisarm[name] = call.Pos()
			}
		}
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Cleanup" && len(call.Args) == 1 {
			cleanups = append(cleanups, call)
		}
		return true
	})
	var names []string
	for _, cleanup := range cleanups {
		var closed []string
		switch arg := cleanup.Args[0].(type) {
		case *ast.SelectorExpr:
			if arg.Sel.Name == "Close" {
				closed = []string{types.ExprString(arg.X)}
			}
		case *ast.FuncLit:
			closed = closedExpressions(arg.Body)
		}
		for _, name := range closed {
			if pos, ok := firstDisarm[name]; ok && cleanup.Pos() > pos {
				names = append(names, name)
			}
		}
	}
	return names
}

// disarmedDatabase returns the database expression call passes to
// DisarmFindingWriteStopForTest, and whether call is such a call.
func disarmedDatabase(call *ast.CallExpr) (string, bool) {
	if calledName(call) != "DisarmFindingWriteStopForTest" || len(call.Args) != 2 {
		return "", false
	}
	return types.ExprString(call.Args[1]), true
}

// closedExpressions returns the receiver of every Close call under node.
func closedExpressions(node ast.Node) []string {
	var names []string
	ast.Inspect(node, func(inner ast.Node) bool {
		call, ok := inner.(*ast.CallExpr)
		if !ok {
			return true
		}
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Close" {
			names = append(names, types.ExprString(sel.X))
		}
		return true
	})
	return names
}

// calledName returns the unqualified name of the function call invokes, or "" when the
// callee is not a plain or package-qualified name.
func calledName(call *ast.CallExpr) string {
	switch fun := call.Fun.(type) {
	case *ast.Ident:
		return fun.Name
	case *ast.SelectorExpr:
		return fun.Sel.Name
	}
	return ""
}

// TestFindingWriteStopWholeTestDisarmOutlivesClose is the GREEN half: no file that calls
// DisarmFindingWriteStopForTest closes the database expression it passed before the re-arm,
// as earlyClosedDisarmedDatabases defines it. Close it from a t.Cleanup registered before
// the disarm; cleanups run last-in first-out, so the re-arm runs on an open pool and the
// Close follows it.
func TestFindingWriteStopWholeTestDisarmOutlivesClose(t *testing.T) {
	t.Parallel()

	root := filepath.Join("..", "..", "..")
	files, err := findingWriteStopCallerFiles(root)
	if err != nil {
		t.Fatalf("scan the Go tree: %v", err)
	}
	for _, file := range files {
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file)))
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		names, err := earlyClosedDisarmedDatabases(raw)
		if err != nil {
			t.Fatalf("parse %s: %v", file, err)
		}
		for _, name := range names {
			t.Errorf("%s passes %s to DisarmFindingWriteStopForTest and closes it with defer, or with a Cleanup registered after the disarm: that Close runs before the cleanup re-arm, which then fails with \"sql: database is closed\" and leaves the stop disabled; close %s with t.Cleanup registered before the disarm", file, name, name)
		}
	}
}

// TestFindingWriteStopCloseOrderScanCatchesPlantedCallers is the RED half. Reported: a
// deferred Close of the disarmed database (direct call, closure with other statements,
// selector argument) and a Cleanup Close registered after the disarm (closure, method value,
// between two disarms). Not reported: a Cleanup Close registered before the disarm (closure
// or method value), a Close of another handle, a Cleanup Close in another function, and a
// comment.
func TestFindingWriteStopCloseOrderScanCatchesPlantedCallers(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		code string
		want []string
	}{
		"deferred closure": {
			"db, _ := sql.Open(\"pgx\", dsn)\ndefer func() { _ = db.Close() }()\npostgresproof.DisarmFindingWriteStopForTest(t, db)\n",
			[]string{"db"},
		},
		"deferred call": {
			"pool, _ := sql.Open(\"pgx\", dsn)\ndefer pool.Close()\npostgresproof.DisarmFindingWriteStopForTest(t, pool)\n",
			[]string{"pool"},
		},
		"deferred closure with other statements": {
			"db, _ := sql.Open(\"pgx\", dsn)\ndefer func() {\ncancel()\nif err := db.Close(); err != nil {\nt.Log(err)\n}\n}()\npostgresproof.DisarmFindingWriteStopForTest(t, db)\n",
			[]string{"db"},
		},
		"selector argument": {
			"defer fx.db.Close()\npostgresproof.DisarmFindingWriteStopForTest(t, fx.db)\n",
			[]string{"fx.db"},
		},
		"cleanup close": {
			"db, _ := sql.Open(\"pgx\", dsn)\nt.Cleanup(func() { _ = db.Close() })\npostgresproof.DisarmFindingWriteStopForTest(t, db)\n",
			nil,
		},
		"other handle deferred": {
			"admin, _ := sql.Open(\"pgx\", dsn)\ndefer func() { _ = admin.Close() }()\nt.Cleanup(func() { _ = db.Close() })\npostgresproof.DisarmFindingWriteStopForTest(t, db)\n",
			nil,
		},
		"cleanup closure registered after the disarm": {
			"db, _ := sql.Open(\"pgx\", dsn)\npostgresproof.DisarmFindingWriteStopForTest(t, db)\nt.Cleanup(func() { _ = db.Close() })\n",
			[]string{"db"},
		},
		"cleanup method value registered after the disarm": {
			"postgresproof.DisarmFindingWriteStopForTest(t, fx.pool)\nt.Cleanup(fx.pool.Close)\n",
			[]string{"fx.pool"},
		},
		"cleanup between two disarms": {
			"postgresproof.DisarmFindingWriteStopForTest(t, db)\nt.Cleanup(func() { _ = db.Close() })\npostgresproof.DisarmFindingWriteStopForTest(t, db)\n",
			[]string{"db"},
		},
		"cleanup method value registered before the disarm": {
			"t.Cleanup(pool.Close)\npostgresproof.DisarmFindingWriteStopForTest(t, pool)\n",
			nil,
		},
		"cleanup close of another handle after the disarm": {
			"postgresproof.DisarmFindingWriteStopForTest(t, db)\nt.Cleanup(func() { _ = admin.Close() })\n",
			nil,
		},
		"cleanup close in another function": {
			"postgresproof.DisarmFindingWriteStopForTest(t, db)\n}\n\nfunc g() {\nt.Cleanup(func() { _ = db.Close() })\n",
			nil,
		},
		"comment only": {
			"// defer db.Close()\nt.Cleanup(func() { _ = db.Close() })\npostgresproof.DisarmFindingWriteStopForTest(t, db)\n",
			nil,
		},
	}
	for name, tc := range cases {
		got, err := earlyClosedDisarmedDatabases([]byte("package x\n\nfunc f() {\n" + tc.code + "}\n"))
		if err != nil {
			t.Fatalf("%s: parse planted source: %v", name, err)
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: earlyClosedDisarmedDatabases = %v, want %v", name, got, tc.want)
		}
	}
}
