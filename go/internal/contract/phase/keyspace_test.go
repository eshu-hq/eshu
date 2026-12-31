// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package phase

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"testing"
)

func TestKeyspaceValidCoversEveryDeclaredConstant(t *testing.T) {
	t.Parallel()

	file, err := parser.ParseFile(token.NewFileSet(), "keyspace.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	declared := 0
	ast.Inspect(file, func(n ast.Node) bool {
		spec, ok := n.(*ast.ValueSpec)
		if !ok || len(spec.Values) != 1 {
			return true
		}
		ident, isType := spec.Type.(*ast.Ident)
		lit, isLit := spec.Values[0].(*ast.BasicLit)
		if !isType || ident.Name != "Keyspace" || !isLit {
			return true
		}
		value, err := strconv.Unquote(lit.Value)
		if err != nil {
			t.Fatal(err)
		}
		declared++
		if !Keyspace(value).Valid() {
			t.Errorf("Keyspace(%q).Valid() = false for a declared constant", value)
		}
		return true
	})
	if declared == 0 {
		t.Fatal("found no Keyspace constants in keyspace.go")
	}
	for _, bad := range []Keyspace{"", "cloud_resource_uidd", "CLOUD_RESOURCE_UID"} {
		if bad.Valid() {
			t.Errorf("Keyspace(%q).Valid() = true, want false", bad)
		}
	}
}
