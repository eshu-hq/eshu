// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build cgo

package localgraph

import (
	"strings"
	"unicode"
	"unicode/utf8"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"
)

type jstsWalkState struct {
	exportedNames map[string]bool
	topLevelUIDs  map[string]bool
	importAliases map[string]string
}

func (s *jstsWalkState) recordImportAlias(alias, orig string) {
	alias, orig = strings.TrimSpace(alias), strings.TrimSpace(orig)
	if s == nil || alias == "" || orig == "" || alias == orig {
		return
	}
	if s.importAliases == nil {
		s.importAliases = make(map[string]string)
	}
	if prev, ok := s.importAliases[alias]; ok && prev != orig {
		s.importAliases[alias] = ""
		return
	}
	s.importAliases[alias] = orig
}

func (s *jstsWalkState) resolveImportCtor(ctorName string) (string, string) {
	if s != nil && s.importAliases[ctorName] != "" {
		return ctorName, s.importAliases[ctorName]
	}
	return "", ctorName
}

func (s *jstsWalkState) recordTopLevelUID(uid string) {
	if s == nil || uid == "" {
		return
	}
	if s.topLevelUIDs == nil {
		s.topLevelUIDs = make(map[string]bool)
	}
	s.topLevelUIDs[uid] = true
}

func (s *jstsWalkState) markExported(name string) {
	name = strings.TrimSpace(name)
	if name == "" || isJSTSLiteralOrKeyword(name) {
		return
	}
	s.exportedNames[name] = true
}

func (e *tsExtractor) propagateJSTSExports(state *jstsWalkState) {
	if state == nil || len(state.exportedNames) == 0 {
		return
	}
	for i := range e.out.Nodes {
		if e.out.Nodes[i].Receiver == "" && state.topLevelUIDs[e.out.Nodes[i].UID] && state.exportedNames[e.out.Nodes[i].Name] {
			e.out.Nodes[i].Exported = true
		}
	}
}

func isJSTSLiteralOrKeyword(name string) bool {
	switch name {
	case "", "true", "false", "null", "undefined", "this", "super", "NaN", "Infinity":
		return true
	default:
		return false
	}
}

func isUpperInitial(s string) bool {
	r, _ := utf8.DecodeRuneInString(s)
	return r != utf8.RuneError && unicode.IsUpper(r)
}

func (e *tsExtractor) jstsEffectiveCaller(callerUID string) string {
	if callerUID != "" {
		return callerUID
	}
	return fileModuleUID(e.out.Path)
}

func (e *tsExtractor) jstsMemberQualifier(obj *tree_sitter.Node, receiver string) string {
	if obj == nil {
		return ""
	}
	switch obj.Kind() {
	case "this":
		return receiver
	case "identifier", "super":
		return e.text(obj)
	case "member_expression":
		if objProp := obj.ChildByFieldName("property"); objProp != nil {
			return e.text(objProp)
		}
	case "new_expression":
		if ctor := obj.ChildByFieldName("constructor"); ctor != nil {
			if ctor.Kind() == "identifier" {
				return e.text(ctor)
			}
			if ctor.Kind() == "member_expression" {
				if prop := ctor.ChildByFieldName("property"); prop != nil {
					return e.text(prop)
				}
			}
		}
	}
	return "*"
}

func (e *tsExtractor) jstsPropertyName(n *tree_sitter.Node) string {
	return strings.TrimSpace(strings.Trim(e.text(n), "\"'`"))
}

func jstsIsDefaultExport(n *tree_sitter.Node) bool {
	if n == nil {
		return false
	}
	for i := uint(0); i < n.ChildCount(); i++ {
		if ch := n.Child(i); ch != nil && ch.Kind() == "default" {
			return true
		}
	}
	return false
}

func (e *tsExtractor) jstsDeclName(n *tree_sitter.Node) string {
	if n == nil {
		return ""
	}
	nameNode := n.ChildByFieldName("name")
	if nameNode == nil {
		nameNode = tsFindFirstChildByKinds(n, "type_identifier", "identifier")
	}
	return strings.TrimSpace(e.text(nameNode))
}

func (e *tsExtractor) addJSTSMemberRef(expr *tree_sitter.Node, receiver, effectiveCaller string) {
	if expr == nil {
		return
	}
	prop := expr.ChildByFieldName("property")
	if prop == nil {
		return
	}
	qual := e.jstsMemberQualifier(expr.ChildByFieldName("object"), receiver)
	e.addReference(effectiveCaller, qual, e.text(prop), tsStartLine(expr))
}

func (e *tsExtractor) extractJSTSJSXElement(n *tree_sitter.Node, receiver, callerUID string) {
	nameNode := n.ChildByFieldName("name")
	if nameNode == nil {
		return
	}
	effectiveCaller := e.jstsEffectiveCaller(callerUID)
	line := tsStartLine(nameNode)

	switch nameNode.Kind() {
	case "identifier":
		name := e.text(nameNode)
		if isUpperInitial(name) {
			e.addReference(effectiveCaller, "", name, line)
		}
	case "member_expression":
		prop := nameNode.ChildByFieldName("property")
		obj := nameNode.ChildByFieldName("object")
		if prop != nil {
			qual := e.jstsMemberQualifier(obj, receiver)
			e.addReference(effectiveCaller, qual, e.text(prop), line)
		}
		cur := obj
		for cur != nil && cur.Kind() == "member_expression" {
			cur = cur.ChildByFieldName("object")
		}
		if cur != nil && cur.Kind() == "identifier" {
			rootObj := e.text(cur)
			if isUpperInitial(rootObj) {
				e.addReference(effectiveCaller, "", rootObj, line)
			}
		}
	}
}

func (e *tsExtractor) extractJSTSJSXExpression(n *tree_sitter.Node, receiver, callerUID string) {
	effectiveCaller := e.jstsEffectiveCaller(callerUID)
	for i := uint(0); i < n.NamedChildCount(); i++ {
		expr := n.NamedChild(i)
		if expr == nil {
			continue
		}
		switch expr.Kind() {
		case "identifier":
			name := e.text(expr)
			if !isJSTSLiteralOrKeyword(name) {
				e.addReference(effectiveCaller, "", name, tsStartLine(expr))
			}
		case "member_expression":
			e.addJSTSMemberRef(expr, receiver, effectiveCaller)
		case "object":
			e.extractJSTSObjectValueRefs(expr, receiver, effectiveCaller)
		}
	}
}

func (e *tsExtractor) extractJSTSObjectValueRefs(obj *tree_sitter.Node, receiver, effectiveCaller string) {
	for i := uint(0); i < obj.NamedChildCount(); i++ {
		ch := obj.NamedChild(i)
		if ch == nil {
			continue
		}
		switch ch.Kind() {
		case "shorthand_property_identifier":
			name := e.text(ch)
			if !isJSTSLiteralOrKeyword(name) {
				e.addReference(effectiveCaller, "", name, tsStartLine(ch))
			}
		case "pair":
			val := ch.ChildByFieldName("value")
			if val == nil {
				continue
			}
			switch val.Kind() {
			case "identifier":
				name := e.text(val)
				if !isJSTSLiteralOrKeyword(name) {
					e.addReference(effectiveCaller, "", name, tsStartLine(val))
				}
			case "member_expression":
				e.addJSTSMemberRef(val, receiver, effectiveCaller)
			}
		}
	}
}

func (e *tsExtractor) extractJSTSCallArgRefs(args *tree_sitter.Node, receiver, effectiveCaller string) {
	if args == nil {
		return
	}
	for i := uint(0); i < args.NamedChildCount(); i++ {
		arg := args.NamedChild(i)
		if arg == nil {
			continue
		}
		switch arg.Kind() {
		case "identifier":
			name := e.text(arg)
			if !isJSTSLiteralOrKeyword(name) {
				e.addReference(effectiveCaller, "", name, tsStartLine(arg))
			}
		case "member_expression":
			e.addJSTSMemberRef(arg, receiver, effectiveCaller)
		}
	}
}

func (e *tsExtractor) extractJSTSBindTargetRef(obj *tree_sitter.Node, receiver, effectiveCaller string, line int) {
	if obj == nil {
		return
	}
	switch obj.Kind() {
	case "identifier":
		name := e.text(obj)
		if !isJSTSLiteralOrKeyword(name) {
			e.addReference(effectiveCaller, "", name, line)
		}
	case "member_expression":
		prop := obj.ChildByFieldName("property")
		if prop != nil {
			qual := e.jstsMemberQualifier(obj.ChildByFieldName("object"), receiver)
			e.addReference(effectiveCaller, qual, e.text(prop), line)
		}
	}
}

func (e *tsExtractor) collectJSTSWrappedExportNames(call *tree_sitter.Node, state *jstsWalkState) {
	for cur := call; cur != nil && cur.Kind() == "call_expression"; cur = cur.ChildByFieldName("function") {
		args := cur.ChildByFieldName("arguments")
		if args == nil {
			continue
		}
		for i := uint(0); i < args.NamedChildCount(); i++ {
			arg := args.NamedChild(i)
			if arg != nil && arg.Kind() == "identifier" {
				state.markExported(e.text(arg))
			}
		}
	}
}

func (e *tsExtractor) extractJSTSExportValue(val *tree_sitter.Node, receiver, callerUID, decs string, state *jstsWalkState) {
	if val == nil || val.Kind() == "decorator" {
		return
	}
	fileUID := fileModuleUID(e.out.Path)
	exportCaller := e.jstsEffectiveCaller(callerUID)

	switch val.Kind() {
	case "identifier":
		name := e.text(val)
		if !isJSTSLiteralOrKeyword(name) {
			state.markExported(name)
			e.addReference(fileUID, "", name, tsStartLine(val))
		}
	case "function_declaration", "generator_function_declaration", "function_expression", "generator_function":
		if name := e.jstsDeclName(val); name != "" {
			uid := e.addNode(val, name, "function", "", true, false, "")
			e.addReference(fileUID, "", name, tsStartLine(val))
			if body := val.ChildByFieldName("body"); body != nil {
				e.walkJSTSNode(body, receiver, uid, false, state)
			}
			return
		}
		e.walkJSTSNode(val, receiver, exportCaller, false, state)
	case "class", "class_declaration", "abstract_class_declaration":
		if name := e.jstsDeclName(val); name != "" {
			e.extractJSTSClass(val, true, decs, true, state)
			e.addReference(fileUID, "", name, tsStartLine(val))
			return
		}
		e.walkJSTSNode(val, receiver, exportCaller, false, state)
	case "call_expression":
		e.collectJSTSWrappedExportNames(val, state)
		e.walkJSTSNode(val, receiver, exportCaller, false, state)
	default:
		e.walkJSTSNode(val, receiver, exportCaller, false, state)
	}
}

func (e *tsExtractor) isJSTSModuleExports(n *tree_sitter.Node) bool {
	if n == nil || n.Kind() != "member_expression" {
		return false
	}
	obj := n.ChildByFieldName("object")
	prop := n.ChildByFieldName("property")
	return obj != nil && prop != nil &&
		obj.Kind() == "identifier" && e.text(obj) == "module" &&
		e.text(prop) == "exports"
}

func (e *tsExtractor) tryExtractJSTSCommonJSExport(n *tree_sitter.Node, receiver string, state *jstsWalkState) bool {
	left := n.ChildByFieldName("left")
	right := n.ChildByFieldName("right")
	if left == nil || right == nil || left.Kind() != "member_expression" {
		return false
	}

	isDirect := e.isJSTSModuleExports(left)
	exportName := ""
	if !isDirect {
		obj := left.ChildByFieldName("object")
		prop := left.ChildByFieldName("property")
		if obj == nil || prop == nil {
			return false
		}
		isExportsProp := obj.Kind() == "identifier" && e.text(obj) == "exports"
		if !isExportsProp && !e.isJSTSModuleExports(obj) {
			return false
		}
		exportName = e.jstsPropertyName(prop)
		if exportName == "" {
			return false
		}
	}

	fileUID := fileModuleUID(e.out.Path)
	if isDirect {
		e.extractJSTSCommonJSDirectValue(right, receiver, fileUID, state)
		return true
	}

	switch right.Kind() {
	case "function_expression", "arrow_function", "generator_function":
		uid := e.addNode(n, exportName, "function", "", true, false, "")
		e.addReference(fileUID, "", exportName, tsStartLine(n))
		if body := right.ChildByFieldName("body"); body != nil {
			e.walkJSTSNode(body, "", uid, false, state)
		}
	case "object":
		e.extractJSTSCommonJSObject(right, state)
	case "identifier":
		ident := e.text(right)
		if !isJSTSLiteralOrKeyword(ident) {
			state.markExported(ident)
			e.addReference(fileUID, "", ident, tsStartLine(right))
		}
	case "member_expression":
		e.addJSTSMemberRef(right, receiver, fileUID)
		e.walkJSTSNode(right, receiver, fileUID, false, state)
	default:
		e.walkJSTSNode(right, receiver, fileUID, false, state)
	}
	return true
}

func (e *tsExtractor) extractJSTSCommonJSDirectValue(right *tree_sitter.Node, receiver, fileUID string, state *jstsWalkState) {
	switch right.Kind() {
	case "object":
		e.extractJSTSCommonJSObject(right, state)
	case "function_expression", "generator_function", "arrow_function":
		if name := e.jstsDeclName(right); name != "" {
			uid := e.addNode(right, name, "function", "", true, false, "")
			e.addReference(fileUID, "", name, tsStartLine(right))
			if body := right.ChildByFieldName("body"); body != nil {
				e.walkJSTSNode(body, "", uid, false, state)
			}
			return
		}
		e.walkJSTSNode(right, receiver, fileUID, false, state)
	case "class", "class_declaration", "abstract_class_declaration":
		if name := e.jstsDeclName(right); name != "" {
			e.extractJSTSClass(right, true, "", true, state)
			e.addReference(fileUID, "", name, tsStartLine(right))
			return
		}
		e.walkJSTSNode(right, receiver, fileUID, false, state)
	case "identifier":
		ident := e.text(right)
		if !isJSTSLiteralOrKeyword(ident) {
			state.markExported(ident)
			e.addReference(fileUID, "", ident, tsStartLine(right))
		}
	case "member_expression":
		e.addJSTSMemberRef(right, receiver, fileUID)
		e.walkJSTSNode(right, receiver, fileUID, false, state)
	default:
		e.walkJSTSNode(right, receiver, fileUID, false, state)
	}
}

func (e *tsExtractor) extractJSTSCommonJSObject(obj *tree_sitter.Node, state *jstsWalkState) {
	fileUID := fileModuleUID(e.out.Path)
	for i := uint(0); i < obj.NamedChildCount(); i++ {
		ch := obj.NamedChild(i)
		if ch == nil {
			continue
		}
		switch ch.Kind() {
		case "pair":
			keyName := e.jstsPropertyName(ch.ChildByFieldName("key"))
			val := ch.ChildByFieldName("value")
			if val == nil {
				continue
			}
			switch val.Kind() {
			case "function_expression", "arrow_function", "generator_function":
				if keyName != "" {
					uid := e.addNode(ch, keyName, "function", "", true, false, "")
					e.addReference(fileUID, "", keyName, tsStartLine(ch))
					if body := val.ChildByFieldName("body"); body != nil {
						e.walkJSTSNode(body, "", uid, false, state)
					}
					continue
				}
				e.walkJSTSNode(val, "", fileUID, false, state)
			case "object":
				e.extractJSTSCommonJSObject(val, state)
			case "identifier":
				ident := e.text(val)
				if !isJSTSLiteralOrKeyword(ident) {
					state.markExported(ident)
					e.addReference(fileUID, "", ident, tsStartLine(val))
				}
			case "member_expression":
				e.addJSTSMemberRef(val, "", fileUID)
				e.walkJSTSNode(val, "", fileUID, false, state)
			default:
				e.walkJSTSNode(val, "", fileUID, false, state)
			}
		case "method_definition":
			name := e.jstsPropertyName(ch.ChildByFieldName("name"))
			if name != "" {
				uid := e.addNode(ch, name, "function", "", true, false, "")
				e.addReference(fileUID, "", name, tsStartLine(ch))
				if body := ch.ChildByFieldName("body"); body != nil {
					e.walkJSTSNode(body, "", uid, false, state)
				}
			}
		case "shorthand_property_identifier":
			ident := e.text(ch)
			if !isJSTSLiteralOrKeyword(ident) {
				state.markExported(ident)
				e.addReference(fileUID, "", ident, tsStartLine(ch))
			}
		default:
			e.walkJSTSNode(ch, "", fileUID, false, state)
		}
	}
}
