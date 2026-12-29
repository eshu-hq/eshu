// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate

import (
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/cpe"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

const

// CPE-to-consumption confidence tiers. cpe_exact is a full GAV identity
// match (group carries the vendor, artifact names the product); cpe_mapped
// is a curated-alias or host-display-name match whose identity is weaker.
// Both are owned anchors (a repository observed the dependency, or a host
// reported the install), so neither is the unanchored weak_product guess.

cpeConsumptionConfidenceExact = "cpe_exact"

const cpeConsumptionConfidenceMapped = "cpe_mapped"

// cpeMavenAliasGroups maps NVD vendor/product pairs whose Maven coordinates
// diverge from the CPE identity to the owning Maven group. The artifact side
// of the join still has to carry the CPE product token, so an alias never
// matches a sibling artifact that merely shares the group.
var cpeMavenAliasGroups = map[string]string{
	"jboss\x00seam":      "org.jboss.seam",
	"redhat\x00jbosseam": "org.jboss.seam",
	"apache\x00log4j":    "org.apache.logging.log4j",
	"apache\x00struts":   "org.apache.struts",
}

// CpeConsumptionImpactPath is one owned, non-SBOM anchor for a CPE product
// match: either a repository consumption row (Maven GAV evidence) or an SSM
// host application observation (installed-software evidence).
type CpeConsumptionImpactPath struct {
	confidence      string
	observedVersion string
	repositoryID    string
	instanceID      string
	anchor          string
	evidenceFactIDs []string
	evidenceKinds   []string
	consumption     supplychainmodel.PackageConsumption
	// hostApps carries the matched SSM host application rows a host-anchor
	// finding publishes identity from; empty on consumption anchors.
	HostApps []supplychainmodel.HostApplication
}

// appendConsumptionProductImpactFindings builds one finding per owned,
// non-SBOM anchor for a CPE product match. It reports false when no Maven
// consumption or SSM host application row joins, so the caller falls through
// to the unanchored weak_product finding.
func appendConsumptionProductImpactFindings(
	cve supplychainmodel.ImpactCVE,
	severityObservation supplychainmodel.ImpactCVE,
	publish supplychainmodel.ImpactCVE,
	product supplychainmodel.AffectedProduct,
	index SupplyChainImpactIndex,
	imagePathMissing []string,
) ([]scfinding.SupplyChainImpactFinding, bool) {
	cpePaths := matchingConsumptionProductImpactPaths(product, index)
	if len(cpePaths) == 0 {
		return nil, false
	}
	out := make([]scfinding.SupplyChainImpactFinding, 0, len(cpePaths))
	for _, path := range cpePaths {
		finding := baseSupplyChainImpactProductFinding(cve, severityObservation, publish, product, index)
		if path.consumption.FactID != "" {
			applyCPEConsumptionIdentity(&finding, path.consumption)
			applySupplyChainConsumptionEvidence(&finding, path.consumption)
			// A manifest anchor is package-manifest evidence, not an
			// unclaimed token: package_manifest is the handled
			// reachability the fallback resolves as dependency evidence.
			finding.RuntimeReachability = cpeConsumptionReachabilityManifest
		} else {
			ApplyCPEHostApplicationIdentity(&finding, path)
			finding.EvidenceFactIDs = append(finding.EvidenceFactIDs, path.evidenceFactIDs...)
			finding.EvidencePath = append(finding.EvidencePath, path.evidenceKinds...)
			finding.RuntimeReachability = path.anchor
		}
		// The observed version is the version the CPE join verified, not
		// whatever the row's ecosystem rule prefers.
		finding.ObservedVersion = path.observedVersion
		if path.repositoryID != "" {
			finding.RepositoryID = path.repositoryID
		}
		if path.confidence == cpeConsumptionConfidenceExact {
			finding.Status = scfinding.SupplyChainImpactAffectedDerived
		} else {
			finding.Status = scfinding.SupplyChainImpactPossiblyAffected
		}
		finding.Confidence = path.confidence
		finding.CanonicalWrites = 1
		finalizeSupplyChainImpactFinding(&finding, index, imagePathMissing, aliasGroupMissingEvidence(finding.CVEID, index))
		out = append(out, finding)
	}
	return out, true
}

// matchingConsumptionProductImpactPaths bridges vulnerability.affected_product
// (CPE 2.3) rows to Maven consumption and SSM host application evidence.
// SBOM-anchored matches win elsewhere; this is the fallback that keeps an
// NVD CPE-only advisory from dropping as an unanchored weak_product row when
// a repository or host actually observed the dependency. Results are sorted
// and deduped by (repository, version) so the join is deterministic.
func matchingConsumptionProductImpactPaths(
	product supplychainmodel.AffectedProduct,
	index SupplyChainImpactIndex,
) []CpeConsumptionImpactPath {
	criteria := strings.TrimSpace(product.Criteria)
	parsed, ok := version.ParseCPE23(criteria)
	if !ok {
		return nil
	}
	vendorNorm := normalizeCPENameToken(parsed.Vendor)
	productNorm := normalizeCPENameToken(parsed.Product)
	if vendorNorm == "" || productNorm == "" {
		return nil
	}
	// Hand-built indexes (unit tests) carry no prebuilt row index; build it
	// from the same rows so the zero value stays correct. Production passes
	// always arrive with the builder's index.
	cpeIndex := index.cpeIndex
	if cpeIndex.mavenByArtifact == nil {
		cpeIndex = buildCPEConsumptionRowIndex(index.Consumption, index.hostApps)
	}
	var raw []CpeConsumptionImpactPath
	// The index serves the same candidate rows the full scan admitted —
	// exact artifacts, alias groups, and product-token host rows — and the
	// per-row matchers below still decide. Rows are tried once each:
	// exact candidates first so an exact match wins over an alias match
	// for the same row, exactly as the ordered branches did.
	coherentKey := ""
	if coherentCPE, cpeOK := cpe.ParseCPE23(criteria); cpeOK {
		coherentKey = cpe.ProductKey(coherentCPE.Vendor, coherentCPE.Product)
	}
	seenRows := make(map[string]struct{})
	tryMavenRow := func(row supplychainmodel.PackageConsumption) {
		if strings.TrimSpace(row.RepositoryID) == "" {
			return
		}
		if row.EvidenceKind == factload.FactKindContentEntity && len(index.manifestDeps) > 0 {
			return
		}
		if mavenCPEHandledRow(coherentKey, row, index) {
			return
		}
		if _, dup := seenRows[row.FactID]; dup {
			return
		}
		seenRows[row.FactID] = struct{}{}
		confidence, observed, ok := matchMavenConsumptionRow(parsed, product, row)
		if !ok {
			return
		}
		raw = append(raw, CpeConsumptionImpactPath{
			confidence:      confidence,
			observedVersion: observed,
			repositoryID:    strings.TrimSpace(row.RepositoryID),
			evidenceFactIDs: []string{row.FactID},
			evidenceKinds:   []string{row.EvidenceKind},
			consumption:     row,
			anchor:          "manifest",
		})
	}
	for _, row := range cpeIndex.cpeMavenExactCandidates(productNorm) {
		tryMavenRow(row)
	}
	for _, row := range cpeIndex.cpeMavenAliasCandidates(vendorNorm, productNorm) {
		tryMavenRow(row)
	}
	for _, app := range cpeIndex.cpeHostCandidates(productNorm) {
		if index.ssmAssessed && !index.freshSSMInstances[strings.TrimSpace(app.InstanceID)] {
			continue
		}
		if coherentKey != "" && slices.Contains(cpe.HostAppProductKeys(app.Name), coherentKey) {
			continue
		}
		observed, ok := matchHostApplicationRow(parsed, product, app)
		if !ok {
			continue
		}
		raw = append(raw, CpeConsumptionImpactPath{
			confidence:      cpeConsumptionConfidenceMapped,
			observedVersion: observed,
			instanceID:      strings.TrimSpace(app.InstanceID),
			evidenceFactIDs: []string{app.FactID},
			evidenceKinds:   []string{cloud.SSMHostApplicationFactKind},
			anchor:          "host_inventory",
			HostApps:        []supplychainmodel.HostApplication{app},
		})
	}
	if len(raw) == 0 {
		return nil
	}
	slices.SortFunc(raw, func(a, b CpeConsumptionImpactPath) int {
		if a.confidence != b.confidence {
			if a.confidence == cpeConsumptionConfidenceExact {
				return -1
			}
			return 1
		}
		if a.repositoryID != b.repositoryID {
			return strings.Compare(a.repositoryID, b.repositoryID)
		}
		if a.observedVersion != b.observedVersion {
			return strings.Compare(a.observedVersion, b.observedVersion)
		}
		if a.instanceID != b.instanceID {
			return strings.Compare(a.instanceID, b.instanceID)
		}
		return strings.Compare(strings.Join(a.evidenceFactIDs, "\x00"), strings.Join(b.evidenceFactIDs, "\x00"))
	})
	paths := make([]CpeConsumptionImpactPath, 0, len(raw))
	byKey := make(map[string]int, len(raw))
	for _, item := range raw {
		dedupeKey := item.repositoryID + "\x00" + item.observedVersion + "\x00" + item.instanceID
		if idx, dup := byKey[dedupeKey]; dup {
			paths[idx].evidenceFactIDs = append(paths[idx].evidenceFactIDs, item.evidenceFactIDs...)
			paths[idx].evidenceKinds = append(paths[idx].evidenceKinds, item.evidenceKinds...)
			paths[idx].HostApps = append(paths[idx].HostApps, item.HostApps...)
			continue
		}
		byKey[dedupeKey] = len(paths)
		paths = append(paths, item)
	}
	return paths
}

// matchMavenConsumptionRow joins one Maven consumption row to a CPE product
// identity. Exact needs the artifact to name the product and the group to
// carry the vendor; mapped needs a curated alias group plus the artifact
// carrying the product token. Anything else — including same-artifact
// unrelated vendors and same-group unrelated artifacts — fails closed.
func matchMavenConsumptionRow(
	parsed version.ParsedCPE23,
	product supplychainmodel.AffectedProduct,
	row supplychainmodel.PackageConsumption,
) (string, string, bool) {
	observed := payloadcore.FirstNonBlank(strings.TrimSpace(row.ObservedVersion), strings.TrimSpace(row.InstalledVersion))
	if observed == "" {
		return "", "", false
	}
	group, artifact, ok := parseMavenCoordinate(row.PackageID)
	if !ok {
		return "", "", false
	}
	vendorNorm := normalizeCPENameToken(parsed.Vendor)
	productNorm := normalizeCPENameToken(parsed.Product)
	if vendorNorm == "" || productNorm == "" {
		return "", "", false
	}
	groupNorm := normalizeCPENameToken(group)
	artifactNorm := normalizeCPENameToken(artifact)
	if artifactNorm == productNorm && mavenGroupCarriesVendor(group, vendorNorm) {
		if !cpeConsumptionVersionMatches(product, observed) {
			return "", "", false
		}
		return cpeConsumptionConfidenceExact, observed, true
	}
	if aliasGroup, ok := cpeMavenAliasGroups[vendorNorm+"\x00"+productNorm]; ok &&
		groupNorm == normalizeCPENameToken(aliasGroup) &&
		strings.Contains(artifactNorm, productNorm) {
		if !cpeConsumptionVersionMatches(product, observed) {
			return "", "", false
		}
		return cpeConsumptionConfidenceMapped, observed, true
	}
	return "", "", false
}

// matchHostApplicationRow joins one SSM host application observation to a CPE
// product identity by display-name tokens. Host display names are unreliable
// ("Apache Tomcat" vs "tomcat9"), so every host match is cpe_mapped: the
// install is owned evidence, the identity is not exact.
func matchHostApplicationRow(
	parsed version.ParsedCPE23,
	product supplychainmodel.AffectedProduct,
	app supplychainmodel.HostApplication,
) (string, bool) {
	name := strings.TrimSpace(app.Name)
	observed := strings.TrimSpace(app.Version)
	if name == "" || observed == "" {
		return "", false
	}
	vendorNorm := normalizeCPENameToken(parsed.Vendor)
	productNorm := normalizeCPENameToken(parsed.Product)
	if vendorNorm == "" || productNorm == "" {
		return "", false
	}
	tokens := cpeDisplayNameTokens(name)
	if !slices.Contains(tokens, productNorm) {
		return "", false
	}
	if !slices.Contains(tokens, vendorNorm) {
		if _, ok := cpeMavenAliasGroups[vendorNorm+"\x00"+productNorm]; !ok {
			return "", false
		}
	}
	if !cpeConsumptionVersionMatches(product, observed) {
		return "", false
	}
	return observed, true
}

// cpeConsumptionVersionMatches gates a CPE-consumption identity match on the
// NVD version evidence. A pinned CPE version must equal the observed version;
// a wildcard CPE version must satisfy the advisory's version bounds, and an
// unbounded wildcard (no bounds) fails closed: an identity match alone never
// reports a finding.
func cpeConsumptionVersionMatches(product supplychainmodel.AffectedProduct, observed string) bool {
	if strings.TrimSpace(observed) == "" {
		return false
	}
	if pinned := version.VersionFromCPE23Criteria(product.Criteria); pinned != "" {
		c, ok := version.CompareCPEVersion(observed, pinned)
		return ok && c == 0
	}
	if !version.AffectedProductHasVersionBounds(product) {
		return false
	}
	return version.CpeVersionSatisfiesBounds(observed, product)
}

// parseMavenCoordinate splits a Maven package identity into group and
// artifact. It accepts purl form (pkg:maven/<group>/<artifact>[@version])
// and bare group:artifact form; anything else fails closed.
func parseMavenCoordinate(packageID string) (string, string, bool) {
	s := strings.TrimSpace(packageID)
	if strings.HasPrefix(strings.ToLower(s), "pkg:maven/") {
		s = s[len("pkg:maven/"):]
	} else if !strings.Contains(s, "/") && strings.Contains(s, ":") {
		parts := strings.SplitN(s, ":", 2)
		if strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
			return "", "", false
		}
		return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1]), true
	}
	identity, _ := version.SplitPackagePURLVersion(s)
	parts := strings.Split(identity, "/")
	if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
		return "", "", false
	}
	return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1]), true
}

// mavenGroupCarriesVendor reports whether a Maven group names the CPE vendor
// as a full dot segment, so org.example never matches an apache CPE.
func mavenGroupCarriesVendor(group, vendorNorm string) bool {
	for _, segment := range strings.Split(strings.ToLower(group), ".") {
		if normalizeCPENameToken(segment) == vendorNorm {
			return true
		}
	}
	return false
}

// normalizeCPENameToken lowercases a CPE or Maven name token and strips
// separator characters so jboss-seam, jboss_seam, and JBossSeam compare
// equal. It never merges distinct alphanumeric tokens: tomcat-native stays
// distinct from tomcat.
func normalizeCPENameToken(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch r {
		case '-', '_', '.', ':', '~', ' ', '\t':
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// cpeDisplayNameTokens splits a host display name into normalized tokens on
// non-alphanumeric and letter-digit boundaries, so "tomcat9" and
// "Apache Tomcat" both carry a tomcat token.
func cpeDisplayNameTokens(name string) []string {
	lowered := strings.ToLower(name)
	var tokens []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			tokens = append(tokens, cur.String())
			cur.Reset()
		}
	}
	var prevIsDigit bool
	var prevSet bool
	for _, r := range lowered {
		isAlnum := r >= 'a' && r <= 'z' || r >= '0' && r <= '9'
		if !isAlnum {
			flush()
			prevSet = false
			continue
		}
		isDigit := r >= '0' && r <= '9'
		if prevSet && isDigit != prevIsDigit {
			flush()
		}
		cur.WriteRune(r)
		prevIsDigit = isDigit
		prevSet = true
	}
	flush()
	return tokens
}

func mavenCPEHandledRow(coherentKey string, row supplychainmodel.PackageConsumption, index SupplyChainImpactIndex) bool {
	if coherentKey == "" || len(index.mavenCPE) == 0 {
		return false
	}
	repoID := strings.TrimSpace(row.RepositoryID)
	group, artifact, ok := parseMavenCoordinate(row.PackageID)
	if !ok || repoID == "" {
		return false
	}
	groupNorm := normalizeCPENameToken(group)
	artifactNorm := normalizeCPENameToken(artifact)
	for _, entry := range index.mavenCPE[coherentKey] {
		if strings.TrimSpace(entry.dep.RepositoryID) == repoID &&
			normalizeCPENameToken(entry.groupID) == groupNorm &&
			normalizeCPENameToken(entry.artifactID) == artifactNorm {
			return true
		}
	}
	return false
}
