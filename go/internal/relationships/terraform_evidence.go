// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"regexp"
	"strings"

	"github.com/eshu-hq/eshu-sdk/factschema"

	tfremote "github.com/eshu-hq/eshu/go/internal/tfstate/remote"
)

var (
	terraformRegistrySourcePattern = regexp.MustCompile(`^[a-z0-9._-]+/[a-z0-9._-]+/[a-z0-9._-]+(?://.*)?$`)
	evidenceQuotedStringPattern    = regexp.MustCompile(`"([^"]+)"`)
)

func normalizeTerraformEvidencePathExpression(expression string) string {
	trimmed := strings.TrimSpace(expression)
	if trimmed == "" {
		return ""
	}
	trimmed = strings.TrimSuffix(trimmed, ",")
	trimmed = strings.TrimSpace(trimmed)
	if trimmed == "" {
		return ""
	}
	if !strings.ContainsAny(trimmed, "()[]{}\"") {
		if value := normalizeTerraformEvidencePathLiteral(trimmed, trimmed); value != "" {
			return value
		}
	}
	matches := evidenceQuotedStringPattern.FindAllStringSubmatch(trimmed, -1)
	for index := len(matches) - 1; index >= 0; index-- {
		match := matches[index]
		if len(match) < 2 {
			continue
		}
		if value := normalizeTerraformEvidencePathLiteral(match[1], trimmed); value != "" {
			return value
		}
	}
	return ""
}

func normalizeTerraformEvidencePathLiteral(value, expression string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}
	lower := strings.ToLower(trimmed)
	if strings.Contains(trimmed, "://") ||
		strings.HasPrefix(lower, "git::") ||
		strings.HasPrefix(lower, "tfr:///") {
		return ""
	}

	replacer := strings.NewReplacer(
		"${get_repo_root()}/", "",
		"${path.module}/", "",
		"${path_relative_to_include()}/", "",
		"${path_relative_to_include()}", "",
		"${get_parent_terragrunt_dir()}/", "",
		"${get_terragrunt_dir()}/", "",
	)
	trimmed = replacer.Replace(trimmed)
	trimmed = strings.TrimPrefix(trimmed, "./")
	trimmed = strings.TrimPrefix(trimmed, "/")
	trimmed = strings.TrimSpace(trimmed)
	if trimmed == "" || trimmed == "." {
		return ""
	}

	if strings.HasPrefix(trimmed, "../") || strings.HasPrefix(trimmed, "./") || strings.HasPrefix(trimmed, "/") {
		return trimmed
	}
	if strings.Contains(expression, "get_repo_root(") ||
		strings.Contains(expression, "path.module") ||
		strings.Contains(expression, "get_parent_terragrunt_dir(") ||
		strings.Contains(expression, "get_terragrunt_dir(") ||
		strings.Contains(expression, "path_relative_to_include(") ||
		strings.Contains(expression, "local.") ||
		strings.Contains(expression, "join(") ||
		strings.Contains(expression, "lookup(") ||
		strings.Contains(expression, "file(") ||
		strings.Contains(expression, "templatefile(") {
		return trimmed
	}
	return ""
}

// discoverStructuredTerraformEvidence reads parser-emitted Terraform buckets:
// terraform_resources, terraform_modules, terragrunt_dependencies,
// terraform_repo_references, terraform_iam_ssm_config_reads, and
// terraform_runtime_service_modules.
func discoverStructuredTerraformEvidence(
	sourceRepoID, filePath, commitSHA string,
	parsedFileData map[string]any,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
	stats *DiscoveryStats,
) ([]EvidenceFact, bool) {
	evidence, resourcesParsed := discoverStructuredTerraformSchemaEvidence(
		sourceRepoID, filePath, parsedFileData, matcher, seen, stats,
	)

	modules, _ := factschema.DecodeParsedFileDataTerraformModules(parsedFileData)
	for _, module := range modules {
		source := strings.TrimSpace(module.Source)
		helperDerived := false
		if normalized := normalizeTerraformEvidencePathExpression(source); normalized != "" {
			source = normalized
			helperDerived = normalized != strings.TrimSpace(module.Source)
		}
		if source == "" {
			continue
		}
		if !helperDerived && !looksLikeRemoteModuleSource(source) {
			continue
		}
		evidence = append(evidence, matchTerraformModuleSource(
			sourceRepoID,
			source,
			filePath,
			EvidenceKindTerraformModuleSource,
			RelUsesModule,
			DefaultConfidenceRegistry.ConfidenceFor(EvidenceKindTerraformModuleSource),
			"Terraform or Terragrunt module source points at the target module repository",
			"terraform-module-source",
			matcher,
			seen,
			withFirstPartyRefDetails(
				map[string]any{
					"module_name": module.Name,
					"source_ref":  source,
				},
				"terraform_module_source",
				module.Name,
				"",
				"",
				"",
				normalizeTerraformFirstPartyRef(source),
			),
		)...)
	}

	dependencies, _ := factschema.DecodeParsedFileDataTerragruntDependencies(parsedFileData)
	for _, dependency := range dependencies {
		configPath := strings.TrimSpace(dependency.ConfigPath)
		helperDerived := false
		if normalized := normalizeTerraformEvidencePathExpression(configPath); normalized != "" {
			configPath = normalized
			helperDerived = normalized != strings.TrimSpace(dependency.ConfigPath)
		}
		if configPath == "" {
			continue
		}
		if !helperDerived && !looksLikeRemoteModuleSource(configPath) {
			continue
		}
		evidence = append(evidence, matchTerraformModuleSource(
			sourceRepoID,
			configPath,
			filePath,
			EvidenceKindTerragruntDependencyConfigPath,
			RelDiscoversConfigIn,
			DefaultConfidenceRegistry.ConfidenceFor(EvidenceKindTerragruntDependencyConfigPath),
			"Terragrunt dependency config_path points at the target repository",
			"terragrunt-dependency-config-path",
			matcher,
			seen,
			withFirstPartyRefDetails(
				map[string]any{
					"dependency_name": dependency.Name,
					"config_path":     configPath,
				},
				"terragrunt_dependency_config_path",
				dependency.Name,
				configPath,
				"",
				"",
				normalizeTerraformFirstPartyRef(configPath),
			),
		)...)
	}

	iamConfigReads := terraformIAMSSMConfigReadsFromParsed(parsedFileData)
	evidence = append(evidence, discoverTerraformIAMSSMConfigReadEvidence(
		sourceRepoID, filePath, iamConfigReads, matcher, seen,
	)...)
	evidence = append(evidence, discoverTerraformRuntimeServiceModuleEvidence(
		sourceRepoID, filePath, parsedFileData, matcher, seen,
	)...)
	evidence = append(evidence, discoverStructuredTerraformRepoReferenceEvidence(
		sourceRepoID, filePath, commitSHA, parsedFileData, iamConfigReads, matcher, seen,
	)...)

	return evidence, resourcesParsed
}

func discoverStructuredTerraformRepoReferenceEvidence(
	sourceRepoID, filePath, commitSHA string,
	parsedFileData map[string]any,
	iamConfigReads []terraformIAMSSMConfigRead,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
) []EvidenceFact {
	var evidence []EvidenceFact
	for _, row := range payloadAnyMapSlice(parsedFileData["terraform_repo_references"]) {
		refKind := strings.TrimSpace(stringValue(row["ref_kind"]))
		candidate := strings.TrimSpace(firstNonEmptyString(stringValue(row["value"]), stringValue(row["name"])))
		if candidate == "" {
			continue
		}
		kind, rel, rationale, ok := terraformRepoReferenceKind(refKind)
		if !ok {
			continue
		}
		if kind == EvidenceKindTerraformConfigPath && isTerraformIAMConfigReadCandidate(candidate, iamConfigReads) {
			continue
		}
		extra := structuredCitation(row)
		extra = mergeCommitSHA(extra, commitSHA)
		evidence = append(evidence, matchCatalog(
			sourceRepoID, candidate, filePath,
			kind, rel, DefaultConfidenceRegistry.ConfidenceFor(kind), rationale,
			"terraform", matcher, seen, extra,
		)...)
	}
	return evidence
}

func terraformRepoReferenceKind(refKind string) (EvidenceKind, RelationshipType, string, bool) {
	switch refKind {
	case "app_repo":
		return EvidenceKindTerraformAppRepo, RelProvisionsDependencyFor, "Terraform app_repo points at the target repository", true
	case "app_name":
		return EvidenceKindTerraformAppName, RelProvisionsDependencyFor, "Terraform app_name matches the target repository name", true
	case "github_repo":
		return EvidenceKindTerraformGitHubRepo, RelProvisionsDependencyFor, "Terraform GitHub reference points at the target repository", true
	case "github_actions_oidc":
		return EvidenceKindTerraformGitHubActions, RelProvisionsDependencyFor, "Terraform GitHub Actions subject references the target repository", true
	case "config_path":
		return EvidenceKindTerraformConfigPath, RelProvisionsDependencyFor, "Terraform configuration path references the target repository name", true
	default:
		return "", "", "", false
	}
}

func structuredCitation(row map[string]any) map[string]any {
	extra := map[string]any{}
	if line := intFromAny(row["line_number"]); line > 0 {
		extra["start_line"] = line
		extra["end_line"] = line
	}
	if offset := intFromAny(row["byte_offset"]); offset > 0 {
		extra["byte_offset"] = offset
	}
	if length := intFromAny(row["byte_length"]); length > 0 {
		extra["byte_length"] = length
	}
	if len(extra) == 0 {
		return nil
	}
	return extra
}

func intFromAny(raw any) int {
	switch typed := raw.(type) {
	case int:
		return typed
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	default:
		return 0
	}
}

func isTerraformArtifact(artifactType, filePath string) bool {
	if artifactType == "terraform" || artifactType == "terraform_hcl" || artifactType == "terragrunt" {
		return true
	}
	lower := strings.ToLower(filePath)
	if strings.HasSuffix(lower, ".pkr.hcl") || strings.HasSuffix(lower, ".pkrvars.hcl") {
		return false
	}
	return isTerraformConfigPath(lower) ||
		strings.HasSuffix(lower, ".tfvars") ||
		strings.HasSuffix(lower, ".tfvars.json") ||
		strings.HasSuffix(lower, ".hcl")
}

func looksLikeRemoteModuleSource(source string) bool {
	lower := normalizeTerraformModuleSource(source)
	if lower == "" {
		return false
	}
	if hasUnresolvedTerraformPlaceholder(lower) {
		return false
	}
	if strings.HasPrefix(lower, "tfr:///") {
		return false
	}
	if isSameRepoTerraformPath(lower) {
		return false
	}
	if isRemoteGitTerraformModuleSource(lower) {
		return true
	}
	if isPrivateTerraformRegistryModuleSource(lower) {
		return true
	}
	if terraformRegistrySourcePattern.MatchString(lower) {
		return false
	}
	return isParentRelativeTerraformPath(lower)
}

type (
	// TerraformRemoteStateResolutionStats aliases tfstate/remote.TerraformRemoteStateResolutionStats.
	TerraformRemoteStateResolutionStats = tfremote.TerraformRemoteStateResolutionStats
	// TerraformRemoteStateRead aliases tfstate/remote.TerraformRemoteStateRead.
	TerraformRemoteStateRead = tfremote.TerraformRemoteStateRead
	// TerraformRemoteStateIndex aliases tfstate/remote.TerraformRemoteStateIndex.
	TerraformRemoteStateIndex = tfremote.TerraformRemoteStateIndex
	// TerraformRemoteStateResolution aliases tfstate/remote.TerraformRemoteStateResolution.
	TerraformRemoteStateResolution = tfremote.TerraformRemoteStateResolution
)

// ExtractTerraformRemoteStateReads aliases tfstate/remote.ExtractTerraformRemoteStateReads.
var ExtractTerraformRemoteStateReads = tfremote.ExtractTerraformRemoteStateReads

// ResolveTerraformRemoteStateEvidence aliases tfstate/remote.ResolveTerraformRemoteStateEvidence.
var ResolveTerraformRemoteStateEvidence = tfremote.ResolveTerraformRemoteStateEvidence
