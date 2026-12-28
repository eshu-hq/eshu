// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build cgo

package localgraph

import (
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"
)

func (e *tsExtractor) walkJava(n *tree_sitter.Node, className, callerUID string) {
	if n == nil {
		return
	}
	switch n.Kind() {
	case "import_declaration":
		raw := strings.TrimSpace(e.text(n))
		raw = strings.TrimPrefix(raw, "import")
		raw = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "static"))
		raw = strings.TrimSuffix(strings.TrimSpace(raw), ";")
		e.addImport(raw, "", tsStartLine(n))
		return
	case "class_declaration", "interface_declaration", "enum_declaration", "record_declaration":
		e.extractJavaType(n)
		return
	case "method_declaration", "constructor_declaration":
		e.extractJavaMethod(n, className)
		return
	case "method_invocation":
		if callerUID != "" {
			name := e.text(n.ChildByFieldName("name"))
			qual := ""
			if obj := n.ChildByFieldName("object"); obj != nil && (obj.Kind() == "identifier" || obj.Kind() == "this" || obj.Kind() == "super") {
				qual = e.text(obj)
			}
			e.addCall(callerUID, className, qual, name, tsStartLine(n))
		}
	case "object_creation_expression":
		if callerUID != "" {
			if typ := n.ChildByFieldName("type"); typ != nil {
				for _, base := range splitBaseTypeNames(e.text(typ)) {
					e.addCall(callerUID, className, "", base, tsStartLine(n))
				}
			}
		}
	}

	for i := uint(0); i < n.ChildCount(); i++ {
		e.walkJava(n.Child(i), className, callerUID)
	}
}

func (e *tsExtractor) extractJavaType(n *tree_sitter.Node) {
	nameNode := n.ChildByFieldName("name")
	name := e.text(nameNode)
	if name == "" {
		return
	}
	kind := "class"
	switch n.Kind() {
	case "interface_declaration":
		kind = "interface"
	case "enum_declaration":
		kind = "type"
	}
	mods := tsFindFirstChildByKinds(n, "modifiers")
	modText := e.text(mods)
	exported := !strings.Contains(modText, "private")
	uid := e.addNodeWithStart(n, nameNode, name, kind, "", exported, false, "")

	for i := uint(0); i < n.ChildCount(); i++ {
		ch := n.Child(i)
		if ch == nil {
			continue
		}
		switch ch.Kind() {
		case "superclass", "super_interfaces", "extends_interfaces":
			raw := strings.TrimPrefix(strings.TrimPrefix(e.text(ch), "extends"), "implements")
			e.addInherits(uid, raw, tsStartLine(ch))
		}
	}
	if body := n.ChildByFieldName("body"); body != nil {
		e.walkJava(body, name, "")
	}
}

func (e *tsExtractor) extractJavaMethod(n *tree_sitter.Node, className string) {
	nameNode := n.ChildByFieldName("name")
	name := e.text(nameNode)
	if name == "" {
		return
	}
	mods := tsFindFirstChildByKinds(n, "modifiers")
	modText := e.text(mods)
	exported := !strings.Contains(modText, "private")
	decs := e.collectChildKindsText(mods, "marker_annotation", "annotation")
	isTestFn := strings.Contains(decs, "@Test")
	kind := "method"
	if className == "" {
		kind = "function"
	}
	uid := e.addNodeWithStart(n, nameNode, name, kind, className, exported, isTestFn, "")
	if body := n.ChildByFieldName("body"); body != nil {
		e.walkJava(body, className, uid)
	}
}

func (e *tsExtractor) walkKotlin(n *tree_sitter.Node, className, callerUID string) {
	if n == nil {
		return
	}
	switch n.Kind() {
	case "import_header", "import":
		raw := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(e.text(n)), "import"))
		alias := ""
		if parts := strings.Split(raw, " as "); len(parts) == 2 {
			raw = strings.TrimSpace(parts[0])
			alias = strings.TrimSpace(parts[1])
		}
		e.addImport(raw, alias, tsStartLine(n))
		return
	case "class_declaration", "object_declaration":
		e.extractKotlinType(n)
		return
	case "function_declaration":
		e.extractKotlinFunc(n, className, callerUID)
		return
	case "call_expression":
		e.extractKotlinCall(n, className, callerUID)
	}

	for i := uint(0); i < n.ChildCount(); i++ {
		e.walkKotlin(n.Child(i), className, callerUID)
	}
}

func (e *tsExtractor) extractKotlinType(n *tree_sitter.Node) {
	nameNode := n.ChildByFieldName("name")
	if nameNode == nil {
		nameNode = tsFindFirstChildByKinds(n, "type_identifier", "simple_identifier", "identifier")
	}
	name := e.text(nameNode)
	if name == "" {
		return
	}
	kind := "class"
	if n.Kind() == "object_declaration" {
		kind = "type"
	} else {
		head := e.signature(n, "")
		if strings.Contains(head, "interface ") {
			kind = "interface"
		} else if strings.Contains(head, "enum ") {
			kind = "type"
		}
	}
	mods := tsFindFirstChildByKinds(n, "modifiers")
	exported := !strings.Contains(e.text(mods), "private")
	uid := e.addNode(n, name, kind, "", exported, false, "")

	for i := uint(0); i < n.ChildCount(); i++ {
		ch := n.Child(i)
		if ch == nil {
			continue
		}
		switch ch.Kind() {
		case "delegation_specifier", "delegation_specifiers":
			e.addInherits(uid, e.text(ch), tsStartLine(ch))
		case "class_body", "enum_class_body":
			e.walkKotlin(ch, name, "")
		}
	}
}

func (e *tsExtractor) extractKotlinFunc(n *tree_sitter.Node, className, callerUID string) {
	nameNode := n.ChildByFieldName("name")
	if nameNode == nil {
		nameNode = tsFindFirstChildByKinds(n, "simple_identifier", "identifier")
	}
	name := e.text(nameNode)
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
	exported := !strings.Contains(e.text(mods), "private")
	decs := e.collectChildKindsText(mods, "annotation")
	isTestFn := strings.Contains(decs, "@Test")
	uid := e.addNode(n, name, kind, recv, exported, isTestFn, "")
	if body := tsFindFirstChildByKinds(n, "function_body"); body != nil {
		e.walkKotlin(body, className, uid)
	}
}

func (e *tsExtractor) extractKotlinCall(n *tree_sitter.Node, className, callerUID string) {
	if callerUID == "" || n.ChildCount() == 0 {
		return
	}
	target := n.Child(0)
	if target == nil {
		return
	}
	line := tsStartLine(n)
	switch target.Kind() {
	case "simple_identifier", "identifier":
		e.addCall(callerUID, className, "", e.text(target), line)
	case "navigation_expression":
		if recv := target.NamedChild(0); recv != nil && recv.Kind() == "super_expression" {
			if member := target.NamedChild(target.NamedChildCount() - 1); member != nil && member != recv {
				method := strings.TrimPrefix(strings.TrimSpace(e.text(member)), ".")
				baseHint := ""
				if ut := tsFindFirstChildByKinds(recv, "user_type", "type_identifier"); ut != nil {
					baseHint = strings.TrimSpace(e.text(ut))
					if idx := strings.LastIndex(baseHint, "."); idx >= 0 {
						baseHint = strings.TrimSpace(baseHint[idx+1:])
					}
				}
				e.addSuperCall(callerUID, className, "super", baseHint, method, line)
				return
			}
		}
		parts := strings.Split(e.text(target), ".")
		if len(parts) >= 2 {
			method := strings.TrimSpace(parts[len(parts)-1])
			qual := strings.TrimSuffix(strings.TrimSpace(parts[len(parts)-2]), "?")
			e.addCall(callerUID, className, qual, method, line)
		}
	}
}

func (e *tsExtractor) walkPHP(n *tree_sitter.Node, className, callerUID string) {
	if n == nil {
		return
	}
	switch n.Kind() {
	case "namespace_use_declaration":
		e.extractPHPImports(n)
		return
	case "class_declaration", "interface_declaration", "trait_declaration", "enum_declaration":
		e.extractPHPType(n)
		return
	case "function_definition", "method_declaration":
		e.extractPHPFunc(n, className, callerUID)
		return
	case "function_call_expression":
		if callerUID != "" {
			fn := e.text(n.ChildByFieldName("function"))
			if idx := strings.LastIndex(fn, `\`); idx >= 0 {
				fn = fn[idx+1:]
			}
			e.addCall(callerUID, className, "", fn, tsStartLine(n))
		}
	case "member_call_expression", "nullsafe_member_call_expression":
		if callerUID != "" {
			name := e.text(n.ChildByFieldName("name"))
			obj := strings.TrimPrefix(e.text(n.ChildByFieldName("object")), "$")
			e.addCall(callerUID, className, obj, name, tsStartLine(n))
		}
	case "scoped_call_expression":
		if callerUID != "" {
			name := e.text(n.ChildByFieldName("name"))
			scope := e.text(n.ChildByFieldName("scope"))
			e.addCall(callerUID, className, scope, name, tsStartLine(n))
		}
	}

	for i := uint(0); i < n.ChildCount(); i++ {
		e.walkPHP(n.Child(i), className, callerUID)
	}
}

func (e *tsExtractor) extractPHPImports(n *tree_sitter.Node) {
	line := tsStartLine(n)
	for i := uint(0); i < n.ChildCount(); i++ {
		ch := n.Child(i)
		if ch == nil || ch.Kind() != "namespace_use_clause" {
			continue
		}
		raw := strings.TrimSpace(e.text(ch))
		alias := ""
		if parts := strings.Split(raw, " as "); len(parts) == 2 {
			raw = strings.TrimSpace(parts[0])
			alias = strings.TrimSpace(parts[1])
		}
		e.addImport(raw, alias, line)
	}
}

func (e *tsExtractor) extractPHPType(n *tree_sitter.Node) {
	nameNode := n.ChildByFieldName("name")
	name := e.text(nameNode)
	if name == "" {
		return
	}
	kind := "class"
	switch n.Kind() {
	case "interface_declaration", "trait_declaration":
		kind = "interface"
	case "enum_declaration":
		kind = "type"
	}
	decs := e.collectChildKindsText(n, "attribute_list")
	uid := e.addNodeWithStart(n, nameNode, name, kind, "", true, false, decs)

	for i := uint(0); i < n.ChildCount(); i++ {
		ch := n.Child(i)
		if ch == nil {
			continue
		}
		switch ch.Kind() {
		case "base_clause", "class_interface_clause":
			raw := strings.TrimPrefix(strings.TrimPrefix(e.text(ch), "extends"), "implements")
			e.addInherits(uid, raw, tsStartLine(ch))
		}
	}
	if body := n.ChildByFieldName("body"); body != nil {
		e.walkPHP(body, name, "")
	}
}

func (e *tsExtractor) extractPHPFunc(n *tree_sitter.Node, className, callerUID string) {
	nameNode := n.ChildByFieldName("name")
	name := e.text(nameNode)
	if name == "" {
		return
	}
	kind := "function"
	recv := ""
	if n.Kind() == "method_declaration" && className != "" && callerUID == "" {
		kind = "method"
		recv = className
	}
	vis := e.text(tsFindFirstChildByKinds(n, "visibility_modifier"))
	exported := vis != "private" && !strings.HasPrefix(name, "_")
	decs := e.collectChildKindsText(n, "attribute_list")
	uid := e.addNodeWithStart(n, nameNode, name, kind, recv, exported, false, decs)
	if body := n.ChildByFieldName("body"); body != nil {
		e.walkPHP(body, className, uid)
	}
}
