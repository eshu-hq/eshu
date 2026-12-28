// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build cgo

package localgraph

import (
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"
)

func (e *tsExtractor) walkJSTS(n *tree_sitter.Node, receiver, callerUID string, exported bool) {
	if n == nil {
		return
	}
	state := &jstsWalkState{
		exportedNames: make(map[string]bool),
		topLevelUIDs:  make(map[string]bool),
	}
	e.walkJSTSNode(n, receiver, callerUID, exported, state)
	e.propagateJSTSExports(state)
}

func (e *tsExtractor) walkJSTSNode(n *tree_sitter.Node, receiver, callerUID string, exported bool, state *jstsWalkState) {
	if n == nil {
		return
	}
	switch n.Kind() {
	case "import_statement":
		e.extractJSTSImport(n, state)
		return
	case "export_statement":
		e.extractJSTSExport(n, receiver, callerUID, state)
		return
	case "class_declaration", "abstract_class_declaration":
		e.extractJSTSClass(n, exported, "", callerUID == "" && receiver == "", state)
		return
	case "interface_declaration":
		e.extractJSTSInterface(n, exported, callerUID == "" && receiver == "", state)
		return
	case "type_alias_declaration", "enum_declaration":
		e.extractJSTSTypeOrEnum(n, exported, callerUID == "" && receiver == "", state)
		return
	case "function_declaration", "generator_function_declaration":
		e.extractJSTSFunc(n, receiver, exported, callerUID == "" && receiver == "", state)
		return
	case "method_definition", "abstract_method_signature":
		e.extractJSTSMethod(n, receiver, state)
		return
	case "public_field_definition", "field_definition":
		if e.extractJSTSFieldFunc(n, receiver, state) {
			return
		}
	case "lexical_declaration", "variable_declaration":
		e.extractJSTSVarDecls(n, receiver, callerUID, exported, state)
		return
	case "assignment_expression":
		if e.tryExtractJSTSCommonJSExport(n, receiver, state) {
			return
		}
	case "jsx_opening_element", "jsx_self_closing_element":
		e.extractJSTSJSXElement(n, receiver, callerUID)
	case "jsx_expression":
		e.extractJSTSJSXExpression(n, receiver, callerUID)
	case "call_expression":
		e.extractJSTSCall(n, receiver, callerUID)
	case "new_expression":
		e.extractJSTSNew(n, receiver, callerUID, state)
	}

	for i := uint(0); i < n.ChildCount(); i++ {
		e.walkJSTSNode(n.Child(i), receiver, callerUID, false, state)
	}
}

func (e *tsExtractor) extractJSTSImport(n *tree_sitter.Node, state *jstsWalkState) {
	sourceNode := n.ChildByFieldName("source")
	if sourceNode == nil {
		return
	}
	importPath := strings.Trim(e.text(sourceNode), `"'`)
	if importPath == "" {
		return
	}
	line := tsStartLine(n)
	e.addImport(importPath, defaultLexicalImportAlias(importPath), line)

	var visitClause func(cur *tree_sitter.Node)
	visitClause = func(cur *tree_sitter.Node) {
		if cur == nil {
			return
		}
		switch cur.Kind() {
		case "import_specifier":
			aliasNode, nameNode := cur.ChildByFieldName("alias"), cur.ChildByFieldName("name")
			if aliasNode != nil {
				alias := e.text(aliasNode)
				e.addImport(importPath, alias, line)
				state.recordImportAlias(alias, e.text(nameNode))
			} else if nameNode != nil {
				e.addImport(importPath, e.text(nameNode), line)
			}
			return
		case "namespace_import":
			if id := tsFindFirstChildByKinds(cur, "identifier"); id != nil {
				e.addImport(importPath, e.text(id), line)
			}
			return
		case "identifier":
			if cur.Parent() != nil && cur.Parent().Kind() == "import_clause" {
				e.addImport(importPath, e.text(cur), line)
			}
			return
		}
		for i := uint(0); i < cur.ChildCount(); i++ {
			visitClause(cur.Child(i))
		}
	}
	visitClause(n)
}

func (e *tsExtractor) extractJSTSExport(n *tree_sitter.Node, receiver, callerUID string, state *jstsWalkState) {
	line := tsStartLine(n)
	sourceNode := n.ChildByFieldName("source")
	if sourceNode != nil {
		// Re-export: export { a, b as c } from './mod' or export * from './mod'.
		importPath := strings.Trim(e.text(sourceNode), `"'`)
		if importPath != "" {
			e.addImport(importPath, defaultLexicalImportAlias(importPath), line)
			var visitExport func(cur *tree_sitter.Node)
			visitExport = func(cur *tree_sitter.Node) {
				if cur == nil {
					return
				}
				switch cur.Kind() {
				case "export_specifier":
					nameNode := cur.ChildByFieldName("name")
					aliasNode := cur.ChildByFieldName("alias")
					if nameNode != nil {
						name := e.text(nameNode)
						e.addImport(importPath, name, line)
						e.addReference(fileModuleUID(e.out.Path), "", name, line)
					}
					if aliasNode != nil {
						e.addImport(importPath, e.text(aliasNode), line)
					}
					return
				case "namespace_export":
					if id := tsFindFirstChildByKinds(cur, "identifier"); id != nil {
						e.addImport(importPath, e.text(id), line)
					}
					return
				}
				for i := uint(0); i < cur.ChildCount(); i++ {
					visitExport(cur.Child(i))
				}
			}
			visitExport(n)
		}
		return
	}

	isDefault := jstsIsDefaultExport(n)
	decs := e.collectChildKindsText(n, "decorator")
	if decl := n.ChildByFieldName("declaration"); decl != nil {
		switch decl.Kind() {
		case "class_declaration", "abstract_class_declaration":
			e.extractJSTSClass(decl, true, decs, callerUID == "" && receiver == "", state)
			if isDefault {
				if name := e.jstsDeclName(decl); name != "" {
					e.addReference(fileModuleUID(e.out.Path), "", name, tsStartLine(decl))
				}
			}
		case "function_declaration", "generator_function_declaration":
			e.extractJSTSFunc(decl, receiver, true, callerUID == "" && receiver == "", state)
			if isDefault {
				if name := e.jstsDeclName(decl); name != "" {
					e.addReference(fileModuleUID(e.out.Path), "", name, tsStartLine(decl))
				}
			}
		default:
			e.walkJSTSNode(decl, receiver, callerUID, true, state)
		}
		return
	}

	if val := n.ChildByFieldName("value"); val != nil {
		e.extractJSTSExportValue(val, receiver, callerUID, decs, state)
		return
	}

	// Local `export { foo }` or default export child without a value field.
	for i := uint(0); i < n.ChildCount(); i++ {
		ch := n.Child(i)
		if ch == nil || !ch.IsNamed() {
			continue
		}
		if ch.Kind() == "export_clause" {
			for j := uint(0); j < ch.ChildCount(); j++ {
				spec := ch.Child(j)
				if spec != nil && spec.Kind() == "export_specifier" {
					if nameNode := spec.ChildByFieldName("name"); nameNode != nil {
						name := e.text(nameNode)
						state.markExported(name)
						e.addReference(fileModuleUID(e.out.Path), "", name, tsStartLine(spec))
					}
				}
			}
			continue
		}
		if isDefault {
			e.extractJSTSExportValue(ch, receiver, callerUID, decs, state)
		} else {
			e.walkJSTSNode(ch, receiver, callerUID, true, state)
		}
	}
}

func (e *tsExtractor) extractJSTSClass(n *tree_sitter.Node, exported bool, outerDecs string, topLevel bool, state *jstsWalkState) {
	nameNode := n.ChildByFieldName("name")
	if nameNode == nil {
		nameNode = tsFindFirstChildByKinds(n, "type_identifier", "identifier")
	}
	name := e.text(nameNode)
	if name == "" {
		return
	}
	decs := strings.TrimSpace(outerDecs + " " + e.collectChildKindsText(n, "decorator"))
	uid := e.addNode(n, name, "class", "", exported, false, decs)
	if topLevel {
		state.recordTopLevelUID(uid)
	}

	for i := uint(0); i < n.ChildCount(); i++ {
		ch := n.Child(i)
		if ch == nil {
			continue
		}
		switch ch.Kind() {
		case "class_heritage":
			e.extractJSTSHeritage(ch, uid)
		case "class_body":
			for j := uint(0); j < ch.ChildCount(); j++ {
				e.walkJSTSNode(ch.Child(j), name, "", false, state)
			}
		}
	}
}

func (e *tsExtractor) extractJSTSHeritage(heritage *tree_sitter.Node, uid string) {
	matchedClause := false
	for i := uint(0); i < heritage.ChildCount(); i++ {
		ch := heritage.Child(i)
		if ch == nil {
			continue
		}
		switch ch.Kind() {
		case "extends_clause", "implements_clause":
			matchedClause = true
			raw := strings.TrimPrefix(strings.TrimPrefix(e.text(ch), "extends"), "implements")
			e.addInherits(uid, raw, tsStartLine(ch))
		}
	}
	if !matchedClause {
		raw := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(e.text(heritage)), "extends"))
		e.addInherits(uid, raw, tsStartLine(heritage))
	}
}

func (e *tsExtractor) extractJSTSInterface(n *tree_sitter.Node, exported, topLevel bool, state *jstsWalkState) {
	nameNode := n.ChildByFieldName("name")
	if nameNode == nil {
		nameNode = tsFindFirstChildByKinds(n, "type_identifier", "identifier")
	}
	name := e.text(nameNode)
	if name == "" {
		return
	}
	uid := e.addNode(n, name, "interface", "", exported, false, "")
	if topLevel {
		state.recordTopLevelUID(uid)
	}
	for i := uint(0); i < n.ChildCount(); i++ {
		ch := n.Child(i)
		if ch != nil && ch.Kind() == "extends_type_clause" {
			raw := strings.TrimPrefix(e.text(ch), "extends")
			e.addInherits(uid, raw, tsStartLine(ch))
		}
	}
}

func (e *tsExtractor) extractJSTSTypeOrEnum(n *tree_sitter.Node, exported, topLevel bool, state *jstsWalkState) {
	nameNode := n.ChildByFieldName("name")
	if nameNode == nil {
		nameNode = tsFindFirstChildByKinds(n, "type_identifier", "identifier")
	}
	name := e.text(nameNode)
	if name == "" {
		return
	}
	uid := e.addNode(n, name, "type", "", exported, false, "")
	if topLevel {
		state.recordTopLevelUID(uid)
	}
}

func (e *tsExtractor) extractJSTSFunc(n *tree_sitter.Node, receiver string, exported, topLevel bool, state *jstsWalkState) {
	nameNode := n.ChildByFieldName("name")
	name := e.text(nameNode)
	if name == "" {
		return
	}
	uid := e.addNode(n, name, "function", "", exported, false, "")
	if topLevel {
		state.recordTopLevelUID(uid)
	}
	if body := n.ChildByFieldName("body"); body != nil {
		e.walkJSTSNode(body, receiver, uid, false, state)
	}
}

func (e *tsExtractor) extractJSTSMethod(n *tree_sitter.Node, receiver string, state *jstsWalkState) {
	nameNode := n.ChildByFieldName("name")
	name := e.text(nameNode)
	if name == "" {
		return
	}
	exported := name != "constructor" && !strings.HasPrefix(name, "_") && !strings.HasPrefix(name, "#")
	for i := uint(0); i < n.ChildCount(); i++ {
		ch := n.Child(i)
		if ch != nil && ch.Kind() == "accessibility_modifier" && e.text(ch) == "private" {
			exported = false
		}
	}
	decs := strings.TrimSpace(e.collectLeadingSiblingsText(n, "decorator") + " " + e.collectChildKindsText(n, "decorator"))
	uid := e.addNode(n, name, "method", receiver, exported, false, decs)
	if body := n.ChildByFieldName("body"); body != nil {
		e.walkJSTSNode(body, receiver, uid, false, state)
	}
}

func (e *tsExtractor) extractJSTSFieldFunc(n *tree_sitter.Node, receiver string, state *jstsWalkState) bool {
	val := n.ChildByFieldName("value")
	if val == nil || (val.Kind() != "arrow_function" && val.Kind() != "function_expression") {
		return false
	}
	nameNode := n.ChildByFieldName("name")
	name := e.text(nameNode)
	if name == "" {
		return false
	}
	exported := !strings.HasPrefix(name, "_") && !strings.HasPrefix(name, "#")
	decs := e.collectLeadingSiblingsText(n, "decorator")
	uid := e.addNode(n, name, "method", receiver, exported, false, decs)
	if body := val.ChildByFieldName("body"); body != nil {
		e.walkJSTSNode(body, receiver, uid, false, state)
	}
	return true
}

func (e *tsExtractor) extractJSTSVarDecls(n *tree_sitter.Node, receiver, callerUID string, exported bool, state *jstsWalkState) {
	for i := uint(0); i < n.ChildCount(); i++ {
		decl := n.Child(i)
		if decl == nil || decl.Kind() != "variable_declarator" {
			continue
		}
		nameNode := decl.ChildByFieldName("name")
		valNode := decl.ChildByFieldName("value")
		if valNode == nil {
			continue
		}
		if e.tryExtractRequire(nameNode, valNode) {
			continue
		}
		if valNode.Kind() == "arrow_function" || valNode.Kind() == "function_expression" || valNode.Kind() == "generator_function" {
			if nameNode != nil && nameNode.Kind() == "identifier" {
				name := e.text(nameNode)
				uid := e.addNode(decl, name, "function", "", exported, false, "")
				if callerUID == "" && receiver == "" {
					state.recordTopLevelUID(uid)
				}
				if body := valNode.ChildByFieldName("body"); body != nil {
					e.walkJSTSNode(body, receiver, uid, false, state)
				}
				continue
			}
		}
		e.walkJSTSNode(valNode, receiver, callerUID, false, state)
	}
}

func (e *tsExtractor) tryExtractRequire(nameNode, valNode *tree_sitter.Node) bool {
	if valNode == nil || valNode.Kind() != "call_expression" {
		return false
	}
	fn := valNode.ChildByFieldName("function")
	if fn == nil || e.text(fn) != "require" {
		return false
	}
	args := valNode.ChildByFieldName("arguments")
	if args == nil {
		return false
	}
	strNode := tsFindFirstChildByKinds(args, "string")
	if strNode == nil {
		return false
	}
	importPath := strings.Trim(e.text(strNode), `"'`)
	if importPath == "" {
		return false
	}
	line := tsStartLine(valNode)
	e.addImport(importPath, defaultLexicalImportAlias(importPath), line)
	if nameNode == nil {
		return true
	}
	switch nameNode.Kind() {
	case "identifier":
		e.addImport(importPath, e.text(nameNode), line)
	case "object_pattern":
		for i := uint(0); i < nameNode.ChildCount(); i++ {
			ch := nameNode.Child(i)
			if ch == nil {
				continue
			}
			switch ch.Kind() {
			case "shorthand_property_identifier_pattern":
				e.addImport(importPath, e.text(ch), line)
			case "pair_pattern":
				if val := ch.ChildByFieldName("value"); val != nil {
					e.addImport(importPath, e.text(val), line)
				}
			}
		}
	}
	return true
}

func (e *tsExtractor) extractJSTSCall(n *tree_sitter.Node, receiver, callerUID string) {
	fn := n.ChildByFieldName("function")
	if fn == nil {
		return
	}
	if e.text(fn) == "require" {
		e.tryExtractRequire(nil, n)
		return
	}
	effectiveCaller, line := e.jstsEffectiveCaller(callerUID), tsStartLine(n)
	switch fn.Kind() {
	case "identifier":
		e.addCall(effectiveCaller, receiver, "", e.text(fn), line)
	case "member_expression":
		prop := fn.ChildByFieldName("property")
		obj := fn.ChildByFieldName("object")
		if prop != nil {
			propName := e.text(prop)
			qual := e.jstsMemberQualifier(obj, receiver)
			e.addCall(effectiveCaller, receiver, qual, propName, line)
			if propName == "bind" {
				e.extractJSTSBindTargetRef(obj, receiver, effectiveCaller, line)
			}
		}
	}
	if args := n.ChildByFieldName("arguments"); args != nil {
		e.extractJSTSCallArgRefs(args, receiver, effectiveCaller)
	}
}

func (e *tsExtractor) extractJSTSNew(n *tree_sitter.Node, receiver, callerUID string, state *jstsWalkState) {
	ctor := n.ChildByFieldName("constructor")
	if ctor == nil {
		return
	}
	effectiveCaller, line := e.jstsEffectiveCaller(callerUID), tsStartLine(n)
	switch ctor.Kind() {
	case "identifier":
		ctorName := e.text(ctor)
		e.addCall(effectiveCaller, receiver, "", ctorName, line)
		qual, target := state.resolveImportCtor(ctorName)
		e.addPendingCtorCall(effectiveCaller, qual, target, line)
	case "member_expression":
		prop, obj := ctor.ChildByFieldName("property"), ctor.ChildByFieldName("object")
		if prop != nil {
			propName, qual := e.text(prop), ""
			if obj != nil && obj.Kind() == "identifier" {
				qual = e.text(obj)
				e.addPendingCtorCall(effectiveCaller, qual, propName, line)
			}
			e.addCall(effectiveCaller, receiver, qual, propName, line)
		}
	}
	if args := n.ChildByFieldName("arguments"); args != nil {
		e.extractJSTSCallArgRefs(args, receiver, effectiveCaller)
	}
}
