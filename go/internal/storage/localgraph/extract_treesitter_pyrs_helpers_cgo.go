// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build cgo

package localgraph

import (
	"maps"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"
)

type rustPendingImpl struct {
	targetType string
	traitName  string
	line       int
}

type rustPendingModCall struct {
	rawPath string
	line    int
}

type rustPendingParentImport struct {
	modPath string
	alias   string
	line    int
}

type rustWalkState struct {
	inlineMods           map[string]bool
	importQuals          map[string]bool
	pendingImpls         []rustPendingImpl
	pendingModCalls      []rustPendingModCall
	pendingParentImports []rustPendingParentImport
}

func (e *tsExtractor) rustAddImport(state *rustWalkState, importPath, qualifier string, line int) {
	importPath = strings.TrimSpace(strings.Trim(importPath, `"'<>`))
	if importPath == "" {
		return
	}
	if qualifier == "" {
		qualifier = defaultLexicalImportAlias(importPath)
	}
	e.addImport(importPath, qualifier, line)
	if state != nil && qualifier != "" {
		state.importQuals[qualifier] = true
	}
}

func isRustRootModKeyword(path string) bool {
	trimmed := strings.Trim(strings.TrimSpace(path), ":")
	if trimmed == "" {
		return true
	}
	for seg := range strings.SplitSeq(trimmed, "::") {
		seg = strings.TrimSpace(seg)
		if seg != "" && seg != "crate" && seg != "self" && seg != "super" {
			return false
		}
	}
	return true
}

func rustParentModulePath(full string) string {
	idx := strings.LastIndex(full, "::")
	if idx <= 0 {
		return ""
	}
	parent := strings.TrimSuffix(strings.TrimSpace(full[:idx]), "::")
	if isRustRootModKeyword(parent) {
		return ""
	}
	return parent
}

func isRustModulePath(rawPath string) bool {
	trimmed := strings.TrimPrefix(strings.TrimSpace(rawPath), "::")
	if trimmed == "" || isRustRootModKeyword(trimmed) {
		return false
	}
	for seg := range strings.SplitSeq(trimmed, "::") {
		seg = strings.TrimSpace(seg)
		seg = strings.TrimPrefix(seg, "r#")
		if seg == "" || strings.ContainsAny(seg, "<>()[] ") {
			return false
		}
		c := seg[0]
		if (c < 'a' || c > 'z') && c != '_' {
			return false
		}
	}
	return true
}

func (e *tsExtractor) findRustSameFileTypeUID(targetType string) string {
	for _, node := range e.out.Nodes {
		if node.Name != targetType {
			continue
		}
		switch node.Kind {
		case "struct", "type", "class":
			return node.UID
		}
	}
	return ""
}

func rustAliasUsedAsModPrefix(pendingModCalls []rustPendingModCall, alias string) bool {
	if alias == "" {
		return false
	}
	prefix := alias + "::"
	for _, mc := range pendingModCalls {
		if mc.rawPath == alias || strings.HasPrefix(mc.rawPath, prefix) {
			return true
		}
	}
	return false
}

func (e *tsExtractor) finalizeRustWalk(state *rustWalkState) {
	if state == nil {
		return
	}
	for _, impl := range state.pendingImpls {
		sourceUID := e.findRustSameFileTypeUID(impl.targetType)
		if sourceUID == "" {
			sourceUID = fileModuleUID(e.out.Path)
		}
		e.addInherits(sourceUID, impl.traitName, impl.line)
	}
	for _, pi := range state.pendingParentImports {
		if rustAliasUsedAsModPrefix(state.pendingModCalls, pi.alias) {
			continue
		}
		e.rustAddImport(state, pi.modPath, pi.alias, pi.line)
	}
	for _, mc := range state.pendingModCalls {
		checkPath := strings.TrimPrefix(mc.rawPath, "self::")
		firstSeg, _, _ := strings.Cut(checkPath, "::")
		if state.inlineMods[firstSeg] || state.importQuals[mc.rawPath] {
			continue
		}
		e.rustAddImport(state, mc.rawPath, mc.rawPath, mc.line)
	}
}

func cloneStringSet(src map[string]bool) map[string]bool {
	out := make(map[string]bool, len(src))
	maps.Copy(out, src)
	return out
}

func sameTSSpan(a, b *tree_sitter.Node) bool {
	if a == nil || b == nil {
		return false
	}
	return a.StartByte() == b.StartByte() && a.EndByte() == b.EndByte() && a.Kind() == b.Kind()
}

func (e *tsExtractor) walkRubyNode(n *tree_sitter.Node, className, callerUID string, locals map[string]bool) {
	if n == nil {
		return
	}
	switch n.Kind() {
	case "class", "module":
		name := e.text(n.ChildByFieldName("name"))
		if name == "" {
			return
		}
		uid := e.addNode(n, name, n.Kind(), "", true, false, "")
		if super := n.ChildByFieldName("superclass"); super != nil {
			e.addInherits(uid, strings.TrimPrefix(e.text(super), "<"), tsStartLine(super))
		}
		if body := n.ChildByFieldName("body"); body != nil {
			e.walkRubyNode(body, name, "", nil)
		}
		return
	case "method", "singleton_method":
		name := e.text(n.ChildByFieldName("name"))
		if name == "" {
			return
		}
		kind := "function"
		recv := ""
		if className != "" && callerUID == "" {
			kind = "method"
			recv = className
		}
		uid := e.addNode(n, name, kind, recv, !strings.HasPrefix(name, "_"), false, "")
		methodLocals := make(map[string]bool)
		if params := n.ChildByFieldName("parameters"); params != nil {
			e.collectRubyParamsAndWalkDefaults(params, className, uid, methodLocals)
		}
		if body := n.ChildByFieldName("body"); body != nil {
			e.walkRubyNode(body, className, uid, methodLocals)
		}
		return
	case "do_block", "block", "lambda":
		blockLocals := cloneStringSet(locals)
		params := n.ChildByFieldName("parameters")
		if params != nil {
			e.collectRubyParamsAndWalkDefaults(params, className, callerUID, blockLocals)
		}
		for i := uint(0); i < n.ChildCount(); i++ {
			ch := n.Child(i)
			if ch == nil || sameTSSpan(ch, params) {
				continue
			}
			e.walkRubyNode(ch, className, callerUID, blockLocals)
		}
		return
	case "assignment", "operator_assignment":
		left := n.ChildByFieldName("left")
		right := n.ChildByFieldName("right")
		e.collectRubyAssignTargets(left, className, callerUID, locals)
		e.walkRubyNode(right, className, callerUID, locals)
		return
	case "for":
		pattern := n.ChildByFieldName("pattern")
		value := n.ChildByFieldName("value")
		body := n.ChildByFieldName("body")
		e.walkRubyNode(value, className, callerUID, locals)
		e.collectRubyAssignTargets(pattern, className, callerUID, locals)
		e.walkRubyNode(body, className, callerUID, locals)
		return
	case "rescue":
		for i := uint(0); i < n.ChildCount(); i++ {
			ch := n.Child(i)
			if ch == nil {
				continue
			}
			if ch.Kind() == "exception_variable" {
				e.collectRubyExceptionVar(ch, locals)
				continue
			}
			e.walkRubyNode(ch, className, callerUID, locals)
		}
		return
	case "call":
		if e.extractRubyCall(n, className, callerUID) {
			return
		}
		e.walkRubyCallChildren(n, className, callerUID, locals)
		return
	case "identifier":
		if callerUID != "" {
			name := e.text(n)
			if name != "" && !locals[name] {
				e.addCall(callerUID, className, "", name, tsStartLine(n))
			}
		}
		return
	case "simple_symbol", "hash_key_symbol", "bare_symbol", "delimited_symbol", "alias", "undef", "comment":
		return
	}

	for i := uint(0); i < n.ChildCount(); i++ {
		e.walkRubyNode(n.Child(i), className, callerUID, locals)
	}
}

func (e *tsExtractor) walkRubyCallChildren(n *tree_sitter.Node, className, callerUID string, locals map[string]bool) {
	methodNode := n.ChildByFieldName("method")
	for i := uint(0); i < n.ChildCount(); i++ {
		ch := n.Child(i)
		if ch == nil || sameTSSpan(ch, methodNode) {
			continue
		}
		e.walkRubyNode(ch, className, callerUID, locals)
	}
}

func (e *tsExtractor) collectRubyParamsAndWalkDefaults(
	params *tree_sitter.Node,
	className, callerUID string,
	locals map[string]bool,
) {
	if params == nil {
		return
	}
	for i := uint(0); i < params.ChildCount(); i++ {
		e.collectRubyParamNode(params.Child(i), className, callerUID, locals)
	}
}

func (e *tsExtractor) collectRubyParamNode(
	n *tree_sitter.Node,
	className, callerUID string,
	locals map[string]bool,
) {
	if n == nil || !n.IsNamed() {
		return
	}
	switch n.Kind() {
	case "identifier":
		if name := e.text(n); name != "" && locals != nil {
			locals[name] = true
		}
	case "optional_parameter", "keyword_parameter":
		if nameNode := n.ChildByFieldName("name"); nameNode != nil {
			if name := e.text(nameNode); name != "" && locals != nil {
				locals[name] = true
			}
		}
		if val := n.ChildByFieldName("value"); val != nil {
			e.walkRubyNode(val, className, callerUID, locals)
		}
	case "splat_parameter", "hash_splat_parameter", "block_parameter":
		if nameNode := n.ChildByFieldName("name"); nameNode != nil {
			if name := e.text(nameNode); name != "" && locals != nil {
				locals[name] = true
			}
		}
	case "destructured_parameter", "block_parameters", "lambda_parameters", "method_parameters":
		for i := uint(0); i < n.ChildCount(); i++ {
			e.collectRubyParamNode(n.Child(i), className, callerUID, locals)
		}
	}
}

func (e *tsExtractor) collectRubyAssignTargets(
	n *tree_sitter.Node,
	className, callerUID string,
	locals map[string]bool,
) {
	if n == nil {
		return
	}
	switch n.Kind() {
	case "identifier":
		if name := e.text(n); name != "" && locals != nil {
			locals[name] = true
		}
	case "left_assignment_list", "destructured_left_assignment", "rest_assignment":
		for i := uint(0); i < n.ChildCount(); i++ {
			e.collectRubyAssignTargets(n.Child(i), className, callerUID, locals)
		}
	default:
		// Attribute or index LHS (e.g. obj.attr = val, arr[idx] = val): not a local binding.
		e.walkRubyNode(n, className, callerUID, locals)
	}
}

func (e *tsExtractor) collectRubyExceptionVar(n *tree_sitter.Node, locals map[string]bool) {
	if n == nil || locals == nil {
		return
	}
	if n.Kind() == "identifier" {
		if name := e.text(n); name != "" {
			locals[name] = true
		}
		return
	}
	for i := uint(0); i < n.ChildCount(); i++ {
		e.collectRubyExceptionVar(n.Child(i), locals)
	}
}
