// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package golang

import (
	"fmt"
	"strings"

	fpcontract "github.com/eshu-hq/eshu-sdk/parsercontract/fingerprint"
	"github.com/eshu-hq/eshu/go/internal/parser/fingerprint"
	"github.com/eshu-hq/eshu/go/internal/parser/golang/dataflow"
	"github.com/eshu-hq/eshu/go/internal/parser/golang/deadcode"
	"github.com/eshu-hq/eshu/go/internal/parser/golang/symbols"
	"github.com/eshu-hq/eshu/go/internal/parser/shared"
	tree_sitter "github.com/tree-sitter/go-tree-sitter"
)

// Parse extracts Go parser payloads from one source file using the provided
// tree-sitter parser.
func Parse(
	parser *tree_sitter.Parser,
	path string,
	isDependency bool,
	options shared.Options,
) (map[string]any, error) {
	source, err := shared.ReadSource(path)
	if err != nil {
		return nil, err
	}
	tree := parser.Parse(source, nil)
	if tree == nil {
		return nil, fmt.Errorf("parse go file %q: parser returned nil tree", path)
	}
	defer tree.Close()

	payload := shared.BasePayload(path, "go", isDependency)
	payload["interfaces"] = []map[string]any{}
	payload["structs"] = []map[string]any{}
	payload["embedded_sql_queries"] = embeddedSQLQueryPayloads(string(source))
	payload["embedded_shell_commands"] = embeddedShellCommandPayloads(string(source))
	root := tree.RootNode()
	// Build the parent-lookup once per file so every helper that walks
	// ancestors does so in amortized O(1) per step instead of paying
	// tree-sitter's O(depth) Node.Parent() cost on each call (#161).
	lookup := symbols.BuildParentLookup(root)
	importAliases, constructorReturns, localNameBindings := goCollectFileLevelIndexes(root, source, lookup)
	localReceiverBindings := symbols.LocalReceiverBindings(root, source, constructorReturns, lookup)
	awsSDKServiceBindings := goAWSSDKReceiverBindings(root, source, goAWSSDKServiceAliases(importAliases), lookup)
	deadCodeEvidence := deadcode.Evidence(
		root,
		source,
		importAliases,
		options.GoImportedInterfaceParamMethods,
		options.GoDirectMethodCallRoots,
		options.GoPackageImportPath,
		localNameBindings,
		constructorReturns,
		lookup,
	)
	// Skip the parent-lookup build and full-tree walk in
	// goHTTPFrameworkSemantics entirely when the file imports none of
	// net/http or a goRouteFrameworkConstructors framework package: it can
	// only ever return (nil, false) for such a file (issue #5219). Profiling
	// on the kubernetes corpus (17,490 files) showed this gate skips the
	// walk for 94.7% of files, output-identical.
	fileFramework := ""
	if goFileImportsRouteFramework(importAliases) {
		if frameworkSemantics, ok := goHTTPFrameworkSemantics(root, source, importAliases); ok {
			payload["framework_semantics"] = frameworkSemantics
			fileFramework = goSingleFileFramework(frameworkSemantics)
		}
	}
	scope := options.NormalizedVariableScope()
	packageImportPath := strings.TrimSpace(options.GoPackageImportPath)
	if packageImportPath != "" {
		// The file's own package import path (#7347). The projector reads
		// this back out of parsed_file_data to place the file in its Go
		// package for package-level import cycles. Absent without package
		// identity, so those payloads stay byte-identical.
		payload["package_import_path"] = packageImportPath
	}
	// Fingerprint state for the #6833 code-divergence report: error graphs
	// are excluded per the #6834 verdict, and per-file outcomes accumulate
	// for collector-side telemetry via payload[fpcontract.StatsKey].
	fpStats := &fpcontract.Stats{}
	fpHasError := root.HasError()

	shared.WalkNamed(root, func(node *tree_sitter.Node) {
		switch node.Kind() {
		case "function_declaration", "method_declaration":
			nameNode := node.ChildByFieldName("name")
			name := nodeText(nameNode, source)
			if strings.TrimSpace(name) == "" {
				return
			}
			item := map[string]any{
				"name":                  name,
				"line_number":           nodeLine(nameNode),
				"end_line":              nodeEndLine(node),
				"decorators":            []string{},
				"lang":                  "go",
				"parameter_count":       goParameterCount(node.ChildByFieldName("parameters"), source),
				"cyclomatic_complexity": cyclomaticComplexity(node, source),
			}
			if docstring := symbols.Docstring(node, source); docstring != "" {
				item["docstring"] = docstring
			}
			classContext := symbols.ReceiverContext(node, source)
			if classContext != "" {
				item["class_context"] = classContext
			}
			if packageImportPath != "" {
				item["package_import_path"] = packageImportPath
				if scipSymbol := goSCIPSymbol(packageImportPath, classContext, name); scipSymbol != "" {
					item["scip_symbol"] = scipSymbol
				}
			}
			if returnType := symbols.TypeNameFromNode(node.ChildByFieldName("result"), source); returnType != "" {
				item["return_type"] = returnType
			}
			if rootKinds := deadcode.RootKinds(node, source, importAliases, deadCodeEvidence.FunctionRootKinds); len(rootKinds) > 0 {
				item["dead_code_root_kinds"] = rootKinds
			}
			if fileFramework != "" {
				item["framework"] = fileFramework
			}
			if options.IndexSource {
				item["source"] = nodeText(node, source)
			}
			fingerprint.Attach("go", fpHasError, node.ChildByFieldName("body"), source, item, fpStats)
			shared.AppendBucket(payload, "functions", item)
		case "type_spec":
			nameNode := node.ChildByFieldName("name")
			typeNode := node.ChildByFieldName("type")
			name := nodeText(nameNode, source)
			if strings.TrimSpace(name) == "" || typeNode == nil {
				return
			}
			item := map[string]any{
				"name":        name,
				"line_number": nodeLine(nameNode),
				"end_line":    nodeEndLine(node),
				"lang":        "go",
			}
			if docstring := symbols.Docstring(node, source); docstring != "" {
				item["docstring"] = docstring
			}
			switch typeNode.Kind() {
			case "struct_type":
				if rootKinds := deadCodeEvidence.StructRootKinds[strings.ToLower(name)]; len(rootKinds) > 0 {
					item["dead_code_root_kinds"] = rootKinds
				}
				shared.AppendBucket(payload, "structs", item)
			case "interface_type":
				if rootKinds := deadCodeEvidence.InterfaceRootKinds[strings.ToLower(name)]; len(rootKinds) > 0 {
					item["dead_code_root_kinds"] = rootKinds
				}
				shared.AppendBucket(payload, "interfaces", item)
			}
		case "import_spec":
			pathNode := node.ChildByFieldName("path")
			if pathNode == nil {
				return
			}
			name := strings.Trim(nodeText(pathNode, source), `"`)
			if strings.TrimSpace(name) == "" {
				return
			}
			item := map[string]any{
				"name":        name,
				"line_number": nodeLine(pathNode),
				"lang":        "go",
			}
			// The alias is recorded verbatim, including the blank ("_") and
			// dot (".") bindings: delta derivation (#10301) must tell a
			// file whose bare names may come from a dot-imported package
			// apart from one whose bare names are provably same-package.
			// The in-memory import-alias index still ignores those two
			// (see symbols.CollectImportAlias): no selector qualifier can
			// ever be "." or "_", so they bind no qualified resolution.
			if aliasNode := node.ChildByFieldName("name"); aliasNode != nil {
				if alias := strings.TrimSpace(nodeText(aliasNode, source)); alias != "" {
					item["alias"] = alias
				}
			}
			shared.AppendBucket(payload, "imports", item)
		case "call_expression":
			functionNode := node.ChildByFieldName("function")
			name := goCallName(functionNode, source)
			if strings.TrimSpace(name) == "" {
				return
			}
			item := map[string]any{
				"name":        name,
				"full_name":   strings.TrimSpace(nodeText(functionNode, source)),
				"line_number": nodeLine(node),
				"lang":        "go",
			}
			goAnnotateCallMetadata(
				item,
				node,
				functionNode,
				source,
				importAliases,
				localNameBindings,
				localReceiverBindings,
				awsSDKServiceBindings,
				lookup,
			)
			shared.AppendBucket(payload, "function_calls", item)
		case "composite_literal":
			name := symbols.CompositeLiteralTypeName(node.ChildByFieldName("type"), source)
			if strings.TrimSpace(name) == "" {
				return
			}
			shared.AppendBucket(payload, "function_calls", map[string]any{
				"name":        name,
				"full_name":   strings.TrimSpace(nodeText(node.ChildByFieldName("type"), source)),
				"line_number": nodeLine(node),
				"call_kind":   "go.composite_literal_type_reference",
				"lang":        "go",
			})
		case "var_spec", "const_spec":
			if scope == "module" && symbols.InsideFunction(node, lookup) {
				return
			}
			for _, item := range symbols.VariableNames(node, source) {
				shared.AppendBucket(payload, "variables", item)
			}
		case "short_var_declaration":
			if scope == "module" {
				return
			}
			for _, item := range symbols.ShortVariableNames(node, source) {
				shared.AppendBucket(payload, "variables", item)
			}
		}
	})
	for _, item := range goFunctionValueReferenceCalls(root, source, localNameBindings, lookup) {
		shared.AppendBucket(payload, "function_calls", item)
	}

	shared.SortNamedBucket(payload, "functions")
	payload[fpcontract.StatsKey] = fpStats.Map()
	shared.SortNamedBucket(payload, "structs")
	shared.SortNamedBucket(payload, "interfaces")
	shared.SortNamedBucket(payload, "variables")
	shared.SortNamedBucket(payload, "imports")
	shared.SortNamedBucket(payload, "function_calls")

	// Dataflow and taint facts are opt-in: when off the payload is byte-identical
	// to before this feature because no key is added.
	if options.EmitDataflow {
		dataflowRows, findings := dataflow.EmitBuckets(root, source)
		if len(dataflowRows) > 0 {
			payload["dataflow_functions"] = dataflowRows
		}
		if len(findings) > 0 {
			payload["taint_findings"] = findings
		}
		interprocRows, summaryRows, sourceRows := dataflow.InterprocPayloads(root, source, options.RepositoryID, options.GoPackageImportPath)
		if len(interprocRows) > 0 {
			payload["interproc_findings"] = interprocRows
		}
		if len(summaryRows) > 0 {
			payload["dataflow_summaries"] = summaryRows
		}
		if len(sourceRows) > 0 {
			payload["dataflow_sources"] = sourceRows
		}
	}

	return payload, nil
}

func embeddedSQLQueryPayloads(source string) []map[string]any {
	queries := EmbeddedSQLQueries(source)
	if len(queries) == 0 {
		return []map[string]any{}
	}
	payload := make([]map[string]any, 0, len(queries))
	for _, query := range queries {
		payload = append(payload, map[string]any{
			"function_name":        query.FunctionName,
			"function_line_number": query.FunctionLineNumber,
			"table_name":           query.TableName,
			"operation":            query.Operation,
			"line_number":          query.LineNumber,
			"api":                  query.API,
		})
	}
	return payload
}

func embeddedShellCommandPayloads(source string) []map[string]any {
	commands := EmbeddedShellCommands(source)
	if len(commands) == 0 {
		return []map[string]any{}
	}
	payload := make([]map[string]any, 0, len(commands))
	for _, command := range commands {
		payload = append(payload, map[string]any{
			"function_name":        command.FunctionName,
			"function_line_number": command.FunctionLineNumber,
			"line_number":          command.LineNumber,
			"api":                  command.API,
			"language":             command.Language,
		})
	}
	return payload
}

func goCallName(node *tree_sitter.Node, source []byte) string {
	if node == nil {
		return ""
	}
	switch node.Kind() {
	case "identifier":
		return nodeText(node, source)
	case "selector_expression":
		field := node.ChildByFieldName("field")
		return nodeText(field, source)
	default:
		return ""
	}
}

func goAnnotateCallMetadata(
	item map[string]any,
	callNode *tree_sitter.Node,
	functionNode *tree_sitter.Node,
	source []byte,
	importAliases map[string][]string,
	localNameBindings []symbols.LocalNameBinding,
	localReceiverBindings []symbols.LocalReceiverBinding,
	awsSDKServiceBindings []symbols.LocalReceiverBinding,
	lookup *symbols.ParentLookup,
) {
	receiverIdentifier, receiverIsImportAlias := goCallReceiverIdentifier(functionNode, source, importAliases)
	if receiverIdentifier == "" {
		goAnnotateCallChainMetadata(item, callNode, functionNode, source, localReceiverBindings)
		return
	}
	if receiverIsImportAlias && symbols.NameIsLocallyBound(receiverIdentifier, nodeLine(callNode), localNameBindings) {
		receiverIsImportAlias = false
	}

	item["receiver_identifier"] = receiverIdentifier
	item["receiver_is_import_alias"] = receiverIsImportAlias
	if receiverIsImportAlias {
		if importPath := symbols.ImportPathForAlias(receiverIdentifier, importAliases); importPath != "" {
			name, _ := item["name"].(string)
			if stableSymbol := goSCIPSymbol(importPath, "", name); stableSymbol != "" {
				item["stable_symbol_key"] = stableSymbol
			}
		}
	}
	if !receiverIsImportAlias {
		if receiverType := symbols.InferredReceiverType(receiverIdentifier, nodeLine(callNode), localReceiverBindings); receiverType != "" {
			item["inferred_obj_type"] = receiverType
		}
		if service := goInferredReceiverSDKService(receiverIdentifier, nodeLine(callNode), awsSDKServiceBindings); service != "" {
			item["receiver_sdk_service"] = service
		}
	}

	enclosingReceiverName, enclosingClassContext := symbols.EnclosingMethodReceiver(callNode, source, lookup)
	if receiverIsImportAlias || enclosingReceiverName == "" || enclosingClassContext == "" {
		return
	}
	if receiverIdentifier == enclosingReceiverName {
		item["class_context"] = enclosingClassContext
	}
}

func goCallReceiverIdentifier(
	functionNode *tree_sitter.Node,
	source []byte,
	importAliases map[string][]string,
) (string, bool) {
	if functionNode == nil || functionNode.Kind() != "selector_expression" {
		return "", false
	}

	baseNode := functionNode.ChildByFieldName("operand")
	if baseNode == nil {
		cursor := functionNode.Walk()
		defer cursor.Close()
		children := functionNode.NamedChildren(cursor)
		if len(children) == 0 {
			return "", false
		}
		baseNode = &children[0]
	}
	if baseNode.Kind() != "identifier" {
		return "", false
	}

	receiverIdentifier := strings.TrimSpace(nodeText(baseNode, source))
	if receiverIdentifier == "" {
		return "", false
	}
	return receiverIdentifier, goIdentifierMatchesImportAlias(receiverIdentifier, importAliases)
}

func goIdentifierMatchesImportAlias(identifier string, importAliases map[string][]string) bool {
	trimmed := strings.TrimSpace(identifier)
	if trimmed == "" {
		return false
	}
	for _, aliases := range importAliases {
		for _, alias := range aliases {
			if alias == trimmed {
				return true
			}
		}
	}
	return false
}
