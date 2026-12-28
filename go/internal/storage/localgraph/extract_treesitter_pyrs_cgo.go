// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build cgo

package localgraph

import (
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"
)

func (e *tsExtractor) walkPython(n *tree_sitter.Node, className, callerUID, decorators string) {
	if n == nil {
		return
	}
	switch n.Kind() {
	case "import_statement":
		e.extractPyImport(n)
		return
	case "import_from_statement":
		e.extractPyImportFrom(n)
		return
	case "decorated_definition":
		decs := e.collectChildKindsText(n, "decorator")
		if def := n.ChildByFieldName("definition"); def != nil {
			e.walkPython(def, className, callerUID, decs)
		}
		return
	case "class_definition":
		name := e.text(n.ChildByFieldName("name"))
		if name == "" {
			return
		}
		uid := e.addNode(n, name, "class", "", !strings.HasPrefix(name, "_"), false, decorators)
		if supers := n.ChildByFieldName("superclasses"); supers != nil {
			e.addInherits(uid, e.text(supers), tsStartLine(supers))
		}
		if body := n.ChildByFieldName("body"); body != nil {
			e.walkPython(body, name, "", "")
		}
		return
	case "function_definition":
		name := e.text(n.ChildByFieldName("name"))
		if name == "" {
			return
		}
		kind := "function"
		recv := ""
		exported := !strings.HasPrefix(name, "_")
		if className != "" {
			if callerUID == "" {
				kind = "method"
				recv = className
			} else {
				// Method-nested defs are private to the enclosing method; top-level
				// function-nested defs preserve !HasPrefix("_") for locked python.golden.json.
				exported = false
			}
		}
		isTestFn := strings.HasPrefix(name, "test_")
		uid := e.addNode(n, name, kind, recv, exported, isTestFn, decorators)
		if body := n.ChildByFieldName("body"); body != nil {
			e.walkPython(body, className, uid, "")
		}
		return
	case "call":
		e.extractPyCall(n, className, callerUID)
	}

	for i := uint(0); i < n.ChildCount(); i++ {
		e.walkPython(n.Child(i), className, callerUID, "")
	}
}

func (e *tsExtractor) extractPyImport(n *tree_sitter.Node) {
	line := tsStartLine(n)
	for i := uint(0); i < n.ChildCount(); i++ {
		ch := n.Child(i)
		if ch == nil {
			continue
		}
		switch ch.Kind() {
		case "dotted_name":
			mod := e.text(ch)
			e.addImport(mod, defaultLexicalImportAlias(mod), line)
		case "aliased_import":
			mod := e.text(ch.ChildByFieldName("name"))
			alias := e.text(ch.ChildByFieldName("alias"))
			e.addImport(mod, alias, line)
		}
	}
}

func (e *tsExtractor) extractPyImportFrom(n *tree_sitter.Node) {
	line := tsStartLine(n)
	modNode := n.ChildByFieldName("module_name")
	mod := strings.TrimSpace(e.text(modNode))
	if mod == "" {
		return
	}
	e.addImport(mod, defaultLexicalImportAlias(mod), line)

	for i := uint(0); i < n.ChildCount(); i++ {
		ch := n.Child(i)
		if ch == nil || ch == modNode {
			continue
		}
		switch ch.Kind() {
		case "dotted_name", "identifier":
			e.addImport(mod, e.text(ch), line)
		case "aliased_import":
			alias := e.text(ch.ChildByFieldName("alias"))
			if alias == "" {
				alias = e.text(ch.ChildByFieldName("name"))
			}
			e.addImport(mod, alias, line)
		}
	}
}

func (e *tsExtractor) extractPyCall(n *tree_sitter.Node, className, callerUID string) {
	if callerUID == "" {
		return
	}
	fn := n.ChildByFieldName("function")
	if fn == nil {
		return
	}
	line := tsStartLine(n)
	switch fn.Kind() {
	case "identifier":
		e.addCall(callerUID, className, "", e.text(fn), line)
	case "attribute":
		attr := fn.ChildByFieldName("attribute")
		obj := fn.ChildByFieldName("object")
		if attr == nil {
			return
		}
		qual := ""
		if obj != nil {
			if obj.Kind() == "identifier" {
				qual = e.text(obj)
			} else if obj.Kind() == "attribute" {
				qual = e.text(obj.ChildByFieldName("attribute"))
			}
		}
		e.addCall(callerUID, className, qual, e.text(attr), line)
	}
}

func (e *tsExtractor) walkRust(n *tree_sitter.Node, implType, callerUID string) {
	state := &rustWalkState{
		inlineMods:  make(map[string]bool),
		importQuals: make(map[string]bool),
	}
	e.walkRustNode(n, implType, callerUID, state)
	e.finalizeRustWalk(state)
}

func (e *tsExtractor) walkRustNode(n *tree_sitter.Node, implType, callerUID string, state *rustWalkState) {
	if n == nil {
		return
	}
	switch n.Kind() {
	case "use_declaration":
		e.extractRustUse(n, state)
		return
	case "mod_item":
		name := e.text(n.ChildByFieldName("name"))
		if body := n.ChildByFieldName("body"); body != nil {
			if name != "" {
				state.inlineMods[name] = true
			}
			e.walkRustNode(body, implType, callerUID, state)
		} else if name != "" {
			e.rustAddImport(state, name, name, tsStartLine(n))
		}
		return
	case "struct_item", "enum_item", "trait_item", "type_item":
		e.extractRustTypeItem(n, state)
		return
	case "impl_item":
		e.extractRustImpl(n, state)
		return
	case "function_item", "function_signature_item":
		e.extractRustFunc(n, implType, callerUID, state)
		return
	case "call_expression":
		e.extractRustCall(n, implType, callerUID, state)
	}

	for i := uint(0); i < n.ChildCount(); i++ {
		e.walkRustNode(n.Child(i), implType, callerUID, state)
	}
}

func (e *tsExtractor) extractRustUse(n *tree_sitter.Node, state *rustWalkState) {
	arg := n.ChildByFieldName("argument")
	if arg == nil {
		return
	}
	line := tsStartLine(n)
	isPub := tsFindFirstChildByKinds(n, "visibility_modifier") != nil
	e.walkRustUseTree(arg, "", line, isPub, state)
}

func (e *tsExtractor) walkRustUseTree(n *tree_sitter.Node, prefix string, line int, isPub bool, state *rustWalkState) {
	if n == nil {
		return
	}
	joinPath := func(a, b string) string {
		if a == "" {
			return b
		}
		if b == "" {
			return a
		}
		return a + "::" + b
	}
	switch n.Kind() {
	case "scoped_use_list":
		pathPrefix := joinPath(prefix, e.text(n.ChildByFieldName("path")))
		if list := n.ChildByFieldName("list"); list != nil {
			for i := uint(0); i < list.ChildCount(); i++ {
				ch := list.Child(i)
				if ch != nil && ch.IsNamed() {
					e.walkRustUseTree(ch, pathPrefix, line, isPub, state)
				}
			}
		}
	case "use_list":
		for i := uint(0); i < n.ChildCount(); i++ {
			ch := n.Child(i)
			if ch != nil && ch.IsNamed() {
				e.walkRustUseTree(ch, prefix, line, isPub, state)
			}
		}
	case "use_as_clause":
		pathText := strings.TrimSpace(e.text(n.ChildByFieldName("path")))
		alias := strings.TrimSpace(e.text(n.ChildByFieldName("alias")))
		if pathText == "self" {
			if !isRustRootModKeyword(prefix) && alias != "" {
				e.rustAddImport(state, prefix, alias, line)
			}
			return
		}
		full := joinPath(prefix, pathText)
		e.rustAddImport(state, full, alias, line)
		if modPath := rustParentModulePath(full); modPath != "" {
			state.pendingParentImports = append(state.pendingParentImports, rustPendingParentImport{
				modPath: modPath,
				alias:   alias,
				line:    line,
			})
		}
		if isPub {
			e.addReference(fileModuleUID(e.out.Path), "", defaultLexicalImportAlias(full), line)
		}
	case "self":
		if !isRustRootModKeyword(prefix) {
			e.rustAddImport(state, prefix, defaultLexicalImportAlias(prefix), line)
		}
	case "scoped_identifier", "identifier":
		full := joinPath(prefix, e.text(n))
		if trimmed, ok := strings.CutSuffix(full, "::self"); ok {
			if !isRustRootModKeyword(trimmed) {
				e.rustAddImport(state, trimmed, defaultLexicalImportAlias(trimmed), line)
			}
			return
		}
		alias := defaultLexicalImportAlias(full)
		e.rustAddImport(state, full, alias, line)
		if modPath := rustParentModulePath(full); modPath != "" {
			state.pendingParentImports = append(state.pendingParentImports, rustPendingParentImport{
				modPath: modPath,
				alias:   alias,
				line:    line,
			})
		}
		if isPub && alias != "" {
			e.addReference(fileModuleUID(e.out.Path), "", alias, line)
		}
	case "use_wildcard":
		raw := strings.TrimSpace(e.text(n))
		full := prefix
		if raw != "*" {
			full = joinPath(prefix, strings.TrimSuffix(raw, "::*"))
		}
		if !isRustRootModKeyword(full) {
			e.rustAddImport(state, full, defaultLexicalImportAlias(full), line)
		}
	}
}

func (e *tsExtractor) extractRustTypeItem(n *tree_sitter.Node, state *rustWalkState) {
	name := e.text(n.ChildByFieldName("name"))
	if name == "" {
		return
	}
	kind := "type"
	switch n.Kind() {
	case "struct_item":
		kind = "struct"
	case "trait_item":
		kind = "interface"
	}
	exported := tsFindFirstChildByKinds(n, "visibility_modifier") != nil
	attrs := e.collectLeadingSiblingsText(n, "attribute_item")
	uid := e.addNode(n, name, kind, "", exported, false, attrs)
	if n.Kind() == "trait_item" {
		if bounds := tsFindFirstChildByKinds(n, "trait_bounds"); bounds != nil {
			e.addInherits(uid, strings.TrimPrefix(e.text(bounds), ":"), tsStartLine(bounds))
		}
		if body := n.ChildByFieldName("body"); body != nil {
			e.walkRustNode(body, name, "", state)
		}
	}
}

func (e *tsExtractor) extractRustImpl(n *tree_sitter.Node, state *rustWalkState) {
	targetType := rustBaseTypeName(e.text(n.ChildByFieldName("type")))
	if traitNode := n.ChildByFieldName("trait"); traitNode != nil {
		traitName := rustBaseTypeName(e.text(traitNode))
		if traitName != "" {
			state.pendingImpls = append(state.pendingImpls, rustPendingImpl{
				targetType: targetType,
				traitName:  traitName,
				line:       tsStartLine(traitNode),
			})
		}
	}
	if body := n.ChildByFieldName("body"); body != nil {
		e.walkRustNode(body, targetType, "", state)
	}
}

func (e *tsExtractor) extractRustFunc(n *tree_sitter.Node, implType, callerUID string, state *rustWalkState) {
	name := e.text(n.ChildByFieldName("name"))
	if name == "" {
		return
	}
	kind := "function"
	recv := ""
	if implType != "" && callerUID == "" {
		kind = "method"
		recv = implType
	}
	exported := tsFindFirstChildByKinds(n, "visibility_modifier") != nil
	attrs := e.collectLeadingSiblingsText(n, "attribute_item")
	isTestFn := strings.Contains(attrs, "#[test]") || strings.Contains(attrs, "::test]")
	uid := e.addNode(n, name, kind, recv, exported, isTestFn, attrs)
	if body := n.ChildByFieldName("body"); body != nil {
		e.walkRustNode(body, implType, uid, state)
	}
}

func (e *tsExtractor) extractRustCall(n *tree_sitter.Node, implType, callerUID string, state *rustWalkState) {
	if callerUID == "" {
		return
	}
	fn := n.ChildByFieldName("function")
	if fn == nil {
		return
	}
	if fn.Kind() == "generic_function" {
		fn = fn.ChildByFieldName("function")
		if fn == nil {
			return
		}
	}
	line := tsStartLine(n)
	switch fn.Kind() {
	case "identifier":
		e.addCall(callerUID, implType, "", e.text(fn), line)
	case "field_expression":
		field := fn.ChildByFieldName("field")
		val := fn.ChildByFieldName("value")
		if field != nil {
			qual := ""
			if val != nil && (val.Kind() == "identifier" || val.Kind() == "self") {
				qual = e.text(val)
			}
			e.addCall(callerUID, implType, qual, e.text(field), line)
		}
	case "scoped_identifier":
		nameNode := fn.ChildByFieldName("name")
		pathNode := fn.ChildByFieldName("path")
		if nameNode == nil {
			return
		}
		target := e.text(nameNode)
		rawPath := strings.TrimPrefix(strings.TrimSpace(e.text(pathNode)), "::")
		switch {
		case isRustModulePath(rawPath):
			state.pendingModCalls = append(state.pendingModCalls, rustPendingModCall{
				rawPath: rawPath,
				line:    line,
			})
			e.addCall(callerUID, implType, rawPath, target, line)
		case rawPath == "self":
			e.addCall(callerUID, implType, "", target, line)
		case rawPath == "super" || rawPath == "crate":
			e.addCall(callerUID, implType, rawPath, target, line)
		default:
			qual := rustBaseTypeName(rawPath)
			e.addCall(callerUID, implType, qual, target, line)
		}
	}
}

func rustBaseTypeName(raw string) string {
	s := strings.TrimSpace(raw)
	if idx := strings.IndexByte(s, '<'); idx >= 0 {
		s = s[:idx]
	}
	if idx := strings.LastIndex(s, "::"); idx >= 0 {
		s = s[idx+2:]
	}
	return strings.TrimSpace(s)
}

func (e *tsExtractor) walkRuby(n *tree_sitter.Node, className, callerUID string) {
	e.walkRubyNode(n, className, callerUID, nil)
}

func (e *tsExtractor) extractRubyCall(n *tree_sitter.Node, className, callerUID string) bool {
	methodNode := n.ChildByFieldName("method")
	if methodNode == nil {
		return false
	}
	methodName := e.text(methodNode)
	line := tsStartLine(n)
	if methodName == "require" || methodName == "require_relative" {
		if args := n.ChildByFieldName("arguments"); args != nil {
			if str := tsFindFirstChildByKinds(args, "string"); str != nil {
				e.addImport(e.text(str), "", line)
			}
		}
		return true
	}
	if callerUID == "" {
		return false
	}
	qual := ""
	if recv := n.ChildByFieldName("receiver"); recv != nil {
		if recv.Kind() == "identifier" || recv.Kind() == "constant" || recv.Kind() == "self" {
			qual = e.text(recv)
		}
	}
	e.addCall(callerUID, className, qual, methodName, line)
	return false
}
