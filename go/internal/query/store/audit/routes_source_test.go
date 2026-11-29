// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"go/ast"
	"go/constant"
	"go/types"
	"sort"
	"sync"
	"testing"

	"golang.org/x/tools/go/packages"
)

// routeSourcePackages are the packages whose Mount methods the route coverage
// guard reads: the query tree and the service intelligence report handler that
// cmd/core-api mounts beside it. A tool request that lands on a route none of
// them registers fails the guard, so a handler package outside this list shows
// up as a failure rather than as an unseen route.
var routeSourcePackages = []string{
	"github.com/eshu-hq/eshu/go/internal/query/...",
	"github.com/eshu-hq/eshu/go/internal/serviceintelhttp",
}

// sourceRoutes is what the coverage guard reads from the query source: every
// route pattern a Mount method registers on an *http.ServeMux, and for each
// pattern the matrix capability ids its handler reaches.
type sourceRoutes struct {
	// byCapability maps a capability id to the route patterns whose handler
	// names it.
	byCapability map[string]map[string]bool
	// holders maps a route pattern and a capability id to the declared
	// functions (holderName) whose bodies hold that capability's constant on
	// the route's walk; rootHolder stands for the handler expression itself.
	holders map[string]map[string]map[string]bool
	// patterns lists every registered route pattern.
	patterns []string
}

var (
	sourceRoutesOnce   sync.Once
	sourceRoutesResult sourceRoutes
	sourceRoutesErr    error
)

// loadSourceRoutes type-checks routeSourcePackages once per test binary and
// derives the route-to-capability map (deriveSourceRoutes). capabilities is the
// matrix id set; every caller passes the same one.
func loadSourceRoutes(t *testing.T, capabilities map[string]bool) sourceRoutes {
	t.Helper()
	sourceRoutesOnce.Do(func() {
		var pkgs []*packages.Package
		pkgs, sourceRoutesErr = loadRoutePackages("", routeSourcePackages...)
		if sourceRoutesErr == nil {
			sourceRoutesResult = deriveSourceRoutes(pkgs, capabilities)
		}
	})
	if sourceRoutesErr != nil {
		t.Fatalf("load %v: %v", routeSourcePackages, sourceRoutesErr)
	}
	return sourceRoutesResult
}

// loadRoutePackages type-checks the non-test files of the packages patterns
// names, resolved from dir (the working directory when empty). A package that
// fails to load or type-check is an error, so the guard never derives routes
// from a partial tree.
func loadRoutePackages(dir string, patterns ...string) ([]*packages.Package, error) {
	cfg := &packages.Config{Dir: dir, Mode: packages.NeedName | packages.NeedFiles | packages.NeedSyntax |
		packages.NeedTypes | packages.NeedTypesInfo | packages.NeedImports}
	pkgs, err := packages.Load(cfg, patterns...)
	if err != nil {
		return nil, err
	}
	for _, pkg := range pkgs {
		if len(pkg.Errors) > 0 {
			return nil, pkg.Errors[0]
		}
	}
	return pkgs, nil
}

// funcBody is one function declaration with the type info that checked it.
type funcBody struct {
	body *ast.BlockStmt
	info *types.Info
}

// deriveSourceRoutes maps every constant route pattern registered on an
// *http.ServeMux in pkgs to the capability ids its handler reaches. A route
// serves a capability when a function its handler reaches, through static calls
// or function values declared in pkgs, holds a constant string equal to that
// capability id: a CapabilityUnsupported gate, a truth envelope, a read-failure
// envelope or a helper argument. Calls through an interface (the store ports)
// are not followed, so a store adapter's capability mention is not attributed
// to the route. A constant outside capabilities is ignored.
func deriveSourceRoutes(pkgs []*packages.Package, capabilities map[string]bool) sourceRoutes {
	decls := map[*types.Func]funcBody{}
	for _, pkg := range pkgs {
		for _, file := range pkg.Syntax {
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Body == nil {
					continue
				}
				if obj, ok := pkg.TypesInfo.Defs[fn.Name].(*types.Func); ok {
					decls[obj] = funcBody{fn.Body, pkg.TypesInfo}
				}
			}
		}
	}
	out := sourceRoutes{byCapability: map[string]map[string]bool{}, holders: map[string]map[string]map[string]bool{}}
	seenPattern := map[string]bool{}
	for _, pkg := range pkgs {
		for _, file := range pkg.Syntax {
			ast.Inspect(file, func(node ast.Node) bool {
				pattern, handler, ok := muxRegistration(pkg.TypesInfo, node)
				if !ok {
					return true
				}
				if !seenPattern[pattern] {
					seenPattern[pattern] = true
					out.patterns = append(out.patterns, pattern)
				}
				for capability, holders := range reachedCapabilities(handler, pkg.TypesInfo, decls, capabilities) {
					if out.byCapability[capability] == nil {
						out.byCapability[capability] = map[string]bool{}
					}
					out.byCapability[capability][pattern] = true
					if out.holders[pattern] == nil {
						out.holders[pattern] = map[string]map[string]bool{}
					}
					if out.holders[pattern][capability] == nil {
						out.holders[pattern][capability] = map[string]bool{}
					}
					for holder := range holders {
						out.holders[pattern][capability][holder] = true
					}
				}
				return true
			})
		}
	}
	sort.Strings(out.patterns)
	return out
}

// muxRegistration reports a mux.HandleFunc or mux.Handle call on an
// *http.ServeMux whose pattern is a constant, with its handler expression.
func muxRegistration(info *types.Info, node ast.Node) (string, ast.Expr, bool) {
	call, ok := node.(*ast.CallExpr)
	if !ok || len(call.Args) != 2 {
		return "", nil, false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || (sel.Sel.Name != "HandleFunc" && sel.Sel.Name != "Handle") {
		return "", nil, false
	}
	recv := info.TypeOf(sel.X)
	if recv == nil || recv.String() != "*net/http.ServeMux" {
		return "", nil, false
	}
	tv, ok := info.Types[call.Args[0]]
	if !ok || tv.Value == nil || tv.Value.Kind() != constant.String {
		return "", nil, false
	}
	return constant.StringVal(tv.Value), call.Args[1], true
}

// rootHolder is the holder name of a capability constant written in the
// handler expression a route registers, outside any declared function.
const rootHolder = "(handler expression)"

// holderName renders a declared function as package.Function or
// package.Type.Method, the form sectionRoutes pins holders in.
func holderName(fn *types.Func) string {
	name := fn.Name()
	if recv := fn.Signature().Recv(); recv != nil {
		t := recv.Type()
		if ptr, ok := t.(*types.Pointer); ok {
			t = ptr.Elem()
		}
		if named, ok := t.(*types.Named); ok {
			name = named.Obj().Name() + "." + name
		}
	}
	if fn.Pkg() == nil {
		return name
	}
	return fn.Pkg().Name() + "." + name
}

// reachedCapabilities walks the handler expression and every declared function
// it reaches, collecting the capability ids held in constant strings, each
// with the holders (holderName, or rootHolder) whose bodies hold it.
func reachedCapabilities(root ast.Node, rootInfo *types.Info, decls map[*types.Func]funcBody, capabilities map[string]bool) map[string]map[string]bool {
	found := map[string]map[string]bool{}
	visited := map[*types.Func]bool{}
	type work struct {
		node   ast.Node
		info   *types.Info
		holder string
	}
	queue := []work{{root, rootInfo, rootHolder}}
	for len(queue) > 0 {
		w := queue[0]
		queue = queue[1:]
		ast.Inspect(w.node, func(node ast.Node) bool {
			expr, ok := node.(ast.Expr)
			if !ok {
				return true
			}
			if tv, ok := w.info.Types[expr]; ok && tv.Value != nil && tv.Value.Kind() == constant.String {
				if value := constant.StringVal(tv.Value); capabilities[value] {
					if found[value] == nil {
						found[value] = map[string]bool{}
					}
					found[value][w.holder] = true
				}
			}
			ident, ok := expr.(*ast.Ident)
			if !ok {
				return true
			}
			fn, ok := w.info.Uses[ident].(*types.Func)
			if !ok {
				return true
			}
			fn = fn.Origin()
			if visited[fn] {
				return true
			}
			visited[fn] = true
			if body, ok := decls[fn]; ok {
				queue = append(queue, work{body.body, body.info, holderName(fn)})
			}
			return true
		})
	}
	return found
}
