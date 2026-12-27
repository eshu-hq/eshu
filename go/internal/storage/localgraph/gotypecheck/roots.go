// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gotypecheck

import (
	"go/ast"
	"go/token"
	"go/types"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/tools/go/packages"
)

var (
	chiRouteMethods = stringSet(
		"Get", "Post", "Put", "Patch", "Delete", "Head", "Options", "Connect", "Trace",
		"Handle", "HandleFunc", "Method", "MethodFunc", "Mount", "Use", "With",
		"NotFound", "MethodNotAllowed",
	)
	ginRouteMethods = stringSet(
		"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS",
		"Any", "Handle", "Match", "Use", "NoRoute", "NoMethod",
	)
	echoRouteMethods = stringSet(
		"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS", "CONNECT", "TRACE",
		"Any", "Add", "Match", "Use", "Pre", "RouteNotFound",
	)
	fiberRouteMethods = stringSet(
		"Get", "Post", "Put", "Patch", "Delete", "Head", "Options", "Connect", "Trace",
		"All", "Add", "Use", "Mount",
	)
	cobraCommandFields = stringSet(
		"Run", "RunE", "PreRun", "PreRunE", "PostRun", "PostRunE",
		"PersistentPreRun", "PersistentPreRunE", "PersistentPostRun", "PersistentPostRunE",
		"Args", "ValidArgsFunction",
	)
)

func stringSet(items ...string) map[string]struct{} {
	m := make(map[string]struct{}, len(items))
	for _, item := range items {
		m[item] = struct{}{}
	}
	return m
}

func extractPackageRoots(pkg *packages.Package, resolver *nodeResolver) []RootHint {
	if pkg == nil || pkg.TypesInfo == nil || pkg.Fset == nil {
		return nil
	}
	var roots []RootHint
	for _, file := range pkg.Syntax {
		if file == nil {
			continue
		}
		pos := pkg.Fset.Position(file.Pos())
		relPath, ok := resolver.toRelPath(pos.Filename)
		if !ok {
			continue
		}
		roots = append(roots, extractFileRoots(pkg, resolver, file, relPath)...)
	}
	return roots
}

func extractFileRoots(pkg *packages.Package, resolver *nodeResolver, file *ast.File, relPath string) []RootHint {
	fset := pkg.Fset
	info := pkg.TypesInfo
	isTestFile := strings.HasSuffix(relPath, "_test.go")
	pkgName := ""
	if file.Name != nil {
		pkgName = file.Name.Name
	}

	var roots []RootHint
	for _, decl := range file.Decls {
		fnDecl, ok := decl.(*ast.FuncDecl)
		if !ok || fnDecl.Name == nil {
			continue
		}
		span, matched := resolver.resolveFuncDecl(fset, relPath, fnDecl)
		if !matched {
			continue
		}
		roots = append(roots, classifyDeclRoots(info, fnDecl, span, relPath, pkgName, isTestFile)...)
	}

	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.CallExpr:
			roots = append(roots, extractCallFrameworkRoots(info, fset, resolver, node)...)
		case *ast.CompositeLit:
			roots = append(roots, extractCompositeLitRoots(info, fset, resolver, node)...)
		case *ast.AssignStmt:
			roots = append(roots, extractAssignRoots(info, fset, resolver, node)...)
		}
		return true
	})

	return roots
}

func classifyDeclRoots(
	info *types.Info,
	decl *ast.FuncDecl,
	span NodeSpan,
	relPath, pkgName string,
	isTestFile bool,
) []RootHint {
	var roots []RootHint
	name := decl.Name.Name
	isMethod := decl.Recv != nil && len(decl.Recv.List) > 0

	if !isMethod {
		if name == "main" && pkgName == "main" && !isTestFile {
			roots = append(roots, RootHint{
				UID:       span.UID,
				Path:      relPath,
				Category:  "language_entrypoints",
				Kind:      "go.main_function",
				Framework: "go",
				Detail:    "func main()",
			})
		}
		if name == "init" {
			roots = append(roots, RootHint{
				UID:       span.UID,
				Path:      relPath,
				Category:  "language_entrypoints",
				Kind:      "go.init_function",
				Framework: "go",
				Detail:    "func init()",
			})
		}
		if isTestFile {
			if kind := classifyGoTestFunc(name); kind != "" {
				roots = append(roots, RootHint{
					UID:       span.UID,
					Path:      relPath,
					Category:  "test_roots",
					Kind:      kind,
					Framework: "testing",
					Detail:    name,
				})
			}
		}
		return roots
	}

	if fnObj, ok := info.Defs[decl.Name].(*types.Func); ok {
		if sig, ok := fnObj.Type().(*types.Signature); ok {
			if isNetHTTPServeHTTP(name, sig) {
				roots = append(roots, RootHint{
					UID:       span.UID,
					Path:      relPath,
					Category:  "http_and_rpc_roots",
					Kind:      "go.http_handler",
					Framework: "net/http",
					Detail:    "ServeHTTP",
				})
			}
			if isControllerRuntimeCallback(name, sig) {
				roots = append(roots, RootHint{
					UID:       span.UID,
					Path:      relPath,
					Category:  "framework_callback_roots",
					Kind:      "go.controller_runtime_callback",
					Framework: "controller-runtime",
					Detail:    name,
				})
			}
		}
	}
	return roots
}

func classifyGoTestFunc(name string) string {
	switch {
	case name == "TestMain":
		return "go.test_main"
	case hasGoTestPrefix(name, "Test"):
		return "go.test_function"
	case hasGoTestPrefix(name, "Benchmark"):
		return "go.benchmark_function"
	case hasGoTestPrefix(name, "Fuzz"):
		return "go.fuzz_function"
	case hasGoTestPrefix(name, "Example"):
		return "go.example_function"
	default:
		return ""
	}
}

func hasGoTestPrefix(name, prefix string) bool {
	if !strings.HasPrefix(name, prefix) {
		return false
	}
	rest := name[len(prefix):]
	if rest == "" {
		return true
	}
	r, _ := utf8.DecodeRuneInString(rest)
	return !unicode.IsLower(r)
}

func isNetHTTPServeHTTP(name string, sig *types.Signature) bool {
	if name != "ServeHTTP" || sig.Params().Len() != 2 || sig.Results().Len() != 0 {
		return false
	}
	p0 := namedTypePkgAndName(sig.Params().At(0).Type())
	p1 := namedTypePkgAndName(sig.Params().At(1).Type())
	return p0 == "net/http.ResponseWriter" && p1 == "net/http.Request"
}

func isControllerRuntimeCallback(name string, sig *types.Signature) bool {
	switch name {
	case "Reconcile":
		if sig.Params().Len() != 2 || sig.Results().Len() != 2 {
			return false
		}
		p1 := namedTypePkgAndName(sig.Params().At(1).Type())
		return strings.Contains(p1, "controller-runtime") && strings.HasSuffix(p1, ".Request")
	case "SetupWithManager":
		if sig.Params().Len() < 1 {
			return false
		}
		p0 := namedTypePkgAndName(sig.Params().At(0).Type())
		return strings.Contains(p0, "controller-runtime") && strings.HasSuffix(p0, ".Manager")
	default:
		return false
	}
}

func extractCallFrameworkRoots(
	info *types.Info,
	fset *token.FileSet,
	resolver *nodeResolver,
	call *ast.CallExpr,
) []RootHint {
	callee := resolveCalleeFunc(info, call)
	if callee == nil || callee.Pkg() == nil {
		return nil
	}
	pkgPath := callee.Pkg().Path()
	methodName := callee.Name()

	framework, kind := classifyRouterCall(pkgPath, methodName)
	if framework == "" {
		return nil
	}

	var roots []RootHint
	for _, arg := range call.Args {
		for _, target := range resolveHandlerTargets(info, fset, resolver, arg) {
			roots = append(roots, RootHint{
				UID:       target.uid,
				Path:      target.path,
				Category:  "http_and_rpc_roots",
				Kind:      kind,
				Framework: framework,
				Detail:    methodName,
			})
		}
	}
	return roots
}

func classifyRouterCall(pkgPath, methodName string) (framework, kind string) {
	switch {
	case pkgPath == "net/http" && (methodName == "Handle" || methodName == "HandleFunc"):
		return "net/http", "go.http_handler"
	case isFrameworkPkg(pkgPath, "github.com/go-chi/chi"):
		if _, ok := chiRouteMethods[methodName]; ok {
			return "chi", "go.chi_route_handler"
		}
	case isFrameworkPkg(pkgPath, "github.com/gin-gonic/gin"):
		if _, ok := ginRouteMethods[methodName]; ok {
			return "gin", "go.gin_route_handler"
		}
	case isFrameworkPkg(pkgPath, "github.com/labstack/echo"):
		if _, ok := echoRouteMethods[methodName]; ok {
			return "echo", "go.echo_route_handler"
		}
	case isFrameworkPkg(pkgPath, "github.com/gofiber/fiber"):
		if _, ok := fiberRouteMethods[methodName]; ok {
			return "fiber", "go.fiber_route_handler"
		}
	}
	return "", ""
}

func isFrameworkPkg(pkgPath, base string) bool {
	return pkgPath == base || strings.HasPrefix(pkgPath, base+"/")
}

func extractCompositeLitRoots(
	info *types.Info,
	fset *token.FileSet,
	resolver *nodeResolver,
	lit *ast.CompositeLit,
) []RootHint {
	litType := namedTypePkgAndName(info.TypeOf(lit))
	if litType == "" {
		return nil
	}
	var roots []RootHint
	for _, elt := range lit.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		key, ok := kv.Key.(*ast.Ident)
		if !ok {
			continue
		}
		roots = append(roots, extractStructFieldRoot(info, fset, resolver, litType, key.Name, kv.Value)...)
	}
	return roots
}

func extractAssignRoots(
	info *types.Info,
	fset *token.FileSet,
	resolver *nodeResolver,
	assign *ast.AssignStmt,
) []RootHint {
	var roots []RootHint
	for i := 0; i < len(assign.Lhs) && i < len(assign.Rhs); i++ {
		sel, ok := assign.Lhs[i].(*ast.SelectorExpr)
		if !ok || sel.Sel == nil {
			continue
		}
		recvType := namedTypePkgAndName(info.TypeOf(sel.X))
		roots = append(roots, extractStructFieldRoot(info, fset, resolver, recvType, sel.Sel.Name, assign.Rhs[i])...)
	}
	return roots
}

func extractStructFieldRoot(
	info *types.Info,
	fset *token.FileSet,
	resolver *nodeResolver,
	structType, fieldName string,
	val ast.Expr,
) []RootHint {
	var category, kind, framework, detail string
	switch {
	case structType == "net/http.Server" && fieldName == "Handler":
		category = "http_and_rpc_roots"
		kind = "go.http_handler"
		framework = "net/http"
		detail = "http.Server.Handler"
	case isCobraCommandType(structType):
		if _, match := cobraCommandFields[fieldName]; !match {
			return nil
		}
		category = "cli_command_roots"
		kind = "go.cobra_command_handler"
		framework = "cobra"
		detail = "cobra.Command." + fieldName
	default:
		return nil
	}

	var roots []RootHint
	for _, target := range resolveHandlerTargets(info, fset, resolver, val) {
		roots = append(roots, RootHint{
			UID:       target.uid,
			Path:      target.path,
			Category:  category,
			Kind:      kind,
			Framework: framework,
			Detail:    detail,
		})
	}
	return roots
}

func isCobraCommandType(typeFullName string) bool {
	return typeFullName == "github.com/spf13/cobra.Command"
}

type resolvedTarget struct {
	uid  string
	path string
}

func resolveHandlerTargets(
	info *types.Info,
	fset *token.FileSet,
	resolver *nodeResolver,
	expr ast.Expr,
) []resolvedTarget {
	expr = unwrapParens(expr)
	switch e := expr.(type) {
	case *ast.Ident:
		if fn, ok := info.Uses[e].(*types.Func); ok {
			if uid, path, resolved := resolver.resolveFunc(fset, fn); resolved {
				return []resolvedTarget{{uid: uid, path: path}}
			}
		}
	case *ast.SelectorExpr:
		if sel, ok := info.Selections[e]; ok {
			if fn, isFn := sel.Obj().(*types.Func); isFn {
				if uid, path, resolved := resolver.resolveFunc(fset, fn); resolved {
					return []resolvedTarget{{uid: uid, path: path}}
				}
			}
		} else if e.Sel != nil {
			if fn, ok := info.Uses[e.Sel].(*types.Func); ok {
				if uid, path, resolved := resolver.resolveFunc(fset, fn); resolved {
					return []resolvedTarget{{uid: uid, path: path}}
				}
			}
		}
	case *ast.CallExpr:
		// Unwrap conversions such as http.HandlerFunc(myHandler).
		if len(e.Args) == 1 {
			if tv, ok := info.Types[unwrapParens(e.Fun)]; ok && tv.IsType() {
				return resolveHandlerTargets(info, fset, resolver, e.Args[0])
			}
		}
	}

	// If expression evaluates to a concrete type implementing ServeHTTP, bind ServeHTTP.
	if typ := info.TypeOf(expr); typ != nil {
		obj, _, _ := types.LookupFieldOrMethod(typ, true, nil, "ServeHTTP")
		if fn, ok := obj.(*types.Func); ok {
			if uid, path, resolved := resolver.resolveFunc(fset, fn); resolved {
				return []resolvedTarget{{uid: uid, path: path}}
			}
		}
	}
	return nil
}

func resolveCalleeFunc(info *types.Info, call *ast.CallExpr) *types.Func {
	funExpr := unwrapCallFun(call.Fun)
	switch fnNode := funExpr.(type) {
	case *ast.Ident:
		fn, _ := info.Uses[fnNode].(*types.Func)
		return fn
	case *ast.SelectorExpr:
		if sel, ok := info.Selections[fnNode]; ok {
			fn, _ := sel.Obj().(*types.Func)
			return fn
		}
		if fnNode.Sel != nil {
			fn, _ := info.Uses[fnNode.Sel].(*types.Func)
			return fn
		}
	}
	return nil
}

func namedTypePkgAndName(t types.Type) string {
	for {
		switch u := t.(type) {
		case *types.Pointer:
			t = u.Elem()
		case *types.Named:
			obj := u.Obj()
			if obj == nil {
				return ""
			}
			if obj.Pkg() != nil {
				return obj.Pkg().Path() + "." + obj.Name()
			}
			return obj.Name()
		case *types.Alias:
			obj := u.Obj()
			if obj == nil {
				return ""
			}
			if obj.Pkg() != nil {
				return obj.Pkg().Path() + "." + obj.Name()
			}
			return obj.Name()
		default:
			return ""
		}
	}
}
