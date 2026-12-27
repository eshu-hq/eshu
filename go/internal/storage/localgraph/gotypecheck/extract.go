// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gotypecheck

import (
	"go/ast"
	"go/token"
	"go/types"

	"golang.org/x/tools/go/packages"
)

func extractPackageEdges(pkg *packages.Package, resolver *nodeResolver) []Edge {
	if pkg == nil || pkg.TypesInfo == nil || pkg.Fset == nil {
		return nil
	}
	var edges []Edge
	for _, file := range pkg.Syntax {
		if file == nil {
			continue
		}
		pos := pkg.Fset.Position(file.Pos())
		relPath, ok := resolver.toRelPath(pos.Filename)
		if !ok {
			continue
		}
		edges = append(edges, extractFileEdges(pkg, resolver, file, relPath)...)
	}
	return edges
}

func extractFileEdges(pkg *packages.Package, resolver *nodeResolver, file *ast.File, relPath string) []Edge {
	fset := pkg.Fset
	info := pkg.TypesInfo
	var edges []Edge

	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			span, ok := resolver.resolveFuncDecl(fset, relPath, d)
			if !ok {
				continue
			}
			if d.Recv != nil {
				edges = append(edges, extractNodeEdges(info, fset, resolver, span.UID, relPath, d.Recv)...)
			}
			if d.Type != nil {
				edges = append(edges, extractNodeEdges(info, fset, resolver, span.UID, relPath, d.Type)...)
			}
			if d.Body != nil {
				edges = append(edges, extractNodeEdges(info, fset, resolver, span.UID, relPath, d.Body)...)
			}
		case *ast.GenDecl:
			switch d.Tok {
			case token.TYPE:
				for _, spec := range d.Specs {
					ts, ok := spec.(*ast.TypeSpec)
					if !ok {
						continue
					}
					span, matched := resolver.resolveTypeSpec(fset, relPath, ts)
					if !matched {
						continue
					}
					if ts.TypeParams != nil {
						edges = append(edges, extractNodeEdges(info, fset, resolver, span.UID, relPath, ts.TypeParams)...)
					}
					if ts.Type != nil {
						edges = append(edges, extractNodeEdges(info, fset, resolver, span.UID, relPath, ts.Type)...)
					}
				}
			case token.VAR, token.CONST:
				srcUID := fileAnchorUID(relPath)
				for _, spec := range d.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok || isBlankInterfaceCheck(info, vs) {
						continue
					}
					if vs.Type != nil {
						edges = append(edges, extractNodeEdges(info, fset, resolver, srcUID, relPath, vs.Type)...)
					}
					for _, val := range vs.Values {
						if val != nil {
							edges = append(edges, extractNodeEdges(info, fset, resolver, srcUID, relPath, val)...)
						}
					}
				}
			default:
			}
		}
	}
	return edges
}

func extractNodeEdges(
	info *types.Info,
	fset *token.FileSet,
	resolver *nodeResolver,
	sourceUID, sourcePath string,
	root ast.Node,
) []Edge {
	if root == nil {
		return nil
	}
	var edges []Edge
	consumed := make(map[ast.Node]struct{})

	ast.Inspect(root, func(n ast.Node) bool {
		if n == nil {
			return false
		}
		switch node := n.(type) {
		case *ast.CallExpr:
			handleCallExpr(info, fset, resolver, sourceUID, sourcePath, node, consumed, &edges)
		case *ast.SelectorExpr:
			if _, skip := consumed[node]; skip {
				return true
			}
			handleSelectorRef(info, fset, resolver, sourceUID, sourcePath, node, consumed, &edges)
		case *ast.Ident:
			if _, skip := consumed[node]; skip {
				return false
			}
			handleIdentRef(info, fset, resolver, sourceUID, sourcePath, node, &edges)
		}
		return true
	})

	return edges
}

func handleCallExpr(
	info *types.Info,
	fset *token.FileSet,
	resolver *nodeResolver,
	sourceUID, sourcePath string,
	call *ast.CallExpr,
	consumed map[ast.Node]struct{},
	edges *[]Edge,
) {
	funExpr := unwrapCallFun(call.Fun)
	if tv, ok := info.Types[funExpr]; ok && tv.IsType() {
		return
	}
	line := fset.Position(call.Pos()).Line

	switch fnNode := funExpr.(type) {
	case *ast.Ident:
		obj := info.Uses[fnNode]
		if fn, ok := obj.(*types.Func); ok {
			consumed[fnNode] = struct{}{}
			if targetUID, targetPath, resolved := resolver.resolveFunc(fset, fn); resolved {
				*edges = append(*edges, Edge{
					SourceUID:  sourceUID,
					TargetUID:  targetUID,
					EdgeKind:   EdgeKindCalls,
					SourcePath: sourcePath,
					TargetPath: targetPath,
					Line:       line,
				})
			}
		}
	case *ast.SelectorExpr:
		if sel, ok := info.Selections[fnNode]; ok {
			if fn, isFn := sel.Obj().(*types.Func); isFn {
				consumed[fnNode] = struct{}{}
				consumed[fnNode.Sel] = struct{}{}
				if targetUID, targetPath, resolved := resolver.resolveFunc(fset, fn); resolved {
					*edges = append(*edges, Edge{
						SourceUID:  sourceUID,
						TargetUID:  targetUID,
						EdgeKind:   EdgeKindCalls,
						SourcePath: sourcePath,
						TargetPath: targetPath,
						Line:       line,
					})
				}
			}
			return
		}
		if fn, ok := info.Uses[fnNode.Sel].(*types.Func); ok {
			consumed[fnNode] = struct{}{}
			consumed[fnNode.Sel] = struct{}{}
			if targetUID, targetPath, resolved := resolver.resolveFunc(fset, fn); resolved {
				*edges = append(*edges, Edge{
					SourceUID:  sourceUID,
					TargetUID:  targetUID,
					EdgeKind:   EdgeKindCalls,
					SourcePath: sourcePath,
					TargetPath: targetPath,
					Line:       line,
				})
			}
		}
	}
}

func handleSelectorRef(
	info *types.Info,
	fset *token.FileSet,
	resolver *nodeResolver,
	sourceUID, sourcePath string,
	selExpr *ast.SelectorExpr,
	consumed map[ast.Node]struct{},
	edges *[]Edge,
) {
	line := fset.Position(selExpr.Pos()).Line
	if sel, ok := info.Selections[selExpr]; ok {
		if sel.Kind() == types.MethodVal || sel.Kind() == types.MethodExpr {
			if fn, isFn := sel.Obj().(*types.Func); isFn {
				consumed[selExpr.Sel] = struct{}{}
				if targetUID, targetPath, resolved := resolver.resolveFunc(fset, fn); resolved {
					*edges = append(*edges, Edge{
						SourceUID:  sourceUID,
						TargetUID:  targetUID,
						EdgeKind:   EdgeKindReferences,
						SourcePath: sourcePath,
						TargetPath: targetPath,
						Line:       line,
					})
				}
			}
		}
		return
	}
	if selExpr.Sel != nil {
		if fn, ok := info.Uses[selExpr.Sel].(*types.Func); ok {
			consumed[selExpr.Sel] = struct{}{}
			if targetUID, targetPath, resolved := resolver.resolveFunc(fset, fn); resolved {
				*edges = append(*edges, Edge{
					SourceUID:  sourceUID,
					TargetUID:  targetUID,
					EdgeKind:   EdgeKindReferences,
					SourcePath: sourcePath,
					TargetPath: targetPath,
					Line:       line,
				})
			}
		}
	}
}

func handleIdentRef(
	info *types.Info,
	fset *token.FileSet,
	resolver *nodeResolver,
	sourceUID, sourcePath string,
	ident *ast.Ident,
	edges *[]Edge,
) {
	obj := info.Uses[ident]
	if obj == nil {
		return
	}
	line := fset.Position(ident.Pos()).Line
	switch target := obj.(type) {
	case *types.Func:
		if targetUID, targetPath, resolved := resolver.resolveFunc(fset, target); resolved {
			*edges = append(*edges, Edge{
				SourceUID:  sourceUID,
				TargetUID:  targetUID,
				EdgeKind:   EdgeKindReferences,
				SourcePath: sourcePath,
				TargetPath: targetPath,
				Line:       line,
			})
		}
	case *types.TypeName:
		if targetUID, targetPath, _, resolved := resolver.resolveTypeName(fset, target); resolved && targetUID != sourceUID {
			*edges = append(*edges, Edge{
				SourceUID:  sourceUID,
				TargetUID:  targetUID,
				EdgeKind:   EdgeKindReferences,
				SourcePath: sourcePath,
				TargetPath: targetPath,
				Line:       line,
			})
		}
	}
}

func unwrapCallFun(expr ast.Expr) ast.Expr {
	for {
		switch e := expr.(type) {
		case *ast.ParenExpr:
			expr = e.X
		case *ast.IndexExpr:
			expr = e.X
		case *ast.IndexListExpr:
			expr = e.X
		default:
			return expr
		}
	}
}

// isBlankInterfaceCheck reports whether a package-level var spec is a pure
// compile-time interface satisfaction assertion such as `var _ I = (*T)(nil)`
// or `var _ I = T{}` with no executable function calls or values.
func isBlankInterfaceCheck(info *types.Info, spec *ast.ValueSpec) bool {
	if len(spec.Names) != 1 || spec.Names[0] == nil || spec.Names[0].Name != "_" {
		return false
	}
	if spec.Type == nil || len(spec.Values) != 1 {
		return false
	}
	lhsType := info.TypeOf(spec.Type)
	if lhsType == nil || !types.IsInterface(lhsType) {
		return false
	}
	val := unwrapParens(spec.Values[0])
	switch v := val.(type) {
	case *ast.CallExpr:
		// (*T)(nil) is parsed as CallExpr{Fun: (*T), Args: [nil]}.
		if len(v.Args) != 1 {
			return false
		}
		if tv, ok := info.Types[unwrapParens(v.Fun)]; !ok || !tv.IsType() {
			return false
		}
		argIdent, ok := unwrapParens(v.Args[0]).(*ast.Ident)
		return ok && argIdent.Name == "nil"
	case *ast.CompositeLit:
		return len(v.Elts) == 0
	case *ast.UnaryExpr:
		if v.Op == token.AND {
			comp, ok := unwrapParens(v.X).(*ast.CompositeLit)
			return ok && len(comp.Elts) == 0
		}
	}
	return false
}

func unwrapParens(expr ast.Expr) ast.Expr {
	for {
		p, ok := expr.(*ast.ParenExpr)
		if !ok {
			return expr
		}
		expr = p.X
	}
}
