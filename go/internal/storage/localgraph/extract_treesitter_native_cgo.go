// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build cgo

package localgraph

import (
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"
)

func (e *tsExtractor) walkCCPP(n *tree_sitter.Node, className, callerUID string) {
	if n == nil {
		return
	}
	switch n.Kind() {
	case "preproc_include":
		if pathNode := n.ChildByFieldName("path"); pathNode != nil {
			e.addImport(e.text(pathNode), "", tsStartLine(n))
		}
		return
	case "class_specifier", "struct_specifier", "union_specifier", "enum_specifier":
		if e.extractCCPPType(n) {
			return
		}
	case "type_definition":
		if decl := n.ChildByFieldName("declarator"); decl != nil {
			name := e.extractCCPPDeclName(decl)
			if name != "" {
				e.addNode(n, name, "type", "", true, false, "")
			}
		}
		return
	case "alias_declaration":
		if name := e.text(n.ChildByFieldName("name")); name != "" {
			e.addNode(n, name, "type", "", true, false, "")
		}
		return
	case "function_definition":
		e.extractCCPPFunc(n, className)
		return
	case "call_expression":
		e.extractCCPPCall(n, className, callerUID)
	}

	for i := uint(0); i < n.ChildCount(); i++ {
		e.walkCCPP(n.Child(i), className, callerUID)
	}
}

func (e *tsExtractor) extractCCPPType(n *tree_sitter.Node) bool {
	body := n.ChildByFieldName("body")
	if body == nil {
		return false
	}
	name := e.text(n.ChildByFieldName("name"))
	if name == "" {
		return false
	}
	kind := "struct"
	switch n.Kind() {
	case "class_specifier":
		kind = "class"
	case "enum_specifier", "union_specifier":
		kind = "type"
	}
	uid := e.addNode(n, name, kind, "", true, false, "")
	if bases := tsFindFirstChildByKinds(n, "base_class_clause"); bases != nil {
		e.addInherits(uid, strings.TrimPrefix(e.text(bases), ":"), tsStartLine(bases))
	}
	e.walkCCPP(body, name, "")
	return true
}

func (e *tsExtractor) extractCCPPFunc(n *tree_sitter.Node, className string) {
	decl := n.ChildByFieldName("declarator")
	recv, name := e.extractCCPPFuncName(decl)
	if name == "" {
		return
	}
	if recv == "" {
		recv = className
	}
	kind := "function"
	if recv != "" {
		kind = "method"
	}
	exported := !strings.Contains(e.signature(n, ""), "static ") && !strings.HasPrefix(name, "_")
	uid := e.addNode(n, name, kind, recv, exported, false, "")
	if body := n.ChildByFieldName("body"); body != nil {
		e.walkCCPP(body, recv, uid)
	}
}

func (e *tsExtractor) extractCCPPFuncName(n *tree_sitter.Node) (receiver, name string) {
	for n != nil {
		switch n.Kind() {
		case "function_declarator", "pointer_declarator", "reference_declarator", "parenthesized_declarator":
			n = n.ChildByFieldName("declarator")
		case "qualified_identifier":
			scope := e.text(n.ChildByFieldName("scope"))
			id := e.text(n.ChildByFieldName("name"))
			return rustBaseTypeName(scope), id
		case "identifier", "field_identifier", "destructor_name", "operator_name":
			return "", e.text(n)
		default:
			if child := n.ChildByFieldName("declarator"); child != nil {
				n = child
			} else {
				return "", ""
			}
		}
	}
	return "", ""
}

func (e *tsExtractor) extractCCPPDeclName(n *tree_sitter.Node) string {
	for n != nil {
		switch n.Kind() {
		case "type_identifier", "identifier":
			return e.text(n)
		default:
			if child := n.ChildByFieldName("declarator"); child != nil {
				n = child
			} else {
				return ""
			}
		}
	}
	return ""
}

func (e *tsExtractor) extractCCPPCall(n *tree_sitter.Node, className, callerUID string) {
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
	case "field_expression":
		field := e.text(fn.ChildByFieldName("field"))
		arg := e.text(fn.ChildByFieldName("argument"))
		e.addCall(callerUID, className, arg, field, line)
	case "qualified_identifier":
		scope := rustBaseTypeName(e.text(fn.ChildByFieldName("scope")))
		name := e.text(fn.ChildByFieldName("name"))
		e.addCall(callerUID, className, scope, name, line)
	}
}

func (e *tsExtractor) walkCSharp(n *tree_sitter.Node, className, callerUID string) {
	if n == nil {
		return
	}
	switch n.Kind() {
	case "using_directive":
		raw := strings.TrimSpace(e.text(n))
		raw = strings.TrimPrefix(raw, "using")
		raw = strings.TrimSuffix(strings.TrimSpace(raw), ";")
		raw = strings.TrimSpace(strings.TrimPrefix(raw, "static"))
		alias := ""
		if parts := strings.SplitN(raw, "=", 2); len(parts) == 2 {
			alias = strings.TrimSpace(parts[0])
			raw = strings.TrimSpace(parts[1])
		}
		e.addImport(raw, alias, tsStartLine(n))
		return
	case "class_declaration", "interface_declaration", "struct_declaration", "record_declaration", "enum_declaration":
		e.extractCSharpType(n)
		return
	case "method_declaration", "constructor_declaration", "local_function_statement":
		e.extractCSharpFunc(n, className, callerUID)
		return
	case "invocation_expression":
		e.extractCSharpCall(n, className, callerUID)
	}

	for i := uint(0); i < n.ChildCount(); i++ {
		e.walkCSharp(n.Child(i), className, callerUID)
	}
}

func (e *tsExtractor) extractCSharpType(n *tree_sitter.Node) {
	nameNode := n.ChildByFieldName("name")
	name := e.text(nameNode)
	if name == "" {
		return
	}
	kind := "class"
	switch n.Kind() {
	case "interface_declaration":
		kind = "interface"
	case "struct_declaration":
		kind = "struct"
	case "enum_declaration":
		kind = "type"
	}
	decs := e.collectChildKindsText(n, "attribute_list")
	exported := !strings.Contains(e.signature(n, ""), "private ")
	uid := e.addNodeWithStart(n, nameNode, name, kind, "", exported, false, decs)
	if bases := tsFindFirstChildByKinds(n, "base_list"); bases != nil {
		e.addInherits(uid, strings.TrimPrefix(e.text(bases), ":"), tsStartLine(bases))
	}
	if body := n.ChildByFieldName("body"); body != nil {
		e.walkCSharp(body, name, "")
	}
}

func (e *tsExtractor) extractCSharpFunc(n *tree_sitter.Node, className, callerUID string) {
	nameNode := n.ChildByFieldName("name")
	name := e.text(nameNode)
	if name == "" {
		return
	}
	kind := "function"
	recv := ""
	if n.Kind() != "local_function_statement" && className != "" && callerUID == "" {
		kind = "method"
		recv = className
	}
	decs := e.collectChildKindsText(n, "attribute_list")
	exported := !strings.Contains(e.signature(n, ""), "private ") && !strings.HasPrefix(name, "_")
	isTestFn := strings.Contains(decs, "[Fact") || strings.Contains(decs, "[Theory") || strings.Contains(decs, "[Test")
	uid := e.addNodeWithStart(n, nameNode, name, kind, recv, exported, isTestFn, decs)
	if body := n.ChildByFieldName("body"); body != nil {
		e.walkCSharp(body, className, uid)
	} else if arrow := tsFindFirstChildByKinds(n, "arrow_expression_clause"); arrow != nil {
		e.walkCSharp(arrow, className, uid)
	}
}

func (e *tsExtractor) extractCSharpCall(n *tree_sitter.Node, className, callerUID string) {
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
	case "member_access_expression":
		name := e.extractCSharpMemberName(fn.ChildByFieldName("name"))
		expr := e.text(fn.ChildByFieldName("expression"))
		if idx := strings.LastIndex(expr, "."); idx >= 0 {
			expr = expr[idx+1:]
		}
		e.addCall(callerUID, className, expr, name, line)
	case "member_binding_expression":
		name := e.extractCSharpMemberName(fn.ChildByFieldName("name"))
		expr := e.extractCSharpConditionalReceiver(n)
		e.addCall(callerUID, className, expr, name, line)
	case "generic_name":
		if id := tsFindFirstChildByKinds(fn, "identifier"); id != nil {
			e.addCall(callerUID, className, "", e.text(id), line)
		}
	}
}

func (e *tsExtractor) extractCSharpConditionalReceiver(n *tree_sitter.Node) string {
	for cur := n; cur != nil; cur = cur.Parent() {
		p := cur.Parent()
		if p == nil || p.Kind() != "conditional_access_expression" {
			continue
		}
		cond := p.ChildByFieldName("condition")
		if cond != nil && cur.StartByte() == cond.StartByte() && cur.EndByte() == cond.EndByte() {
			continue
		}
		expr := strings.TrimSpace(e.text(cond))
		if idx := strings.LastIndex(expr, "."); idx >= 0 {
			expr = expr[idx+1:]
		}
		expr = strings.TrimRight(strings.TrimSpace(expr), "?!")
		if expr != "" {
			return expr
		}
		return "*"
	}
	return "*"
}

func (e *tsExtractor) extractCSharpMemberName(n *tree_sitter.Node) string {
	if n == nil {
		return ""
	}
	if n.Kind() == "generic_name" {
		if id := tsFindFirstChildByKinds(n, "identifier"); id != nil {
			return e.text(id)
		}
	}
	return e.text(n)
}

type pendingSwiftExtension struct {
	typeName string
	baseText string
	line     int
}

func (e *tsExtractor) walkSwift(n *tree_sitter.Node, className, callerUID string) {
	var pending []pendingSwiftExtension
	e.walkSwiftNode(n, className, callerUID, &pending)
	for _, ext := range pending {
		if uid := e.findUniqueSameFileTypeUID(ext.typeName); uid != "" {
			e.addInherits(uid, ext.baseText, ext.line)
		}
	}
}

func (e *tsExtractor) walkSwiftNode(n *tree_sitter.Node, className, callerUID string, pending *[]pendingSwiftExtension) {
	if n == nil {
		return
	}
	switch n.Kind() {
	case "import_declaration":
		raw := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(e.text(n)), "import"))
		e.addImport(raw, "", tsStartLine(n))
		return
	case "class_declaration", "protocol_declaration":
		e.extractSwiftType(n, pending)
		return
	case "typealias_declaration":
		if nameNode := n.ChildByFieldName("name"); nameNode != nil {
			e.addNode(n, e.text(nameNode), "type", "", !strings.Contains(e.signature(n, ""), "private "), false, "")
		}
		return
	case "function_declaration", "protocol_function_declaration", "init_declaration":
		e.extractSwiftFunc(n, className, callerUID, pending)
		return
	case "call_expression":
		e.extractSwiftCall(n, className, callerUID)
	}

	for i := uint(0); i < n.ChildCount(); i++ {
		e.walkSwiftNode(n.Child(i), className, callerUID, pending)
	}
}

func hasSwiftDeclarationKeyword(n *tree_sitter.Node, kw string) bool {
	if n == nil {
		return false
	}
	for i := uint(0); i < n.ChildCount(); i++ {
		ch := n.Child(i)
		if ch == nil {
			continue
		}
		if ch.Kind() == "class_body" || ch.Kind() == "enum_class_body" {
			break
		}
		if !ch.IsNamed() && ch.Kind() == kw {
			return true
		}
	}
	return false
}

func (e *tsExtractor) findUniqueSameFileTypeUID(name string) string {
	var found string
	for _, node := range e.out.Nodes {
		if node.Name != name {
			continue
		}
		switch node.Kind {
		case "class", "struct", "interface", "type":
			if found != "" {
				return ""
			}
			found = node.UID
		}
	}
	return found
}

func (e *tsExtractor) extractSwiftType(n *tree_sitter.Node, pending *[]pendingSwiftExtension) {
	nameNode := n.ChildByFieldName("name")
	if nameNode == nil {
		nameNode = tsFindFirstChildByKinds(n, "type_identifier", "user_type", "simple_identifier")
	}
	name := e.text(nameNode)
	if name == "" {
		return
	}
	if n.Kind() == "class_declaration" && hasSwiftDeclarationKeyword(n, "extension") {
		for i := uint(0); i < n.ChildCount(); i++ {
			ch := n.Child(i)
			if ch != nil && ch.Kind() == "inheritance_specifier" {
				*pending = append(*pending, pendingSwiftExtension{
					typeName: name,
					baseText: e.text(ch),
					line:     tsStartLine(ch),
				})
			}
		}
		if body := n.ChildByFieldName("body"); body != nil {
			e.walkSwiftNode(body, name, "", pending)
		}
		return
	}
	kind := "class"
	switch {
	case n.Kind() == "protocol_declaration":
		kind = "interface"
	case hasSwiftDeclarationKeyword(n, "struct"):
		kind = "struct"
	case hasSwiftDeclarationKeyword(n, "enum"):
		kind = "type"
	}
	mods := tsFindFirstChildByKinds(n, "modifiers")
	modText := e.text(mods)
	exported := !strings.Contains(modText, "private") && !strings.Contains(modText, "fileprivate")
	decs := e.collectChildKindsText(mods, "attribute")
	uid := e.addNode(n, name, kind, "", exported, false, decs)

	for i := uint(0); i < n.ChildCount(); i++ {
		ch := n.Child(i)
		if ch != nil && ch.Kind() == "inheritance_specifier" {
			e.addInherits(uid, e.text(ch), tsStartLine(ch))
		}
	}
	if body := n.ChildByFieldName("body"); body != nil {
		e.walkSwiftNode(body, name, "", pending)
	}
}

func (e *tsExtractor) extractSwiftFunc(n *tree_sitter.Node, className, callerUID string, pending *[]pendingSwiftExtension) {
	name := "init"
	if n.Kind() != "init_declaration" {
		nameNode := n.ChildByFieldName("name")
		if nameNode == nil {
			nameNode = tsFindFirstChildByKinds(n, "simple_identifier")
		}
		name = e.text(nameNode)
	}
	if name == "" {
		return
	}
	kind := "function"
	recv := ""
	if className != "" && callerUID == "" {
		kind = "method"
		recv = className
	}
	mods := tsFindFirstChildByKinds(n, "modifiers")
	modText := e.text(mods)
	exported := !strings.Contains(modText, "private") && !strings.Contains(modText, "fileprivate") && !strings.HasPrefix(name, "_")
	decs := e.collectChildKindsText(mods, "attribute")
	uid := e.addNode(n, name, kind, recv, exported, false, decs)
	if body := n.ChildByFieldName("body"); body != nil {
		e.walkSwiftNode(body, className, uid, pending)
	}
}

func (e *tsExtractor) extractSwiftCall(n *tree_sitter.Node, className, callerUID string) {
	if callerUID == "" || n.ChildCount() == 0 {
		return
	}
	fn := n.Child(0)
	if fn == nil {
		return
	}
	line := tsStartLine(n)
	switch fn.Kind() {
	case "simple_identifier":
		e.addCall(callerUID, className, "", e.text(fn), line)
	case "navigation_expression":
		parts := strings.Split(e.text(fn), ".")
		if len(parts) >= 2 {
			method := strings.TrimSpace(parts[len(parts)-1])
			qual := strings.TrimRight(strings.TrimSpace(parts[len(parts)-2]), "?!")
			e.addCall(callerUID, className, qual, method, line)
		}
	}
}
