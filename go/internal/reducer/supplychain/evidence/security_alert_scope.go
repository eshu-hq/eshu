// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"strings"

	packageidentity "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/cicdrun"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/securityalert"
)

// SupplyChainImpactUsesSecurityAlertScope executes supply-chain reducer logic in the evidence package.
func SupplyChainImpactUsesSecurityAlertScope(intent reducercontract.Intent, envelopes []facts.Envelope) bool {
	if !strings.EqualFold(strings.TrimSpace(intent.SourceSystem), "security_alert") &&
		!strings.HasPrefix(strings.TrimSpace(intent.ScopeID), "security-alert:") {
		return false
	}
	return len(securityalert.ExtractProviderSecurityAlerts(envelopes)) > 0
}

type alertRepoScopeSet struct {
	repoIDs   map[string]struct{}
	repoNames map[string]struct{}
}

func (s *alertRepoScopeSet) add(repoID, repoName string) {
	if repoID != "" {
		if s.repoIDs == nil {
			s.repoIDs = make(map[string]struct{})
		}
		s.repoIDs[repoID] = struct{}{}
	}
	if repoName != "" {
		if s.repoNames == nil {
			s.repoNames = make(map[string]struct{})
		}
		s.repoNames[repoName] = struct{}{}
	}
}

func (s *alertRepoScopeSet) matches(repoID, repoName string) bool {
	if s == nil {
		return false
	}
	if repoID != "" {
		if _, ok := s.repoIDs[repoID]; ok {
			return true
		}
	}
	if repoName != "" {
		if _, ok := s.repoNames[repoName]; ok {
			return true
		}
	}
	return false
}

type securityAlertScopeIndex struct {
	byPkgID          map[string]*alertRepoScopeSet
	byPkgLowerName   map[string]*alertRepoScopeSet
	allowedRepoIDs   map[string]struct{}
	allowedManifests map[string]struct{}
	repoNameByID     map[string]string
}

// ExtractUnambiguousRepositoryNamesByID maps each canonical repository ID to
// its normalized bare name, failing closed when more than one distinct
// repository ID claims the same bare name (#13244). It also returns the set
// of bare names claimed by more than one repository ID so bare-name fallbacks
// can fail closed on known catalog ambiguity.
func ExtractUnambiguousRepositoryNamesByID(envelopes []facts.Envelope) (map[string]string, map[string]struct{}) {
	idsByName := make(map[string]map[string]struct{})
	for _, env := range envelopes {
		if env.FactKind != "repository" || env.IsTombstone {
			continue
		}
		repoID := payloadcore.FirstNonBlank(
			payloadcore.PayloadStr(env.Payload, "repo_id"),
			payloadcore.PayloadStr(env.Payload, "repository_id"),
		)
		repoName := strings.ToLower(strings.TrimSpace(payloadcore.FirstNonBlank(
			payloadcore.PayloadStr(env.Payload, "name"),
			payloadcore.PayloadStr(env.Payload, "repository_name"),
			payloadcore.PayloadStr(env.Payload, "repo_name"),
		)))
		if repoID == "" || repoName == "" {
			continue
		}
		ids := idsByName[repoName]
		if ids == nil {
			ids = make(map[string]struct{}, 1)
			idsByName[repoName] = ids
		}
		ids[repoID] = struct{}{}
	}
	out := make(map[string]string, len(idsByName))
	ambiguous := make(map[string]struct{})
	for repoName, ids := range idsByName {
		if len(ids) != 1 {
			ambiguous[repoName] = struct{}{}
			continue
		}
		for repoID := range ids {
			out[repoID] = repoName
		}
	}
	return out, ambiguous
}

// newSecurityAlertScopeIndex builds an O(|alerts| + |envelopes|) lookup index
// for scoping cross-scope evidence to provider security alerts (#13244).
func newSecurityAlertScopeIndex(
	alerts []securityalert.ProviderSecurityAlert,
	envelopes []facts.Envelope,
	openOnly bool,
) securityAlertScopeIndex {
	repoNameByID, _ := ExtractUnambiguousRepositoryNamesByID(envelopes)
	idx := securityAlertScopeIndex{
		byPkgID:          make(map[string]*alertRepoScopeSet),
		byPkgLowerName:   make(map[string]*alertRepoScopeSet),
		allowedRepoIDs:   make(map[string]struct{}),
		allowedManifests: make(map[string]struct{}),
		repoNameByID:     repoNameByID,
	}
	for _, alert := range alerts {
		if openOnly && evaluate.SecurityAlertIsClosedProviderState(alert.ProviderState) {
			continue
		}
		repoID := strings.TrimSpace(alert.RepositoryID)
		repoName := strings.ToLower(strings.TrimSpace(alert.RepositoryName))
		if securityAlertRepositoryIDIsCanonical(repoID) {
			idx.allowedRepoIDs[repoID] = struct{}{}
		}
		pkgSet := idx.byPkgID[alert.PackageID]
		if pkgSet == nil {
			pkgSet = &alertRepoScopeSet{}
			idx.byPkgID[alert.PackageID] = pkgSet
		}
		pkgSet.add(repoID, repoName)
		for _, lowerName := range correlation.SecurityAlertPackageNameLowerCandidates(alert) {
			nameSet := idx.byPkgLowerName[lowerName]
			if nameSet == nil {
				nameSet = &alertRepoScopeSet{}
				idx.byPkgLowerName[lowerName] = nameSet
			}
			nameSet.add(repoID, repoName)
		}
	}
	for _, consumption := range securityalert.ExtractSecurityAlertConsumptions(envelopes) {
		repoID := strings.TrimSpace(consumption.RepositoryID)
		repoName := strings.ToLower(strings.TrimSpace(consumption.RepositoryName))
		if repoName == "" && repoID != "" {
			repoName = idx.repoNameByID[repoID]
		}
		if idx.byPkgID[consumption.PackageID].matches(repoID, repoName) && repoID != "" {
			idx.allowedRepoIDs[repoID] = struct{}{}
		}
	}
	deps := correlation.ExtractPackageManifestDependencies(envelopes)
	for _, dep := range deps {
		if dep.RepositoryID == "" || dep.DependencyName == "" {
			continue
		}
		depRepoID := strings.TrimSpace(dep.RepositoryID)
		depRepoName := strings.ToLower(strings.TrimSpace(dep.RepositoryName))
		for _, cand := range correlation.PackageManifestDependencyNameCandidates(dep) {
			lower := packageidentity.LowerASCII(strings.TrimSpace(cand))
			if lower == "" {
				continue
			}
			if idx.byPkgLowerName[lower].matches(depRepoID, depRepoName) {
				idx.allowedRepoIDs[depRepoID] = struct{}{}
				break
			}
		}
	}
	for _, dep := range deps {
		if dep.FactID == "" || dep.DependencyName == "" {
			continue
		}
		depRepoID := strings.TrimSpace(dep.RepositoryID)
		depRepoName := strings.ToLower(strings.TrimSpace(dep.RepositoryName))
		_, repoAllowed := idx.allowedRepoIDs[depRepoID]
		for _, cand := range correlation.PackageManifestDependencyNameCandidates(dep) {
			lower := packageidentity.LowerASCII(strings.TrimSpace(cand))
			if lower == "" {
				continue
			}
			nameSet, knownPkg := idx.byPkgLowerName[lower]
			if !knownPkg {
				continue
			}
			if repoAllowed || nameSet.matches(depRepoID, depRepoName) {
				idx.allowedManifests[dep.FactID] = struct{}{}
				break
			}
		}
	}
	return idx
}

func (idx securityAlertScopeIndex) envelopeAllowed(envelope facts.Envelope) bool {
	switch envelope.FactKind {
	case correlation.PackageConsumptionFactKind:
		repoID := payloadcore.PayloadStr(envelope.Payload, "repository_id")
		repoName := strings.ToLower(strings.TrimSpace(payloadcore.PayloadStr(envelope.Payload, "repository_name")))
		if repoName == "" && repoID != "" {
			repoName = idx.repoNameByID[repoID]
		}
		pkgID := payloadcore.PayloadStr(envelope.Payload, "package_id")
		return idx.byPkgID[pkgID].matches(repoID, repoName)
	case factload.FactKindContentEntity:
		_, ok := idx.allowedManifests[envelope.FactID]
		return ok
	case reducercontract.ContainerImageIdentityFactKind, cicdrun.CICDRunCorrelationFactKind, reducercontract.ServiceCatalogCorrelationFactKind:
		return securityAlertRepositoryIDAllowed(payloadcore.PayloadStr(envelope.Payload, "repository_id"), idx.allowedRepoIDs)
	default:
		return true
	}
}

// ScopeSupplyChainImpactEvidenceToSecurityAlerts executes supply-chain reducer logic in the evidence package.
func ScopeSupplyChainImpactEvidenceToSecurityAlerts(envelopes []facts.Envelope) []facts.Envelope {
	alerts := securityalert.ExtractProviderSecurityAlerts(envelopes)
	if len(alerts) == 0 {
		return envelopes
	}
	idx := newSecurityAlertScopeIndex(alerts, envelopes, false)
	out := make([]facts.Envelope, 0, len(envelopes))
	for _, envelope := range envelopes {
		if idx.envelopeAllowed(envelope) {
			out = append(out, envelope)
		}
	}
	return out
}

// ScopeManifestDependenciesToSecurityAlerts narrows cross-scope manifest
// dependency rows to repositories and packages owned by open provider security
// alerts before activeEvidenceFilter is constructed (#13244).
func ScopeManifestDependenciesToSecurityAlerts(
	intent reducercontract.Intent,
	scopeEnvelopes []facts.Envelope,
	manifestDeps []facts.Envelope,
) []facts.Envelope {
	if len(manifestDeps) == 0 || !SupplyChainImpactUsesSecurityAlertScope(intent, scopeEnvelopes) {
		return manifestDeps
	}
	alerts := securityalert.ExtractProviderSecurityAlerts(scopeEnvelopes)
	if len(alerts) == 0 {
		return manifestDeps
	}
	combined := make([]facts.Envelope, 0, len(scopeEnvelopes)+len(manifestDeps))
	combined = append(combined, scopeEnvelopes...)
	combined = append(combined, manifestDeps...)
	idx := newSecurityAlertScopeIndex(alerts, combined, true)
	out := make([]facts.Envelope, 0, len(manifestDeps))
	for _, dep := range manifestDeps {
		if _, ok := idx.allowedManifests[dep.FactID]; ok {
			out = append(out, dep)
		}
	}
	return out
}

// SecurityAlertOwnedRepositories resolves direct alert repository IDs and
// unambiguous canonical repository IDs joined via sibling repository facts in
// envelopes in O(|alerts| + |envelopes|), failing closed when multiple
// repositories share the same bare name (#13244).
func SecurityAlertOwnedRepositories(
	envelopes []facts.Envelope,
	ownRepos map[string]struct{},
) map[string]struct{} {
	ownAlerts := securityalert.ExtractProviderSecurityAlerts(envelopes)
	alertRepoNames := make(map[string]struct{}, len(ownAlerts))
	unambiguousRepoNames, ambiguousRepoNames := ExtractUnambiguousRepositoryNamesByID(envelopes)
	for _, alert := range ownAlerts {
		if id := strings.TrimSpace(alert.RepositoryID); id != "" {
			ownRepos[id] = struct{}{}
		}
		if name := strings.ToLower(strings.TrimSpace(alert.RepositoryName)); name != "" {
			if _, ambig := ambiguousRepoNames[name]; !ambig {
				alertRepoNames[name] = struct{}{}
			}
		}
	}
	for repoID, repoName := range unambiguousRepoNames {
		if _, ok := alertRepoNames[repoName]; ok {
			ownRepos[repoID] = struct{}{}
		}
	}
	return alertRepoNames
}

// SecurityAlertEnvelopeOwned reports in O(1) whether env belongs to a
// repository owned by the security-alert scope (#13244).
func SecurityAlertEnvelopeOwned(
	env facts.Envelope,
	ownRepos map[string]struct{},
	alertRepoNames map[string]struct{},
) bool {
	repoID := payloadcore.FirstNonBlank(
		payloadcore.PayloadStr(env.Payload, "repository_id"),
		payloadcore.PayloadStr(env.Payload, "repo_id"),
	)
	if repoID != "" {
		if _, ok := ownRepos[repoID]; ok {
			return true
		}
	}
	repoName := strings.ToLower(strings.TrimSpace(payloadcore.FirstNonBlank(
		payloadcore.PayloadStr(env.Payload, "repository_name"),
		payloadcore.PayloadStr(env.Payload, "repo_name"),
	)))
	if repoName != "" {
		if _, ok := alertRepoNames[repoName]; ok {
			return true
		}
	}
	return false
}

// FinalSupplyChainImpactLoadedFilter executes supply-chain reducer logic in the evidence package.
func FinalSupplyChainImpactLoadedFilter(
	activeEvidenceFilter SupplyChainImpactFactFilter,
	envelopes []facts.Envelope,
	securityAlertApplied bool,
) SupplyChainImpactFactFilter {
	postFilter := SupplyChainImpactFilter(envelopes)
	if securityAlertApplied {
		return postFilter
	}
	return MergeSupplyChainImpactFactFilters(activeEvidenceFilter, postFilter)
}

func securityAlertRepositoryIDAllowed(repositoryID string, allowed map[string]struct{}) bool {
	repositoryID = strings.TrimSpace(repositoryID)
	if repositoryID == "" {
		return false
	}
	_, ok := allowed[repositoryID]
	return ok
}

func securityAlertRepositoryIDIsCanonical(repositoryID string) bool {
	repositoryID = strings.TrimSpace(repositoryID)
	return repositoryID != "" &&
		!strings.HasPrefix(repositoryID, "security-alert:") &&
		!strings.Contains(repositoryID, ":security-alert:")
}

// supplyChainImpactPyPIRepositoryIDs returns the deduplicated repository IDs
// in envelopes that carry PyPI package consumption, manifest dependency, or
// open PyPI security-alert evidence, so org-wide security-alert passes do not
// fold Python reachability files for non-PyPI repositories (#13244).
func supplyChainImpactPyPIRepositoryIDs(envelopes []facts.Envelope) []string {
	var repoIDs []string
	alertPyPIRepoNames := make(map[string]struct{})
	for _, env := range envelopes {
		if env.IsTombstone {
			continue
		}
		switch env.FactKind {
		case correlation.PackageConsumptionFactKind:
			if version.NormalizedSupplyChainVersionEcosystem(payloadcore.PayloadStr(env.Payload, "ecosystem")) == "pypi" ||
				strings.HasPrefix(packageidentity.LowerASCII(payloadcore.PayloadStr(env.Payload, "package_id")), "pkg:pypi/") {
				if id := payloadcore.PayloadStr(env.Payload, "repository_id"); id != "" {
					repoIDs = append(repoIDs, id)
				}
			}
		case facts.SecurityAlertRepositoryAlertFactKind:
			if evaluate.SecurityAlertIsClosedProviderState(payloadcore.PayloadStr(env.Payload, "provider_state")) {
				continue
			}
			if version.NormalizedSupplyChainVersionEcosystem(payloadcore.PayloadStr(env.Payload, "ecosystem")) == "pypi" ||
				strings.HasPrefix(packageidentity.LowerASCII(payloadcore.PayloadStr(env.Payload, "package_id")), "pkg:pypi/") {
				if id := payloadcore.PayloadStr(env.Payload, "repository_id"); securityAlertRepositoryIDIsCanonical(id) {
					repoIDs = append(repoIDs, id)
				}
				if name := strings.ToLower(strings.TrimSpace(payloadcore.PayloadStr(env.Payload, "repository_name"))); name != "" {
					alertPyPIRepoNames[name] = struct{}{}
				}
			}
		}
	}
	for _, dep := range correlation.ExtractPackageManifestDependencies(envelopes) {
		if packageidentity.NormalizeEcosystem(packageidentity.Ecosystem(dep.PackageManager)) == packageidentity.EcosystemPyPI {
			if dep.RepositoryID != "" {
				repoIDs = append(repoIDs, dep.RepositoryID)
			}
		}
	}
	if len(alertPyPIRepoNames) > 0 {
		unambiguousRepoNames, _ := ExtractUnambiguousRepositoryNamesByID(envelopes)
		for repoID, repoName := range unambiguousRepoNames {
			if _, ok := alertPyPIRepoNames[repoName]; ok {
				repoIDs = append(repoIDs, repoID)
			}
		}
	}
	return payloadcore.UniqueSortedStrings(repoIDs)
}
