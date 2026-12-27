// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gotypecheck

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"path/filepath"
	"strings"
)

type relPathResult struct {
	rel string
	ok  bool
}

type nodeResolver struct {
	strict       bool
	nodesByPath  map[string][]NodeSpan
	worktreeRoot string
	resolvedRoot string
	relPathCache map[string]relPathResult
}

func newNodeResolver(worktreeRoot, resolvedRoot string, provided map[string][]NodeSpan) *nodeResolver {
	r := &nodeResolver{
		strict:       len(provided) > 0,
		nodesByPath:  make(map[string][]NodeSpan, len(provided)),
		worktreeRoot: worktreeRoot,
		resolvedRoot: resolvedRoot,
		relPathCache: make(map[string]relPathResult, 256),
	}
	for p, spans := range provided {
		norm := filepath.ToSlash(filepath.Clean(p))
		cp := make([]NodeSpan, len(spans))
		copy(cp, spans)
		r.nodesByPath[norm] = cp
	}
	return r
}

func (r *nodeResolver) toRelPath(absPath string) (string, bool) {
	if absPath == "" {
		return "", false
	}
	if cached, ok := r.relPathCache[absPath]; ok {
		return cached.rel, cached.ok
	}
	res := r.computeRelPath(absPath)
	r.relPathCache[absPath] = res
	return res.rel, res.ok
}

func (r *nodeResolver) computeRelPath(absPath string) relPathResult {
	clean := filepath.Clean(absPath)
	if rel, ok := relWithinRoot(r.worktreeRoot, clean); ok {
		return relPathResult{rel: rel, ok: true}
	}
	if r.resolvedRoot != "" && r.resolvedRoot != r.worktreeRoot {
		if rel, ok := relWithinRoot(r.resolvedRoot, clean); ok {
			return relPathResult{rel: rel, ok: true}
		}
		if evalPath, err := filepath.EvalSymlinks(clean); err == nil {
			if rel, ok := relWithinRoot(r.resolvedRoot, filepath.Clean(evalPath)); ok {
				return relPathResult{rel: rel, ok: true}
			}
		}
	}
	return relPathResult{}
}

func relWithinRoot(root, target string) (string, bool) {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return "", false
	}
	if rel == "." || rel == "" {
		return "", false
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

func fileAnchorUID(relPath string) string {
	return "file:" + relPath
}

// registerFallbackFile populates deterministic NodeSpan entries from an AST
// file when the caller did not supply NodesByPath. In strict mode this is a
// no-op so orphan UIDs are never fabricated.
func (r *nodeResolver) registerFallbackFile(relPath string, fset *token.FileSet, file *ast.File) {
	if r.strict || file == nil {
		return
	}
	if _, exists := r.nodesByPath[relPath]; exists {
		return
	}
	isTest := strings.HasSuffix(relPath, "_test.go")
	seen := make(map[string]int)
	nextUID := func(kind, receiver, name string) string {
		var base string
		if receiver != "" {
			base = fmt.Sprintf("%s:%s:%s.%s", relPath, kind, receiver, name)
		} else {
			base = fmt.Sprintf("%s:%s:%s", relPath, kind, name)
		}
		seen[base]++
		if seen[base] == 1 {
			return base
		}
		return fmt.Sprintf("%s#%d", base, seen[base])
	}

	var spans []NodeSpan
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Name == nil {
				continue
			}
			kind := "function"
			recv := ""
			if d.Recv != nil && len(d.Recv.List) > 0 {
				kind = "method"
				recv = astTypeBaseName(d.Recv.List[0].Type)
			}
			spans = append(spans, NodeSpan{
				UID:       nextUID(kind, recv, d.Name.Name),
				Path:      relPath,
				Name:      d.Name.Name,
				Kind:      kind,
				Receiver:  recv,
				StartLine: fset.Position(d.Pos()).Line,
				EndLine:   fset.Position(d.End()).Line,
				Exported:  ast.IsExported(d.Name.Name),
				IsTest:    isTest,
			})
		case *ast.GenDecl:
			if d.Tok != token.TYPE {
				continue
			}
			for _, spec := range d.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok || ts.Name == nil {
					continue
				}
				kind := "type"
				switch ts.Type.(type) {
				case *ast.StructType:
					kind = "struct"
				case *ast.InterfaceType:
					kind = "interface"
				}
				spans = append(spans, NodeSpan{
					UID:       nextUID(kind, "", ts.Name.Name),
					Path:      relPath,
					Name:      ts.Name.Name,
					Kind:      kind,
					StartLine: fset.Position(ts.Pos()).Line,
					EndLine:   fset.Position(ts.End()).Line,
					Exported:  ast.IsExported(ts.Name.Name),
					IsTest:    isTest,
				})
			}
		}
	}
	r.nodesByPath[relPath] = spans
}

func (r *nodeResolver) resolveFunc(fset *token.FileSet, fn *types.Func) (uid, relPath string, ok bool) {
	if fn == nil || fset == nil {
		return "", "", false
	}
	fn = fn.Origin()
	pos := fn.Pos()
	if !pos.IsValid() {
		return "", "", false
	}
	p := fset.Position(pos)
	relPath, inWS := r.toRelPath(p.Filename)
	if !inWS {
		return "", "", false
	}
	recv := ""
	kind := "function"
	if sig, isSig := fn.Type().(*types.Signature); isSig && sig.Recv() != nil {
		if types.IsInterface(sig.Recv().Type()) {
			return "", "", false
		}
		kind = "method"
		recv = typesBaseName(sig.Recv().Type())
	}
	span, matched := r.matchSymbol(relPath, p.Line, fn.Name(), kind, recv)
	if !matched {
		return "", "", false
	}
	return span.UID, relPath, true
}

func (r *nodeResolver) resolveTypeName(fset *token.FileSet, tn *types.TypeName) (uid, relPath string, line int, ok bool) {
	if tn == nil || fset == nil {
		return "", "", 0, false
	}
	pos := tn.Pos()
	if !pos.IsValid() {
		return "", "", 0, false
	}
	p := fset.Position(pos)
	relPath, inWS := r.toRelPath(p.Filename)
	if !inWS {
		return "", "", 0, false
	}
	kind := "type"
	switch tn.Type().Underlying().(type) {
	case *types.Struct:
		kind = "struct"
	case *types.Interface:
		kind = "interface"
	}
	span, matched := r.matchSymbol(relPath, p.Line, tn.Name(), kind, "")
	if !matched {
		return "", "", 0, false
	}
	return span.UID, relPath, p.Line, true
}

func (r *nodeResolver) resolveFuncDecl(fset *token.FileSet, relPath string, decl *ast.FuncDecl) (NodeSpan, bool) {
	if decl == nil || decl.Name == nil {
		return NodeSpan{}, false
	}
	kind := "function"
	recv := ""
	if decl.Recv != nil && len(decl.Recv.List) > 0 {
		kind = "method"
		recv = astTypeBaseName(decl.Recv.List[0].Type)
	}
	line := fset.Position(decl.Name.Pos()).Line
	return r.matchSymbol(relPath, line, decl.Name.Name, kind, recv)
}

func (r *nodeResolver) resolveTypeSpec(fset *token.FileSet, relPath string, spec *ast.TypeSpec) (NodeSpan, bool) {
	if spec == nil || spec.Name == nil {
		return NodeSpan{}, false
	}
	kind := "type"
	switch spec.Type.(type) {
	case *ast.StructType:
		kind = "struct"
	case *ast.InterfaceType:
		kind = "interface"
	}
	line := fset.Position(spec.Name.Pos()).Line
	return r.matchSymbol(relPath, line, spec.Name.Name, kind, "")
}

func (r *nodeResolver) matchSymbol(relPath string, line int, name, kind, receiver string) (NodeSpan, bool) {
	spans := r.nodesByPath[relPath]
	if len(spans) == 0 {
		return NodeSpan{}, false
	}
	normRecv := stripReceiverDecorators(receiver)
	var best NodeSpan
	found := false
	for _, n := range spans {
		if line < n.StartLine || line > n.EndLine {
			continue
		}
		if n.Name != name {
			continue
		}
		if !symbolKindMatches(n.Kind, kind) {
			continue
		}
		if stripReceiverDecorators(n.Receiver) != normRecv {
			continue
		}
		if !found || betterSymbolMatch(n, best, line, kind) {
			best = n
			found = true
		}
	}
	return best, found
}

func symbolKindMatches(nodeKind, wantKind string) bool {
	if nodeKind == wantKind || nodeKind == "" {
		return true
	}
	switch wantKind {
	case "type", "struct", "interface":
		return nodeKind == "type" || nodeKind == "struct" || nodeKind == "interface"
	default:
		return false
	}
}

func betterSymbolMatch(a, b NodeSpan, line int, wantKind string) bool {
	if aExact, bExact := a.StartLine == line, b.StartLine == line; aExact != bExact {
		return aExact
	}
	if aKind, bKind := a.Kind == wantKind, b.Kind == wantKind; aKind != bKind {
		return aKind
	}
	if aSpan, bSpan := a.EndLine-a.StartLine, b.EndLine-b.StartLine; aSpan != bSpan {
		return aSpan < bSpan
	}
	if a.StartLine != b.StartLine {
		return a.StartLine > b.StartLine
	}
	return a.UID < b.UID
}

func stripReceiverDecorators(recv string) string {
	recv = strings.TrimSpace(strings.TrimPrefix(recv, "*"))
	if idx := strings.IndexByte(recv, '['); idx >= 0 {
		recv = recv[:idx]
	}
	return recv
}

func typesBaseName(t types.Type) string {
	for {
		switch u := t.(type) {
		case *types.Pointer:
			t = u.Elem()
		case *types.Named:
			return u.Obj().Name()
		case *types.Alias:
			return u.Obj().Name()
		default:
			return ""
		}
	}
}

func astTypeBaseName(expr ast.Expr) string {
	for {
		switch e := expr.(type) {
		case *ast.StarExpr:
			expr = e.X
		case *ast.ParenExpr:
			expr = e.X
		case *ast.IndexExpr:
			expr = e.X
		case *ast.IndexListExpr:
			expr = e.X
		case *ast.Ident:
			return e.Name
		case *ast.SelectorExpr:
			if e.Sel != nil {
				return e.Sel.Name
			}
			return ""
		default:
			return ""
		}
	}
}
