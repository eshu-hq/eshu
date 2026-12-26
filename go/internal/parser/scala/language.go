// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scala

import (
	"fmt"
	"slices"
	"strings"

	fpcontract "github.com/eshu-hq/eshu-sdk/parsercontract/fingerprint"
	"github.com/eshu-hq/eshu/go/internal/parser/fingerprint"
	"github.com/eshu-hq/eshu/go/internal/parser/shared"
	tree_sitter "github.com/tree-sitter/go-tree-sitter"
)

// Parse extracts Scala declarations, imports, variables, and calls.
func Parse(path string, isDependency bool, options shared.Options, parser *tree_sitter.Parser) (map[string]any, error) {
	source, err := shared.ReadSource(path)
	if err != nil {
		return nil, err
	}
	if isScalaPlayRoutesPath(path) {
		return parseScalaPlayRoutesPayload(path, source, isDependency), nil
	}
	tree := parser.Parse(source, nil)
	if tree == nil {
		return nil, fmt.Errorf("parse scala file %q: parser returned nil tree", path)
	}
	defer tree.Close()

	payload := shared.BasePayload(path, "scala", isDependency)
	payload["traits"] = []map[string]any{}
	root := tree.RootNode()
	// Fingerprint state for the #6833 code-divergence report (exact-only
	// tier): error graphs are excluded per the #6834 verdict, and per-file
	// outcomes accumulate for collector-side telemetry via
	// payload[fpcontract.StatsKey].
	fpStats := &fpcontract.Stats{}
	fpHasError := root.HasError()
	scope := options.NormalizedVariableScope()
	traitMethods, typeTraits := scalaCollectTypeContracts(root, source)

	// http4sRoutes is collected unconditionally alongside the main payload
	// buckets in this single shared.WalkNamed pass. Before the walk-collapse
	// fix (issue #4841, epic #4831), HTTP4s route detection ran its own
	// full-tree walk gated on the imports bucket. That gate only needs the
	// fully-populated imports bucket (built by this same pass) to decide
	// whether to surface the routes, not a second traversal to collect them,
	// so buildScalaFrameworkSemantics below applies the gate to routes this
	// pass already gathered.
	var http4sRoutes []scalaRoute
	shared.WalkNamed(root, func(node *tree_sitter.Node) {
		switch node.Kind() {
		case "class_definition":
			appendNamedType(payload, "classes", node, source, "scala", node.Kind())
		case "object_definition":
			appendNamedType(payload, "classes", node, source, "scala", node.Kind())
		case "trait_definition":
			appendNamedType(payload, "traits", node, source, "scala", node.Kind())
		case "function_definition", "function_declaration":
			appendFunctionWithContext(
				payload,
				node,
				source,
				"scala",
				options,
				traitMethods,
				typeTraits,
				fpHasError,
				fpStats,
				"class_definition",
				"object_definition",
				"trait_definition",
			)
		case "val_definition", "var_definition":
			if scope == "module" && scalaInsideFunction(node) {
				return
			}
			appendScalaVariables(payload, node, source)
		case "import_declaration":
			names := scalaImportNames(node, source)
			for _, name := range names {
				if strings.TrimSpace(name) == "" {
					continue
				}
				shared.AppendBucket(payload, "imports", map[string]any{
					"name":        name,
					"line_number": shared.NodeLine(node),
					"lang":        "scala",
				})
			}
		case "call_expression":
			appendCall(payload, scalaCallNameNode(node), source, "scala")
			if scalaIsHTTP4sRoutesOfCall(node, source) {
				http4sRoutes = append(http4sRoutes, scalaHTTP4sRoutesFromCall(node, source)...)
			}
		}
	})

	for _, bucket := range []string{"functions", "classes", "traits", "variables", "imports", "function_calls"} {
		shared.SortNamedBucket(payload, bucket)
	}
	payload["framework_semantics"] = buildScalaFrameworkSemantics(payloadMapSlice(payload["imports"]), http4sRoutes)
	payload[fpcontract.StatsKey] = fpStats.Map()

	return payload, nil
}

// PreScan returns Scala names used by the collector import-map pre-scan.
func PreScan(path string, parser *tree_sitter.Parser) ([]string, error) {
	payload, err := Parse(path, false, shared.Options{}, parser)
	if err != nil {
		return nil, err
	}
	names := shared.CollectBucketNames(payload, "functions", "classes", "traits")
	slices.Sort(names)
	return names, nil
}

func appendScalaVariables(payload map[string]any, node *tree_sitter.Node, source []byte) {
	cursor := node.Walk()
	defer cursor.Close()
	for _, child := range node.NamedChildren(cursor) {
		child := child
		if child.Kind() != "identifier" {
			continue
		}
		name := shared.NodeText(&child, source)
		if strings.TrimSpace(name) == "" {
			continue
		}
		shared.AppendBucket(payload, "variables", map[string]any{
			"name":        name,
			"line_number": shared.NodeLine(&child),
			"end_line":    shared.NodeEndLine(node),
			"lang":        "scala",
		})
	}
}

func scalaImportNames(node *tree_sitter.Node, source []byte) []string {
	cursor := node.Walk()
	defer cursor.Close()
	var prefix []string
	var results []string
	for _, child := range node.NamedChildren(cursor) {
		child := child
		switch child.Kind() {
		case "identifier":
			prefix = append(prefix, shared.NodeText(&child, source))
		case "namespace_selectors":
			selectors := scalaImportSelectorNames(&child, source, prefix)
			results = append(results, selectors...)
		case "namespace_wildcard":
			base := strings.Join(prefix, ".")
			if base != "" {
				base += "."
			}
			results = append(results, base+"_")
		case "arrow_renamed_identifier", "as_renamed_identifier":
			name := scalaRenamedImportAlias(&child, source, prefix)
			if name != "" {
				results = append(results, name)
			}
		}
	}
	if len(results) == 0 && len(prefix) > 0 {
		return []string{strings.Join(prefix, ".")}
	}
	return results
}

func scalaImportSelectorNames(node *tree_sitter.Node, source []byte, prefix []string) []string {
	cursor := node.Walk()
	defer cursor.Close()
	var names []string
	base := strings.Join(prefix, ".")
	for _, child := range node.NamedChildren(cursor) {
		child := child
		switch child.Kind() {
		case "identifier":
			if base != "" {
				names = append(names, base+"."+shared.NodeText(&child, source))
			} else {
				names = append(names, shared.NodeText(&child, source))
			}
		case "arrow_renamed_identifier", "as_renamed_identifier":
			name := scalaRenamedImportAlias(&child, source, prefix)
			if name != "" {
				names = append(names, name)
			}
		case "namespace_wildcard":
			if base != "" {
				names = append(names, base+"._")
			} else {
				names = append(names, "_")
			}
		}
	}
	return names
}

func scalaRenamedImportAlias(node *tree_sitter.Node, source []byte, prefix []string) string {
	aliasNode := node.ChildByFieldName("alias")
	if aliasNode == nil {
		return ""
	}
	alias := shared.NodeText(aliasNode, source)
	if strings.TrimSpace(alias) == "" {
		return ""
	}
	base := strings.Join(prefix, ".")
	if base != "" {
		base += "."
	}
	return base + alias
}

func scalaCallNameNode(node *tree_sitter.Node) *tree_sitter.Node {
	if node == nil {
		return nil
	}
	cursor := node.Walk()
	defer cursor.Close()
	for _, child := range node.NamedChildren(cursor) {
		child := child
		switch child.Kind() {
		case "identifier", "generic_function":
			return shared.CloneNode(&child)
		}
	}
	return nil
}

func scalaInsideFunction(node *tree_sitter.Node) bool {
	for current := node.Parent(); current != nil; current = current.Parent() {
		switch current.Kind() {
		case "function_definition", "function_declaration":
			return true
		}
	}
	return false
}

func appendNamedType(payload map[string]any, bucket string, node *tree_sitter.Node, source []byte, lang string, kind string) {
	nameNode := node.ChildByFieldName("name")
	name := shared.NodeText(nameNode, source)
	if strings.TrimSpace(name) == "" {
		return
	}
	item := map[string]any{
		"name":        name,
		"line_number": shared.NodeLine(nameNode),
		"end_line":    shared.NodeEndLine(node),
		"lang":        lang,
	}
	if rootKinds := scalaTypeDeadCodeRootKinds(kind, shared.NodeText(node, source)); len(rootKinds) > 0 {
		item["dead_code_root_kinds"] = rootKinds
	}
	shared.AppendBucket(payload, bucket, item)
}

func appendFunctionWithContext(
	payload map[string]any,
	node *tree_sitter.Node,
	source []byte,
	lang string,
	options shared.Options,
	traitMethods map[string]map[string]struct{},
	typeTraits map[string]map[string]struct{},
	fpHasError bool,
	fpStats *fpcontract.Stats,
	contextKinds ...string,
) {
	nameNode := node.ChildByFieldName("name")
	name := shared.NodeText(nameNode, source)
	if strings.TrimSpace(name) == "" {
		return
	}

	item := map[string]any{
		"name":                  name,
		"line_number":           shared.NodeLine(nameNode),
		"end_line":              shared.NodeEndLine(node),
		"decorators":            []string{},
		"lang":                  lang,
		"cyclomatic_complexity": cyclomaticComplexity(node, source),
	}
	if classContext := nearestNamedAncestor(node, source, contextKinds...); classContext != "" {
		item["class_context"] = classContext
	}
	typeContext := nearestNamedAncestor(node, source, "class_definition", "object_definition", "trait_definition")
	contextKind := nearestAncestorKind(node, "class_definition", "object_definition", "trait_definition")
	if rootKinds := scalaFunctionDeadCodeRootKinds(
		shared.NodeText(node, source),
		name,
		typeContext,
		contextKind,
		traitMethods,
		typeTraits,
	); len(rootKinds) > 0 {
		item["dead_code_root_kinds"] = rootKinds
	}
	if options.IndexSource {
		item["source"] = shared.NodeText(node, source)
	}
	fingerprint.Attach(lang, fpHasError, node.ChildByFieldName("body"), source, item, fpStats)
	shared.AppendBucket(payload, "functions", item)
}

func nearestNamedAncestor(node *tree_sitter.Node, source []byte, kinds ...string) string {
	for current := node.Parent(); current != nil; current = current.Parent() {
		for _, kind := range kinds {
			if current.Kind() != kind {
				continue
			}
			nameNode := current.ChildByFieldName("name")
			return shared.NodeText(nameNode, source)
		}
	}
	return ""
}

func nearestAncestorKind(node *tree_sitter.Node, kinds ...string) string {
	for current := node.Parent(); current != nil; current = current.Parent() {
		for _, kind := range kinds {
			if current.Kind() == kind {
				return current.Kind()
			}
		}
	}
	return ""
}

func scalaNodeName(node *tree_sitter.Node, source []byte) string {
	return strings.TrimSpace(shared.NodeText(node.ChildByFieldName("name"), source))
}

func appendCall(payload map[string]any, nameNode *tree_sitter.Node, source []byte, lang string) {
	name := shared.NodeText(nameNode, source)
	if strings.TrimSpace(name) == "" {
		return
	}
	shared.AppendBucket(payload, "function_calls", map[string]any{
		"name":        name,
		"line_number": shared.NodeLine(nameNode),
		"lang":        lang,
	})
}

func payloadMapSlice(value any) []map[string]any {
	items, _ := value.([]map[string]any)
	return items
}
