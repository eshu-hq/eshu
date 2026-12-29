// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reach

import (
	"strings"

	packageidentity "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
)

// JsTSPackageAPIMissingReason defines a supply-chain domain constant in the reach package.
const JsTSPackageAPIMissingReason = "javascript/typescript package API evidence missing"

// JsTSPackageAPIAmbiguousReason defines a supply-chain domain constant in the reach package.
const JsTSPackageAPIAmbiguousReason = "javascript/typescript package API identity ambiguous"

// JsTSParserOrSCIPMissingReason defines a supply-chain domain constant in the reach package.
const JsTSParserOrSCIPMissingReason = "javascript/typescript parser or SCIP package API evidence missing"

// JsTSPackageIdentityMissingReason defines a supply-chain domain constant in the reach package.
const JsTSPackageIdentityMissingReason = "javascript/typescript npm package identity missing"

// JsTSPackageReachabilityIndex defines a supply-chain domain type in the reach package.
type JsTSPackageReachabilityIndex struct {
	Repositories map[string]*JsTSRepositoryReachability
}

// JsTSRepositoryReachability defines a supply-chain domain type in the reach package.
type JsTSRepositoryReachability struct {
	Packages        map[string]JsTSPackageAPIUsage
	AmbiguousBases  map[string]struct{}
	HasParserOrSCIP bool
}

// JsTSPackageAPIUsage defines a supply-chain domain type in the reach package.
type JsTSPackageAPIUsage struct {
	Evidence string
	source   string
	FactID   string
}

// BuildJSTSPackageReachabilityIndex executes supply-chain reducer logic in the reach package.
func BuildJSTSPackageReachabilityIndex(envelopes []facts.Envelope) JsTSPackageReachabilityIndex {
	index := JsTSPackageReachabilityIndex{Repositories: map[string]*JsTSRepositoryReachability{}}
	for _, envelope := range envelopes {
		if fold := FileReachabilityFoldFromDigest(envelope); fold != nil {
			index.merge(fold.jsTS)
			continue
		}
		index.addFile(envelope)
	}
	return index
}

// addFile folds one parser file envelope into the index. It is the one body
// both buildJSTSPackageReachabilityIndex and FileReachabilityFold.Add run, so
// a folded file and a retained envelope read the same keys the same way.
func (i JsTSPackageReachabilityIndex) addFile(envelope facts.Envelope) {
	if envelope.IsTombstone || envelope.FactKind != factload.FactKindFile {
		return
	}
	repositoryID := payloadcore.FirstNonBlank(
		payloadcore.PayloadStr(envelope.Payload, "repo_id"),
		payloadcore.PayloadStr(envelope.Payload, "repository_id"),
		envelope.ScopeID,
	)
	if repositoryID == "" {
		return
	}
	fileData, ok := envelope.Payload["parsed_file_data"].(map[string]any)
	if !ok {
		return
	}
	if !isJSTSParsedFile(fileData) {
		return
	}
	repo := i.repository(repositoryID)
	repo.HasParserOrSCIP = true
	repo.recordImports(fileData, envelope.FactID)
	repo.recordSCIPEdges(fileData, envelope.FactID)
}

// merge folds a later-ordered index into i as if its files had been added after
// i's own. recordUsage keeps the first usage of the best evidence priority, so
// an existing usage wins every tie and the later one replaces it only on a
// strictly better priority; ambiguous bases are a set union.
func (i JsTSPackageReachabilityIndex) merge(later JsTSPackageReachabilityIndex) {
	for repositoryID, source := range later.Repositories {
		repo := i.repository(repositoryID)
		repo.HasParserOrSCIP = repo.HasParserOrSCIP || source.HasParserOrSCIP
		for base := range source.AmbiguousBases {
			repo.AmbiguousBases[base] = struct{}{}
		}
		for key, usage := range source.Packages {
			current, ok := repo.Packages[key]
			if !ok || jsTSPackageAPIEvidencePriority(usage.Evidence) < jsTSPackageAPIEvidencePriority(current.Evidence) {
				repo.Packages[key] = usage
			}
		}
	}
}

func (i JsTSPackageReachabilityIndex) repository(repositoryID string) *JsTSRepositoryReachability {
	repositoryID = strings.TrimSpace(repositoryID)
	repo := i.Repositories[repositoryID]
	if repo != nil {
		return repo
	}
	repo = &JsTSRepositoryReachability{
		Packages:       map[string]JsTSPackageAPIUsage{},
		AmbiguousBases: map[string]struct{}{},
	}
	i.Repositories[repositoryID] = repo
	return repo
}

func (r *JsTSRepositoryReachability) recordImports(fileData map[string]any, factID string) {
	importAliases := map[string]string{}
	for _, entry := range payloadcore.MapSlice(fileData["imports"]) {
		source := payloadcore.PayloadStr(entry, "source")
		packageRoot, ok := npmPackageRootFromImportSource(source)
		if !ok {
			continue
		}
		evidence := scfinding.JsTSPackageAPIImportEvidence
		if strings.EqualFold(payloadcore.PayloadStr(entry, "import_type"), "reexport") {
			evidence = scfinding.JsTSPackageAPIReExportEvidence
		}
		r.recordUsage(packageRoot, JsTSPackageAPIUsage{
			Evidence: evidence,
			source:   "parser_js_ts",
			FactID:   factID,
		})
		for _, alias := range jsTSImportAliases(entry) {
			importAliases[alias] = packageRoot
		}
	}
	for _, call := range payloadcore.MapSlice(fileData["function_calls"]) {
		callName := payloadcore.FirstNonBlank(payloadcore.PayloadStr(call, "full_name"), payloadcore.PayloadStr(call, "name"))
		for alias, packageRoot := range importAliases {
			if jsTSCallReferencesImportAlias(callName, alias) {
				r.recordUsage(packageRoot, JsTSPackageAPIUsage{
					Evidence: scfinding.JsTSPackageAPICallEvidence,
					source:   "parser_js_ts",
					FactID:   factID,
				})
			}
		}
	}
}

func (r *JsTSRepositoryReachability) recordSCIPEdges(fileData map[string]any, factID string) {
	for _, edge := range payloadcore.MapSlice(fileData["function_calls_scip"]) {
		for _, key := range []string{"package", "package_name", "import_source", "callee_package", "callee_symbol"} {
			packageRoot, ok := npmPackageRootFromSCIPValue(payloadcore.PayloadStr(edge, key))
			if !ok {
				continue
			}
			r.recordUsage(packageRoot, JsTSPackageAPIUsage{
				Evidence: scfinding.JsTSPackageAPISCIPCallEvidence,
				source:   "scip_js_ts",
				FactID:   factID,
			})
		}
	}
}

func (r *JsTSRepositoryReachability) recordUsage(packageRoot string, usage JsTSPackageAPIUsage) {
	key := NormalizeNPMName(packageRoot)
	if key == "" {
		return
	}
	if base := NpmPackageBaseName(key); base != "" && base != key {
		r.AmbiguousBases[base] = struct{}{}
	}
	current, ok := r.Packages[key]
	if !ok || jsTSPackageAPIEvidencePriority(usage.Evidence) < jsTSPackageAPIEvidencePriority(current.Evidence) {
		r.Packages[key] = usage
	}
}

func isJSTSParsedFile(fileData map[string]any) bool {
	switch strings.ToLower(payloadcore.FirstNonBlank(
		payloadcore.PayloadStr(fileData, "language"),
		payloadcore.PayloadStr(fileData, "lang"),
	)) {
	case "javascript", "jsx", "typescript", "tsx":
		return true
	default:
		return false
	}
}

func jsTSImportAliases(entry map[string]any) []string {
	return payloadcore.UniqueSortedStrings([]string{
		payloadcore.PayloadStr(entry, "alias"),
		payloadcore.PayloadStr(entry, "name"),
	})
}

func jsTSCallReferencesImportAlias(callName string, alias string) bool {
	callName = strings.TrimSpace(callName)
	alias = strings.TrimSpace(alias)
	if callName == "" || alias == "" || alias == "default" || alias == "*" {
		return false
	}
	return callName == alias || strings.HasPrefix(callName, alias+".")
}

func npmPackageRootFromImportSource(source string) (string, bool) {
	source = strings.TrimSpace(source)
	if source == "" || strings.HasPrefix(source, ".") || strings.HasPrefix(source, "/") {
		return "", false
	}
	if strings.HasPrefix(source, "node:") {
		return "", false
	}
	parts := strings.Split(source, "/")
	if strings.HasPrefix(source, "@") {
		if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
			return "", false
		}
		return parts[0] + "/" + parts[1], true
	}
	if parts[0] == "" {
		return "", false
	}
	return parts[0], true
}

func npmPackageRootFromSCIPValue(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", false
	}
	fields := strings.Fields(value)
	for i, field := range fields {
		if strings.EqualFold(field, "npm") && i+1 < len(fields) {
			return npmPackageRootFromImportSource(fields[i+1])
		}
	}
	return npmPackageRootFromImportSource(value)
}

// NpmPackageNameForReachability executes supply-chain reducer logic in the reach package.
func NpmPackageNameForReachability(finding scfinding.SupplyChainImpactFinding) string {
	for _, candidate := range []string{
		finding.PackageName,
		PackageNameFromPURL(finding.PURL),
		PackageNameFromPURL(finding.PackageID),
		PackageNameFromPackageID(finding.PackageID),
	} {
		if normalized := NormalizeNPMName(candidate); normalized != "" {
			return normalized
		}
	}
	return ""
}

// NormalizeNPMName executes supply-chain reducer logic in the reach package.
func NormalizeNPMName(value string) string {
	return packageidentity.LowerASCII(strings.TrimSpace(value))
}

// NpmPackageBaseName executes supply-chain reducer logic in the reach package.
func NpmPackageBaseName(packageName string) string {
	packageName = NormalizeNPMName(packageName)
	if strings.HasPrefix(packageName, "@") {
		parts := strings.Split(packageName, "/")
		if len(parts) >= 2 {
			return parts[1]
		}
	}
	if before, _, ok := strings.Cut(packageName, "/"); ok {
		return before
	}
	return packageName
}

func jsTSPackageAPIEvidencePriority(evidence string) int {
	switch evidence {
	case scfinding.JsTSPackageAPICallEvidence, scfinding.JsTSPackageAPISCIPCallEvidence:
		return 0
	case scfinding.JsTSPackageAPIReExportEvidence:
		return 1
	case scfinding.JsTSPackageAPIImportEvidence:
		return 2
	default:
		return 3
	}
}
