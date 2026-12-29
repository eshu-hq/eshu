// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reach

import (
	"context"
	"strings"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"

	packageidentity "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

// JvmRuntimeReachabilityPackageAPIReachable defines a supply-chain domain constant in the reach package.
const JvmRuntimeReachabilityPackageAPIReachable = "jvm_package_api_reachable"

// JVMReachabilityFactFilter bounds active parser/SCIP evidence loading for
// Maven and Gradle impact findings.
type JVMReachabilityFactFilter = contractsupply.JVMReachabilityFactFilter

// ActiveJVMReachabilityFactLoader defines a supply-chain domain type in the reach package.
type ActiveJVMReachabilityFactLoader interface {
	ListActiveJVMReachabilityFacts(context.Context, JVMReachabilityFactFilter) ([]facts.Envelope, error)
}

// JvmReachabilityIndex defines a supply-chain domain type in the reach package.
type JvmReachabilityIndex struct {
	usageByRepository map[string][]JvmReachabilityUsage
}

// JvmReachabilityUsage defines a supply-chain domain type in the reach package.
type JvmReachabilityUsage struct {
	apiPackage      string
	EvidenceKind    string
	EvidenceFactIDs []string
}

// JvmReachabilityFactFilter executes supply-chain reducer logic in the reach package.
func JvmReachabilityFactFilter(envelopes []facts.Envelope) JVMReachabilityFactFilter {
	var repositoryIDs []string
	var apiPackages []string
	for _, dependency := range correlation.ExtractPackageManifestDependencies(envelopes) {
		if !JvmPackageManager(dependency.PackageManager) {
			continue
		}
		if dependency.RepositoryID == "" || len(dependency.PackageAPIPackages) == 0 {
			continue
		}
		repositoryIDs = append(repositoryIDs, dependency.RepositoryID)
		apiPackages = append(apiPackages, dependency.PackageAPIPackages...)
	}
	return JVMReachabilityFactFilter{
		RepositoryIDs: payloadcore.UniqueSortedStrings(repositoryIDs),
		APIPackages:   payloadcore.UniqueSortedStrings(apiPackages),
	}
}

// BuildJVMReachabilityIndex executes supply-chain reducer logic in the reach package.
func BuildJVMReachabilityIndex(envelopes []facts.Envelope) JvmReachabilityIndex {
	index := JvmReachabilityIndex{usageByRepository: map[string][]JvmReachabilityUsage{}}
	for _, envelope := range envelopes {
		if envelope.FactKind != factload.FactKindFile || envelope.IsTombstone {
			continue
		}
		repositoryID := payloadcore.PayloadStr(envelope.Payload, "repo_id")
		if repositoryID == "" {
			continue
		}
		fileData, ok := envelope.Payload["parsed_file_data"].(map[string]any)
		if !ok || !jvmParsedFile(fileData, payloadcore.PayloadStr(envelope.Payload, "relative_path")) {
			continue
		}
		index.usageByRepository[repositoryID] = append(
			index.usageByRepository[repositoryID],
			jvmReachabilityUsagesFromFile(envelope.FactID, fileData)...,
		)
	}
	return index
}

func jvmReachabilityUsagesFromFile(factID string, fileData map[string]any) []JvmReachabilityUsage {
	var usages []JvmReachabilityUsage
	for _, item := range payloadcore.MapSlice(fileData["imports"]) {
		if apiPackage := jvmAPIPackageFromValues(item["source"], item["name"], item["full_import_name"]); apiPackage != "" {
			usages = append(usages, JvmReachabilityUsage{
				apiPackage:      apiPackage,
				EvidenceKind:    "parser_import",
				EvidenceFactIDs: []string{factID},
			})
		}
	}
	for _, item := range payloadcore.MapSlice(fileData["function_calls"]) {
		if apiPackage := jvmAPIPackageFromValues(item["full_name"], item["inferred_obj_type"], item["name"]); apiPackage != "" {
			usages = append(usages, JvmReachabilityUsage{
				apiPackage:      apiPackage,
				EvidenceKind:    "parser_call",
				EvidenceFactIDs: []string{factID},
			})
		}
	}
	for _, item := range payloadcore.MapSlice(fileData["function_calls_scip"]) {
		if apiPackage := jvmAPIPackageFromValues(item["callee_symbol"], item["callee_name"]); apiPackage != "" {
			usages = append(usages, JvmReachabilityUsage{
				apiPackage:      apiPackage,
				EvidenceKind:    "scip_call",
				EvidenceFactIDs: []string{factID},
			})
		}
	}
	return usages
}

// Match handles this operation in the reach package.
func (index JvmReachabilityIndex) Match(repositoryID string, apiPackages []string) (JvmReachabilityUsage, bool) {
	for _, usage := range index.usageByRepository[repositoryID] {
		for _, apiPackage := range apiPackages {
			if jvmPackageMatchesAPIPrefix(usage.apiPackage, apiPackage) ||
				jvmTextContainsAPIPrefix(usage.apiPackage, apiPackage) {
				return usage, true
			}
		}
	}
	return JvmReachabilityUsage{}, false
}

// JvmReachabilityBaselineMissingEvidence executes supply-chain reducer logic in the reach package.
func JvmReachabilityBaselineMissingEvidence(consumption supplychainmodel.PackageConsumption) []string {
	missing := []string{
		"jvm dependency-injection evidence incomplete",
		"jvm reflection evidence incomplete",
	}
	if strings.TrimSpace(consumption.SourceSet) == "" {
		missing = append(missing, "jvm source-set evidence missing")
	}
	if consumption.GeneratedCode == nil {
		missing = append(missing, "jvm generated-code evidence missing")
	}
	return missing
}

func jvmParsedFile(fileData map[string]any, relativePath string) bool {
	switch strings.ToLower(strings.TrimSpace(payloadcore.AnyToString(fileData["lang"]))) {
	case "java", "kotlin", "scala":
		return true
	}
	switch {
	case strings.HasSuffix(relativePath, ".java"),
		strings.HasSuffix(relativePath, ".kt"),
		strings.HasSuffix(relativePath, ".kts"),
		strings.HasSuffix(relativePath, ".scala"),
		strings.HasSuffix(relativePath, ".sc"):
		return true
	default:
		return false
	}
}

func jvmAPIPackageFromValues(values ...any) string {
	for _, value := range values {
		if apiPackage := jvmAPIPackageFromText(payloadcore.AnyToString(value)); apiPackage != "" {
			return apiPackage
		}
	}
	return ""
}

func jvmAPIPackageFromText(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	normalized := strings.NewReplacer("/", ".", "#", ".", " ", ".").Replace(value)
	parts := strings.Split(normalized, ".")
	apiParts := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if len(apiParts) > 0 && jvmLooksLikeTypeOrMember(part) {
			break
		}
		if !jvmLooksLikePackageSegment(part) {
			continue
		}
		apiParts = append(apiParts, strings.ToLower(part))
	}
	if len(apiParts) < 2 {
		return ""
	}
	return strings.Join(apiParts, ".")
}

func jvmPackageMatchesAPIPrefix(observed string, provenPrefix string) bool {
	observed = strings.ToLower(strings.TrimSpace(observed))
	provenPrefix = strings.ToLower(strings.TrimSpace(provenPrefix))
	if observed == "" || provenPrefix == "" {
		return false
	}
	return observed == provenPrefix || strings.HasPrefix(observed, provenPrefix+".")
}

func jvmTextContainsAPIPrefix(observed string, provenPrefix string) bool {
	observed = strings.ToLower(strings.TrimSpace(observed))
	provenPrefix = strings.ToLower(strings.TrimSpace(provenPrefix))
	if observed == "" || provenPrefix == "" {
		return false
	}
	return strings.Contains("."+observed+".", "."+provenPrefix+".")
}

func jvmLooksLikePackageSegment(part string) bool {
	if part == "" {
		return false
	}
	for _, r := range part {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' {
			return false
		}
	}
	return true
}

func jvmLooksLikeTypeOrMember(part string) bool {
	if part == "" {
		return false
	}
	first := rune(part[0])
	return first >= 'A' && first <= 'Z'
}

// JvmPackageManager executes supply-chain reducer logic in the reach package.
func JvmPackageManager(value string) bool {
	return packageidentity.NormalizeEcosystem(packageidentity.Ecosystem(value)) == packageidentity.EcosystemMaven
}
