// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

var supplyChainImpactCanonicalKeyArgs = pgshared.SupplyChainImpactCanonicalKeyArgs

// factRecordSchemaSourceForTest reads the kernel fact_records Go source files
// so static index-name assertions still inspect the shipped DDL constants
// after the FactStore move. This is raw Go source text, never executable SQL.
var factRecordSchemaSourceForTest = func() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		panic("runtime.Caller failed")
	}
	root := filepath.Join(filepath.Dir(file), "..", "..")
	var b strings.Builder
	for _, name := range []string{"schema_fact_records.go", "schema_fact_records_indexes.go"} {
		body, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			panic(err)
		}
		b.Write(body)
		b.WriteByte('\n')
	}
	return b.String()
}()

func factIDs(envelopes []facts.Envelope) []string {
	ids := make([]string, 0, len(envelopes))
	for _, envelope := range envelopes {
		ids = append(ids, envelope.FactID)
	}
	return ids
}

func statementContainsGoSource(stmt string) bool {
	for _, token := range []string{"// SPDX-License-Identifier:", "\npackage postgres\n", "const factRecordSchemaSQL"} {
		if strings.Contains(stmt, token) {
			return true
		}
	}
	return false
}

func openFactCrossBatchFencingSchemaRangedOverOnlyHelper(src string) (bool, string) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "facts_cross_batch_fencing_proof_test.go", src, 0)
	if err != nil {
		return false, "parse failed: " + err.Error()
	}
	var fn *ast.FuncDecl
	for _, decl := range file.Decls {
		if d, ok := decl.(*ast.FuncDecl); ok && d.Name.Name == "openFactCrossBatchFencingSchema" {
			fn = d
			break
		}
	}
	if fn == nil || fn.Body == nil {
		return false, "openFactCrossBatchFencingSchema not found"
	}
	var rangeHelperCount int
	var violation string
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && id.Name == "factRecordSchemaSourceForTest" {
			violation = "openFactCrossBatchFencingSchema references factRecordSchemaSourceForTest"
			return false
		}
		rs, ok := n.(*ast.RangeStmt)
		if !ok {
			return true
		}
		call, ok := rs.X.(*ast.CallExpr)
		if !ok {
			violation = "range expression in openFactCrossBatchFencingSchema is not a direct call to factCrossBatchFencingSchemaStatements()"
			return false
		}
		callee, ok := call.Fun.(*ast.Ident)
		if !ok || callee.Name != "factCrossBatchFencingSchemaStatements" || len(call.Args) != 0 {
			violation = "range expression in openFactCrossBatchFencingSchema must be factCrossBatchFencingSchemaStatements() with no wrapper"
			return false
		}
		rangeHelperCount++
		return true
	})
	if violation != "" {
		return false, violation
	}
	if rangeHelperCount != 1 {
		return false, "expected exactly one range over factCrossBatchFencingSchemaStatements()"
	}
	return true, ""
}

// TestOpenFactCrossBatchFencingSchemaUsesOnlyBootstrapStatements is the
// hermetic regression guard for #13798: it pins openFactCrossBatchFencingSchema
// at the AST level so its execution loop ranges directly over
// factCrossBatchFencingSchemaStatements() (never referencing raw Go source from
// factRecordSchemaSourceForTest), and verifies that helper emits no Go source
// headers. Actual PostgreSQL executability is proven by the live callers.
func TestOpenFactCrossBatchFencingSchemaUsesOnlyBootstrapStatements(t *testing.T) {
	t.Parallel()

	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	proofPath := filepath.Join(filepath.Dir(file), "facts_cross_batch_fencing_proof_test.go")
	raw, err := os.ReadFile(proofPath)
	if err != nil {
		t.Fatalf("read %s: %v", proofPath, err)
	}
	src := string(raw)
	if ok, reason := openFactCrossBatchFencingSchemaRangedOverOnlyHelper(src); !ok {
		t.Fatalf("openFactCrossBatchFencingSchema AST guard failed: %s", reason)
	}
	// Seeded-RED: wrapping the range expression with append(..., factRecordSchemaSourceForTest)
	// restores the pre-#13798 shape and must be rejected.
	mutated := strings.Replace(
		src,
		"range factCrossBatchFencingSchemaStatements()",
		"range append(factCrossBatchFencingSchemaStatements(), factRecordSchemaSourceForTest)",
		1,
	)
	if mutated == src {
		t.Fatal("seeded-RED setup failed: target range expression not found")
	}
	if ok, _ := openFactCrossBatchFencingSchemaRangedOverOnlyHelper(mutated); ok {
		t.Fatal("seeded-RED: AST guard must reject append(factCrossBatchFencingSchemaStatements(), factRecordSchemaSourceForTest)")
	}

	stmts := factCrossBatchFencingSchemaStatements()
	if len(stmts) == 0 {
		t.Fatal("factCrossBatchFencingSchemaStatements() returned 0 statements")
	}
	for i, stmt := range stmts {
		if statementContainsGoSource(stmt) {
			t.Fatalf("factCrossBatchFencingSchemaStatements()[%d] contains raw Go source instead of bootstrap SQL", i)
		}
	}
	if !statementContainsGoSource(factRecordSchemaSourceForTest) {
		t.Fatal("seeded-RED: statementContainsGoSource must reject factRecordSchemaSourceForTest")
	}
}
