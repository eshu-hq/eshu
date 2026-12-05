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

// wantCLISupportNames is the exact count of exported top-level names
// cli_support.go must declare: MountServiceReportCompose alone.
const wantCLISupportNames = 1

const cliSupportInternalImport = "github.com/eshu-hq/eshu/go/internal/cli/support"

// TestCLISupportNamesMirrorCore proves every exported name in cli_support.go
// is core's own symbol in the pinned shape: MountServiceReportCompose(mux
// *http.ServeMux) error is a single-statement identity forwarder
// "return support.MountServiceReportCompose(mux)" over
// internal/cli/support, with no extra exported types, values, or helper
// functions and no other internal imports.
func TestCLISupportNamesMirrorCore(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "cli_support.go", nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse cli_support.go: %v", err)
	}
	checked, violations := cliSupportViolations(file)
	for _, v := range violations {
		t.Error(v)
	}
	if checked != wantCLISupportNames {
		t.Errorf("checked exported names = %d; want %d", checked, wantCLISupportNames)
	}
}

// TestCLISupportNamesMirrorCoreRejectsDrift pairs the clean check with
// sources that break the rule, so the check cannot pass vacuously.
func TestCLISupportNamesMirrorCoreRejectsDrift(t *testing.T) {
	validPreamble := "package coreserve\nimport (\n\t\"net/http\"\n\t\"github.com/eshu-hq/eshu/go/internal/cli/support\"\n)\n"
	cases := map[string]struct {
		preamble string
		src      string
	}{
		"mount forwards elsewhere": {
			preamble: validPreamble,
			src: `func MountServiceReportCompose(mux *http.ServeMux) error {
	return support.MountOther(mux)
}`,
		},
		"mount forwards to another package": {
			preamble: "package coreserve\nimport (\n\t\"net/http\"\n\t\"github.com/eshu-hq/eshu/go/internal/cli/support\"\n\t\"example.com/other\"\n)\n",
			src: `func MountServiceReportCompose(mux *http.ServeMux) error {
	return other.MountServiceReportCompose(mux)
}`,
		},
		"mount adds a statement": {
			preamble: validPreamble,
			src: `func MountServiceReportCompose(mux *http.ServeMux) error {
	_ = mux
	return support.MountServiceReportCompose(mux)
}`,
		},
		"mount rewrites its argument": {
			preamble: validPreamble,
			src: `func MountServiceReportCompose(mux *http.ServeMux) error {
	return support.MountServiceReportCompose(nil)
}`,
		},
		"mount drops its argument": {
			preamble: validPreamble,
			src: `func MountServiceReportCompose(mux *http.ServeMux) error {
	return support.MountServiceReportCompose()
}`,
		},
		"mount widens return signature": {
			preamble: validPreamble,
			src: `func MountServiceReportCompose(mux *http.ServeMux) (int, error) {
	return support.MountServiceReportCompose(mux)
}`,
		},
		"exported func outside surface": {
			preamble: validPreamble,
			src: `func MountOther(mux *http.ServeMux) error {
	return support.MountServiceReportCompose(mux)
}`,
		},
		"exported type outside surface": {
			preamble: validPreamble,
			src:      `type ServiceReportDeps struct{}`,
		},
		"imports another internal package": {
			preamble: "package coreserve\nimport (\n\t\"net/http\"\n\t\"github.com/eshu-hq/eshu/go/internal/cli/support\"\n\t\"github.com/eshu-hq/eshu/go/internal/query\"\n)\n",
			src: `func MountServiceReportCompose(mux *http.ServeMux) error {
	return support.MountServiceReportCompose(mux)
}`,
		},
		"aliases non-support package as support": {
			preamble: "package coreserve\nimport (\n\t\"net/http\"\n\t\"github.com/eshu-hq/eshu/go/internal/cli/support\"\n\tsupport \"example.com/fake\"\n)\n",
			src: `func MountServiceReportCompose(mux *http.ServeMux) error {
	return support.MountServiceReportCompose(mux)
}`,
		},
		"missing support import": {
			preamble: "package coreserve\nimport \"net/http\"\n",
			src: `func MountServiceReportCompose(mux *http.ServeMux) error {
	return support.MountServiceReportCompose(mux)
}`,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			file, err := parser.ParseFile(token.NewFileSet(), "drift.go", tc.preamble+tc.src, parser.SkipObjectResolution)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if _, violations := cliSupportViolations(file); len(violations) == 0 {
				t.Fatalf("drifted source passed the mirror check:\n%s", tc.src)
			}
		})
	}
}

// cliSupportViolations checks imports and every exported top-level name in
// file and returns how many exported declarations it checked plus any rule
// violations found.
func cliSupportViolations(file *ast.File) (int, []string) {
	var out []string
	sawSupport := false
	for _, imp := range file.Imports {
		path := strings.Trim(imp.Path.Value, `"`)
		if path == cliSupportInternalImport {
			sawSupport = true
			if imp.Name != nil && imp.Name.Name != "support" {
				out = append(out, "cli_support.go aliases support import as "+imp.Name.Name)
			}
			continue
		}
		if strings.Contains(path, "/internal/") {
			out = append(out, "cli_support.go imports internal path "+path)
		}
		if imp.Name != nil && imp.Name.Name == "support" {
			out = append(out, "cli_support.go aliases "+path+" as support")
		}
	}
	if !sawSupport {
		out = append(out, "cli_support.go does not import "+cliSupportInternalImport)
	}
	checked := 0
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					if s.Name.IsExported() {
						checked++
						out = append(out, "type "+s.Name.Name+" is outside the cli-support surface")
					}
				case *ast.ValueSpec:
					for _, n := range s.Names {
						if n.IsExported() {
							checked++
							out = append(out, d.Tok.String()+" "+n.Name+" is outside the cli-support surface")
						}
					}
				}
			}
		case *ast.FuncDecl:
			if !d.Name.IsExported() {
				continue
			}
			checked++
			if d.Recv != nil {
				out = append(out, "method "+d.Name.Name+" is outside the cli-support surface")
				continue
			}
			if d.Name.Name != "MountServiceReportCompose" {
				out = append(out, "func "+d.Name.Name+" is outside the cli-support surface")
				continue
			}
			out = append(out, cliSupportMirrorMount(d)...)
		}
	}
	return checked, out
}

func cliSupportMirrorMount(d *ast.FuncDecl) []string {
	var out []string
	params := cliSupportParamNames(d)
	if len(params) != 1 || d.Type.Params == nil || len(d.Type.Params.List) != 1 {
		out = append(out, "func MountServiceReportCompose must take one *http.ServeMux parameter")
	} else {
		star, ok := d.Type.Params.List[0].Type.(*ast.StarExpr)
		if !ok || !isCLISupportSelector(star.X, "http", "ServeMux") {
			out = append(out, "func MountServiceReportCompose parameter is not *http.ServeMux")
		}
	}
	if d.Type.Results == nil || len(d.Type.Results.List) != 1 {
		out = append(out, "func MountServiceReportCompose must return error")
	} else if id, ok := d.Type.Results.List[0].Type.(*ast.Ident); !ok || id.Name != "error" {
		out = append(out, "func MountServiceReportCompose result is not error")
	}
	if d.Body == nil || len(d.Body.List) != 1 {
		return append(out, "func MountServiceReportCompose body is not a single statement")
	}
	ret, ok := d.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return append(out, "func MountServiceReportCompose does not return one value")
	}
	call, ok := ret.Results[0].(*ast.CallExpr)
	if !ok || !isCLISupportSelector(call.Fun, "support", "MountServiceReportCompose") {
		return append(out, "func MountServiceReportCompose does not return support.MountServiceReportCompose(...)")
	}
	if len(call.Args) != len(params) {
		return append(out, "func MountServiceReportCompose passes other arguments than its parameters")
	}
	for i, arg := range call.Args {
		if id, ok := arg.(*ast.Ident); !ok || id.Name != params[i] {
			return append(out, "func MountServiceReportCompose passes other arguments than its parameters")
		}
	}
	return out
}

func cliSupportParamNames(d *ast.FuncDecl) []string {
	if d.Type.Params == nil {
		return nil
	}
	var params []string
	for _, field := range d.Type.Params.List {
		for _, n := range field.Names {
			params = append(params, n.Name)
		}
	}
	return params
}

func isCLISupportSelector(expr ast.Expr, pkg, name string) bool {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && id.Name == pkg && sel.Sel.Name == name
}
