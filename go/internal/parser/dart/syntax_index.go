// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dart

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	fpcontract "github.com/eshu-hq/eshu-sdk/parsercontract/fingerprint"
	"github.com/eshu-hq/eshu/go/internal/parser/fingerprint"
	"github.com/eshu-hq/eshu/go/internal/parser/shared"
	tree_sitter "github.com/tree-sitter/go-tree-sitter"
)

type dartTypeSpan struct {
	name      string
	extends   string
	startLine int
	endLine   int
}

type dartFunctionSpan struct {
	name         string
	classContext string
	decorators   []string
	source       string
	startLine    int
	endLine      int
	// Fingerprint keys for the #6833 code-divergence report (exact-only
	// tier), computed while the tree is live. fingerprinted is false when
	// the body was skipped (below floor, error graph, or no body).
	fpExact       string
	fpRenamed     string
	fpSketch      string
	fpTokens      int
	fingerprinted bool
	complexity    int
	isFactory     bool
}

type dartNamedSpan struct {
	name       string
	importType string
	line       int
}

type dartSyntaxIndex struct {
	types     []dartTypeSpan
	functions []dartFunctionSpan
	variables []dartNamedSpan
	imports   []dartNamedSpan
	calls     []dartCallSite
	// fpStats/fpHasError carry the #6833 code-divergence fingerprint
	// state (exact-only tier) through the collect walk, whose nodes are
	// only live during the walk because dartSourceAndSyntax closes the
	// tree before returning.
	fpStats    *fpcontract.Stats
	fpHasError bool
}

func dartSourceAndSyntax(path string, parser *tree_sitter.Parser) ([]byte, dartSyntaxIndex, error) {
	source, err := shared.ReadSource(path)
	if err != nil {
		return nil, dartSyntaxIndex{}, err
	}
	if parser == nil {
		return nil, dartSyntaxIndex{}, fmt.Errorf("parse dart tree: nil parser")
	}
	tree := parser.Parse(source, nil)
	if tree == nil {
		return nil, dartSyntaxIndex{}, fmt.Errorf("parse dart tree: parser returned nil tree")
	}
	defer tree.Close()

	root := tree.RootNode()
	index := dartSyntaxIndex{
		fpStats:    &fpcontract.Stats{},
		fpHasError: root.HasError(),
	}
	lines := strings.Split(string(source), "\n")
	// One TreeCursor is created here and reused for the entire traversal
	// (GotoFirstChild/GotoNextSibling/GotoParent), so collect allocates a single
	// cgo cursor total instead of one node.Walk() plus a NamedChildren []Node
	// materialization at every node (#5332 mechanism, applied to the merged
	// #5350 pass).
	cursor := root.Walk()
	defer cursor.Close()
	index.collect(cursor, source, lines, dartTypeSpan{}, false)
	return source, index, nil
}

// collect walks the Dart syntax tree once, populating both the declaration
// buckets (imports, types, functions, variables) and i.calls. Call-site
// detection is folded into this single traversal (#5350) rather than run as a
// separate second full tree walk: for each named child, a dartCallChain
// observes the child (emitting a call site when a chain closes) BEFORE collect
// recurses into it, so i.calls order matches a pre-order full-tree walk and
// stays byte-identical to the frozen oracle (TestDartCallSitesMatchOracle).
//
// callsOnly suppresses the declaration switch for a subtree while still running
// call detection. It is set true for the CHILDREN of a signature node
// (method/constructor/function) so their default-value and
// parameter-annotation call sites are still extracted while the declaration
// switch stays inert in that subtree. This faithfully preserves collect's
// original signature early-return pruning (the pre-fold code did not descend
// into signatures at all). It is correctness-by-construction defense, not a
// guard against a live failure: no valid-Dart grammar shape places a
// declaration-switch node inside a signature's formal_parameter_list — param
// names are bare identifiers under formal_parameter, default values are sibling
// expressions, and function-typed params nest another formal_parameter_list
// rather than a function_signature — so a plain fall-through (callsOnly removed)
// happens to emit nothing spurious on today's grammar. Keeping callsOnly guards
// against future grammar drift and keeps the declaration/call split explicit.
// The signature node's own declaration is extracted before the flag is set, so
// nothing is dropped; function bodies are siblings of the signature (reached
// from the parent frame with callsOnly unchanged), so local-function extraction
// inside bodies is untouched.
//
// cursor is shared across the whole traversal and MUST be positioned at the
// node being collected on entry; collect leaves it at that same node on return
// (GotoFirstChild/GotoNextSibling to visit children, GotoParent to restore).
// Anonymous token children (punctuation, keywords) are skipped via IsNamed() so
// the visitation set and emission order stay identical to a NamedChildren walk.
func (i *dartSyntaxIndex) collect(cursor *tree_sitter.TreeCursor, source []byte, lines []string, scope dartTypeSpan, callsOnly bool) {
	node := cursor.Node()
	if node == nil {
		return
	}

	nextScope, nextCallsOnly := scope, callsOnly
	if !callsOnly {
		switch node.Kind() {
		case "library_import":
			if imported := dartQuotedURI(shared.NodeText(node, source)); imported != "" {
				i.imports = append(i.imports, dartNamedSpan{
					name:       imported,
					importType: "import",
					line:       shared.NodeLine(node),
				})
			}
		case "library_export":
			if imported := dartQuotedURI(shared.NodeText(node, source)); imported != "" {
				i.imports = append(i.imports, dartNamedSpan{
					name:       imported,
					importType: "export",
					line:       shared.NodeLine(node),
				})
			}
		case "class_definition", "mixin_declaration", "enum_declaration", "extension_declaration", "extension_type_declaration":
			if typ := dartTypeFromNode(node, source); typ.name != "" {
				nextScope = typ
				i.types = append(i.types, typ)
			}
		case "method_signature":
			if fn := i.dartFunctionFromNode(node, source, lines, scope); fn.name != "" {
				i.functions = append(i.functions, fn)
			}
			// Calls-only descent into the signature subtree: the pre-#5350
			// two-pass code returned here, dropping default-value and
			// parameter-annotation call sites; those are now recovered without
			// re-running the declaration switch on parameter nodes.
			nextCallsOnly = true
		case "constructor_signature", "constant_constructor_signature", "factory_constructor_signature", "redirecting_factory_constructor_signature":
			// The dartParentKind guard is belt-and-suspenders: a signature
			// nested in a method_signature is already reached in calls-only
			// mode (its parent set the flag), so this switch is skipped for it.
			if dartParentKind(node) != "method_signature" {
				if fn := i.dartFunctionFromNode(node, source, lines, scope); fn.name != "" {
					i.functions = append(i.functions, fn)
				}
				nextCallsOnly = true
			}
		case "function_signature":
			if dartParentKind(node) != "method_signature" {
				if fn := i.dartFunctionFromNode(node, source, lines, scope); fn.name != "" {
					i.functions = append(i.functions, fn)
				}
				nextCallsOnly = true
			}
		case "initialized_identifier", "initialized_variable_definition", "static_final_declaration":
			if name := dartVariableName(node, source); name != "" {
				i.variables = append(i.variables, dartNamedSpan{name: name, line: shared.NodeLine(node)})
			}
		}
	}

	chain := dartCallChain{allowDotIdentifierContinuation: dartIsObjectCreationNode(node)}
	if !cursor.GotoFirstChild() {
		return
	}
	for {
		child := cursor.Node()
		if child.IsNamed() {
			chain.observe(child, source, &i.calls)
			i.collect(cursor, source, lines, nextScope, nextCallsOnly)
		}
		if !cursor.GotoNextSibling() {
			break
		}
	}
	cursor.GotoParent()
}

func dartTypeFromNode(node *tree_sitter.Node, source []byte) dartTypeSpan {
	name := strings.TrimSpace(shared.NodeText(node.ChildByFieldName("name"), source))
	if name == "" {
		name = dartFirstIdentifier(node, source)
	}
	return dartTypeSpan{
		name:      name,
		extends:   dartSuperclass(node.ChildByFieldName("superclass"), source),
		startLine: shared.NodeLine(node),
		endLine:   shared.NodeEndLine(node),
	}
}

func (i *dartSyntaxIndex) dartFunctionFromNode(node *tree_sitter.Node, source []byte, lines []string, scope dartTypeSpan) dartFunctionSpan {
	name := dartCallableName(node, source)
	if name == "" {
		return dartFunctionSpan{}
	}
	startLine := shared.NodeLine(node)
	endNode := dartDeclarationEndNode(node)
	bodyNode := endNode
	if bodyNode != nil && bodyNode.Kind() != "function_body" {
		bodyNode = nil
	}
	isFactory := isDartFactoryConstructor(node)
	span := dartFunctionSpan{
		name:         name,
		classContext: scope.name,
		decorators:   dartDecoratorsBeforeLine(lines, startLine),
		source:       strings.TrimSpace(dartNodeRangeText(node, endNode, source)),
		startLine:    startLine,
		endLine:      dartFunctionEndLine(endNode, lines),
		complexity:   dartCyclomaticComplexity(node, bodyNode, source),
		isFactory:    isFactory,
	}
	fpItem := map[string]any{}
	if reason := fingerprint.Attach("dart", i.fpHasError, bodyNode, source, fpItem, i.fpStats); reason == "" {
		span.fpExact, _ = fpItem[fpcontract.KeyExact].(string)
		span.fpRenamed, _ = fpItem[fpcontract.KeyRenamed].(string)
		span.fpSketch, _ = fpItem[fpcontract.KeySketch].(string)
		span.fpTokens, _ = fpItem[fpcontract.KeyTokenCount].(int)
		span.fingerprinted = true
	}
	return span
}

func dartCallableName(node *tree_sitter.Node, source []byte) string {
	switch node.Kind() {
	case "constructor_signature", "constant_constructor_signature", "factory_constructor_signature", "redirecting_factory_constructor_signature":
		if name := dartNameBeforeParameters(shared.NodeText(node, source)); name != "" {
			return name
		}
	}
	if name := dartNodeName(node, source); name != "" {
		return name
	}
	for _, child := range dartNamedChildren(node) {
		child := child
		switch child.Kind() {
		case "constructor_signature", "constant_constructor_signature", "factory_constructor_signature", "redirecting_factory_constructor_signature", "function_signature", "getter_signature", "setter_signature":
			if name := dartCallableName(&child, source); name != "" {
				return name
			}
		}
	}
	return dartNameBeforeParameters(shared.NodeText(node, source))
}

func dartNodeName(node *tree_sitter.Node, source []byte) string {
	if node == nil {
		return ""
	}
	if nameNode := node.ChildByFieldName("name"); nameNode != nil {
		return strings.TrimSpace(shared.NodeText(nameNode, source))
	}
	return ""
}

func dartVariableName(node *tree_sitter.Node, source []byte) string {
	if name := dartNodeName(node, source); name != "" {
		return name
	}
	return dartFirstIdentifier(node, source)
}

func dartFirstIdentifier(node *tree_sitter.Node, source []byte) string {
	for _, child := range dartNamedChildren(node) {
		child := child
		if child.Kind() == "identifier" {
			return strings.TrimSpace(shared.NodeText(&child, source))
		}
	}
	return ""
}

func dartSuperclass(node *tree_sitter.Node, source []byte) string {
	text := strings.TrimSpace(shared.NodeText(node, source))
	text = strings.TrimSpace(strings.TrimPrefix(text, "extends"))
	if text == "" {
		return ""
	}
	fields := strings.FieldsFunc(text, func(character rune) bool {
		return character == '{' || character == ',' || unicode.IsSpace(character)
	})
	if len(fields) == 0 {
		return ""
	}
	return strings.TrimSpace(fields[0])
}

func dartDeclarationEndNode(node *tree_sitter.Node) *tree_sitter.Node {
	for sibling := node.NextNamedSibling(); sibling != nil; sibling = sibling.NextNamedSibling() {
		switch sibling.Kind() {
		case "function_body":
			return sibling
		case "method_signature", "function_signature", "class_definition", "mixin_declaration", "enum_declaration", "extension_declaration":
			return node
		}
	}
	if parent := node.Parent(); parent != nil {
		for sibling := parent.NextNamedSibling(); sibling != nil; sibling = sibling.NextNamedSibling() {
			if sibling.Kind() == "function_body" {
				return sibling
			}
			if sibling.Kind() == "method_signature" || sibling.Kind() == "function_signature" {
				return node
			}
		}
	}
	return node
}

func dartFunctionEndLine(node *tree_sitter.Node, lines []string) int {
	endLine := shared.NodeEndLine(node)
	if node == nil || node.Kind() != "function_body" || endLine <= 1 || endLine > len(lines) {
		return endLine
	}
	if strings.TrimSpace(lines[endLine-1]) == "}" {
		return endLine - 1
	}
	return endLine
}

func dartNodeRangeText(start *tree_sitter.Node, end *tree_sitter.Node, source []byte) string {
	if start == nil || end == nil || end.EndByte() < start.StartByte() {
		return shared.NodeText(start, source)
	}
	return string(source[start.StartByte():end.EndByte()])
}

func dartNamedChildren(node *tree_sitter.Node) []tree_sitter.Node {
	if node == nil {
		return nil
	}
	cursor := node.Walk()
	defer cursor.Close()
	return node.NamedChildren(cursor)
}

func dartParentKind(node *tree_sitter.Node) string {
	if node == nil || node.Parent() == nil {
		return ""
	}
	return node.Parent().Kind()
}

func dartNameBeforeParameters(text string) string {
	index := strings.Index(text, "(")
	if index < 0 {
		return ""
	}
	prefix := strings.TrimSpace(text[:index])
	fields := strings.Fields(prefix)
	if len(fields) == 0 {
		return ""
	}
	name := fields[len(fields)-1]
	name = strings.TrimPrefix(name, "const ")
	name = strings.TrimPrefix(name, "factory ")
	return strings.TrimSpace(name)
}

func dartQuotedURI(text string) string {
	for index, character := range text {
		if character != '\'' && character != '"' {
			continue
		}
		quote := character
		start := index + utf8.RuneLen(character)
		for offset, next := range text[start:] {
			if next == quote {
				return text[start : start+offset]
			}
		}
		return ""
	}
	return ""
}

func isDartFactoryConstructor(node *tree_sitter.Node) bool {
	if node == nil {
		return false
	}
	if node.Kind() == "factory_constructor_signature" || node.Kind() == "redirecting_factory_constructor_signature" {
		return true
	}
	for _, child := range dartNamedChildren(node) {
		if child.Kind() == "factory_constructor_signature" || child.Kind() == "redirecting_factory_constructor_signature" {
			return true
		}
	}
	return false
}

func dartDecoratorsBeforeLine(lines []string, line int) []string {
	var decorators []string
	for index := line - 2; index >= 0; index-- {
		trimmed := strings.TrimSpace(lines[index])
		if trimmed == "" {
			continue
		}
		if !strings.HasPrefix(trimmed, "@") {
			break
		}
		decorators = append(decorators, strings.Fields(trimmed)[0])
	}
	slices.Reverse(decorators)
	return decorators
}
