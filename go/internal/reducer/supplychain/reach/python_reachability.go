// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reach

import (
	"sort"
	"strings"
	"unicode"

	packageidentity "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/source"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

// PythonReachabilityParserImport defines a supply-chain domain constant in the reach package.
const PythonReachabilityParserImport = "python_parser_import"

// PythonReachabilityParserCall defines a supply-chain domain constant in the reach package.
const PythonReachabilityParserCall = "python_parser_call"

// PythonReachabilityParserDecorator defines a supply-chain domain constant in the reach package.
const PythonReachabilityParserDecorator = "python_parser_decorator"

// PythonReachabilitySCIPCall defines a supply-chain domain constant in the reach package.
const PythonReachabilitySCIPCall = "python_scip_call"

// PythonReachabilityRepositoryEvidence defines a supply-chain domain type in the reach package.
type PythonReachabilityRepositoryEvidence struct {
	importedModules  map[string][]string
	calledModules    map[string][]string
	decoratedModules map[string][]string
	scipSymbols      map[string][]string
	dynamicImport    bool
	pluginLoading    bool
}

// PythonReachabilityRepositoryScope defines a supply-chain domain type in the reach package.
type PythonReachabilityRepositoryScope struct {
	ScopeID      string
	GenerationID string
}

// PythonReachabilityRepositoryIDsByScope executes supply-chain reducer logic in the reach package.
func PythonReachabilityRepositoryIDsByScope(
	envelopes []facts.Envelope,
	repositoryIDs []string,
) map[PythonReachabilityRepositoryScope][]string {
	needed := make(map[string]struct{}, len(repositoryIDs))
	for _, repositoryID := range repositoryIDs {
		repositoryID = strings.TrimSpace(repositoryID)
		if repositoryID == "" {
			continue
		}
		needed[repositoryID] = struct{}{}
	}
	if len(needed) == 0 {
		return nil
	}

	out := map[PythonReachabilityRepositoryScope][]string{}
	for _, envelope := range envelopes {
		if envelope.FactKind != factload.FactKindRepository || envelope.IsTombstone {
			continue
		}
		repositoryID := payloadcore.FirstNonBlank(
			payloadcore.PayloadStr(envelope.Payload, "graph_id"),
			payloadcore.PayloadStr(envelope.Payload, "repo_id"),
			payloadcore.PayloadStr(envelope.Payload, "repository_id"),
			source.RepositoryIDFromScope(envelope.ScopeID),
		)
		if _, ok := needed[repositoryID]; !ok {
			continue
		}
		repoScope := PythonReachabilityRepositoryScope{
			ScopeID:      strings.TrimSpace(envelope.ScopeID),
			GenerationID: strings.TrimSpace(envelope.GenerationID),
		}
		if repoScope.ScopeID == "" || repoScope.GenerationID == "" {
			continue
		}
		out[repoScope] = append(out[repoScope], repositoryID)
	}
	for repoScope, ids := range out {
		out[repoScope] = payloadcore.UniqueSortedStrings(ids)
	}
	return out
}

// SortedPythonReachabilityRepositoryScopes executes supply-chain reducer logic in the reach package.
func SortedPythonReachabilityRepositoryScopes(
	repositoriesByScope map[PythonReachabilityRepositoryScope][]string,
) []PythonReachabilityRepositoryScope {
	repoScopes := make([]PythonReachabilityRepositoryScope, 0, len(repositoriesByScope))
	for repoScope := range repositoriesByScope {
		repoScopes = append(repoScopes, repoScope)
	}
	sort.Slice(repoScopes, func(i, j int) bool {
		if repoScopes[i].ScopeID != repoScopes[j].ScopeID {
			return repoScopes[i].ScopeID < repoScopes[j].ScopeID
		}
		return repoScopes[i].GenerationID < repoScopes[j].GenerationID
	})
	return repoScopes
}

// SupplyChainImpactHasPyPIEvidence executes supply-chain reducer logic in the reach package.
func SupplyChainImpactHasPyPIEvidence(envelopes []facts.Envelope) bool {
	for _, envelope := range envelopes {
		if envelope.IsTombstone {
			continue
		}
		switch envelope.FactKind {
		case chain.VulnerabilityAffectedPackageFactKind,
			chain.PackageRegistryPackageFactKind,
			correlation.PackageConsumptionFactKind:
			if version.NormalizedSupplyChainVersionEcosystem(payloadcore.PayloadStr(envelope.Payload, "ecosystem")) == "pypi" {
				return true
			}
			if strings.HasPrefix(packageidentity.LowerASCII(payloadcore.PayloadStr(envelope.Payload, "package_id")), "pkg:pypi/") {
				return true
			}
		}
	}
	return false
}

// AppendPythonReachabilityEvidence executes supply-chain reducer logic in the reach package.
func AppendPythonReachabilityEvidence(
	finding *scfinding.SupplyChainImpactFinding,
	fileFactIDs []string,
) {
	finding.EvidenceFactIDs = append(finding.EvidenceFactIDs, fileFactIDs...)
	finding.EvidencePath = append(finding.EvidencePath, factload.FactKindFile)
	finding.EvidenceFactIDs = payloadcore.UniqueSortedStrings(finding.EvidenceFactIDs)
	finding.EvidencePath = payloadcore.UniqueSortedStrings(finding.EvidencePath)
}

// HasParserEvidence handles this operation in the reach package.
func (e PythonReachabilityRepositoryEvidence) HasParserEvidence() bool {
	return len(e.importedModules) > 0 ||
		len(e.calledModules) > 0 ||
		len(e.decoratedModules) > 0 ||
		len(e.scipSymbols) > 0 ||
		e.dynamicImport ||
		e.pluginLoading
}

// ImportFactIDs handles this operation in the reach package.
func (e PythonReachabilityRepositoryEvidence) ImportFactIDs(identity string) []string {
	return payloadcore.UniqueSortedStrings(e.importedModules[identity])
}

// CallFactIDs handles this operation in the reach package.
func (e PythonReachabilityRepositoryEvidence) CallFactIDs(identity string) []string {
	return payloadcore.UniqueSortedStrings(e.calledModules[identity])
}

// DecoratorFactIDs handles this operation in the reach package.
func (e PythonReachabilityRepositoryEvidence) DecoratorFactIDs(identity string) []string {
	return payloadcore.UniqueSortedStrings(e.decoratedModules[identity])
}

// ScipCallFactIDs handles this operation in the reach package.
func (e PythonReachabilityRepositoryEvidence) ScipCallFactIDs(identity string) []string {
	var factIDs []string
	for symbol, symbolFactIDs := range e.scipSymbols {
		if pythonSCIPSymbolMatchesPackage(symbol, identity) {
			factIDs = append(factIDs, symbolFactIDs...)
		}
	}
	return payloadcore.UniqueSortedStrings(factIDs)
}

// AmbiguousMissingEvidence handles this operation in the reach package.
func (e PythonReachabilityRepositoryEvidence) AmbiguousMissingEvidence(reason string) []string {
	missing := []string{reason}
	if e.dynamicImport {
		missing = append(missing, "python dynamic import evidence ambiguous")
	}
	if e.pluginLoading {
		missing = append(missing, "python plugin loading evidence ambiguous")
	}
	return payloadcore.UniqueSortedStrings(missing)
}

// PythonPackageAPIIdentities executes supply-chain reducer logic in the reach package.
func PythonPackageAPIIdentities(pkg supplychainmodel.AffectedPackage) []string {
	candidates := []string{
		strings.TrimSpace(pkg.Name),
		pythonPackageNameFromPURL(pkg.PURL),
		pythonPackageNameFromPackageID(pkg.PackageID),
	}
	identities := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		identity := pythonImportIdentity(candidate)
		if identity == "" {
			continue
		}
		identities = append(identities, identity)
	}
	return payloadcore.UniqueSortedStrings(identities)
}

func pythonPackageNameFromPackageID(packageID string) string {
	packageID = strings.TrimSpace(packageID)
	if packageID == "" {
		return ""
	}
	if strings.HasPrefix(packageidentity.LowerASCII(packageID), "pkg:pypi/") {
		return strings.TrimPrefix(packageID, "pkg:pypi/")
	}
	if idx := strings.LastIndex(packageID, "/"); idx >= 0 && idx+1 < len(packageID) {
		return packageID[idx+1:]
	}
	return ""
}

func pythonPackageNameFromPURL(purl string) string {
	purl = strings.TrimSpace(purl)
	if purl == "" {
		return ""
	}
	if at := strings.Index(purl, "@"); at >= 0 {
		purl = purl[:at]
	}
	if idx := strings.LastIndex(purl, "/"); idx >= 0 && idx+1 < len(purl) {
		return purl[idx+1:]
	}
	return ""
}

func pythonImportIdentity(name string) string {
	name = strings.TrimSpace(name)
	if name == "" || strings.ContainsAny(name, "-./") {
		return ""
	}
	for i, r := range name {
		if i == 0 {
			if r != '_' && !unicode.IsLetter(r) {
				return ""
			}
			continue
		}
		if r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			return ""
		}
	}
	return strings.ToLower(name)
}

func pythonImportRoot(value string) string {
	value = strings.TrimSpace(strings.TrimPrefix(value, "@"))
	if value == "" || strings.HasPrefix(value, ".") {
		return ""
	}
	value = strings.Trim(value, "'\"`")
	if idx := strings.IndexAny(value, "(.["); idx >= 0 {
		value = value[:idx]
	}
	return pythonImportIdentity(value)
}

func pythonSCIPSymbolMatchesPackage(symbol string, identity string) bool {
	symbol = strings.ToLower(strings.TrimSpace(symbol))
	identity = strings.ToLower(strings.TrimSpace(identity))
	if symbol == "" || identity == "" {
		return false
	}
	for _, token := range strings.FieldsFunc(symbol, func(r rune) bool {
		return r == ' ' || r == '/' || r == '#' || r == '.' || r == ':' || r == '(' || r == ')'
	}) {
		if token == identity {
			return true
		}
	}
	return false
}

func (e *PythonReachabilityRepositoryEvidence) ensureMaps() {
	if e.importedModules == nil {
		e.importedModules = map[string][]string{}
	}
	if e.calledModules == nil {
		e.calledModules = map[string][]string{}
	}
	if e.decoratedModules == nil {
		e.decoratedModules = map[string][]string{}
	}
	if e.scipSymbols == nil {
		e.scipSymbols = map[string][]string{}
	}
}

func collectPythonImportEvidence(
	evidence *PythonReachabilityRepositoryEvidence,
	factID string,
	fileData map[string]any,
) map[string]string {
	aliases := make(map[string]string)
	for _, entry := range payloadcore.MapSlice(fileData["imports"]) {
		if lang := strings.ToLower(strings.TrimSpace(payloadcore.PayloadStr(entry, "lang"))); lang != "" && lang != "python" {
			continue
		}
		root := pythonImportRoot(payloadcore.FirstNonBlank(payloadcore.PayloadStr(entry, "source"), payloadcore.PayloadStr(entry, "name")))
		if root == "" {
			continue
		}
		evidence.importedModules[root] = append(evidence.importedModules[root], factID)
		for _, alias := range []string{
			payloadcore.PayloadStr(entry, "alias"),
			payloadcore.PayloadStr(entry, "name"),
		} {
			if aliasRoot := pythonImportRoot(alias); aliasRoot != "" {
				aliases[aliasRoot] = root
			}
		}
	}
	return aliases
}

func collectPythonCallEvidence(
	evidence *PythonReachabilityRepositoryEvidence,
	factID string,
	fileData map[string]any,
	aliases map[string]string,
) {
	for _, call := range payloadcore.MapSlice(fileData["function_calls"]) {
		if lang := strings.ToLower(strings.TrimSpace(payloadcore.PayloadStr(call, "lang"))); lang != "" && lang != "python" {
			continue
		}
		fullName := payloadcore.FirstNonBlank(payloadcore.PayloadStr(call, "full_name"), payloadcore.PayloadStr(call, "name"))
		if pythonDynamicImportCall(fullName) {
			evidence.dynamicImport = true
		}
		if pythonPluginLoadingCall(fullName) {
			evidence.pluginLoading = true
		}
		root := pythonImportRoot(fullName)
		if root == "" {
			continue
		}
		if mapped := aliases[root]; mapped != "" {
			root = mapped
		}
		evidence.calledModules[root] = append(evidence.calledModules[root], factID)
	}
}

func collectPythonDecoratorEvidence(
	evidence *PythonReachabilityRepositoryEvidence,
	factID string,
	fileData map[string]any,
	aliases map[string]string,
) {
	for _, bucket := range []string{"functions", "classes"} {
		for _, entity := range payloadcore.MapSlice(fileData[bucket]) {
			for _, decorator := range payloadcore.SemanticPayloadStringSlice(entity, "decorators") {
				root := pythonImportRoot(decorator)
				if root == "" {
					continue
				}
				if mapped := aliases[root]; mapped != "" {
					root = mapped
				}
				evidence.decoratedModules[root] = append(evidence.decoratedModules[root], factID)
			}
		}
	}
}

func pythonDynamicImportCall(fullName string) bool {
	fullName = strings.ToLower(strings.TrimSpace(fullName))
	return fullName == "__import__" ||
		fullName == "importlib.import_module" ||
		strings.HasSuffix(fullName, ".import_module")
}

func pythonPluginLoadingCall(fullName string) bool {
	fullName = strings.ToLower(strings.TrimSpace(fullName))
	return fullName == "pkg_resources.iter_entry_points" ||
		fullName == "importlib.metadata.entry_points" ||
		strings.HasSuffix(fullName, ".entry_points")
}
