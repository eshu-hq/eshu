// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package exactdeadcode

import (
	"go/ast"
	"go/token"
)

type nodeLookup struct {
	relPath      string
	pkgDir       string
	fileNodes    []NodeRecord
	byFuncName   map[string][]NodeRecord
	byRecvMethod map[string][]NodeRecord
	byMethodName map[string][]NodeRecord
}

func buildNodeLookup(relPath string, nodes []NodeRecord) *nodeLookup {
	idx := &nodeLookup{
		relPath:      relPath,
		pkgDir:       pathDir(relPath),
		byFuncName:   make(map[string][]NodeRecord),
		byRecvMethod: make(map[string][]NodeRecord),
		byMethodName: make(map[string][]NodeRecord),
	}
	for _, n := range nodes {
		n.Path = normalizeRelPath(n.Path)
		if n.Path == relPath {
			idx.fileNodes = append(idx.fileNodes, n)
		}
		if n.Kind == "function" && n.Receiver == "" {
			idx.byFuncName[n.Name] = append(idx.byFuncName[n.Name], n)
		} else if n.Kind == "method" {
			idx.byMethodName[n.Name] = append(idx.byMethodName[n.Name], n)
			if n.Receiver != "" {
				key := n.Receiver + "." + n.Name
				idx.byRecvMethod[key] = append(idx.byRecvMethod[key], n)
			}
		}
	}
	return idx
}

func (l *nodeLookup) pickBest(candidates []NodeRecord) []NodeRecord {
	if len(candidates) <= 1 {
		return candidates
	}
	var sameFile, samePkg []NodeRecord
	for _, c := range candidates {
		if c.Path == l.relPath {
			sameFile = append(sameFile, c)
		} else if pathDir(c.Path) == l.pkgDir {
			samePkg = append(samePkg, c)
		}
	}
	if len(sameFile) > 0 {
		return sameFile
	}
	if len(samePkg) > 0 {
		return samePkg
	}
	return nil
}

func resolveHandlerExpr(expr ast.Expr, idx *nodeLookup, localTypes map[string]string) []NodeRecord {
	switch e := expr.(type) {
	case *ast.Ident:
		if nodes := idx.pickBest(idx.byFuncName[e.Name]); len(nodes) > 0 {
			return nodes
		}
		if recvType := localTypes[e.Name]; recvType != "" {
			return idx.pickBest(idx.byRecvMethod[recvType+".ServeHTTP"])
		}
	case *ast.SelectorExpr:
		if e.Sel == nil {
			return nil
		}
		if xIdent, ok := e.X.(*ast.Ident); ok {
			if recvType := localTypes[xIdent.Name]; recvType != "" {
				if nodes := idx.pickBest(idx.byRecvMethod[recvType+"."+e.Sel.Name]); len(nodes) > 0 {
					return nodes
				}
			}
		}
		if nodes := idx.pickBest(idx.byMethodName[e.Sel.Name]); len(nodes) > 0 {
			return nodes
		}
		return idx.pickBest(idx.byFuncName[e.Sel.Name])
	case *ast.CallExpr:
		if len(e.Args) == 1 && isHandlerWrapperCall(e.Fun) {
			return resolveHandlerExpr(e.Args[0], idx, localTypes)
		}
	case *ast.UnaryExpr:
		if e.Op == token.AND {
			return resolveHandlerExpr(e.X, idx, localTypes)
		}
	case *ast.CompositeLit:
		if typeName := exprTypeBaseName(e.Type); typeName != "" {
			return idx.pickBest(idx.byRecvMethod[typeName+".ServeHTTP"])
		}
	}
	return nil
}

func isHandlerWrapperCall(fun ast.Expr) bool {
	sel, ok := fun.(*ast.SelectorExpr)
	if !ok || sel.Sel == nil {
		return false
	}
	return sel.Sel.Name == "HandlerFunc" || sel.Sel.Name == "Handler"
}

func collectTopLevelVarTypes(file *ast.File) map[string]string {
	types := make(map[string]string)
	for _, decl := range file.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.VAR {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			if base := exprTypeBaseName(vs.Type); base != "" {
				for _, name := range vs.Names {
					types[name.Name] = base
				}
			}
			for i := 0; i < len(vs.Names) && i < len(vs.Values); i++ {
				if base := rhsCompositeType(vs.Values[i]); base != "" {
					types[vs.Names[i].Name] = base
				}
			}
		}
	}
	return types
}

func recordFieldTypes(list *ast.FieldList, localTypes map[string]string) {
	if list == nil {
		return
	}
	for _, f := range list.List {
		base := exprTypeBaseName(f.Type)
		if base == "" {
			continue
		}
		for _, name := range f.Names {
			localTypes[name.Name] = base
		}
	}
}

func recordAssignVarTypes(stmt *ast.AssignStmt, localTypes map[string]string) {
	for i := 0; i < len(stmt.Lhs) && i < len(stmt.Rhs); i++ {
		ident, ok := stmt.Lhs[i].(*ast.Ident)
		if !ok || ident.Name == "_" {
			continue
		}
		if base := rhsCompositeType(stmt.Rhs[i]); base != "" {
			localTypes[ident.Name] = base
		}
	}
}

func rhsCompositeType(expr ast.Expr) string {
	if u, ok := expr.(*ast.UnaryExpr); ok && u.Op == token.AND {
		expr = u.X
	}
	if lit, ok := expr.(*ast.CompositeLit); ok {
		return exprTypeBaseName(lit.Type)
	}
	return ""
}

func exprTypeBaseName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		return exprTypeBaseName(t.X)
	case *ast.SelectorExpr:
		if t.Sel != nil {
			return t.Sel.Name
		}
	case *ast.IndexExpr:
		return exprTypeBaseName(t.X)
	case *ast.IndexListExpr:
		return exprTypeBaseName(t.X)
	}
	return ""
}
