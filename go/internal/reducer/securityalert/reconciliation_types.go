// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securityalert

import (
	"strings"
	"time"
)

// ProviderSecurityAlert is one decoded security_alert.repository_alert fact.
// ExtractProviderSecurityAlerts and ExtractProviderSecurityAlertsWithQuarantine
// are the only constructors; they seed the embedded
// SecurityAlertReconciliationDecision with the alert's provider-reported and
// identity fields (ProviderAlertFactID, RepositoryID, PackageID, CVEIDs,
// GHSAIDs, and the rest) and leave every reconciliation-only field
// (Status, Reason, ReasonCode, MissingEvidence, EshuImpactStatus, ...) at its
// zero value until BuildSecurityAlertReconciliations or
// BuildSecurityAlertReconciliationsWithQuarantine classifies it. The
// unexported updatedAtTime carries the alert's provider UpdatedAt parsed into
// a comparable time.Time; consumption matching uses it to decide
// whether a stale-consumption candidate postdates the alert, so a caller that
// builds a ProviderSecurityAlert outside the decode path (there is none in
// this package) must not rely on this field being set.
type ProviderSecurityAlert struct {
	SecurityAlertReconciliationDecision
	updatedAtTime time.Time
}

// SecurityAlertConsumption is one piece of Eshu-owned dependency-consumption
// evidence a provider alert is reconciled against — either a
// reducer_package_consumption_correlation fact (via
// ExtractSecurityAlertConsumptions) or a manifest/lockfile dependency fact
// supplied by the caller-injected ManifestConsumptionExtractor.
// RepositoryID/RepositoryName/PackageID identify the owned package;
// RelativePath is the manifest or lockfile path the evidence was observed at.
// ObservedVersion is authoritative when non-empty; otherwise
// InstalledVersion/DependencyRange/RequestedRange carry the manifest-declared
// range a caller can resolve a version from. FactID is the evidence fact this
// consumption came from and becomes a decision's DependencyEvidenceID when
// matched; a zero value (empty FactID) signals "no consumption," the sentinel
// SecurityAlertRepositoryScopeMatches, ExactSecurityAlertConsumptions, and
// selectSecurityAlertConsumption use to report "no match."
type SecurityAlertConsumption struct {
	FactID           string
	EvidenceKind     string
	RepositoryID     string
	RepositoryName   string
	PackageID        string
	RelativePath     string
	ObservedAt       time.Time
	DependencyRange  string
	ObservedVersion  string
	InstalledVersion string
	RequestedRange   string
	DependencyPath   []string
	DependencyDepth  int
	DirectDependency *bool
	DependencyScope  string
	Lockfile         bool
	// DependencyResolutionState is the state the parser gave the manifest row
	// ("resolved", "partial", "unresolved"), read from the manifest evidence or
	// from the persisted fact's dependency_resolution_state. It is empty when
	// the ecosystem emits none and for a fact written before the field existed.
	// An unresolved row never falls back to its text as the observed version
	// (issue #8988).
	DependencyResolutionState string
}

// SecurityAlertImpact is one reducer_supply_chain_impact_finding fact,
// projected down to the fields matchSecurityAlertImpact needs to decide
// whether a reducer impact finding already covers a provider alert's
// repository/package/advisory identity. RepositoryID and PackageID scope the
// match; CVEID and AdvisoryID are compared against a ProviderSecurityAlert's
// CVEIDs/GHSAIDs via SecurityAlertIDMatches (case-insensitive). Status is
// copied onto a matched decision's EshuImpactStatus. A zero value (empty
// FactID) is the "no impact finding" sentinel matchSecurityAlertImpact
// returns when nothing matches.
type SecurityAlertImpact struct {
	FactID       string
	RepositoryID string
	PackageID    string
	Ecosystem    string
	PackageName  string
	CVEID        string
	AdvisoryID   string
	// AdvisorySources holds the distinct advisory_id values carried by the
	// finding's provenance.advisory_sources (and advisory_group_members) so
	// consolidated NVD/GHSA/OSV findings reconcile against alerts naming any
	// alias in the group (#12420).
	AdvisorySources []string
	Status          string
	// ObservedVersion is the finding's installed version. One package can
	// hold one finding per installed version (#11113).
	ObservedVersion string
}

type repoPkgIndexKey struct {
	repoKey string
	pkgKey  string
}

type repoAdvisoryIndexKey struct {
	repoID     string
	advisoryID string
}

// securityAlertReconciliationIndex indexes consumptions and impacts once per
// reconciliation pass so classifying N alerts against M consumptions and K
// impacts runs in O(N + M + K) instead of O(N*(M + K)) (#12475). Every lookup
// preserves the exact consumption and impact admission predicates for
// non-empty repository identities.
type securityAlertReconciliationIndex struct {
	consumptions    []SecurityAlertConsumption
	byRepoPkg       map[repoPkgIndexKey][]int
	impacts         []SecurityAlertImpact
	byRepoAdvisory  map[repoAdvisoryIndexKey][]int
	seenConsStamp   []uint32
	seenImpactStamp []uint32
	stamp           uint32
}

func newSecurityAlertReconciliationIndex(
	consumptions []SecurityAlertConsumption,
	impacts []SecurityAlertImpact,
) *securityAlertReconciliationIndex {
	idx := &securityAlertReconciliationIndex{
		consumptions:    consumptions,
		impacts:         impacts,
		seenConsStamp:   make([]uint32, len(consumptions)),
		seenImpactStamp: make([]uint32, len(impacts)),
	}
	if len(consumptions) > 0 {
		idx.byRepoPkg = make(map[repoPkgIndexKey][]int, len(consumptions)*2)
		for i, c := range consumptions {
			repoKeys := securityAlertRepoLookupKeys(c.RepositoryID, c.RepositoryName)
			if len(repoKeys) == 0 {
				continue
			}
			pkgKeys := securityAlertPackageLookupKeys(c.PackageID)
			if len(pkgKeys) == 0 {
				continue
			}
			for _, rk := range repoKeys {
				for _, pk := range pkgKeys {
					k := repoPkgIndexKey{repoKey: rk, pkgKey: pk}
					idx.byRepoPkg[k] = append(idx.byRepoPkg[k], i)
				}
			}
		}
	}
	if len(impacts) > 0 {
		idx.byRepoAdvisory = make(map[repoAdvisoryIndexKey][]int, len(impacts)*2)
		for i, imp := range impacts {
			if imp.RepositoryID == "" {
				continue
			}
			idx.addImpactAdvisoryKey(imp.RepositoryID, imp.CVEID, i)
			idx.addImpactAdvisoryKey(imp.RepositoryID, imp.AdvisoryID, i)
			for _, src := range imp.AdvisorySources {
				idx.addImpactAdvisoryKey(imp.RepositoryID, src, i)
			}
		}
	}
	return idx
}

func (idx *securityAlertReconciliationIndex) addImpactAdvisoryKey(repoID, rawID string, impactIdx int) {
	norm := strings.ToLower(strings.TrimSpace(rawID))
	if norm == "" {
		return
	}
	k := repoAdvisoryIndexKey{repoID: repoID, advisoryID: norm}
	idx.byRepoAdvisory[k] = append(idx.byRepoAdvisory[k], impactIdx)
}

func (idx *securityAlertReconciliationIndex) nextStamp() uint32 {
	idx.stamp++
	if idx.stamp == 0 {
		clear(idx.seenConsStamp)
		clear(idx.seenImpactStamp)
		idx.stamp = 1
	}
	return idx.stamp
}

func (idx *securityAlertReconciliationIndex) matchConsumption(
	alert ProviderSecurityAlert,
) ([]SecurityAlertConsumption, SecurityAlertConsumption, SecurityAlertConsumption, bool) {
	if len(idx.byRepoPkg) == 0 {
		return nil, SecurityAlertConsumption{}, SecurityAlertConsumption{}, false
	}
	repoKeys := securityAlertRepoLookupKeys(alert.RepositoryID, alert.RepositoryName)
	if len(repoKeys) == 0 {
		return nil, SecurityAlertConsumption{}, SecurityAlertConsumption{}, false
	}
	pkgKeys := securityAlertPackageLookupKeys(alert.PackageID)
	if len(pkgKeys) == 0 {
		return nil, SecurityAlertConsumption{}, SecurityAlertConsumption{}, false
	}
	stamp := idx.nextStamp()
	var exactCandidates, staleCandidates []SecurityAlertConsumption
	for _, rk := range repoKeys {
		for _, pk := range pkgKeys {
			for _, cIdx := range idx.byRepoPkg[repoPkgIndexKey{repoKey: rk, pkgKey: pk}] {
				if idx.seenConsStamp[cIdx] == stamp {
					continue
				}
				idx.seenConsStamp[cIdx] = stamp
				consumption := idx.consumptions[cIdx]
				if alert.ManifestPath == "" || consumption.RelativePath == alert.ManifestPath {
					exactCandidates = append(exactCandidates, consumption)
					continue
				}
				if !alert.updatedAtTime.IsZero() && consumption.ObservedAt.After(alert.updatedAtTime) {
					staleCandidates = append(staleCandidates, consumption)
				}
			}
		}
	}
	exact, exactAmbiguous := selectSecurityAlertConsumption(exactCandidates)
	stale, staleAmbiguous := selectSecurityAlertConsumption(staleCandidates)
	return exactCandidates, exact, stale, exactAmbiguous || (exact.FactID == "" && staleAmbiguous)
}

func (idx *securityAlertReconciliationIndex) matchImpact(
	alert ProviderSecurityAlert,
	manifestVersions map[string]struct{},
) SecurityAlertImpact {
	if len(idx.byRepoAdvisory) == 0 || alert.RepositoryID == "" ||
		(len(alert.CVEIDs) == 0 && len(alert.GHSAIDs) == 0) {
		return SecurityAlertImpact{}
	}
	stamp := idx.nextStamp()
	var best, bestInManifest SecurityAlertImpact
	probe := func(rawIDs []string) {
		for _, rawID := range rawIDs {
			norm := strings.ToLower(strings.TrimSpace(rawID))
			if norm == "" {
				continue
			}
			for _, iIdx := range idx.byRepoAdvisory[repoAdvisoryIndexKey{repoID: alert.RepositoryID, advisoryID: norm}] {
				if idx.seenImpactStamp[iIdx] == stamp {
					continue
				}
				idx.seenImpactStamp[iIdx] = stamp
				impact := idx.impacts[iIdx]
				if !securityAlertImpactPackageMatches(alert, impact) {
					continue
				}
				if best.FactID == "" || securityAlertImpactOutranks(impact, best) {
					best = impact
				}
				if _, held := manifestVersions[impact.ObservedVersion]; held &&
					(bestInManifest.FactID == "" || securityAlertImpactOutranks(impact, bestInManifest)) {
					bestInManifest = impact
				}
			}
		}
	}
	probe(alert.CVEIDs)
	probe(alert.GHSAIDs)
	if bestInManifest.FactID != "" {
		return bestInManifest
	}
	return best
}

func securityAlertRepoLookupKeys(repoID, repoName string) []string {
	var keys [2]string
	n := 0
	if id := strings.TrimSpace(repoID); id != "" {
		keys[n] = "id:" + id
		n++
	}
	if name := normalizeSecurityAlertRepositoryName(repoName); name != "" {
		keys[n] = "name:" + name
		n++
	}
	return keys[:n]
}

func securityAlertPackageLookupKeys(rawPackageID string) []string {
	trimmed := strings.TrimSpace(rawPackageID)
	if trimmed == "" {
		return nil
	}
	keys := make([]string, 0, 4)
	keys = append(keys, "p:"+trimmed)
	if canonical := canonicalSecurityAlertPackageID(trimmed); canonical != "" && canonical != trimmed {
		keys = append(keys, "p:"+canonical)
	}
	for _, ck := range securityAlertPackageConsumptionKeys(trimmed) {
		keys = append(keys, "ck:"+string(ck.Ecosystem)+"\x00"+ck.PackageName)
	}
	return keys
}
