// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

// coreAlias names the import of internal/core/admin/mutation in mutation.go.
const coreAlias = "mutation"

// renamedForwarders lists the mutation.go functions whose name does not
// follow the AdminMutation<X> or MountAdmin<X> rule, with the core function
// each forwards to.
var renamedForwarders = map[string]string{
	"GovernanceAuditAppendGrants": "AuditAppendGrants",
}

// TestAdminMutationNamesMirrorCore proves every exported name in mutation.go
// is core's own symbol under one naming rule: AdminMutation<X> is an alias or
// constant equal to mutation.<X>, AdminMutationOperations returns
// mutation.Operations(), and MountAdmin<X> is the single statement
// "return mutation.Mount<X>(mux, deps)". Tests cannot import the internal
// package, so this shape check is the identity proof; it keeps the next
// operation one mechanical row.
func TestAdminMutationNamesMirrorCore(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "mutation.go", nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse mutation.go: %v", err)
	}
	checked, violations := mirrorViolations(file)
	for _, v := range violations {
		t.Error(v)
	}
	// 6 types, 5 privileges, 2 object kinds, 10 IDs, 2 getters, 10 mounts.
	if checked != 35 {
		t.Errorf("checked exported names = %d; want 35", checked)
	}
}

// TestAdminMutationNamesMirrorCoreRejectsDrift pairs the clean check with
// sources that break the rule, so the check cannot pass vacuously.
func TestAdminMutationNamesMirrorCoreRejectsDrift(t *testing.T) {
	cases := map[string]string{
		"constant names another symbol": `const AdminMutationSkip = mutation.Reindex`,
		"type is not an alias":          `type AdminMutationDeps mutation.Deps`,
		"mount forwards elsewhere": `func MountAdminSkip(mux *http.ServeMux, deps AdminMutationDeps) error {
	return mutation.MountReindex(mux, deps)
}`,
		"mount adds a statement": `func MountAdminSkip(mux *http.ServeMux, deps AdminMutationDeps) error {
	_ = deps
	return mutation.MountSkip(mux, deps)
}`,
		"mount rewrites its arguments": `func MountAdminSkip(mux *http.ServeMux, deps AdminMutationDeps) error {
	return mutation.MountSkip(mux, AdminMutationDeps{})
}`,
		"name outside the rule": `func AdminMutationHelper() int { return 1 }`,
	}
	for name, src := range cases {
		t.Run(name, func(t *testing.T) {
			file, err := parser.ParseFile(token.NewFileSet(), "drift.go", "package coreserve\n"+src, parser.SkipObjectResolution)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if _, violations := mirrorViolations(file); len(violations) == 0 {
				t.Fatalf("drifted source passed the mirror check:\n%s", src)
			}
		})
	}
}

// mirrorViolations checks every exported top-level name in file and returns
// how many it checked and every rule break it found.
func mirrorViolations(file *ast.File) (int, []string) {
	checked := 0
	var out []string
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					if !s.Name.IsExported() {
						continue
					}
					checked++
					if !s.Assign.IsValid() {
						out = append(out, "type "+s.Name.Name+" is not an = alias")
					}
					out = append(out, mirrorSelector(s.Name.Name, s.Type)...)
				case *ast.ValueSpec:
					for i, n := range s.Names {
						if !n.IsExported() {
							continue
						}
						checked++
						if i >= len(s.Values) {
							out = append(out, d.Tok.String()+" "+n.Name+" has no value")
							continue
						}
						out = append(out, mirrorSelector(n.Name, s.Values[i])...)
					}
				}
			}
		case *ast.FuncDecl:
			if d.Recv != nil || !d.Name.IsExported() {
				continue
			}
			checked++
			out = append(out, mirrorFunc(d)...)
		}
	}
	return checked, out
}

// mirrorSelector requires expr to be mutation.<X> for a name AdminMutation<X>.
func mirrorSelector(name string, expr ast.Expr) []string {
	core, ok := strings.CutPrefix(name, "AdminMutation")
	if !ok {
		return []string{name + " does not follow the AdminMutation<X> rule"}
	}
	if !isCoreSelector(expr, core) {
		return []string{name + " is not " + coreAlias + "." + core}
	}
	return nil
}

// mirrorFunc requires a function body to be one return of core's matching
// function, called with the forwarder's own parameters in order.
func mirrorFunc(d *ast.FuncDecl) []string {
	name := d.Name.Name
	core, ok := renamedForwarders[name]
	switch {
	case ok:
	case strings.HasPrefix(name, "MountAdmin"):
		core = "Mount" + strings.TrimPrefix(name, "MountAdmin")
	case name == "AdminMutationOperations":
		core = "Operations"
	default:
		return []string{"func " + name + " does not follow the MountAdmin<X> or AdminMutation<X> rule"}
	}
	if d.Body == nil || len(d.Body.List) != 1 {
		return []string{"func " + name + " body is not a single statement"}
	}
	ret, ok := d.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return []string{"func " + name + " does not return one value"}
	}
	call, ok := ret.Results[0].(*ast.CallExpr)
	if !ok || !isCoreSelector(call.Fun, core) {
		return []string{"func " + name + " does not return " + coreAlias + "." + core + "(...)"}
	}
	var params []string
	for _, field := range d.Type.Params.List {
		for _, n := range field.Names {
			params = append(params, n.Name)
		}
	}
	if len(call.Args) != len(params) {
		return []string{"func " + name + " passes other arguments than its parameters"}
	}
	for i, arg := range call.Args {
		if id, ok := arg.(*ast.Ident); !ok || id.Name != params[i] {
			return []string{"func " + name + " passes other arguments than its parameters"}
		}
	}
	return nil
}

func isCoreSelector(expr ast.Expr, name string) bool {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == coreAlias && sel.Sel.Name == name
}
