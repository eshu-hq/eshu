// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package yaml

import (
	"bytes"

	"github.com/eshu-hq/eshu/go/internal/parser/cloudformation"
	"github.com/eshu-hq/eshu/go/internal/parser/shared"
	"github.com/eshu-hq/eshu/go/internal/parser/yaml/ansible"
	yamlv3 "gopkg.in/yaml.v3"

	"github.com/eshu-hq/eshu-sdk/parsercontract/pathrule"
)

// isStackFile reports whether filename is a Stack manifest. Stack reads only
// the exact name stack.yaml, so stack.yaml.lock, cabal.project and freeze
// files never match.
func isStackFile(filename string) bool {
	return filename == "stack.yaml"
}

// stackEvidenceFromDecoded reads the root resolver from the single shared
// decode the generic YAML path already produced, so native parsing never
// pays for a second pass over the same source. ok is false when the file is
// a CloudFormation template that happens to carry the stack.yaml name, so
// the generic handling keeps owning it. Only a plain string scalar declares
// a resolver: a custom-snapshot mapping or any other shape is a counted
// rejection, never a version. A file without a resolver is absent, distinct
// from a malformed file, which stays a decode error for the caller. Source
// positions come from that shared decode.
func stackEvidenceFromDecoded(source []byte, documents []any, nodes []*yamlv3.Node) (evidence shared.RuntimeEvidence, ok bool) {
	evidence = shared.NewRuntimeEvidence(source)
	if evidence.State == "over_cap" || len(documents) == 0 {
		return evidence, true
	}
	object, isMap := documents[0].(map[string]any)
	if !isMap {
		evidence.State = "unavailable"
		return evidence, true
	}
	if cloudformation.IsTemplate(object) {
		return shared.RuntimeEvidence{}, false
	}
	var root *yamlv3.Node
	if len(nodes) > 0 {
		root = nodes[0]
	}
	if root == nil || root.Kind != yamlv3.MappingNode {
		evidence.State = "unavailable"
		return evidence, true
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		key, value := root.Content[i], root.Content[i+1]
		if key.Value != "resolver" {
			continue
		}
		if value.Kind != yamlv3.ScalarNode || value.Tag != "!!str" {
			evidence.Rejected++
			continue
		}
		evidence.Add("stack_yaml_resolver", "haskell", value.Value, value.Line)
	}
	return evidence, true
}

// ExtractStackRuntimeEvidence reads a supplied stack.yaml body for
// content-only callers: one decode, the same scalar-only resolver rule, and
// a CloudFormation template carrying the stack.yaml name reads as absent.
// Native parsing uses stackEvidenceFromDecoded on its existing decode.
func ExtractStackRuntimeEvidence(source []byte) shared.RuntimeEvidence {
	evidence := shared.NewRuntimeEvidence(source)
	if evidence.State == "over_cap" {
		return evidence
	}
	var document yamlv3.Node
	if err := yamlv3.Unmarshal(source, &document); err != nil || len(document.Content) == 0 {
		if err != nil {
			evidence.State = "unavailable"
		}
		return evidence
	}
	root := document.Content[0]
	if root.Kind != yamlv3.MappingNode {
		evidence.State = "unavailable"
		return evidence
	}
	if value, err := yamlNodeToAny(root); err == nil {
		if object, isMap := value.(map[string]any); isMap && cloudformation.IsTemplate(object) {
			return shared.NewRuntimeEvidence(source)
		}
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		key, value := root.Content[i], root.Content[i+1]
		if key.Value != "resolver" {
			continue
		}
		if value.Kind != yamlv3.ScalarNode || value.Tag != "!!str" {
			evidence.Rejected++
			continue
		}
		evidence.Add("stack_yaml_resolver", "haskell", value.Value, value.Line)
	}
	return evidence
}

// helmRuntimeEvidence reads kubeVersion from the root of the same chart bytes.
func helmRuntimeEvidence(source []byte) shared.RuntimeEvidence {
	evidence := shared.NewRuntimeEvidence(source)
	if evidence.State == "over_cap" {
		return evidence
	}
	var document yamlv3.Node
	if err := yamlv3.Unmarshal(source, &document); err != nil || len(document.Content) != 1 {
		evidence.State = "unavailable"
		return evidence
	}
	root := document.Content[0]
	if root.Kind != yamlv3.MappingNode {
		evidence.State = "unavailable"
		return evidence
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		key, value := root.Content[i], root.Content[i+1]
		if key.Value != "kubeVersion" {
			continue
		}
		if value.Kind != yamlv3.ScalarNode || value.Tag != "!!str" {
			evidence.Rejected++
			continue
		}
		evidence.Add("helm_chart_kube_version", "kubernetes", value.Value, value.Line)
	}
	return evidence
}

func parseAnsibleVaultPayload(payload map[string]any, path string, source, original []byte, options Options) (map[string]any, bool) {
	if !ansible.IsVaultFile(source) {
		return nil, false
	}
	return applyAnsibleResult(payload, source, original, options, ansible.ExtractVault(path, original)), true
}

func decodeYAMLDocuments(
	payload map[string]any,
	path string,
	source, original []byte,
	options Options,
) ([]any, []*yamlv3.Node, map[string]any, bool, error) {
	excluded := pathrule.IsExcludedYAMLPath(path)
	hasTemplating := hasYAMLTemplating(source)
	hasTab := bytes.IndexByte(source, '\t') >= 0
	sanitizedOnFirstPass := excluded && hasTemplating

	var (
		documents     []any
		documentNodes []*yamlv3.Node
		err           error
	)
	if sanitizedOnFirstPass {
		documents, documentNodes, err = decodeDocumentsWithNodes(SanitizeTemplating(string(source)))
	} else {
		documents, documentNodes, err = decodeDocumentsWithNodes(string(source))
	}

	if err != nil {
		if !excluded {
			if result := ansible.ExtractFromJinjaSource(path, source, original); result.Handled {
				return nil, nil, applyAnsibleResult(payload, source, original, options, result), true, nil
			}
		}
		if !sanitizedOnFirstPass && (hasTemplating || hasTab) {
			if sanitized, changed := sanitizeTemplating(string(source), true); changed {
				documents, documentNodes, err = decodeDocumentsWithNodes(sanitized)
			}
		}
		if err != nil {
			return nil, nil, nil, false, err
		}
		return documents, documentNodes, nil, false, nil
	}

	if !excluded {
		if result := ansible.ExtractFromNodes(path, original, documentNodes); result.Handled {
			return nil, nil, applyAnsibleResult(payload, source, original, options, result), true, nil
		}
		if hasTemplating {
			if sanitized, changed := sanitizeTemplating(string(source), false); changed {
				if sanitizedDocs, sanitizedNodes, sanitizedErr := decodeDocumentsWithNodes(sanitized); sanitizedErr == nil {
					documents, documentNodes = sanitizedDocs, sanitizedNodes
				}
			}
		}
	}
	return documents, documentNodes, nil, false, nil
}

func hasYAMLTemplating(source []byte) bool {
	return bytes.Contains(source, []byte("{{")) ||
		bytes.Contains(source, []byte("{%")) ||
		bytes.Contains(source, []byte("{#"))
}

func applyAnsibleResult(payload map[string]any, source, original []byte, options Options, result ansible.Result) map[string]any {
	result.RuntimeEvidence.BindOriginal(original)
	for _, row := range result.Variables {
		shared.AppendBucket(payload, "variables", row)
	}
	shared.SortNamedBucket(payload, "variables")
	payload["iac_runtime_evidence"] = result.RuntimeEvidence
	if options.IndexSource {
		payload["source"] = string(source)
	}
	return payload
}

func attachEmptyAnsibleRuntimeEvidenceIfNeeded(payload map[string]any, path string, original []byte) {
	if _, present := payload["iac_runtime_evidence"]; present {
		return
	}
	if ansible.IsAnsiblePath(path) {
		payload["iac_runtime_evidence"] = shared.NewRuntimeEvidence(original)
	}
}
