// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate

import (
	"slices"
	"strings"

	packageidentity "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	"github.com/eshu-hq/eshu/go/internal/reducer/ssmhost"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/cpe"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/ssm"
	scversion "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

type mavenCPEEntry struct {
	dep        correlation.PackageManifestDependency
	groupID    string
	artifactID string
}

type ownedSSMWildcardApp struct {
	name    string
	version string
}

// OwnedHostMavenWildcardMatcher defines a supply-chain domain type in the evaluate package.
type OwnedHostMavenWildcardMatcher struct {
	mavenByKey map[string][]mavenCPEEntry
	ssmByKey   map[string][]ownedSSMWildcardApp
}

// NewOwnedHostMavenWildcardMatcher executes supply-chain reducer logic in the evaluate package.
func NewOwnedHostMavenWildcardMatcher(envelopes []facts.Envelope, ownScopeID string, boundEnabled bool) OwnedHostMavenWildcardMatcher {
	var matcher OwnedHostMavenWildcardMatcher
	var ownedContentEnvs []facts.Envelope
	var hasContentEntity bool
	for _, env := range envelopes {
		if env.IsTombstone {
			continue
		}
		if ownScopeID != "" && boundEnabled && env.ScopeID != ownScopeID {
			continue
		}
		switch env.FactKind {
		case factload.FactKindContentEntity:
			hasContentEntity = true
			ownedContentEnvs = append(ownedContentEnvs, env)
		case cloud.SSMHostApplicationFactKind:
			app, err := ssmhost.DecodeApplication(env)
			if err != nil || app.Name == nil {
				continue
			}
			name := strings.TrimSpace(*app.Name)
			if name == "" {
				continue
			}
			ver := ""
			if app.Version != nil {
				ver = strings.TrimSpace(*app.Version)
			}
			if matcher.ssmByKey == nil {
				matcher.ssmByKey = make(map[string][]ownedSSMWildcardApp)
			}
			entry := ownedSSMWildcardApp{name: name, version: ver}
			for _, key := range cpe.HostAppProductKeys(name) {
				matcher.ssmByKey[key] = append(matcher.ssmByKey[key], entry)
			}
		}
	}
	if hasContentEntity {
		matcher.mavenByKey = buildMavenCPEIndex(correlation.ExtractPackageManifestDependencies(ownedContentEnvs))
	}
	return matcher
}

// MatchesProduct handles this operation in the evaluate package.
func (m OwnedHostMavenWildcardMatcher) MatchesProduct(product supplychainmodel.AffectedProduct) bool {
	if len(m.mavenByKey) == 0 && len(m.ssmByKey) == 0 {
		return false
	}
	parsed, ok := cpe.ParseCPE23(product.Criteria)
	if !ok {
		return false
	}
	key := cpe.ProductKey(parsed.Vendor, parsed.Product)
	for _, entry := range m.mavenByKey[key] {
		if _, matched := cpe.MatchMavenDependencyParsed(entry.dep, entry.groupID, entry.artifactID, product, parsed); matched {
			return true
		}
	}
	for _, app := range m.ssmByKey[key] {
		if _, matched := cpe.MatchHostApplicationParsed(app.name, app.version, product, parsed); matched {
			return true
		}
	}
	return false
}

func buildMavenCPEIndex(deps []correlation.PackageManifestDependency) map[string][]mavenCPEEntry {
	var byKey map[string][]mavenCPEEntry
	for _, dep := range deps {
		if strings.TrimSpace(dep.RepositoryID) == "" {
			continue
		}
		if packageidentity.NormalizeEcosystem(packageidentity.Ecosystem(dep.PackageManager)) != packageidentity.EcosystemMaven {
			continue
		}
		groupID, artifactID, ok := cpe.SplitMavenCoordinate(dep)
		if !ok {
			continue
		}
		keys := cpe.MavenDependencyProductKeys(groupID, artifactID)
		if len(keys) == 0 {
			continue
		}
		if byKey == nil {
			byKey = make(map[string][]mavenCPEEntry)
		}
		entry := mavenCPEEntry{dep: dep, groupID: groupID, artifactID: artifactID}
		for _, key := range keys {
			byKey[key] = append(byKey[key], entry)
		}
	}
	return byKey
}

func buildSSMCPEIndex(apps []ssm.HostApplicationRecord) map[string][]ssm.HostApplicationRecord {
	if len(apps) == 0 {
		return nil
	}
	byKey := make(map[string][]ssm.HostApplicationRecord, len(apps))
	for _, app := range apps {
		for _, key := range cpe.HostAppProductKeys(app.PackageName) {
			byKey[key] = append(byKey[key], app)
		}
	}
	return byKey
}

func manifestWildcardProbes(deps []correlation.PackageManifestDependency) []string {
	var probes []string
	for _, dep := range deps {
		if packageidentity.NormalizeEcosystem(packageidentity.Ecosystem(dep.PackageManager)) != packageidentity.EcosystemMaven {
			continue
		}
		probes = append(probes, cpe.WildcardProbesForMavenDependency(dep)...)
	}
	return probes
}

func nonBlankFirst(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// EolDedupeKey executes supply-chain reducer logic in the evaluate package.
func EolDedupeKey(repoID, digest, subjectKind, subjectID, hostID string, risk supplychainmodel.EOLRisk) string {
	return strings.Join([]string{
		strings.TrimSpace(repoID),
		strings.TrimSpace(digest),
		strings.TrimSpace(subjectKind),
		strings.TrimSpace(subjectID),
		strings.TrimSpace(hostID),
		strings.TrimSpace(risk.Vendor),
		strings.TrimSpace(risk.Product),
		strings.TrimSpace(risk.Cycle),
	}, "|")
}

// appendSupplyChainImpactIndexFindings classifies every group the index holds
// and returns the findings plus the products the newest-copy admission
// dropped: a product whose own scope and generation holds no admitted NVD
// copy forms no finding (#10735).
func appendSupplyChainImpactIndexFindings(findings []scfinding.SupplyChainImpactFinding, index SupplyChainImpactIndex) ([]scfinding.SupplyChainImpactFinding, int) {
	var dropped int
	cveGroups := advisory.GroupSupplyChainCVEsByID(index.Cves)
	if findings == nil {
		findings = make([]scfinding.SupplyChainImpactFinding, 0, len(index.AffectedPackages)+len(index.AffectedProducts))
	}
	hasMavenOrSSM := len(index.mavenCPE) > 0 || len(index.ssmCPE) > 0
	for _, cveID := range advisory.SortedCVEKeys(cveGroups) {
		group := cveGroups[cveID]
		affected := index.AffectedPackages[cveID]
		if len(affected) > 0 {
			pkgGroups := advisory.GroupSupplyChainAffectedByPackage(affected)
			for _, packageID := range advisory.SortedPackageKeys(pkgGroups) {
				pkgs := pkgGroups[packageID]
				findings = AppendSupplyChainImpactPackageFindings(findings, group, pkgs, index)
			}
			// A package natively keyed to this group skips its products. Packages
			// that are all upstream copies do not: a distro record naming the CVE
			// must not hide an NVD product match (#9914).
			if !allUpstreamCopies(affected) {
				continue
			}
		}
		products := index.AffectedProducts[cveID]
		if len(products) == 0 {
			continue
		}
		native := group.NativeObservations()
		if len(native.Observations) == 0 {
			continue
		}
		// Newest copy first (#10735): the elected copy alone supplies the
		// product set, the representative, and the severity, so a superseded
		// copy lends nothing. The two guards keep today's behavior: an
		// unreadable sibling may still assert the advisory, and a truncated
		// load may have cut the winning copy.
		reduced := native
		admissionActive := false
		var admitted map[advisory.AdvisoryCopyScope]bool
		var admittedOrigin advisory.SupplyChainCVEGroup
		if _, unreadable := index.unreadableCVEs[cveID]; !unreadable && !index.evidenceTruncated {
			admissionActive = true
			var admittedObs []supplychainmodel.ImpactCVE
			admitted, admittedObs = advisory.NewestCopyAdmittedProductScopes(native.Observations)
			admittedOrigin = advisory.SupplyChainCVEGroup{CveID: reduced.CveID, Observations: admittedObs}
			reduced.Observations = advisory.NewestCopyCVEByRecord(native.Observations)
		}
		representative, retraction := reduced.Representative(), index.retractionForGroup(native)
		severity := reduced.SeverityObservation(representative)
		// The group-wide publish fallback: the highest-priority non-withdrawn
		// observation with a parseable publish instant, else the
		// representative (#13187).
		fallbackPublish := reduced.PublishObservation()
		for _, product := range products {
			if admissionActive && !admitted[advisory.AdvisoryCopyScope{Scope: product.ScopeID, Generation: product.GenerationID}] {
				dropped++
				continue
			}
			// The publish triple follows the product's admitted origin (including
			// equal-SourceUpdatedAt tied copies) while identity and severity stay
			// the representative's. With admission inactive (an unreadable sibling
			// or a truncated load) the representative supplies the triple.
			publish := representative
			if admissionActive {
				publish = fallbackPublish
				if origin, ok := admittedOrigin.PublishObservationForScope(advisory.AdvisoryCopyScope{Scope: product.ScopeID, Generation: product.GenerationID}); ok {
					publish = origin
				}
			}
			for _, finding := range classifySupplyChainImpactProducts(representative, severity, publish, product, index) {
				finding.AdvisoryRetraction = retraction
				findings = AppendSupplyChainImpactFinding(findings, finding)
			}
			if !hasMavenOrSSM || !product.Vulnerable || product.Negated() {
				continue
			}
			parsedCPE, parsedOK := cpe.ParseCPE23(product.Criteria)
			if !parsedOK {
				continue
			}
			cpeKey := cpe.ProductKey(parsedCPE.Vendor, parsedCPE.Product)
			for _, finding := range classifyMavenCPEDependencyFindings(representative, severity, publish, product, parsedCPE, cpeKey, index) {
				finding.AdvisoryRetraction = retraction
				findings = AppendSupplyChainImpactFinding(findings, finding)
			}
			for _, finding := range classifySSMHostCPEFindings(representative, severity, publish, product, parsedCPE, cpeKey, index) {
				finding.AdvisoryRetraction = retraction
				findings = AppendSupplyChainImpactFinding(findings, finding)
			}
		}
	}
	return findings, dropped
}

func classifyMavenCPEDependencyFindings(
	cve supplychainmodel.ImpactCVE,
	severityObservation supplychainmodel.ImpactCVE,
	publish supplychainmodel.ImpactCVE,
	product supplychainmodel.AffectedProduct,
	parsedCPE cpe.CPE23,
	cpeKey string,
	index SupplyChainImpactIndex,
) []scfinding.SupplyChainImpactFinding {
	candidates := index.mavenCPE[cpeKey]
	if len(candidates) == 0 {
		return nil
	}
	var out []scfinding.SupplyChainImpactFinding
	for _, entry := range candidates {
		matched, ok := cpe.MatchMavenDependencyParsed(entry.dep, entry.groupID, entry.artifactID, product, parsedCPE)
		if !ok {
			continue
		}
		finding := baseSupplyChainImpactProductFinding(cve, severityObservation, publish, product, index)
		finding.RepositoryID = strings.TrimSpace(entry.dep.RepositoryID)
		finding.Ecosystem = "maven"
		finding.PackageID = "maven://" + entry.groupID + "/" + entry.artifactID
		finding.PackageName = entry.dep.DependencyName
		if matched.ObservedVersion != "" {
			finding.PURL = "pkg:maven/" + entry.groupID + "/" + entry.artifactID + "@" + matched.ObservedVersion
		} else {
			finding.PURL = "pkg:maven/" + entry.groupID + "/" + entry.artifactID
		}
		finding.ObservedVersion = matched.ObservedVersion
		finding.RequestedRange = matched.RequestedRange
		finding.FixedVersion = matched.FixedVersion
		finding.VulnerableRange = matched.VulnerableRange
		finding.MatchReason = matched.MatchReason
		finding.Status = scfinding.SupplyChainImpactStatus(matched.Status)
		finding.Confidence = matched.Confidence
		finding.DependencyScope = strings.TrimSpace(entry.dep.DependencyScope)
		finding.DependencyPath = slices.Clone(entry.dep.DependencyPath)
		finding.DependencyDepth = entry.dep.DependencyDepth
		finding.DirectDependency = entry.dep.DirectDependency
		finding.RuntimeReachability = "manifest_dependency"
		finding.CanonicalWrites = 1
		finding.EvidencePath = append(finding.EvidencePath, factload.FactKindContentEntity)
		finding.EvidenceFactIDs = append(finding.EvidenceFactIDs, entry.dep.FactID)
		finalizeSupplyChainImpactFinding(&finding, index, nil, aliasGroupMissingEvidence(finding.CVEID, index))
		out = append(out, finding)
	}
	return out
}

func classifySSMHostCPEFindings(
	cve supplychainmodel.ImpactCVE,
	severityObservation supplychainmodel.ImpactCVE,
	publish supplychainmodel.ImpactCVE,
	product supplychainmodel.AffectedProduct,
	parsedCPE cpe.CPE23,
	cpeKey string,
	index SupplyChainImpactIndex,
) []scfinding.SupplyChainImpactFinding {
	candidates := index.ssmCPE[cpeKey]
	if len(candidates) == 0 {
		return nil
	}
	var out []scfinding.SupplyChainImpactFinding
	for _, rec := range candidates {
		matched, ok := cpe.MatchHostApplicationParsed(rec.PackageName, rec.Version, product, parsedCPE)
		if !ok {
			continue
		}
		finding := baseSupplyChainImpactProductFinding(cve, severityObservation, publish, product, index)
		finding.Ecosystem = "ssm"
		finding.PackageID = rec.PackageID
		finding.PackageName = rec.PackageName
		finding.ObservedVersion = matched.ObservedVersion
		finding.FixedVersion = matched.FixedVersion
		finding.VulnerableRange = matched.VulnerableRange
		finding.MatchReason = matched.MatchReason
		finding.Status = scfinding.SupplyChainImpactStatus(matched.Status)
		finding.Confidence = matched.Confidence
		finding.HostInstanceID = rec.HostInstanceID
		finding.SubjectKind = rec.SubjectKind
		finding.SubjectID = rec.SubjectID
		finding.RuntimeReachability = ssm.RuntimeReachabilitySSMHost
		finding.CanonicalWrites = 1
		finding.EvidencePath = append(finding.EvidencePath, rec.EvidencePath...)
		finding.EvidenceFactIDs = append(finding.EvidenceFactIDs, rec.EvidenceFacts...)
		finalizeSupplyChainImpactFinding(&finding, index, nil, aliasGroupMissingEvidence(finding.CVEID, index))
		out = append(out, finding)
	}
	return out
}

// allUpstreamCopies reports whether every package reached this group only
// through the OS advisory grouping pass.
func allUpstreamCopies(pkgs []supplychainmodel.AffectedPackage) bool {
	for _, pkg := range pkgs {
		if !pkg.UpstreamCopy {
			return false
		}
	}
	return true
}

// AppendAssetCPEKeyRaw executes supply-chain reducer logic in the evaluate package.
func AppendAssetCPEKeyRaw(cpeKeys *[]AssetCPEKey, cpeSeen map[[2]string]struct{}, rawCPE, ver string) {
	rawCPE = strings.TrimSpace(rawCPE)
	if rawCPE == "" {
		return
	}
	parsed, ok := scversion.ParseCPE23(rawCPE)
	if !ok {
		return
	}
	pKey := Cpe23ProductKey(parsed)
	dk := [2]string{pKey, rawCPE}
	if _, dup := cpeSeen[dk]; dup {
		return
	}
	cpeSeen[dk] = struct{}{}
	*cpeKeys = append(*cpeKeys, AssetCPEKey{CPEProductKey: pKey, CPE: rawCPE, Version: ver})
}

// AppendManifestAndHostAssetKeys executes supply-chain reducer logic in the evaluate package.
func AppendManifestAndHostAssetKeys(
	envelopes []facts.Envelope,
	addDep func(kind, eco, key string),
	addCPE func(rawCPE, ver string),
) {
	deps := correlation.ExtractPackageManifestDependencies(envelopes)
	for _, dep := range deps {
		fallbackEco := string(packageidentity.NormalizeEcosystem(packageidentity.Ecosystem(dep.PackageManager)))
		for _, key := range dep.ConsumptionKeys(dep.DependencyName) {
			eco, _, hasSep := strings.Cut(key, "\x00")
			if !hasSep {
				eco = fallbackEco
			}
			addDep(CatalogAssetKeyKindManifestName, eco, NormalizeManifestLookupKey(key))
		}
		if pkgID, purl := CanonicalGoManifestPackageIdentity(dep); pkgID != "" {
			addDep(CatalogAssetKeyKindPackageID, "", pkgID)
			if pk := scversion.PurlPackageKey(purl); pk != "" {
				addDep(CatalogAssetKeyKindPURLKey, "", pk)
			}
		}
	}
	appendHostAndMavenAssetCPEKeys(deps, envelopes, addCPE)
}

func appendHostAndMavenAssetCPEKeys(
	deps []correlation.PackageManifestDependency,
	envelopes []facts.Envelope,
	addCPE func(rawCPE, ver string),
) {
	for _, dep := range deps {
		if packageidentity.NormalizeEcosystem(packageidentity.Ecosystem(dep.PackageManager)) != packageidentity.EcosystemMaven {
			continue
		}
		ver := strings.TrimSpace(dep.ObservedVersion)
		if ver == "" {
			ver = strings.TrimSpace(dep.InstalledVersion)
		}
		appendPreferredAssetCPEProbes(cpe.WildcardProbesForMavenDependency(dep), ver, addCPE)
	}
	for _, env := range envelopes {
		if env.IsTombstone || env.FactKind != cloud.SSMHostApplicationFactKind {
			continue
		}
		app, err := ssmhost.DecodeApplication(env)
		if err != nil || app.Name == nil {
			continue
		}
		ver := ""
		if app.Version != nil {
			ver = strings.TrimSpace(*app.Version)
		}
		appendPreferredAssetCPEProbes(cpe.WildcardProbesForHostApplication(*app.Name, ver), ver, addCPE)
	}
}

func appendPreferredAssetCPEProbes(probes []string, ver string, addCPE func(rawCPE, ver string)) {
	type choice struct {
		cpe   string
		exact bool
	}
	bestByProduct := make(map[string]choice, len(probes))
	order := make([]string, 0, len(probes))
	for _, probe := range probes {
		parsed, ok := scversion.ParseCPE23(probe)
		if !ok {
			continue
		}
		pKey := Cpe23ProductKey(parsed)
		exact := parsed.Version != "" && parsed.Version != "*" && parsed.Version != "-"
		cur, seen := bestByProduct[pKey]
		if !seen {
			order = append(order, pKey)
			bestByProduct[pKey] = choice{cpe: probe, exact: exact}
			continue
		}
		if exact && !cur.exact {
			bestByProduct[pKey] = choice{cpe: probe, exact: true}
		}
	}
	for _, pKey := range order {
		c := bestByProduct[pKey]
		v := ""
		if c.exact {
			v = ver
		}
		addCPE(c.cpe, v)
	}
}
