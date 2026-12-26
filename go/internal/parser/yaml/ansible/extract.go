// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ansible

import (
	"bytes"
	"io"
	"strings"

	"github.com/eshu-hq/eshu-sdk/parsercontract/lineending"
	"github.com/eshu-hq/eshu-sdk/parsercontract/pathrule"
	"github.com/eshu-hq/eshu/go/internal/parser/shared"

	yamlv3 "gopkg.in/yaml.v3"
)

// Result holds Ansible-specific variable rows and private runtime evidence
// extracted from one YAML file.
type Result struct {
	Handled         bool
	Variables       []map[string]any
	RuntimeEvidence shared.RuntimeEvidence
}

// Extract inspects one YAML source file and extracts Ansible runtime versions,
// dependency rows, and metadata-only secret references when the file is an
// Ansible playbook, role, vars, inventory, or vault file.
func Extract(path string, source []byte) Result {
	original := source
	normalized := lineending.NormalizeLineEndings(source)
	if IsVaultFile(normalized) {
		return ExtractVault(path, original)
	}
	if pathrule.IsExcludedYAMLPath(path) {
		return Result{}
	}

	nodes, ok := decodeYAMLNodesPreservingJinja(string(normalized))
	if !ok {
		return unavailableAnsibleResult(path, original)
	}
	return ExtractFromNodes(path, original, nodes)
}

// ExtractVault returns the whole-file Ansible Vault metadata-only secret
// reference result without decoding ciphertext.
func ExtractVault(path string, original []byte) Result {
	return Result{
		Handled:         true,
		Variables:       []map[string]any{wholeFileVaultSecretRow(path)},
		RuntimeEvidence: shared.NewRuntimeEvidence(original),
	}
}

// ExtractFromNodes inspects already-decoded YAML document root nodes and
// extracts Ansible runtime versions, dependency rows, and metadata-only secret
// references without re-decoding YAML.
func ExtractFromNodes(path string, original []byte, nodes []*yamlv3.Node) Result {
	if !isAnsibleCandidate(path, nodes) {
		return Result{}
	}
	return extractAnsibleFromCandidateNodes(original, nodes)
}

// ExtractFromJinjaSource retries YAML decoding with Jinja-preserving quoting
// after standard YAML decoding fails. Non-Ansible paths without Jinja markers
// return an unhandled Result immediately without decoding.
func ExtractFromJinjaSource(path string, normalized, original []byte) Result {
	if pathrule.IsExcludedYAMLPath(path) {
		return Result{}
	}
	hasJinja := bytes.Contains(normalized, []byte("{{")) ||
		bytes.Contains(normalized, []byte("{%")) ||
		bytes.Contains(normalized, []byte("{#"))
	if !hasJinja {
		return unavailableAnsibleResult(path, original)
	}
	quoted := quoteUnquotedJinjaLines(string(normalized))
	nodes, ok := decodeRawYAMLNodes(quoted)
	if !ok {
		return unavailableAnsibleResult(path, original)
	}
	return ExtractFromNodes(path, original, nodes)
}

func unavailableAnsibleResult(path string, original []byte) Result {
	if !IsAnsiblePath(path) {
		return Result{}
	}
	ev := shared.NewRuntimeEvidence(original)
	ev.State = "unavailable"
	return Result{Handled: true, RuntimeEvidence: ev}
}

func extractAnsibleFromCandidateNodes(original []byte, nodes []*yamlv3.Node) Result {
	ev := shared.NewRuntimeEvidence(original)
	secretEmitter := newSecretRefEmitter()
	for _, root := range nodes {
		extractNodeSecrets(root, "", secretEmitter)
	}

	rtEmitter := newRuntimeDepEmitter(&ev)
	vars := collectSafeVarsAndEmitRuntimeVars(nodes, rtEmitter)
	extractTasksFromNodes(nodes, vars, rtEmitter)

	variables := make([]map[string]any, 0, len(rtEmitter.deps)+len(secretEmitter.rows))
	variables = append(variables, rtEmitter.deps...)
	variables = append(variables, secretEmitter.rows...)

	return Result{
		Handled:         true,
		Variables:       variables,
		RuntimeEvidence: ev,
	}
}

// decodeYAMLNodesPreservingJinja decodes YAML while quoting unquoted Jinja
// template values so lookup(...) and variable expressions stay verbatim for
// AST inspection without altering line numbers.
func decodeYAMLNodesPreservingJinja(source string) ([]*yamlv3.Node, bool) {
	if nodes, ok := decodeRawYAMLNodes(source); ok {
		return nodes, true
	}
	quoted := quoteUnquotedJinjaLines(source)
	return decodeRawYAMLNodes(quoted)
}

func decodeRawYAMLNodes(source string) ([]*yamlv3.Node, bool) {
	decoder := yamlv3.NewDecoder(strings.NewReader(source))
	nodes := make([]*yamlv3.Node, 0, 1)
	for {
		var doc yamlv3.Node
		err := decoder.Decode(&doc)
		if err == io.EOF {
			return nodes, true
		}
		if err != nil {
			return nil, false
		}
		if len(doc.Content) == 0 {
			continue
		}
		nodes = append(nodes, doc.Content[0])
	}
}

// quoteUnquotedJinjaLines wraps bare `key: {{ ... }}` and `- {{ ... }}` values
// in YAML single quotes (escaping embedded single quotes) while keeping line
// numbers identical so raw lookup(...) expressions decode cleanly.
func quoteUnquotedJinjaLines(source string) string {
	lines := strings.Split(source, "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "{%") || strings.HasPrefix(trimmed, "{#") {
			lines[i] = ""
			continue
		}
		if idx := strings.Index(line, ":"); idx > 0 {
			rest := strings.TrimSpace(line[idx+1:])
			if strings.HasPrefix(rest, "{{") && strings.Contains(rest, "}}") {
				lines[i] = line[:idx+1] + " '" + strings.ReplaceAll(rest, "'", "''") + "'"
				continue
			}
		}
		if strings.HasPrefix(trimmed, "- {{") && strings.Contains(trimmed, "}}") {
			dash := strings.Index(line, "-")
			rest := strings.TrimSpace(line[dash+1:])
			lines[i] = line[:dash+1] + " '" + strings.ReplaceAll(rest, "'", "''") + "'"
		}
	}
	return strings.Join(lines, "\n")
}
