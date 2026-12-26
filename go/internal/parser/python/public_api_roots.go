// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package python

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/parser/shared"
	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/eshu-hq/eshu-sdk/parsercontract/lineending"
)

// pythonPublicAPIRootKinds derives public-API root-kind evidence for module
// `__all__` exports, package `__init__` re-exports, and public-API base
// classes. moduleAllNames is the module `__all__` export set computed once
// per file by buildPythonPrimaryIndexes and threaded in here rather than
// re-walked, since it is otherwise an independent full-tree pass over the
// same root.
func pythonPublicAPIRootKinds(
	repoRoot string,
	sourcePath string,
	root *tree_sitter.Node,
	source []byte,
	moduleAllNames map[string]struct{},
) map[string][]string {
	rootKinds := make(map[string][]string)
	for name := range moduleAllNames {
		rootKinds[name] = appendUniqueString(rootKinds[name], "python.module_all_export")
	}
	for name := range pythonPackageInitExportedNames(repoRoot, sourcePath) {
		rootKinds[name] = appendUniqueString(rootKinds[name], "python.package_init_export")
	}
	pythonAddPublicAPIBaseRoots(root, source, rootKinds)
	return rootKinds
}

// pythonStringSequenceLiterals returns the identifier-shaped string literals
// inside an `__all__` value node. It handles list, tuple, and set literals and
// recursively descends concatenated literals (`["a"] + ("b",)`), which the
// grammar represents as a binary_operator over operand containers. Non-literal
// operands such as `base.__all__` contribute no names. Only string entries whose
// content is a valid Python identifier are kept, matching the prior regex-based
// literal extraction that scanned the whole right-hand side text.
func pythonStringSequenceLiterals(value *tree_sitter.Node, source []byte) []string {
	return pythonCollectStringSequenceLiterals(value, source, make([]string, 0))
}

// pythonCollectStringSequenceLiterals appends identifier-shaped string literals
// from an `__all__` value node into names, descending through binary_operator
// concatenations and into the string children of list, tuple, and set literals.
func pythonCollectStringSequenceLiterals(value *tree_sitter.Node, source []byte, names []string) []string {
	if value == nil {
		return names
	}
	switch value.Kind() {
	case "binary_operator":
		names = pythonCollectStringSequenceLiterals(value.ChildByFieldName("left"), source, names)
		return pythonCollectStringSequenceLiterals(value.ChildByFieldName("right"), source, names)
	case "list", "tuple", "set":
		cursor := value.Walk()
		defer cursor.Close()
		for _, child := range value.NamedChildren(cursor) {
			child := child
			if child.Kind() != "string" {
				continue
			}
			literal := pythonStringLiteralValue(&child, source)
			if pythonIsIdentifier(literal) {
				names = appendUniqueString(names, literal)
			}
		}
		return names
	default:
		return names
	}
}

// pythonIsIdentifier reports whether s is a valid Python identifier name
// (leading letter or underscore, then letters, digits, or underscores).
func pythonIsIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for index, char := range s {
		isLetter := char == '_' ||
			(char >= 'A' && char <= 'Z') ||
			(char >= 'a' && char <= 'z')
		isDigit := char >= '0' && char <= '9'
		if index == 0 && !isLetter {
			return false
		}
		if index > 0 && !isLetter && !isDigit {
			return false
		}
	}
	return true
}

func pythonPackageInitExportedNames(repoRoot string, sourcePath string) map[string]struct{} {
	names := make(map[string]struct{})
	repoRoot = pythonLambdaRepoRoot(repoRoot, sourcePath)
	sourcePath = filepath.Clean(sourcePath)
	for _, initPath := range pythonPackageInitCandidates(repoRoot, sourcePath) {
		source, err := shared.ReadFileCapped(initPath) // #nosec G304 -- reads a Python package __init__ file at a path derived from the scan target repo root; capped at shared.SourceReadCap (#8986)
		if err != nil {
			continue
		}
		moduleSpecs := pythonModuleSpecsForInit(repoRoot, initPath, sourcePath)
		if len(moduleSpecs) == 0 {
			continue
		}
		for _, statement := range pythonFromImportStatements(string(source)) {
			modulePath, importClause, ok := strings.Cut(strings.TrimPrefix(statement, "from "), " import ")
			if !ok {
				continue
			}
			if _, ok := moduleSpecs[strings.TrimSpace(modulePath)]; !ok {
				continue
			}
			for _, clause := range pythonSplitImportClauses(strings.Trim(strings.TrimSpace(importClause), "()")) {
				name, _ := pythonSplitImportAlias(clause)
				if name != "" && name != "*" {
					names[name] = struct{}{}
				}
			}
		}
	}
	return names
}

func pythonPackageInitCandidates(repoRoot string, sourcePath string) []string {
	sourcePath = filepath.Clean(sourcePath)
	repoRoot = filepath.Clean(repoRoot)
	dir := filepath.Dir(sourcePath)
	candidates := make([]string, 0)
	seen := make(map[string]struct{})
	for pythonPathWithin(repoRoot, dir) {
		candidate := filepath.Join(dir, "__init__.py")
		if candidate != sourcePath {
			if _, ok := seen[candidate]; !ok {
				seen[candidate] = struct{}{}
				candidates = append(candidates, candidate)
			}
		}
		if dir == repoRoot {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return candidates
}

func pythonModuleSpecsForInit(repoRoot string, initPath string, sourcePath string) map[string]struct{} {
	specs := make(map[string]struct{})
	appendSpec := func(spec string) {
		spec = strings.TrimSpace(spec)
		if spec != "" {
			specs[spec] = struct{}{}
		}
	}
	if rel, err := filepath.Rel(filepath.Dir(initPath), sourcePath); err == nil && !strings.HasPrefix(rel, "..") {
		appendSpec("." + pythonModulePathWithoutExtension(rel))
	}
	if rel, err := filepath.Rel(filepath.Clean(repoRoot), sourcePath); err == nil && !strings.HasPrefix(rel, "..") {
		appendSpec(pythonModulePathWithoutExtension(rel))
	}
	return specs
}

func pythonFromImportStatements(source string) []string {
	// The caller reads __init__.py with its own os.ReadFile rather than
	// through shared.ReadSource, so normalize here: on a bare-CR file this
	// Split yields one element and no `from ... import` statement is ever
	// found (issue #6306).
	lines := strings.Split(string(lineending.NormalizeLineEndings([]byte(source))), "\n")
	statements := make([]string, 0)
	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(trimmed, "from ") {
			continue
		}
		statement := trimmed
		depth := strings.Count(trimmed, "(") - strings.Count(trimmed, ")")
		for depth > 0 && i+1 < len(lines) {
			i++
			next := strings.TrimSpace(lines[i])
			statement += " " + next
			depth += strings.Count(next, "(") - strings.Count(next, ")")
		}
		statements = append(statements, strings.Join(strings.Fields(statement), " "))
	}
	return statements
}

func pythonMergeRootKinds(existing any, additional []string) []string {
	merged := make([]string, 0)
	switch values := existing.(type) {
	case []string:
		for _, value := range values {
			merged = appendUniqueString(merged, value)
		}
	case []any:
		for _, value := range values {
			merged = appendUniqueString(merged, strings.TrimSpace(fmt.Sprint(value)))
		}
	}
	for _, value := range additional {
		merged = appendUniqueString(merged, value)
	}
	return merged
}

func pythonPublicAPIClassMember(classRootKinds []string, memberName string) bool {
	memberName = strings.TrimSpace(memberName)
	if memberName == "" || strings.HasPrefix(memberName, "_") {
		return false
	}
	for _, rootKind := range classRootKinds {
		if pythonPublicAPIClassRootKind(rootKind) {
			return true
		}
	}
	return false
}

func pythonAddPublicAPIBaseRoots(
	root *tree_sitter.Node,
	source []byte,
	rootKinds map[string][]string,
) {
	for {
		changed := false
		walkNamed(root, func(node *tree_sitter.Node) {
			if node.Kind() != "class_definition" {
				return
			}
			name := strings.TrimSpace(nodeText(node.ChildByFieldName("name"), source))
			if name == "" || !pythonHasPublicAPIClassRoot(rootKinds[name]) {
				return
			}
			for _, base := range pythonClassBaseNames(node, source) {
				before := len(rootKinds[base])
				rootKinds[base] = appendUniqueString(rootKinds[base], "python.public_api_base")
				if len(rootKinds[base]) != before {
					changed = true
				}
			}
		})
		if !changed {
			return
		}
	}
}

func pythonHasPublicAPIClassRoot(rootKinds []string) bool {
	for _, rootKind := range rootKinds {
		if pythonPublicAPIClassRootKind(rootKind) {
			return true
		}
	}
	return false
}

func pythonPublicAPIClassRootKind(rootKind string) bool {
	switch rootKind {
	case "python.module_all_export", "python.package_init_export", "python.public_api_base":
		return true
	default:
		return false
	}
}

func pythonModulePathWithoutExtension(path string) string {
	path = strings.TrimSuffix(filepath.Clean(path), ".py")
	return strings.ReplaceAll(path, string(filepath.Separator), ".")
}

func pythonPathWithin(root string, path string) bool {
	if root == "" {
		return true
	}
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
