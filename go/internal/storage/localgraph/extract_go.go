// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
)

var goBuiltins = map[string]struct{}{
	"append": {}, "bool": {}, "byte": {}, "cap": {}, "clear": {},
	"close": {}, "comparable": {}, "complex": {}, "complex64": {}, "complex128": {},
	"copy": {}, "delete": {}, "error": {}, "false": {}, "float32": {},
	"float64": {}, "imag": {}, "int": {}, "int8": {}, "int16": {},
	"int32": {}, "int64": {}, "iota": {}, "len": {}, "make": {},
	"max": {}, "min": {}, "new": {}, "nil": {}, "panic": {},
	"print": {}, "println": {}, "real": {}, "recover": {}, "rune": {},
	"string": {}, "true": {}, "uint": {}, "uint8": {}, "uint16": {},
	"uint32": {}, "uint64": {}, "uintptr": {}, "any": {},
}

func extractGoFile(base extractedFile, src []byte) extractedFile {
	fset := token.NewFileSet()
	file, _ := parser.ParseFile(fset, base.Path, src, parser.ParseComments)
	if file == nil {
		return base
	}

	isTest := strings.HasSuffix(base.Path, "_test.go")
	uids := newUIDAllocator()
	importAliases := make(map[string]string, len(file.Imports))

	for _, imp := range file.Imports {
		importPath := strings.Trim(imp.Path.Value, `"`)
		if importPath == "" {
			continue
		}
		alias := defaultGoImportAlias(importPath)
		if imp.Name != nil {
			alias = imp.Name.Name
		}
		if alias != "_" {
			importAliases[alias] = importPath
		}
		base.RawRefs = append(base.RawRefs, extractedRawRef{
			SourceUID:  fileModuleUID(base.Path),
			SourcePath: base.Path,
			EdgeKind:   EdgeKindImports,
			TargetName: importPath,
			Qualifier:  alias,
			Line:       fset.Position(imp.Pos()).Line,
		})
	}

	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			extractGoFuncDecl(&base, fset, d, isTest, uids, importAliases)
		case *ast.GenDecl:
			if d.Tok == token.TYPE {
				extractGoTypeDecl(&base, fset, d, isTest, uids)
			}
		}
	}

	base.RawRefs = dedupRawRefs(base.RawRefs)
	return base
}

func extractGoFuncDecl(
	out *extractedFile,
	fset *token.FileSet,
	d *ast.FuncDecl,
	isTest bool,
	uids *uidAllocator,
	importAliases map[string]string,
) {
	if d.Name == nil {
		return
	}
	name := d.Name.Name
	kind := "function"
	receiver := ""
	localTypes := make(map[string]string)

	if d.Recv != nil && len(d.Recv.List) > 0 {
		kind = "method"
		receiver = goTypeBaseName(d.Recv.List[0].Type)
		for _, recvName := range d.Recv.List[0].Names {
			if recvName != nil && receiver != "" {
				localTypes[recvName.Name] = receiver
			}
		}
	}

	uid := uids.next(out.Path, kind, receiver, name)
	startLine := fset.Position(d.Pos()).Line
	endLine := fset.Position(d.End()).Line

	out.Nodes = append(out.Nodes, extractedNode{
		UID:        uid,
		Path:       out.Path,
		Name:       name,
		Qualified:  qualifiedSymbolName(out.ModulePath, receiver, name),
		Kind:       kind,
		Language:   out.Language,
		Extractor:  ExtractorGoAST,
		Exported:   ast.IsExported(name),
		IsTest:     isTest,
		StartLine:  startLine,
		EndLine:    endLine,
		Signature:  formatGoFuncSignature(fset, d),
		Receiver:   receiver,
		ModulePath: out.ModulePath,
	})

	recordGoFieldListTypes(out, fset, uid, d.Recv, localTypes)
	recordGoFieldListTypes(out, fset, uid, d.Type.Params, localTypes)
	recordGoFieldListTypes(out, fset, uid, d.Type.Results, nil)

	if d.Body != nil {
		extractGoBodyRefs(out, fset, uid, d.Body, localTypes, importAliases)
	}
}

func extractGoTypeDecl(
	out *extractedFile,
	fset *token.FileSet,
	d *ast.GenDecl,
	isTest bool,
	uids *uidAllocator,
) {
	for _, spec := range d.Specs {
		ts, ok := spec.(*ast.TypeSpec)
		if !ok || ts.Name == nil {
			continue
		}
		name := ts.Name.Name
		kind := "type"
		switch ts.Type.(type) {
		case *ast.StructType:
			kind = "struct"
		case *ast.InterfaceType:
			kind = "interface"
		}

		uid := uids.next(out.Path, kind, "", name)
		startLine := fset.Position(ts.Pos()).Line
		endLine := fset.Position(ts.End()).Line

		out.Nodes = append(out.Nodes, extractedNode{
			UID:        uid,
			Path:       out.Path,
			Name:       name,
			Qualified:  qualifiedSymbolName(out.ModulePath, "", name),
			Kind:       kind,
			Language:   out.Language,
			Extractor:  ExtractorGoAST,
			Exported:   ast.IsExported(name),
			IsTest:     isTest,
			StartLine:  startLine,
			EndLine:    endLine,
			Signature:  formatGoTypeSignature(d, ts),
			ModulePath: out.ModulePath,
		})

		extractGoTypeSpecRefs(out, fset, uid, ts.Type)
	}
}

func extractGoTypeSpecRefs(out *extractedFile, fset *token.FileSet, uid string, expr ast.Expr) {
	switch t := expr.(type) {
	case *ast.StructType:
		if t.Fields == nil {
			return
		}
		for _, field := range t.Fields.List {
			if len(field.Names) == 0 {
				emitGoTypeRef(out, fset, uid, EdgeKindInherits, field.Type)
			} else {
				emitGoTypeRef(out, fset, uid, EdgeKindReferences, field.Type)
			}
		}
	case *ast.InterfaceType:
		if t.Methods == nil {
			return
		}
		for _, method := range t.Methods.List {
			if len(method.Names) == 0 {
				emitGoTypeRef(out, fset, uid, EdgeKindInherits, method.Type)
			} else if ft, ok := method.Type.(*ast.FuncType); ok {
				recordGoFieldListTypes(out, fset, uid, ft.Params, nil)
				recordGoFieldListTypes(out, fset, uid, ft.Results, nil)
			}
		}
	default:
		emitGoTypeRef(out, fset, uid, EdgeKindReferences, expr)
	}
}

func extractGoBodyRefs(
	out *extractedFile,
	fset *token.FileSet,
	sourceUID string,
	body *ast.BlockStmt,
	localTypes map[string]string,
	importAliases map[string]string,
) {
	ast.Inspect(body, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.AssignStmt:
			if node.Tok == token.DEFINE {
				recordLocalAssignTypes(node, localTypes)
			}
		case *ast.ValueSpec:
			if node.Type != nil {
				emitGoTypeRef(out, fset, sourceUID, EdgeKindReferences, node.Type)
				if baseName := goTypeBaseName(node.Type); baseName != "" {
					for _, ident := range node.Names {
						if ident != nil {
							localTypes[ident.Name] = baseName
						}
					}
				}
			}
		case *ast.CompositeLit:
			if node.Type != nil {
				emitGoTypeRef(out, fset, sourceUID, EdgeKindReferences, node.Type)
			}
		case *ast.TypeAssertExpr:
			if node.Type != nil {
				emitGoTypeRef(out, fset, sourceUID, EdgeKindReferences, node.Type)
			}
		case *ast.CallExpr:
			emitGoCallRef(out, fset, sourceUID, node, localTypes, importAliases)
		}
		return true
	})
}

func emitGoCallRef(
	out *extractedFile,
	fset *token.FileSet,
	sourceUID string,
	call *ast.CallExpr,
	localTypes map[string]string,
	importAliases map[string]string,
) {
	fun := unwrapGoIndexExpr(call.Fun)
	line := fset.Position(call.Pos()).Line

	switch fn := fun.(type) {
	case *ast.Ident:
		if _, builtin := goBuiltins[fn.Name]; builtin {
			return
		}
		out.RawRefs = append(out.RawRefs, extractedRawRef{
			SourceUID:  sourceUID,
			SourcePath: out.Path,
			EdgeKind:   EdgeKindCalls,
			TargetName: fn.Name,
			Qualifier:  "",
			Line:       line,
		})
	case *ast.SelectorExpr:
		if fn.Sel == nil {
			return
		}
		qualifier := "*"
		if xIdent, ok := fn.X.(*ast.Ident); ok {
			if _, isImport := importAliases[xIdent.Name]; isImport {
				qualifier = xIdent.Name
			} else if recvType, known := localTypes[xIdent.Name]; known {
				qualifier = recvType
			} else {
				qualifier = xIdent.Name
			}
		}
		out.RawRefs = append(out.RawRefs, extractedRawRef{
			SourceUID:  sourceUID,
			SourcePath: out.Path,
			EdgeKind:   EdgeKindCalls,
			TargetName: fn.Sel.Name,
			Qualifier:  qualifier,
			Line:       line,
		})
	}
}

func recordLocalAssignTypes(stmt *ast.AssignStmt, localTypes map[string]string) {
	for i := 0; i < len(stmt.Lhs) && i < len(stmt.Rhs); i++ {
		lhsIdent, ok := stmt.Lhs[i].(*ast.Ident)
		if !ok || lhsIdent.Name == "_" {
			continue
		}
		rhs := stmt.Rhs[i]
		if unary, ok := rhs.(*ast.UnaryExpr); ok && unary.Op == token.AND {
			rhs = unary.X
		}
		if comp, ok := rhs.(*ast.CompositeLit); ok && comp.Type != nil {
			if baseName := goTypeBaseName(comp.Type); baseName != "" {
				localTypes[lhsIdent.Name] = baseName
			}
		}
	}
}

func recordGoFieldListTypes(
	out *extractedFile,
	fset *token.FileSet,
	sourceUID string,
	list *ast.FieldList,
	localTypes map[string]string,
) {
	if list == nil {
		return
	}
	for _, field := range list.List {
		emitGoTypeRef(out, fset, sourceUID, EdgeKindReferences, field.Type)
		if localTypes != nil {
			if baseName := goTypeBaseName(field.Type); baseName != "" {
				for _, ident := range field.Names {
					if ident != nil {
						localTypes[ident.Name] = baseName
					}
				}
			}
		}
	}
}

func emitGoTypeRef(out *extractedFile, fset *token.FileSet, sourceUID, edgeKind string, expr ast.Expr) {
	if expr == nil {
		return
	}
	switch t := expr.(type) {
	case *ast.Ident:
		if _, builtin := goBuiltins[t.Name]; builtin {
			return
		}
		out.RawRefs = append(out.RawRefs, extractedRawRef{
			SourceUID:  sourceUID,
			SourcePath: out.Path,
			EdgeKind:   edgeKind,
			TargetName: t.Name,
			Line:       fset.Position(t.Pos()).Line,
		})
	case *ast.SelectorExpr:
		if t.Sel == nil {
			return
		}
		qualifier := ""
		if xIdent, ok := t.X.(*ast.Ident); ok {
			qualifier = xIdent.Name
		}
		out.RawRefs = append(out.RawRefs, extractedRawRef{
			SourceUID:  sourceUID,
			SourcePath: out.Path,
			EdgeKind:   edgeKind,
			TargetName: t.Sel.Name,
			Qualifier:  qualifier,
			Line:       fset.Position(t.Pos()).Line,
		})
	case *ast.StarExpr:
		emitGoTypeRef(out, fset, sourceUID, edgeKind, t.X)
	case *ast.ArrayType:
		emitGoTypeRef(out, fset, sourceUID, EdgeKindReferences, t.Elt)
	case *ast.Ellipsis:
		emitGoTypeRef(out, fset, sourceUID, EdgeKindReferences, t.Elt)
	case *ast.MapType:
		emitGoTypeRef(out, fset, sourceUID, EdgeKindReferences, t.Key)
		emitGoTypeRef(out, fset, sourceUID, EdgeKindReferences, t.Value)
	case *ast.ChanType:
		emitGoTypeRef(out, fset, sourceUID, EdgeKindReferences, t.Value)
	case *ast.IndexExpr:
		emitGoTypeRef(out, fset, sourceUID, edgeKind, t.X)
		emitGoTypeRef(out, fset, sourceUID, EdgeKindReferences, t.Index)
	case *ast.IndexListExpr:
		emitGoTypeRef(out, fset, sourceUID, edgeKind, t.X)
		for _, idx := range t.Indices {
			emitGoTypeRef(out, fset, sourceUID, EdgeKindReferences, idx)
		}
	case *ast.FuncType:
		recordGoFieldListTypes(out, fset, sourceUID, t.Params, nil)
		recordGoFieldListTypes(out, fset, sourceUID, t.Results, nil)
	}
}
