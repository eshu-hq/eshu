// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codemod

import (
	"go/ast"
	"go/token"
)

// renameScope walks one file rewriting Pkg.Old selectors, tracking the
// lexical scopes in which a local declaration binds the qualifier name.
// Only the one name matters, so each scope on the stack records a single
// bit: does this scope bind pkg. Statements are walked in order, so a
// binding takes effect exactly where Go scoping says it does (after its
// declaration statement, until its block ends).
type renameScope struct {
	pkg     string
	old     string
	new     string
	scopes  []bool
	changed bool
}

func (w *renameScope) push() { w.scopes = append(w.scopes, false) }

func (w *renameScope) pop() { w.scopes = w.scopes[:len(w.scopes)-1] }

// bind records a declaration of name in the innermost scope.
func (w *renameScope) bind(name string) {
	if name == w.pkg && len(w.scopes) > 0 {
		w.scopes[len(w.scopes)-1] = true
	}
}

func (w *renameScope) shadowed() bool {
	for _, s := range w.scopes {
		if s {
			return true
		}
	}
	return false
}

// bindFileScopeNames binds top-level declarations named pkg. Valid Go
// cannot declare one beside an import of the same name, but the runner
// parses without type-checking, so treat such a file as shadowed
// throughout rather than guess.
func (w *renameScope) bindFileScopeNames(file *ast.File) {
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil {
				w.bind(d.Name.Name)
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch sp := spec.(type) {
				case *ast.ValueSpec:
					for _, n := range sp.Names {
						w.bind(n.Name)
					}
				case *ast.TypeSpec:
					w.bind(sp.Name.Name)
				}
			}
		}
	}
}

func (w *renameScope) decl(decl ast.Decl) {
	switch d := decl.(type) {
	case *ast.FuncDecl:
		w.push()
		w.fieldList(d.Recv)
		w.fieldList(d.Type.TypeParams)
		w.fieldList(d.Type.Params)
		w.fieldList(d.Type.Results)
		if d.Body != nil {
			w.block(d.Body)
		}
		w.pop()
	case *ast.GenDecl:
		w.genDecl(d)
	}
}

// genDecl walks a const/var/type declaration's expressions, then binds
// its names in the current scope: an initializer still sees the package.
func (w *renameScope) genDecl(d *ast.GenDecl) {
	for _, spec := range d.Specs {
		switch sp := spec.(type) {
		case *ast.ValueSpec:
			w.expr(sp.Type)
			for _, v := range sp.Values {
				w.expr(v)
			}
			for _, n := range sp.Names {
				w.bind(n.Name)
			}
		case *ast.TypeSpec:
			w.push()
			w.fieldList(sp.TypeParams)
			w.expr(sp.Type)
			w.pop()
			w.bind(sp.Name.Name)
		}
	}
}

// fieldList walks the fields' type expressions (resolved outside the
// scope the names bind in), then binds every declared name.
func (w *renameScope) fieldList(fl *ast.FieldList) {
	if fl == nil {
		return
	}
	for _, f := range fl.List {
		w.expr(f.Type)
	}
	for _, f := range fl.List {
		for _, n := range f.Names {
			w.bind(n.Name)
		}
	}
}

func (w *renameScope) block(b *ast.BlockStmt) {
	if b == nil {
		return
	}
	w.push()
	w.stmts(b.List)
	w.pop()
}

func (w *renameScope) stmts(list []ast.Stmt) {
	for _, s := range list {
		w.stmt(s)
	}
}

func (w *renameScope) stmt(s ast.Stmt) {
	switch st := s.(type) {
	case nil:
	case *ast.BlockStmt:
		w.block(st)
	case *ast.DeclStmt:
		if gd, ok := st.Decl.(*ast.GenDecl); ok {
			w.genDecl(gd)
		}
	case *ast.AssignStmt:
		w.assign(st)
	case *ast.ExprStmt:
		w.expr(st.X)
	case *ast.ReturnStmt:
		for _, e := range st.Results {
			w.expr(e)
		}
	case *ast.DeferStmt:
		w.expr(st.Call)
	case *ast.GoStmt:
		w.expr(st.Call)
	case *ast.SendStmt:
		w.expr(st.Chan)
		w.expr(st.Value)
	case *ast.IncDecStmt:
		w.expr(st.X)
	case *ast.IfStmt:
		w.push()
		w.stmt(st.Init)
		w.expr(st.Cond)
		w.block(st.Body)
		w.stmt(st.Else)
		w.pop()
	case *ast.ForStmt:
		w.push()
		w.stmt(st.Init)
		w.expr(st.Cond)
		w.block(st.Body)
		w.stmt(st.Post)
		w.pop()
	case *ast.RangeStmt:
		w.expr(st.X)
		w.push()
		if st.Tok == token.DEFINE {
			w.bindTarget(st.Key)
			w.bindTarget(st.Value)
		} else {
			w.expr(st.Key)
			w.expr(st.Value)
		}
		w.block(st.Body)
		w.pop()
	case *ast.SwitchStmt:
		w.push()
		w.stmt(st.Init)
		w.expr(st.Tag)
		w.caseClauses(st.Body, nil)
		w.pop()
	case *ast.TypeSwitchStmt:
		w.typeSwitch(st)
	case *ast.SelectStmt:
		w.selectStmt(st)
	case *ast.LabeledStmt:
		w.stmt(st.Stmt)
	case *ast.BranchStmt, *ast.EmptyStmt, *ast.BadStmt:
	default:
		// An unhandled future statement kind: still rewrite its
		// expressions under the scopes known so far.
		w.inspect(s)
	}
}

// assign walks an assignment. Right-hand sides run first; on a
// short-variable declaration the left-hand identifiers bind only after
// the statement, matching Go scoping.
func (w *renameScope) assign(st *ast.AssignStmt) {
	for _, e := range st.Rhs {
		w.expr(e)
	}
	if st.Tok != token.DEFINE {
		for _, e := range st.Lhs {
			w.expr(e)
		}
		return
	}
	for _, e := range st.Lhs {
		if _, ok := e.(*ast.Ident); !ok {
			w.expr(e)
		}
	}
	for _, e := range st.Lhs {
		w.bindTarget(e)
	}
}

// bindTarget binds a declaration target when it is a plain identifier.
func (w *renameScope) bindTarget(e ast.Expr) {
	if id, ok := e.(*ast.Ident); ok {
		w.bind(id.Name)
	}
}

// caseClauses walks switch case clauses, each an implicit block. guard
// carries type-switch guard names, which bind inside every clause.
func (w *renameScope) caseClauses(body *ast.BlockStmt, guard []string) {
	if body == nil {
		return
	}
	for _, s := range body.List {
		clause, ok := s.(*ast.CaseClause)
		if !ok {
			w.stmt(s)
			continue
		}
		w.push()
		for _, name := range guard {
			w.bind(name)
		}
		for _, e := range clause.List {
			w.expr(e)
		}
		w.stmts(clause.Body)
		w.pop()
	}
}

func (w *renameScope) typeSwitch(st *ast.TypeSwitchStmt) {
	w.push()
	w.stmt(st.Init)
	var guard []string
	if as, ok := st.Assign.(*ast.AssignStmt); ok && as.Tok == token.DEFINE {
		for _, e := range as.Rhs {
			w.expr(e)
		}
		for _, e := range as.Lhs {
			if id, ok := e.(*ast.Ident); ok {
				guard = append(guard, id.Name)
			}
		}
	} else {
		w.stmt(st.Assign)
	}
	w.caseClauses(st.Body, guard)
	w.pop()
}

func (w *renameScope) selectStmt(st *ast.SelectStmt) {
	if st.Body == nil {
		return
	}
	for _, s := range st.Body.List {
		clause, ok := s.(*ast.CommClause)
		if !ok {
			continue
		}
		w.push()
		if as, isAssign := clause.Comm.(*ast.AssignStmt); isAssign && as.Tok == token.DEFINE {
			w.assign(as)
		} else {
			w.stmt(clause.Comm)
		}
		w.stmts(clause.Body)
		w.pop()
	}
}

// expr walks an expression subtree. Function literals open a scope
// holding their parameters and results; every other node is searched for
// rewritable selectors under the current scopes.
func (w *renameScope) expr(e ast.Expr) {
	if e != nil {
		w.inspect(e)
	}
}

func (w *renameScope) inspect(root ast.Node) {
	ast.Inspect(root, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.FuncLit:
			w.push()
			w.fieldList(node.Type.Params)
			w.fieldList(node.Type.Results)
			w.block(node.Body)
			w.pop()
			return false
		case *ast.SelectorExpr:
			if node.Sel.Name != w.old || w.shadowed() {
				return true
			}
			if qual, ok := node.X.(*ast.Ident); ok && qual.Name == w.pkg {
				node.Sel.Name = w.new
				w.changed = true
			}
			return true
		}
		return true
	})
}
