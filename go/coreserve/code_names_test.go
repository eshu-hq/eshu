// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve_test

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

// wantCodeFlowNames is the count of exported names code.go must declare: the
// two deps aliases (cfg-summary pilot plus the trio family alias), the four
// mounts, the reader, and the grants getter. code.go imports
// only codequery (mount and admission seams) and the Postgres storage package
// as pgstatus (read-port adapter): no /internal/query root import may appear,
// because codequery is already pulled in by the query root, so a manifest
// typed as a mutation grant would import-cycle there. The manifest literal
// therefore lives in this package, and the checks below pin that shape.
const wantCodeFlowNames = 8

// TestCodeNamesMirrorCore proves every exported name in code.go is core's own
// symbol in the pinned shape: the deps type aliases codequery's, the mount is
// a one-line forward to codequery's, the reader builds the admission over
// pgstatus with a nil guard, and the grants getter returns the four-row
// manifest as AdminMutationGrant rows (content pinned at runtime in
// code_test.go). Tests cannot import the internal packages, so these shape
// checks are the identity proof.
func TestCodeNamesMirrorCore(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "code.go", nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse code.go: %v", err)
	}
	checked, violations := codeViolations(file)
	for _, v := range violations {
		t.Error(v)
	}
	if checked != wantCodeFlowNames {
		t.Errorf("checked exported names = %d; want %d", checked, wantCodeFlowNames)
	}
}

// TestCodeNamesMirrorCoreRejectsDrift pairs the clean check with sources that
// break the rule, so the check cannot pass vacuously.
func TestCodeNamesMirrorCoreRejectsDrift(t *testing.T) {
	cases := map[string]string{
		"deps aliases another package": `type CodeFlowCfgSummaryDeps = other.Deps`,
		"type is not an alias":         `type CodeFlowCfgSummaryDeps codequery.CodeFlowCfgSummaryDeps`,
		"mount forwards elsewhere": `func MountCodeFlowCfgSummary(mux *http.ServeMux, deps CodeFlowCfgSummaryDeps) error {
	return codequery.MountOther(mux, deps)
}`,
		"trio mount forwards to cfg mount": `func MountCodeFlowPdgSummary(mux *http.ServeMux, deps CodeFlowDeps) error {
	return codequery.MountCodeFlowCfgSummary(mux, deps)
}`,
		"trio deps alias another package": `type CodeFlowDeps = other.Deps`,
		"trio deps is not an alias":       `type CodeFlowDeps codequery.CodeFlowDeps`,
		"mount adds a statement": `func MountCodeFlowCfgSummary(mux *http.ServeMux, deps CodeFlowCfgSummaryDeps) error {
	_ = deps
	return codequery.MountCodeFlowCfgSummary(mux, deps)
}`,
		"reader drops the nil guard": `func NewCodeFlowReader(db *sql.DB) codequery.CodeFlowReadAdmission {
	return codequery.NewCodeFlowReadAdmissionWithReadStore(pgstatus.NewSQLReadStore(db))
}`,
		"reader builds another store": `func NewCodeFlowReader(db *sql.DB) codequery.CodeFlowReadAdmission {
	if db == nil {
		return nil
	}
	return codequery.NewOtherReader(db)
}`,
		"grants returns another type": `func CodeFlowReadGrants() []other.Grant {
	return []other.Grant{}
}`,
		"grants row count drifts": `func CodeFlowReadGrants() []AdminMutationGrant {
	return []AdminMutationGrant{{}, {}, {}}
}`,
		"name outside the surface": `func CodeFlowHelper() int { return 1 }`,
	}
	preamble := "package coreserve\nimport (\n\"database/sql\"\n\"net/http\"\ncodequery \"github.com/eshu-hq/eshu/go/internal/query/codequery\"\npgstatus \"github.com/eshu-hq/eshu/go/internal/storage/postgres\"\n)\n"
	for name, src := range cases {
		t.Run(name, func(t *testing.T) {
			file, err := parser.ParseFile(token.NewFileSet(), "drift.go", preamble+src, parser.SkipObjectResolution)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if _, violations := codeViolations(file); len(violations) == 0 {
				t.Fatalf("drifted source passed the mirror check:\n%s", src)
			}
		})
	}
}

// codeViolations checks every exported top-level name in file and returns how
// many it checked and every rule break it found.
func codeViolations(file *ast.File) (int, []string) {
	var out []string
	for _, imp := range file.Imports {
		path := strings.Trim(imp.Path.Value, `"`)
		if strings.Contains(path, "/internal/") && path != "github.com/eshu-hq/eshu/go/internal/query/codequery" &&
			path != "github.com/eshu-hq/eshu/go/internal/storage/postgres" {
			out = append(out, "code.go imports internal path "+path)
		}
	}
	checked := 0
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				s, ok := spec.(*ast.TypeSpec)
				if !ok || !s.Name.IsExported() {
					continue
				}
				checked++
				if s.Name.Name != "CodeFlowCfgSummaryDeps" && s.Name.Name != "CodeFlowDeps" {
					out = append(out, "type "+s.Name.Name+" is outside the code surface")
					continue
				}
				if !s.Assign.IsValid() {
					out = append(out, "type "+s.Name.Name+" is not an = alias")
					continue
				}
				if !isCodeSelector(s.Type, "codequery", s.Name.Name) {
					out = append(out, "type "+s.Name.Name+" is not codequery."+s.Name.Name)
				}
			}
		case *ast.FuncDecl:
			if d.Recv != nil || !d.Name.IsExported() {
				continue
			}
			checked++
			switch d.Name.Name {
			case "MountCodeFlowCfgSummary", "MountCodeFlowPdgSummary",
				"MountCodeFlowReachingDef", "MountCodeFlowTaintPath":
				out = append(out, codeMirrorMount(d)...)
			case "NewCodeFlowReader":
				out = append(out, codeMirrorReader(d)...)
			case "CodeFlowReadGrants":
				out = append(out, codeMirrorGrants(d)...)
			default:
				out = append(out, "func "+d.Name.Name+" is outside the code surface")
			}
		}
	}
	return checked, out
}

// codeSingleReturn requires body to be exactly "return <call>" and returns
// the call expression.
func codeSingleReturn(d *ast.FuncDecl) (*ast.CallExpr, []string) {
	if d.Body == nil || len(d.Body.List) != 1 {
		return nil, []string{"func " + d.Name.Name + " body is not a single statement"}
	}
	ret, ok := d.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return nil, []string{"func " + d.Name.Name + " does not return one value"}
	}
	call, ok := ret.Results[0].(*ast.CallExpr)
	if !ok {
		return nil, []string{"func " + d.Name.Name + " does not return a call"}
	}
	return call, nil
}

// codeParamNames returns the parameter names of d in order.
func codeParamNames(d *ast.FuncDecl) []string {
	var params []string
	for _, field := range d.Type.Params.List {
		for _, n := range field.Names {
			params = append(params, n.Name)
		}
	}
	return params
}

// codeCallMatches requires call to be pkg.fn of the forwarder's own
// parameters in order.
func codeCallMatches(d *ast.FuncDecl, call *ast.CallExpr, pkg, fn string) []string {
	if !isCodeSelector(call.Fun, pkg, fn) {
		return []string{"func " + d.Name.Name + " does not return " + pkg + "." + fn + "(...)"}
	}
	params := codeParamNames(d)
	if len(call.Args) != len(params) {
		return []string{"func " + d.Name.Name + " passes other arguments than its parameters"}
	}
	for i, arg := range call.Args {
		if id, ok := arg.(*ast.Ident); !ok || id.Name != params[i] {
			return []string{"func " + d.Name.Name + " passes other arguments than its parameters"}
		}
	}
	return nil
}

// codeMirrorMount requires the mount to be the single statement
// "return codequery.<SameName>(mux, deps)": each code-flow mount
// forwards to the codequery mount of its own name and nothing else.
func codeMirrorMount(d *ast.FuncDecl) []string {
	call, violations := codeSingleReturn(d)
	if violations != nil {
		return violations
	}
	return codeCallMatches(d, call, "codequery", d.Name.Name)
}

// codeMirrorReader requires the nil guard plus the single admission
// construction over pgstatus, and the admission interface as the result
// type: "if db == nil { return nil }" then
// "return codequery.NewCodeFlowReadAdmissionWithReadStore(pgstatus.NewSQLReadStore(db))".
func codeMirrorReader(d *ast.FuncDecl) []string {
	if d.Type.Results == nil || len(d.Type.Results.List) != 1 ||
		!isCodeSelector(d.Type.Results.List[0].Type, "codequery", "CodeFlowReadAdmission") {
		return []string{"func NewCodeFlowReader does not return codequery.CodeFlowReadAdmission"}
	}
	if d.Body == nil || len(d.Body.List) != 2 {
		return []string{"func NewCodeFlowReader body is not the nil guard plus one return"}
	}
	guard, ok := d.Body.List[0].(*ast.IfStmt)
	if !ok || guard.Else != nil || len(guard.Body.List) != 1 {
		return []string{"func NewCodeFlowReader first statement is not the nil guard"}
	}
	cond, ok := guard.Cond.(*ast.BinaryExpr)
	if !ok {
		return []string{"func NewCodeFlowReader guard is not a nil comparison"}
	}
	lhs, ok := cond.X.(*ast.Ident)
	if !ok || lhs.Name != "db" {
		return []string{"func NewCodeFlowReader guard does not test db"}
	}
	ret, ok := guard.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return []string{"func NewCodeFlowReader guard does not return one value"}
	}
	if id, ok := ret.Results[0].(*ast.Ident); !ok || id.Name != "nil" {
		return []string{"func NewCodeFlowReader guard does not return nil"}
	}
	retStmt, ok := d.Body.List[1].(*ast.ReturnStmt)
	if !ok || len(retStmt.Results) != 1 {
		return []string{"func NewCodeFlowReader does not return one value"}
	}
	call, ok := retStmt.Results[0].(*ast.CallExpr)
	if !ok || !isCodeSelector(call.Fun, "codequery", "NewCodeFlowReadAdmissionWithReadStore") {
		return []string{"func NewCodeFlowReader does not return codequery.NewCodeFlowReadAdmissionWithReadStore(...)"}
	}
	if len(call.Args) != 1 {
		return []string{"func NewCodeFlowReader passes other arguments than the read store"}
	}
	inner, ok := call.Args[0].(*ast.CallExpr)
	if !ok || !isCodeSelector(inner.Fun, "pgstatus", "NewSQLReadStore") {
		return []string{"func NewCodeFlowReader does not build the read store with pgstatus.NewSQLReadStore"}
	}
	if len(inner.Args) != 1 {
		return []string{"func NewCodeFlowReader passes other arguments than db to NewSQLReadStore"}
	}
	if id, ok := inner.Args[0].(*ast.Ident); !ok || id.Name != "db" {
		return []string{"func NewCodeFlowReader does not pass db to NewSQLReadStore"}
	}
	return nil
}

// codeMirrorGrants requires the grants getter to return a four-row
// []AdminMutationGrant literal: one schema USAGE row plus one SELECT row per
// read table. The exact columns are pinned at runtime in code_test.go.
func codeMirrorGrants(d *ast.FuncDecl) []string {
	if d.Type.Results == nil || len(d.Type.Results.List) != 1 {
		return []string{"func CodeFlowReadGrants does not return one value"}
	}
	result := d.Type.Results.List[0].Type
	array, ok := result.(*ast.ArrayType)
	if !ok {
		return []string{"func CodeFlowReadGrants does not return a slice"}
	}
	elem, ok := array.Elt.(*ast.Ident)
	if !ok || elem.Name != "AdminMutationGrant" {
		return []string{"func CodeFlowReadGrants does not return []AdminMutationGrant"}
	}
	if d.Body == nil || len(d.Body.List) != 1 {
		return []string{"func CodeFlowReadGrants body is not a single statement"}
	}
	ret, ok := d.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return []string{"func CodeFlowReadGrants does not return one value"}
	}
	lit, ok := ret.Results[0].(*ast.CompositeLit)
	if !ok {
		return []string{"func CodeFlowReadGrants does not return a manifest literal"}
	}
	if !isSliceOf(lit.Type, "AdminMutationGrant") {
		return []string{"func CodeFlowReadGrants does not return an []AdminMutationGrant literal"}
	}
	if len(lit.Elts) != 4 {
		return []string{fmt.Sprintf("func CodeFlowReadGrants manifest holds %d rows; want 4", len(lit.Elts))}
	}
	return nil
}

// isSliceOf reports whether expr is []name.
func isSliceOf(expr ast.Expr, name string) bool {
	array, ok := expr.(*ast.ArrayType)
	if !ok || array.Len != nil {
		return false
	}
	id, ok := array.Elt.(*ast.Ident)
	return ok && id.Name == name
}

// isCodeSelector reports whether expr is pkg.Name, or bare Name when pkg is
// empty.
func isCodeSelector(expr ast.Expr, pkg, name string) bool {
	if pkg == "" {
		id, ok := expr.(*ast.Ident)
		return ok && id.Name == name
	}
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && id.Name == pkg && sel.Sel.Name == name
}
