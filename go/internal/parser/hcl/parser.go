// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package hcl

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	packercontract "github.com/eshu-hq/eshu-sdk/parsercontract/packer"
	tfresource "github.com/eshu-hq/eshu-sdk/parsercontract/terraform/resource"
	"github.com/eshu-hq/eshu/go/internal/parser/packer"
	"github.com/eshu-hq/eshu/go/internal/parser/shared"

	"github.com/hashicorp/hcl/v2/hclparse"
	"github.com/hashicorp/hcl/v2/hclsyntax"
)

// Parse extracts Terraform and Terragrunt payload buckets from one HCL file.
func Parse(
	path string,
	isDependency bool,
	options shared.Options,
) (map[string]any, error) {
	source, original, err := shared.ReadSourceWithOriginal(path)
	if err != nil {
		return nil, err
	}

	parser := hclparse.NewParser()
	var body *hclsyntax.Body
	if isTFVarsJSONPath(path) {
		tfVarsBody, err := parseTFVarsJSONBody(parser, source, path)
		if err != nil {
			return nil, err
		}
		body = tfVarsBody
	} else {
		file, diags := parser.ParseHCL(source, path)
		if diags.HasErrors() {
			return nil, fmt.Errorf("parse hcl file %q: %s", path, diags.Error())
		}

		parsed, ok := file.Body.(*hclsyntax.Body)
		if !ok {
			return nil, fmt.Errorf("parse hcl file %q: unsupported body type %T", path, file.Body)
		}
		body = parsed
	}

	payload := hclBasePayload(path, isDependency)
	if packercontract.IsHCLPath(path) {
		result := packer.ParseHCL(path, body, source)
		result.RuntimeEvidence.BindOriginal(original)
		if len(result.Variables) > 0 {
			payload["variables"] = result.Variables
			shared.SortNamedBucket(payload, "variables")
		}
		payload["iac_runtime_evidence"] = result.RuntimeEvidence
		if len(result.Metadata) > 0 {
			payload["packer_metadata"] = result.Metadata
		}
		if options.IndexSource {
			payload["source"] = string(source)
		}
		return payload, nil
	}
	if strings.HasSuffix(strings.ToLower(path), ".tf") || strings.EqualFold(filepath.Base(path), "terragrunt.hcl") {
		ev := runtimeEvidence(body, source, strings.EqualFold(filepath.Base(path), "terragrunt.hcl"))
		ev.BindOriginal(original)
		payload["iac_runtime_evidence"] = ev
	}
	if isTerraformLockFile(path) {
		for _, row := range parseTerraformLockProviders(body, source, path) {
			shared.AppendBucket(payload, "terraform_lock_providers", row)
		}
	} else if strings.EqualFold(filepath.Base(path), "terragrunt.hcl") {
		shared.AppendBucket(payload, "terragrunt_configs", parseTerragruntConfig(body, source, path))
		for _, row := range parseTerragruntModuleSources(body, source, path) {
			shared.AppendBucket(payload, "terraform_modules", row)
		}
		for _, row := range parseTerragruntDependencies(body, source, path) {
			shared.AppendBucket(payload, "terragrunt_dependencies", row)
		}
		for _, row := range parseTerragruntLocals(body, source, path) {
			shared.AppendBucket(payload, "terragrunt_locals", row)
		}
		for _, row := range parseTerragruntInputs(body, source, path) {
			shared.AppendBucket(payload, "terragrunt_inputs", row)
		}
		for _, row := range parseTerragruntRemoteStates(body, source, path) {
			shared.AppendBucket(payload, "terragrunt_remote_states", row)
		}
		includeRows, includeWarnings := resolveTerragruntRemoteStateFromIncludes(body, path)
		for _, row := range includeRows {
			shared.AppendBucket(payload, "terragrunt_remote_states", row)
		}
		for _, row := range includeWarnings {
			shared.AppendBucket(payload, "terragrunt_include_warnings", row)
		}
	} else {
		parseTerraformBlocks(payload, body, source, path)
		// A resource takes the environment its directory declares, such as
		// environments/<env>/; a module or root with no such directory leaves
		// the key absent (issue #12642).
		shared.ApplyPathEnvironment(payload, options.RepoRoot, path, "terraform_resources")
		for bucket, rows := range parseGrafanaDeclarations(body, source, path) {
			for _, row := range rows {
				shared.AppendBucket(payload, bucket, row)
			}
		}
		for _, row := range parsePagerDutyDeclarations(body, source, path) {
			shared.AppendBucket(payload, "pagerduty_declarations", row)
		}
		for _, row := range parseTerraformBackends(body, source, path) {
			shared.AppendBucket(payload, "terraform_backends", row)
		}
	}

	shared.SortNamedBucket(payload, "terraform_blocks")
	shared.SortNamedBucket(payload, "terraform_resources")
	shared.SortNamedBucket(payload, "terraform_variables")
	shared.SortNamedBucket(payload, "terraform_outputs")
	shared.SortNamedBucket(payload, "terraform_modules")
	shared.SortNamedBucket(payload, "terraform_data_sources")
	shared.SortNamedBucket(payload, "terraform_providers")
	shared.SortNamedBucket(payload, "terraform_locals")
	shared.SortNamedBucket(payload, "terraform_backends")
	shared.SortNamedBucket(payload, "terraform_imports")
	shared.SortNamedBucket(payload, "terraform_moved_blocks")
	shared.SortNamedBucket(payload, "terraform_removed_blocks")
	shared.SortNamedBucket(payload, "terraform_checks")
	shared.SortNamedBucket(payload, "terraform_lock_providers")
	shared.SortNamedBucket(payload, "pagerduty_declarations")
	shared.SortNamedBucket(payload, "observability_declared_folders")
	shared.SortNamedBucket(payload, "observability_declared_dashboards")
	shared.SortNamedBucket(payload, "observability_declared_datasources")
	shared.SortNamedBucket(payload, "observability_declared_alert_rules")
	shared.SortNamedBucket(payload, "observability_coverage_warnings")
	shared.SortNamedBucket(payload, "terragrunt_configs")
	shared.SortNamedBucket(payload, "terragrunt_dependencies")
	shared.SortNamedBucket(payload, "terragrunt_locals")
	shared.SortNamedBucket(payload, "terragrunt_inputs")
	shared.SortNamedBucket(payload, "terragrunt_remote_states")
	shared.SortNamedBucket(payload, "terragrunt_include_warnings")
	if options.IndexSource {
		payload["source"] = string(source)
	}
	return payload, nil
}

func hclBasePayload(path string, isDependency bool) map[string]any {
	payload := shared.BasePayload(path, "hcl", isDependency)
	payload["terraform_blocks"] = []map[string]any{}
	payload["terraform_resources"] = []map[string]any{}
	payload["terraform_variables"] = []map[string]any{}
	payload["terraform_outputs"] = []map[string]any{}
	payload["terraform_modules"] = []map[string]any{}
	payload["terraform_data_sources"] = []map[string]any{}
	payload["terraform_providers"] = []map[string]any{}
	payload["terraform_locals"] = []map[string]any{}
	payload["terraform_backends"] = []map[string]any{}
	payload["terraform_imports"] = []map[string]any{}
	payload["terraform_moved_blocks"] = []map[string]any{}
	payload["terraform_removed_blocks"] = []map[string]any{}
	payload["terraform_checks"] = []map[string]any{}
	payload["terraform_lock_providers"] = []map[string]any{}
	payload["pagerduty_declarations"] = []map[string]any{}
	payload["observability_declared_folders"] = []map[string]any{}
	payload["observability_declared_dashboards"] = []map[string]any{}
	payload["observability_declared_datasources"] = []map[string]any{}
	payload["observability_declared_alert_rules"] = []map[string]any{}
	payload["observability_coverage_warnings"] = []map[string]any{}
	payload["terragrunt_configs"] = []map[string]any{}
	payload["terragrunt_dependencies"] = []map[string]any{}
	payload["terragrunt_locals"] = []map[string]any{}
	payload["terragrunt_inputs"] = []map[string]any{}
	payload["terragrunt_remote_states"] = []map[string]any{}
	return payload
}

func parseTerraformBlocks(payload map[string]any, body *hclsyntax.Body, source []byte, path string) {
	providerMetadata := collectRequiredProviders(body, source)

	for _, block := range body.Blocks {
		switch block.Type {
		case "resource":
			if row := parseTerraformResourceBlock(block, source, path); row != nil {
				shared.AppendBucket(payload, "terraform_resources", row)
			}
		case "variable":
			if len(block.Labels) == 0 {
				continue
			}
			shared.AppendBucket(payload, "terraform_variables", map[string]any{
				"name":        block.Labels[0],
				"line_number": block.TypeRange.Start.Line,
				"var_type":    attributeValue(block.Body.Attributes["type"], source),
				"default":     attributeValue(block.Body.Attributes["default"], source),
				"description": attributeValue(block.Body.Attributes["description"], source),
				"path":        path,
				"lang":        "hcl",
			})
		case "output":
			if len(block.Labels) == 0 {
				continue
			}
			shared.AppendBucket(payload, "terraform_outputs", map[string]any{
				"name":        block.Labels[0],
				"line_number": block.TypeRange.Start.Line,
				"description": attributeValue(block.Body.Attributes["description"], source),
				"value":       attributeValue(block.Body.Attributes["value"], source),
				"path":        path,
				"lang":        "hcl",
			})
		case "module":
			if len(block.Labels) == 0 {
				continue
			}
			row := map[string]any{
				"name":            block.Labels[0],
				"line_number":     block.TypeRange.Start.Line,
				"source":          attributeValue(block.Body.Attributes["source"], source),
				"version":         attributeValue(block.Body.Attributes["version"], source),
				"deployment_name": attributeValue(block.Body.Attributes["name"], source),
				"repo_name":       attributeValue(block.Body.Attributes["repo_name"], source),
				"create_deploy":   attributeValue(block.Body.Attributes["create_deploy"], source),
				"cluster_name":    attributeValue(block.Body.Attributes["cluster_name"], source),
				"zone_id":         attributeValue(block.Body.Attributes["zone_id"], source),
				"path":            path,
				"lang":            "hcl",
			}
			if deployConf := objectAttributeMap(block.Body.Attributes["deploy_conf"], source); len(deployConf) > 0 {
				row["deploy_entry_point"] = deployConf["ENTRY_POINT"]
			}
			shared.AppendBucket(payload, "terraform_modules", row)
		case "data":
			if len(block.Labels) < 2 {
				continue
			}
			row := map[string]any{
				"name":        block.Labels[0] + "." + block.Labels[1],
				"line_number": block.TypeRange.Start.Line,
				"data_type":   block.Labels[0],
				"data_name":   block.Labels[1],
				"path":        path,
				"lang":        "hcl",
			}
			addTerraformTypeClassification(row, block.Labels[0])
			enrichTerraformRemoteStateDataRow(row, block, source)
			shared.AppendBucket(payload, "terraform_data_sources", row)
		case "provider":
			if len(block.Labels) == 0 {
				continue
			}
			metadata := providerMetadata[block.Labels[0]]
			shared.AppendBucket(payload, "terraform_providers", map[string]any{
				"name":        block.Labels[0],
				"line_number": block.TypeRange.Start.Line,
				"source":      metadata["source"],
				"version":     metadata["version"],
				"alias":       attributeValue(block.Body.Attributes["alias"], source),
				"region":      attributeValue(block.Body.Attributes["region"], source),
				"path":        path,
				"lang":        "hcl",
			})
		case "locals":
			for _, item := range sortedAttributes(block.Body.Attributes) {
				name := item.name
				attribute := item.attribute
				shared.AppendBucket(payload, "terraform_locals", map[string]any{
					"name":        name,
					"line_number": attribute.NameRange.Start.Line,
					"value":       expressionText(attribute.Expr, source),
					"path":        path,
					"lang":        "hcl",
				})
			}
		case "terraform":
			blockProviders := collectBlockRequiredProviders(block, source)
			shared.AppendBucket(payload, "terraform_blocks", parseTerraformBlockRow(block, blockProviders, path))
		case "import":
			shared.AppendBucket(payload, "terraform_imports", parseTerraformImportBlock(block, source, path))
		case "moved":
			shared.AppendBucket(payload, "terraform_moved_blocks", parseTerraformMovedBlock(block, source, path))
		case "removed":
			shared.AppendBucket(payload, "terraform_removed_blocks", parseTerraformRemovedBlock(block, source, path))
		case "check":
			if len(block.Labels) == 0 {
				continue
			}
			shared.AppendBucket(payload, "terraform_checks", parseTerraformCheckBlock(block, path))
		}
	}
}

func parseTerraformResourceBlock(block *hclsyntax.Block, source []byte, path string) map[string]any {
	if len(block.Labels) < 2 {
		return nil
	}
	row := map[string]any{
		"name":          block.Labels[0] + "." + block.Labels[1],
		"line_number":   block.TypeRange.Start.Line,
		"resource_type": block.Labels[0],
		"resource_name": block.Labels[1],
		"path":          path,
		"lang":          "hcl",
	}
	addTerraformTypeClassification(row, block.Labels[0])
	if countAttr := block.Body.Attributes["count"]; countAttr != nil {
		count := strings.TrimSpace(sourceRange(source, countAttr.Expr.Range()))
		if count != "" {
			row["count"] = count
		}
	}
	if forEachAttr := block.Body.Attributes["for_each"]; forEachAttr != nil {
		forEach := strings.TrimSpace(sourceRange(source, forEachAttr.Expr.Range()))
		if forEach != "" {
			row["for_each"] = forEach
		}
	}
	if known, unknown := extractResourceAttributes(block); len(known) > 0 || len(unknown) > 0 {
		if len(known) > 0 {
			row["attributes"] = known
		}
		if len(unknown) > 0 {
			row["unknown_attributes"] = unknown
		}
	}
	if refs := extractResourceReferences(block); len(refs) > 0 {
		row["attribute_references"] = refs
	}
	return row
}

func parseTerraformBlockRow(block *hclsyntax.Block, providerMetadata map[string]map[string]string, path string) map[string]any {
	requiredProviders, requiredProviderSources, requiredProviderVersions, requiredProviderCount := collectRequiredProviderSummaries(providerMetadata)
	row := map[string]any{
		"name":                      "terraform",
		"line_number":               block.TypeRange.Start.Line,
		"required_providers":        requiredProviders,
		"required_provider_sources": requiredProviderSources,
		"required_provider_count":   requiredProviderCount,
		"path":                      path,
		"lang":                      "hcl",
	}
	if len(requiredProviderVersions) > 0 {
		row["required_provider_versions"] = requiredProviderVersions
	}
	return row
}

func addTerraformTypeClassification(row map[string]any, terraformType string) {
	provider, _, ok := strings.Cut(strings.TrimSpace(terraformType), "_")
	if !ok || provider == "" {
		return
	}
	row["provider"] = provider
	if service := tfresource.ClassifyResourceService(terraformType); service != "" {
		row["resource_service"] = service
	}
	row["resource_category"] = tfresource.ClassifyResourceCategory(terraformType)
}

func collectRequiredProviders(body *hclsyntax.Body, source []byte) map[string]map[string]string {
	result := make(map[string]map[string]string)
	for _, block := range body.Blocks {
		if block.Type != "terraform" {
			continue
		}
		for name, attrs := range collectBlockRequiredProviders(block, source) {
			result[name] = attrs
		}
	}
	return result
}

func collectBlockRequiredProviders(block *hclsyntax.Block, source []byte) map[string]map[string]string {
	result := make(map[string]map[string]string)
	for _, child := range block.Body.Blocks {
		if child.Type != "required_providers" {
			continue
		}
		for _, item := range sortedAttributes(child.Body.Attributes) {
			result[item.name] = objectAttributeMap(item.attribute, source)
		}
	}
	return result
}

func collectRequiredProviderSummaries(metadata map[string]map[string]string) (string, string, map[string]string, int) {
	if len(metadata) == 0 {
		return "", "", nil, 0
	}

	names := make([]string, 0, len(metadata))
	sources := make([]string, 0, len(metadata))
	var versions map[string]string
	for name, provider := range metadata {
		names = append(names, name)
		if source := strings.TrimSpace(provider["source"]); source != "" {
			sources = append(sources, fmt.Sprintf("%s=%s", name, source))
		}
		if version := strings.TrimSpace(provider["version"]); version != "" {
			if versions == nil {
				versions = make(map[string]string)
			}
			versions[name] = version
		}
	}
	sort.Strings(names)
	sort.Strings(sources)
	return strings.Join(names, ","), strings.Join(sources, ","), versions, len(metadata)
}
