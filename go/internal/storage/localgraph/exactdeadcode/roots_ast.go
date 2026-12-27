// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package exactdeadcode

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"strings"
)

var (
	chiRouteMethods = map[string]int{
		"Get": 1, "Post": 1, "Put": 1, "Patch": 1, "Delete": 1,
		"Head": 1, "Options": 1, "Connect": 1, "Trace": 1,
		"Handle": 1, "HandleFunc": 1, "Mount": 1,
		"Method": 2, "MethodFunc": 2,
		"Use": 0, "With": 0, "NotFound": 0, "MethodNotAllowed": 0,
	}
	ginRouteMethods = map[string]int{
		"GET": 1, "POST": 1, "PUT": 1, "PATCH": 1, "DELETE": 1,
		"HEAD": 1, "OPTIONS": 1, "Any": 1,
		"Handle": 2, "Match": 2,
		"Use": 0, "NoRoute": 0, "NoMethod": 0,
	}
	echoRouteMethods = map[string]int{
		"GET": 1, "POST": 1, "PUT": 1, "PATCH": 1, "DELETE": 1,
		"HEAD": 1, "OPTIONS": 1, "CONNECT": 1, "TRACE": 1,
		"Any": 1, "RouteNotFound": 1,
		"Add": 2, "Match": 2,
		"Use": 0, "Pre": 0,
	}
	fiberRouteMethods = map[string]int{
		"Get": 1, "Post": 1, "Put": 1, "Patch": 1, "Delete": 1,
		"Head": 1, "Options": 1, "Connect": 1, "Trace": 1,
		"All": 1, "Mount": 1,
		"Add": 2,
		"Use": 0,
	}
	cobraCommandFields = map[string]struct{}{
		"Run": {}, "RunE": {},
		"PreRun": {}, "PreRunE": {},
		"PostRun": {}, "PostRunE": {},
		"PersistentPreRun": {}, "PersistentPreRunE": {},
		"PersistentPostRun": {}, "PersistentPostRunE": {},
		"Args": {}, "ValidArgsFunction": {},
	}
)

// ClassifyGoFileRoots inspects one Go source file with go/ast and binds
// language entrypoints, generated markers, test roots, and modeled Go framework
// registrations (net/http, chi, gin, echo, fiber, cobra, controller-runtime)
// onto the matching NodeRecord UIDs.
func ClassifyGoFileRoots(relPath string, src []byte, nodes []NodeRecord) []SymbolRootRecord {
	normPath := normalizeRelPath(relPath)
	fset := token.NewFileSet()
	file, _ := parser.ParseFile(fset, normPath, src, parser.ParseComments)
	if file == nil {
		return []SymbolRootRecord{}
	}

	idx := buildNodeLookup(normPath, nodes)
	isTest := IsGoTestFile(normPath)
	isGenerated := IsGeneratedGoSource(src)
	frameworks, aliases := detectImportedFrameworks(file)

	var roots []SymbolRootRecord
	if isGenerated {
		for _, n := range idx.fileNodes {
			roots = append(roots, SymbolRootRecord{
				UID:      n.UID,
				Path:     n.Path,
				Category: RootCategoryGeneratedAndToolOwned,
				Kind:     "go.generated_file",
			})
		}
	}

	roots = append(roots, extractASTDeclRoots(file, idx, isTest, frameworks)...)
	if !isTest && len(frameworks) > 0 {
		roots = append(roots, extractASTRegistrationRoots(file, idx, frameworks, aliases)...)
	}

	return dedupAndSortRoots(roots)
}

func extractASTDeclRoots(
	file *ast.File,
	idx *nodeLookup,
	isTest bool,
	frameworks map[string]bool,
) []SymbolRootRecord {
	var roots []SymbolRootRecord
	isMainPkg := file.Name != nil && file.Name.Name == "main"

	for _, n := range idx.fileNodes {
		if isTest {
			if n.Kind == "function" && n.Receiver == "" {
				if testKind, ok := goTestRootKind(n.Name); ok {
					roots = append(roots, SymbolRootRecord{
						UID:      n.UID,
						Path:     n.Path,
						Category: RootCategoryTestRoots,
						Kind:     testKind,
					})
				}
			}
			continue
		}

		if n.Kind == "function" && n.Receiver == "" {
			if n.Name == "init" {
				roots = append(roots, SymbolRootRecord{
					UID:      n.UID,
					Path:     n.Path,
					Category: RootCategoryLanguageEntrypoints,
					Kind:     "go.init_function",
				})
			} else if n.Name == "main" && isMainPkg {
				roots = append(roots, SymbolRootRecord{
					UID:      n.UID,
					Path:     n.Path,
					Category: RootCategoryLanguageEntrypoints,
					Kind:     "go.main_function",
				})
			}
		}

		if n.Kind == "method" {
			if frameworks[FrameworkNetHTTP] && n.Name == "ServeHTTP" {
				roots = append(roots, SymbolRootRecord{
					UID:       n.UID,
					Path:      n.Path,
					Category:  RootCategoryHTTPAndRPCRoots,
					Kind:      "go.net_http_handler",
					Framework: FrameworkNetHTTP,
				})
			}
			if frameworks[FrameworkControllerRuntime] {
				switch n.Name {
				case "Reconcile":
					roots = append(roots, SymbolRootRecord{
						UID:       n.UID,
						Path:      n.Path,
						Category:  RootCategoryFrameworkCallbackRoots,
						Kind:      "go.controller_runtime_reconciler",
						Framework: FrameworkControllerRuntime,
					})
				case "SetupWithManager":
					roots = append(roots, SymbolRootRecord{
						UID:       n.UID,
						Path:      n.Path,
						Category:  RootCategoryFrameworkCallbackRoots,
						Kind:      "go.controller_runtime_setup",
						Framework: FrameworkControllerRuntime,
					})
				}
			}
		}
	}
	return roots
}

func extractASTRegistrationRoots(
	file *ast.File,
	idx *nodeLookup,
	frameworks map[string]bool,
	aliases map[string]string,
) []SymbolRootRecord {
	var roots []SymbolRootRecord
	pkgTypes := collectTopLevelVarTypes(file)

	for _, decl := range file.Decls {
		localTypes := make(map[string]string, len(pkgTypes))
		for k, v := range pkgTypes {
			localTypes[k] = v
		}
		if fn, ok := decl.(*ast.FuncDecl); ok {
			recordFieldTypes(fn.Recv, localTypes)
			recordFieldTypes(fn.Type.Params, localTypes)
		}
		ast.Inspect(decl, func(node ast.Node) bool {
			switch n := node.(type) {
			case *ast.AssignStmt:
				if n.Tok == token.DEFINE {
					recordAssignVarTypes(n, localTypes)
				} else if frameworks[FrameworkCobra] {
					roots = append(roots, extractCobraAssignRoots(n, idx, localTypes)...)
				}
			case *ast.CompositeLit:
				roots = append(roots, extractCompositeLitRoots(n, idx, frameworks, aliases, localTypes)...)
			case *ast.CallExpr:
				roots = append(roots, extractCallExprRoots(n, idx, frameworks, aliases, localTypes)...)
			}
			return true
		})
	}
	return roots
}

func extractCallExprRoots(
	call *ast.CallExpr,
	idx *nodeLookup,
	frameworks map[string]bool,
	aliases map[string]string,
	localTypes map[string]string,
) []SymbolRootRecord {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel == nil {
		return nil
	}
	methodName := sel.Sel.Name
	recvAlias := ""
	if xIdent, ok := sel.X.(*ast.Ident); ok {
		recvAlias = xIdent.Name
	}

	fw, startArg, ok := matchRouteRegistration(methodName, recvAlias, frameworks, aliases)
	if !ok || startArg >= len(call.Args) {
		return nil
	}

	var roots []SymbolRootRecord
	for _, arg := range call.Args[startArg:] {
		for _, target := range resolveHandlerExpr(arg, idx, localTypes) {
			roots = append(roots, SymbolRootRecord{
				UID:       target.UID,
				Path:      target.Path,
				Category:  RootCategoryHTTPAndRPCRoots,
				Kind:      "go." + fw + "_handler",
				Framework: fw,
			})
		}
	}
	return roots
}

func matchRouteRegistration(
	methodName, recvAlias string,
	frameworks map[string]bool,
	aliases map[string]string,
) (string, int, bool) {
	if frameworks[FrameworkNetHTTP] && (methodName == "Handle" || methodName == "HandleFunc") {
		if aliases[recvAlias] == FrameworkNetHTTP || !frameworks[FrameworkChi] {
			return FrameworkNetHTTP, 1, true
		}
	}
	if frameworks[FrameworkChi] {
		if idx, ok := chiRouteMethods[methodName]; ok {
			return FrameworkChi, idx, true
		}
	}
	if frameworks[FrameworkGin] {
		if idx, ok := ginRouteMethods[methodName]; ok {
			return FrameworkGin, idx, true
		}
	}
	if frameworks[FrameworkEcho] {
		if idx, ok := echoRouteMethods[methodName]; ok {
			return FrameworkEcho, idx, true
		}
	}
	if frameworks[FrameworkFiber] {
		if idx, ok := fiberRouteMethods[methodName]; ok {
			return FrameworkFiber, idx, true
		}
	}
	return "", 0, false
}

func extractCompositeLitRoots(
	lit *ast.CompositeLit,
	idx *nodeLookup,
	frameworks map[string]bool,
	aliases map[string]string,
	localTypes map[string]string,
) []SymbolRootRecord {
	sel, ok := lit.Type.(*ast.SelectorExpr)
	if !ok || sel.Sel == nil {
		return nil
	}
	pkgIdent, ok := sel.X.(*ast.Ident)
	if !ok {
		return nil
	}
	fw := aliases[pkgIdent.Name]
	var roots []SymbolRootRecord

	if fw == FrameworkCobra && sel.Sel.Name == "Command" && frameworks[FrameworkCobra] {
		for _, elt := range lit.Elts {
			kv, ok := elt.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			keyIdent, ok := kv.Key.(*ast.Ident)
			if !ok {
				continue
			}
			if _, ok := cobraCommandFields[keyIdent.Name]; !ok {
				continue
			}
			for _, target := range resolveHandlerExpr(kv.Value, idx, localTypes) {
				roots = append(roots, SymbolRootRecord{
					UID:       target.UID,
					Path:      target.Path,
					Category:  RootCategoryCLICommandRoots,
					Kind:      "go.cobra_command_callback",
					Framework: FrameworkCobra,
				})
			}
		}
	}

	if fw == FrameworkNetHTTP && sel.Sel.Name == "Server" && frameworks[FrameworkNetHTTP] {
		for _, elt := range lit.Elts {
			kv, ok := elt.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			keyIdent, ok := kv.Key.(*ast.Ident)
			if !ok || keyIdent.Name != "Handler" {
				continue
			}
			for _, target := range resolveHandlerExpr(kv.Value, idx, localTypes) {
				roots = append(roots, SymbolRootRecord{
					UID:       target.UID,
					Path:      target.Path,
					Category:  RootCategoryHTTPAndRPCRoots,
					Kind:      "go.net_http_handler",
					Framework: FrameworkNetHTTP,
				})
			}
		}
	}
	return roots
}

func extractCobraAssignRoots(
	stmt *ast.AssignStmt,
	idx *nodeLookup,
	localTypes map[string]string,
) []SymbolRootRecord {
	var roots []SymbolRootRecord
	for i := 0; i < len(stmt.Lhs) && i < len(stmt.Rhs); i++ {
		sel, ok := stmt.Lhs[i].(*ast.SelectorExpr)
		if !ok || sel.Sel == nil {
			continue
		}
		if _, ok := cobraCommandFields[sel.Sel.Name]; !ok {
			continue
		}
		for _, target := range resolveHandlerExpr(stmt.Rhs[i], idx, localTypes) {
			roots = append(roots, SymbolRootRecord{
				UID:       target.UID,
				Path:      target.Path,
				Category:  RootCategoryCLICommandRoots,
				Kind:      "go.cobra_command_callback",
				Framework: FrameworkCobra,
			})
		}
	}
	return roots
}

func detectImportedFrameworks(file *ast.File) (map[string]bool, map[string]string) {
	frameworks := make(map[string]bool)
	aliases := make(map[string]string)
	for _, imp := range file.Imports {
		importPath := strings.Trim(imp.Path.Value, `"`)
		fw := frameworkForImportPath(importPath)
		if fw == "" {
			continue
		}
		frameworks[fw] = true
		alias := defaultImportAlias(importPath)
		if imp.Name != nil && imp.Name.Name != "_" && imp.Name.Name != "." {
			alias = imp.Name.Name
		}
		if alias != "" {
			aliases[alias] = fw
		}
	}
	return frameworks, aliases
}

func frameworkForImportPath(importPath string) string {
	switch {
	case importPath == "net/http":
		return FrameworkNetHTTP
	case importPath == "github.com/go-chi/chi" || strings.HasPrefix(importPath, "github.com/go-chi/chi/"):
		return FrameworkChi
	case importPath == "github.com/gin-gonic/gin" || strings.HasPrefix(importPath, "github.com/gin-gonic/gin/"):
		return FrameworkGin
	case importPath == "github.com/labstack/echo" || strings.HasPrefix(importPath, "github.com/labstack/echo/"):
		return FrameworkEcho
	case importPath == "github.com/gofiber/fiber" || strings.HasPrefix(importPath, "github.com/gofiber/fiber/"):
		return FrameworkFiber
	case importPath == "github.com/spf13/cobra" || strings.HasPrefix(importPath, "github.com/spf13/cobra/"):
		return FrameworkCobra
	case importPath == "sigs.k8s.io/controller-runtime" || strings.HasPrefix(importPath, "sigs.k8s.io/controller-runtime/"):
		return FrameworkControllerRuntime
	default:
		return ""
	}
}

func defaultImportAlias(importPath string) string {
	base := path.Base(importPath)
	if len(base) >= 2 && base[0] == 'v' && isDigits(base[1:]) {
		parent := path.Base(path.Dir(importPath))
		if parent != "" && parent != "." && parent != "/" {
			base = parent
		}
	}
	if idx := strings.LastIndexAny(base, "-."); idx >= 0 && idx+1 < len(base) {
		return base[idx+1:]
	}
	return base
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
