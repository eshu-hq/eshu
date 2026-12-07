// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package yaml

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/parser/cloudformation"
	"github.com/eshu-hq/eshu/go/internal/parser/shared"

	yamlv3 "gopkg.in/yaml.v3"
)

// Options configures one YAML parser execution.
type Options = shared.Options

// Parse reads one YAML-family file and returns the parser payload consumed by
// the parent engine.
func Parse(
	path string,
	isDependency bool,
	options Options,
) (map[string]any, error) {
	source, original, err := shared.ReadSourceWithOriginal(path)
	if err != nil {
		return nil, err
	}

	payload := yamlBasePayload(path, isDependency)
	filename := filepath.Base(path)
	if out, handled := parseChartFile(payload, path, filename, source, original, options); handled {
		return out, nil
	}
	if isHelmValuesFile(filename) {
		// Decode once and share the result between the base HelmValue
		// extraction and the Grafana observability extraction below — both
		// previously called DecodeDocuments independently on this same
		// source (issue #4847). A decode error or empty document set is
		// treated as "nothing to extract" by both extractors, matching the
		// prior per-call swallow-and-return-nil/no-op behavior.
		documents, _ := DecodeDocuments(string(source))
		if item := parseHelmValues(path, documents); item != nil {
			shared.AppendBucket(payload, "helm_values", item)
		}
		if len(documents) > 0 {
			if document, ok := documents[0].(map[string]any); ok {
				environment := helmImageOverrideEnvironment(path)
				for _, row := range collectHelmImageOverrides(document, path, environment) {
					shared.AppendBucket(payload, "image_overrides", row)
				}
				shared.SortNamedBucket(payload, "image_overrides")
			}
		}
		// Only the base values.yaml defines the chart's canonical values; emitting
		// HelmValueDefinition nodes from environment overrides (values-prod.yaml)
		// would let a template usage resolve to an override instead of the base.
		if isHelmBaseValuesFile(filename) {
			for _, row := range parseHelmValueDefinitions(source) {
				shared.AppendBucket(payload, "helm_value_definitions", row)
			}
			shared.SortNamedBucket(payload, "helm_value_definitions")
		}
		appendHelmGrafanaObservability(payload, path, documents)
		sortObservabilityBuckets(payload)
		if options.IndexSource {
			payload["source"] = string(source)
		}
		return payload, nil
	}
	if isHelmTemplateManifest(path) {
		for _, row := range parseHelmTemplateValueUsages(source) {
			shared.AppendBucket(payload, "helm_template_value_usages", row)
		}
		shared.SortNamedBucket(payload, "helm_template_value_usages")
		if options.IndexSource {
			payload["source"] = string(source)
		}
		return payload, nil
	}
	if isAtlantisConfig(filename) {
		// Atlantis configs are decoded directly from source (not the node-walked
		// document) so YAML anchors and merge keys in projects[] resolve. Both
		// buckets come from one shared unmarshal (issue #4846).
		rows, workflowRows, err := parseAtlantisFromSource(source, path)
		if err != nil {
			return nil, fmt.Errorf("parse atlantis config %q: %w", path, err)
		}
		for _, row := range rows {
			shared.AppendBucket(payload, "atlantis_projects", row)
		}
		shared.SortNamedBucket(payload, "atlantis_projects")
		for _, row := range workflowRows {
			shared.AppendBucket(payload, "atlantis_workflows", row)
		}
		shared.SortNamedBucket(payload, "atlantis_workflows")
		if options.IndexSource {
			payload["source"] = string(source)
		}
		return payload, nil
	}
	if isGitlabCIConfig(filename) {
		// GitLab CI configs are decoded directly from source (not the node-walked
		// document) so YAML anchors and merge keys in job definitions resolve.
		pipeline, jobs, err := parseGitlabCIFromSource(source, path)
		if err != nil {
			return nil, fmt.Errorf("parse gitlab ci config %q: %w", path, err)
		}
		if pipeline != nil {
			shared.AppendBucket(payload, "gitlab_pipelines", pipeline)
		}
		for _, row := range jobs {
			shared.AppendBucket(payload, "gitlab_jobs", row)
		}
		shared.SortNamedBucket(payload, "gitlab_pipelines")
		shared.SortNamedBucket(payload, "gitlab_jobs")
		if options.IndexSource {
			payload["source"] = string(source)
		}
		return payload, nil
	}
	if out, handled := parseAnsibleVaultPayload(payload, path, source, original, options); handled {
		return out, nil
	}

	// Decode standard YAML once (including files containing literal tabs or
	// quoted template strings) and share the resulting *yamlv3.Node roots across
	// Ansible classification, Stack resolution, and CloudFormation position
	// attribution. Only files that fail standard YAML decoding or contain
	// unquoted templating directives/expressions retry with template sanitization.
	documents, documentNodes, ansibleOut, handled, err := decodeYAMLDocuments(payload, path, source, original, options)
	if err != nil {
		return nil, fmt.Errorf("parse yaml file %q: %w", path, err)
	}
	if handled {
		return ansibleOut, nil
	}

	// The Stack resolver reuses this same decode, never a second parse.
	if out, handled := parseStackPayload(payload, filename, source, original, options, documents, documentNodes); handled {
		return out, nil
	}

	for index, document := range documents {
		object, ok := document.(map[string]any)
		if !ok {
			continue
		}
		var rootNode *yamlv3.Node
		if index < len(documentNodes) {
			rootNode = documentNodes[index]
		}
		appendYAMLDocument(payload, path, filename, object, rootNode, source)
	}

	sortYAMLNamedBuckets(payload)
	sortObservabilityBuckets(payload)
	attachEmptyAnsibleRuntimeEvidenceIfNeeded(payload, path, original)
	if options.IndexSource {
		payload["source"] = string(source)
	}
	return payload, nil
}

func sortYAMLNamedBuckets(payload map[string]any) {
	for _, bucket := range []string{
		"k8s_resources",
		"argocd_applications",
		"argocd_applicationsets",
		"crossplane_xrds",
		"crossplane_compositions",
		"crossplane_claims",
		"kustomize_overlays",
		"image_overrides",
		"flux_kustomizations",
		"flux_git_repositories",
		"flux_oci_repositories",
		"flux_buckets",
		"flux_helm_releases",
		"flux_helm_repositories",
		"helm_charts",
		"helm_values",
		"helm_value_definitions",
		"helm_template_value_usages",
		"cloudformation_resources",
		"cloudformation_parameters",
		"cloudformation_outputs",
		"cloudformation_conditions",
		"cloudformation_cross_stack_imports",
		"cloudformation_cross_stack_exports",
		"atlantis_projects",
		"atlantis_workflows",
		"gitlab_pipelines",
		"gitlab_jobs",
	} {
		shared.SortNamedBucket(payload, bucket)
	}
}

// parseChartFile attaches the Helm chart evidence and rows for a chart file.
// It reports whether it handled the file.
func parseChartFile(payload map[string]any, path, filename string, source, original []byte, options Options) (map[string]any, bool) {
	if !isHelmChartFile(filename) {
		return nil, false
	}
	ev := helmRuntimeEvidence(source)
	ev.BindOriginal(original)
	payload["iac_runtime_evidence"] = ev
	if item := parseHelmChart(path, source); item != nil {
		shared.AppendBucket(payload, "helm_charts", item)
	}
	if options.IndexSource {
		payload["source"] = string(source)
	}
	return payload, true
}

// parseStackPayload attaches the Stack resolver evidence for a stack.yaml
// file from the shared decode. It reports whether it handled the file: any
// other name, or a CloudFormation template carrying the name, falls through
// to the generic handling. The resolver is the only version declaration this
// reader owns; every other stack.yaml key stays out of runtime truth.
func parseStackPayload(payload map[string]any, filename string, source, original []byte, options Options, documents []any, documentNodes []*yamlv3.Node) (map[string]any, bool) {
	if !isStackFile(filename) {
		return nil, false
	}
	evidence, ok := stackEvidenceFromDecoded(source, documents, documentNodes)
	if !ok {
		return nil, false
	}
	evidence.BindOriginal(original)
	payload["haskell_runtime_evidence"] = evidence
	if options.IndexSource {
		payload["source"] = string(source)
	}
	return payload, true
}

func yamlBasePayload(path string, isDependency bool) map[string]any {
	payload := shared.BasePayload(path, "yaml", isDependency)
	payload["k8s_resources"] = []map[string]any{}
	payload["argocd_applications"] = []map[string]any{}
	payload["argocd_applicationsets"] = []map[string]any{}
	payload["crossplane_xrds"] = []map[string]any{}
	payload["crossplane_compositions"] = []map[string]any{}
	payload["crossplane_claims"] = []map[string]any{}
	payload["kustomize_overlays"] = []map[string]any{}
	payload["image_overrides"] = []map[string]any{}
	payload["flux_kustomizations"] = []map[string]any{}
	payload["flux_git_repositories"] = []map[string]any{}
	payload["flux_oci_repositories"] = []map[string]any{}
	payload["flux_buckets"] = []map[string]any{}
	payload["flux_helm_releases"] = []map[string]any{}
	payload["flux_helm_repositories"] = []map[string]any{}
	payload["helm_charts"] = []map[string]any{}
	payload["helm_values"] = []map[string]any{}
	payload["helm_value_definitions"] = []map[string]any{}
	payload["helm_template_value_usages"] = []map[string]any{}
	payload["cloudformation_resources"] = []map[string]any{}
	payload["cloudformation_parameters"] = []map[string]any{}
	payload["cloudformation_outputs"] = []map[string]any{}
	payload["cloudformation_conditions"] = []map[string]any{}
	payload["cloudformation_cross_stack_imports"] = []map[string]any{}
	payload["cloudformation_cross_stack_exports"] = []map[string]any{}
	payload["cloudformation_position_fallbacks"] = []map[string]any{}
	payload["atlantis_projects"] = []map[string]any{}
	payload["atlantis_workflows"] = []map[string]any{}
	payload["gitlab_pipelines"] = []map[string]any{}
	payload["gitlab_jobs"] = []map[string]any{}
	payload["variables"] = []map[string]any{}
	initObservabilityBuckets(payload)
	return payload
}

func appendYAMLDocument(payload map[string]any, path string, filename string, document map[string]any, rootNode *yamlv3.Node, source []byte) {
	lineNumber := shared.IntValue(document["__eshu_line_number"])
	delete(document, "__eshu_line_number")
	if lineNumber <= 0 {
		lineNumber = 1
	}
	if isPubspecDependencyFile(filename) {
		appendPubspecDependencyRows(payload, filename, document, path, lineNumber)
		if isPubspecManifestFile(filename) {
			payload["dart_runtime_evidence"] = pubspecRuntimeEvidenceFromNode(source, rootNode)
		}
		return
	}
	if cloudformation.IsTemplate(document) {
		positions, fallbacks := cloudformationPositionsFromRoot(rootNode, document)
		for _, fallback := range fallbacks {
			shared.AppendBucket(payload, "cloudformation_position_fallbacks", map[string]any{
				"path":        path,
				"section":     fallback.Section,
				"reason":      fallback.Reason,
				"line_number": firstPositiveInt(fallback.Line, lineNumber),
			})
		}
		result := cloudformation.ParseWithPositions(document, path, lineNumber, "yaml", positions)
		payload["cloudformation_resources"] = append(payload["cloudformation_resources"].([]map[string]any), result.Resources...)
		payload["cloudformation_parameters"] = append(payload["cloudformation_parameters"].([]map[string]any), result.Params...)
		payload["cloudformation_outputs"] = append(payload["cloudformation_outputs"].([]map[string]any), result.Outputs...)
		payload["cloudformation_conditions"] = append(payload["cloudformation_conditions"].([]map[string]any), result.Conditions...)
		payload["cloudformation_cross_stack_imports"] = append(payload["cloudformation_cross_stack_imports"].([]map[string]any), result.Imports...)
		payload["cloudformation_cross_stack_exports"] = append(payload["cloudformation_cross_stack_exports"].([]map[string]any), result.Exports...)
		return
	}

	apiVersion, _ := document["apiVersion"].(string)
	kind, _ := document["kind"].(string)
	metadata, _ := document["metadata"].(map[string]any)
	if metadata == nil {
		metadata = map[string]any{}
	}

	if isKustomization(apiVersion, filename) {
		shared.AppendBucket(payload, "kustomize_overlays", parseKustomization(document, path, lineNumber))
		// imageOverrideDirectoryEnvironment (image_overrides.go), not
		// environmentFromPath directly: it requires <env> to be a real
		// directory and lowercases the result, matching the guards
		// helmImageOverrideEnvironment applies for the Helm producer
		// (issue #5440 P1, independent review).
		environment := imageOverrideDirectoryEnvironment(path)
		for _, row := range collectKustomizeImageOverrides(document, path, environment, lineNumber) {
			shared.AppendBucket(payload, "image_overrides", row)
		}
		return
	}
	if isFluxKustomization(apiVersion, kind) {
		shared.AppendBucket(payload, "flux_kustomizations", parseFluxKustomization(document, metadata, path, lineNumber))
		return
	}
	if isFluxGitRepository(apiVersion, kind) {
		shared.AppendBucket(payload, "flux_git_repositories", parseFluxGitRepository(document, metadata, path, lineNumber))
		return
	}
	if isFluxOCIRepository(apiVersion, kind) {
		shared.AppendBucket(payload, "flux_oci_repositories", parseFluxOCIRepository(document, metadata, path, lineNumber))
		return
	}
	if isFluxBucket(apiVersion, kind) {
		shared.AppendBucket(payload, "flux_buckets", parseFluxBucket(document, metadata, path, lineNumber))
		return
	}
	if isFluxHelmRelease(apiVersion, kind) {
		shared.AppendBucket(payload, "flux_helm_releases", parseFluxHelmRelease(document, metadata, path, lineNumber))
		return
	}
	if isFluxHelmRepository(apiVersion, kind) {
		shared.AppendBucket(payload, "flux_helm_repositories", parseFluxHelmRepository(document, metadata, path, lineNumber))
		return
	}
	if strings.TrimSpace(apiVersion) == "" || strings.TrimSpace(kind) == "" {
		return
	}
	if !appendAppliedObservabilityFromDocument(payload, path, document, metadata, apiVersion, kind, lineNumber) {
		appendGrafanaObservabilityFromDocument(payload, path, document, metadata, apiVersion, kind, lineNumber)
	}
	if isArgoCDApplication(apiVersion, kind) {
		shared.AppendBucket(payload, "argocd_applications", parseArgoCDApplication(document, metadata, path, lineNumber))
		return
	}
	if isArgoCDApplicationSet(apiVersion, kind) {
		shared.AppendBucket(payload, "argocd_applicationsets", parseArgoCDApplicationSet(document, metadata, path, lineNumber))
		return
	}
	if isCrossplaneXRD(apiVersion, kind) {
		shared.AppendBucket(payload, "crossplane_xrds", parseCrossplaneXRD(document, metadata, path, lineNumber))
		return
	}
	if isCrossplaneComposition(apiVersion, kind) {
		shared.AppendBucket(payload, "crossplane_compositions", parseCrossplaneComposition(document, metadata, path, lineNumber))
		return
	}
	// A Crossplane Claim is intentionally not classified here — see the
	// comment above parseK8sResource in semantics.go (issue #5347). It flows
	// through to k8s_resources like any other generic Kubernetes object; the
	// reducer correlation layer classifies it against crossplane_xrds and
	// materializes the SATISFIED_BY edge.
	shared.AppendBucket(payload, "k8s_resources", parseK8sResource(document, metadata, apiVersion, kind, path, lineNumber))
}

// DecodeDocuments decodes one YAML source string into document values while
// preserving the top-level line number on map documents.
func DecodeDocuments(source string) ([]any, error) {
	documents, _, err := decodeDocumentsWithNodes(source)
	return documents, err
}

// decodeDocumentsWithNodes decodes source in a single pass and returns both
// the flattened document values DecodeDocuments has always produced and each
// document's raw *yamlv3.Node root, index-aligned with documents (both slices
// apply the identical empty-document skip rule below, so index i in one
// slice always corresponds to index i in the other).
//
// Retaining the root node costs nothing beyond appending a pointer this same
// decode pass already produced -- yamlNodeToAny reads node.Content[0] to
// build the flattened value regardless, so root is already in hand. This
// lets a CloudFormation/SAM document (cloudformationPositionsFromRoot) reuse
// the identical node tree for real per-entity line positions instead of
// paying for a second full decode of the same source, which used to roughly
// double CFN parse time (issue #5328 performance recovery; the prior
// decodeDocumentNodes second pass is retired). Every document's root is
// retained regardless of its eventual document type: non-CFN documents pay
// only the O(1) append, never a second parse, so this stays free for the
// overwhelming majority of YAML files (Kubernetes manifests, Argo CD,
// Crossplane, Kustomize) that never read documentNodes at all.
func decodeDocumentsWithNodes(source string) ([]any, []*yamlv3.Node, error) {
	decoder := yamlv3.NewDecoder(strings.NewReader(source))
	documents := make([]any, 0)
	nodes := make([]*yamlv3.Node, 0)
	for {
		var node yamlv3.Node
		err := decoder.Decode(&node)
		if err != nil {
			if err.Error() == "EOF" {
				return documents, nodes, nil
			}
			return nil, nil, err
		}
		if len(node.Content) == 0 {
			continue
		}
		root := node.Content[0]
		value, err := yamlNodeToAny(root)
		if err != nil {
			return nil, nil, err
		}
		if object, ok := value.(map[string]any); ok {
			object["__eshu_line_number"] = root.Line
			documents = append(documents, object)
			nodes = append(nodes, root)
			continue
		}
		documents = append(documents, value)
		nodes = append(nodes, root)
	}
}

// SanitizeTemplating removes or quotes common templating forms that would
// otherwise prevent YAML decoding without evaluating those templates.
func SanitizeTemplating(source string) string {
	sanitized, _ := sanitizeTemplating(source, true)
	return sanitized
}

func sanitizeTemplating(source string, expandTabs bool) (string, bool) {
	lines := strings.Split(source, "\n")
	sanitized := make([]string, 0, len(lines))
	changed := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "{%") || strings.HasPrefix(trimmed, "{#") {
			changed = true
			continue
		}
		replaced := line
		if prefix, expr, suffix, ok := splitTemplatedMapping(line); ok {
			replaced = prefix + `"` + expr + `"` + suffix
			changed = true
		}
		if prefix, expr, suffix, ok := splitTemplatedSequence(replaced); ok {
			replaced = prefix + `"` + expr + `"` + suffix
			changed = true
		}
		if expandTabs && strings.ContainsRune(replaced, '\t') {
			replaced = strings.ReplaceAll(replaced, "\t", "  ")
			changed = true
		}
		sanitized = append(sanitized, replaced)
	}
	if !changed {
		return source, false
	}
	return strings.Join(sanitized, "\n"), true
}

func splitTemplatedMapping(line string) (string, string, string, bool) {
	index := strings.Index(line, ":")
	if index <= 0 {
		return "", "", "", false
	}
	prefix := line[:index+1]
	suffix := strings.TrimSpace(line[index+1:])
	if !strings.HasPrefix(suffix, "{{") || !strings.Contains(suffix, "}}") {
		return "", "", "", false
	}
	return prefix + " ", "__ESHU_JINJA_EXPR__", "", true
}

func splitTemplatedSequence(line string) (string, string, string, bool) {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "- {{") || !strings.Contains(trimmed, "}}") {
		return "", "", "", false
	}
	prefix := line[:strings.Index(line, "-")+1] + " "
	return prefix, "__ESHU_JINJA_EXPR__", "", true
}
