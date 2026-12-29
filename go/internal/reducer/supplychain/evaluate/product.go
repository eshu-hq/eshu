// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate

import (
	"cmp"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core/cvss"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	scversion "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

func classifySupplyChainImpactProducts(
	cve supplychainmodel.ImpactCVE,
	severityObservation supplychainmodel.ImpactCVE,
	publish supplychainmodel.ImpactCVE,
	product supplychainmodel.AffectedProduct,
	index SupplyChainImpactIndex,
) []scfinding.SupplyChainImpactFinding {
	paths, imagePathMissing := matchingSBOMProductImpactPaths(product, index)
	if len(paths) > 0 {
		out := make([]scfinding.SupplyChainImpactFinding, 0, len(paths))
		for _, path := range paths {
			finding := baseSupplyChainImpactProductFinding(cve, severityObservation, publish, product, index)
			finding.ObservedVersion = path.observedVersion
			applySBOMProductAnchor(&finding, path.attachment, path.image, path.evidenceFactIDs)
			finding.Status = scfinding.SupplyChainImpactAffectedDerived
			finding.Confidence = "derived_product"
			finding.CanonicalWrites = 1
			finalizeSupplyChainImpactFinding(&finding, index, nil, aliasGroupMissingEvidence(finding.CVEID, index))
			out = append(out, finding)
		}
		return out
	}
	// AMI-baked SBOM components resolve after image subjects and before the
	// CPE-consumption bridge (host_sbom_match.go).
	hostFindings, hostPathMissing := hostSBOMProductImpactFindings(cve, severityObservation, publish, product, index)
	if len(hostFindings) > 0 {
		return hostFindings
	}
	productPathMissing := payloadcore.UniqueSortedStrings(append(imagePathMissing, hostPathMissing...))
	if cpeFindings, ok := appendConsumptionProductImpactFindings(cve, severityObservation, publish, product, index, productPathMissing); ok {
		return cpeFindings
	}
	finding := baseSupplyChainImpactProductFinding(cve, severityObservation, publish, product, index)
	finding.ObservedVersion = scversion.VersionFromCPE23Criteria(product.Criteria)
	finding.Status = scfinding.SupplyChainImpactPossiblyAffected
	finding.Confidence = "weak_product"
	finding.RuntimeReachability = "unknown"
	finding.CanonicalWrites = 1
	finalizeSupplyChainImpactFinding(&finding, index, productPathMissing, aliasGroupMissingEvidence(finding.CVEID, index))
	return []scfinding.SupplyChainImpactFinding{finding}
}

// baseSupplyChainImpactProductFinding names the finding from cve, the ranked
// representative, reports severity from severityObservation, the group's
// best-scored row (#10717), and reports the publish triple from publish, the
// publish-metadata observation (#13187). They are the same record unless the
// ranked row is the less informative one for that axis.
func baseSupplyChainImpactProductFinding(
	cve supplychainmodel.ImpactCVE,
	severityObservation supplychainmodel.ImpactCVE,
	publish supplychainmodel.ImpactCVE,
	product supplychainmodel.AffectedProduct,
	index SupplyChainImpactIndex,
) scfinding.SupplyChainImpactFinding {
	severity := cvss.DeriveSeverity(severityObservation.CVSSScore, severityObservation.CVSSVector, severityObservation.SeverityLabel)
	finding := scfinding.SupplyChainImpactFinding{
		CVEID:                 cve.CVEID,
		AdvisoryID:            advisory.ProductAdvisoryID(cve),
		ProductCriteria:       product.Criteria,
		MatchCriteriaID:       product.MatchCriteriaID,
		CVSSScore:             severity.Score,
		SeverityScoreSource:   advisory.DerivedScoreSource(severity),
		SeverityVector:        strings.TrimSpace(severityObservation.CVSSVector),
		SeverityLabel:         strings.TrimSpace(severityObservation.SeverityLabel),
		AdvisoryPublishedAt:   publish.PublishedAt,
		AdvisoryUpdatedAt:     publish.SourceUpdatedAt,
		AdvisoryPublishSource: strings.ToLower(strings.TrimSpace(publish.Source)),
		EvidencePath:          []string{chain.VulnerabilityCVEFactKind, chain.VulnerabilityAffectedProductFactKind},
		EvidenceFactIDs:       []string{cve.FactID, severityObservation.FactID, product.FactID},
	}
	ApplyRiskSignals(&finding, index.RiskSignals[cve.CVEID])
	applyAliasGroupOutcome(&finding, index)
	PreserveCanonicalSourceAdvisoryMembers(&finding, []supplychainmodel.ImpactCVE{cve}, nil, index)
	return finding
}

// applyAliasGroupOutcome carries the alias-connected grouping pass outcome
// onto a finding: the sorted member-id set and enrichment provenance on
// grouped keys. Ungrouped keys read no entry and keep per-record keys with
// no marker. Quarantine markers ride finalizeSupplyChainImpactFinding's
// extras (see aliasGroupMissingEvidence): finalize recomputes MissingEvidence
// from scratch, so a marker set here would not survive.
func applyAliasGroupOutcome(finding *scfinding.SupplyChainImpactFinding, index SupplyChainImpactIndex) {
	group, ok := index.AliasGroups[finding.CVEID]
	if !ok || !group.grouped {
		return
	}
	finding.AdvisoryGroupMembers = append([]string(nil), group.Members...)
	finding.AdvisoryGroupEPSSSource = group.epssSource
	finding.AdvisoryGroupKEVSource = group.kevSource
}

// aliasGroupMissingEvidence returns the quarantine marker for the finding's
// group key as a finalizeSupplyChainImpactFinding extra, or nil. A fallback
// finding keeps its per-record key with the marker instead of a
// partial-component group id (#10407).
func aliasGroupMissingEvidence(cveID string, index SupplyChainImpactIndex) []string {
	if group, ok := index.AliasGroups[cveID]; ok && group.MissingEvidence != "" {
		return []string{group.MissingEvidence}
	}
	return nil
}

func baseSupplyChainImpactFinding(
	cves advisory.SupplyChainCVEGroup,
	pkgs []supplychainmodel.AffectedPackage,
	holders []advisory.OsHoldingFact,
	index SupplyChainImpactIndex,
) scfinding.SupplyChainImpactFinding {
	// Newest copy first (#10042): version matching, remediation, and
	// reachability read the same reduced group the provenance builder
	// below reads, so a superseded copy decides nothing anywhere on the
	// finding. The builder re-applies the same idempotent reduction for
	// its direct CPE-path caller (retraction.go).
	cves.Observations, pkgs = advisory.NewestCopyAdvisoryInputs(cves.Observations, pkgs)
	pkg := advisory.RepresentativeAffectedPackage(pkgs)
	observations := advisory.BuildAdvisoryProvenanceObservations(cves.Observations, pkgs)
	advisory.MarkOSHoldingObservations(observations, holders)
	provenance := advisory.SelectAdvisoryProvenance(pkg.Ecosystem, observations)
	advisoryID := ProvenanceAdvisoryID(provenance, cves)
	// The publish triple comes from the publish-metadata observation, never
	// from mixed rows: the representative may carry no publish instant while
	// a lower-ranked observation does (#13187).
	publish := cves.PublishObservation()

	finding := scfinding.SupplyChainImpactFinding{
		CVEID:                 cves.CveID,
		AdvisoryID:            advisoryID,
		PackageID:             pkg.PackageID,
		Ecosystem:             pkg.Ecosystem,
		PackageName:           pkg.Name,
		PURL:                  pkg.PURL,
		FixedVersion:          provenance.FixedVersion,
		CVSSScore:             provenance.SeverityScore,
		SeverityScoreSource:   provenance.SeverityScoreSource,
		SeveritySource:        provenance.SeveritySource,
		SeverityVector:        provenance.SeverityVector,
		SeverityLabel:         provenance.SeverityLabel,
		AdvisoryPublishedAt:   publish.PublishedAt,
		AdvisoryUpdatedAt:     publish.SourceUpdatedAt,
		AdvisoryPublishSource: strings.ToLower(strings.TrimSpace(publish.Source)),
		AlternateSeverities:   provenance.AlternateSeverities,
		FixedVersionSource:    provenance.FixedVersionSource,
		FixedVersionBranches:  provenance.FixedVersionBranches,
		RangeSource:           provenance.RangeSource,
		VulnerableRange:       provenance.VulnerableRange,
		AdvisorySources:       provenance.AdvisorySources,
		EvidencePath:          []string{chain.VulnerabilityCVEFactKind, chain.VulnerabilityAffectedPackageFactKind},
		EvidenceFactIDs:       append(provenance.EvidenceFactIDs, cves.RetiredAffectedFactIDs...),
	}
	retractionSources := observations
	if advisory.OsPackageClassEcosystem(pkg.Ecosystem) {
		retractionSources = advisory.RecordsListingThePackage(observations)
	}
	finding.AdvisoryRetraction = index.retractionFor(cves.CveID, retractionSources)
	ApplyRiskSignals(&finding, index.RiskSignals[cves.CveID])
	applyAliasGroupOutcome(&finding, index)
	PreserveCanonicalSourceAdvisoryMembers(&finding, cves.Observations, pkgs, index)
	return finding
}

// ProvenanceAdvisoryID picks the advisory identifier surfaced on the finding
// row. An OS-class finding keeps its deciding record (#9914). A non-OS finding
// keyed to a canonical CVE is named by that CVE so distinct scopes and feeds
// converge on one winners key (#11103); native source ids ride in
// AdvisoryGroupMembers. Non-CVE findings fall back to IdentitySource (#9693),
// then AdvisorySources[0], then the representative.
func ProvenanceAdvisoryID(provenance advisory.AdvisoryProvenanceSelection, cves advisory.SupplyChainCVEGroup) string {
	if provenance.DecidingAdvisoryID != "" {
		return provenance.DecidingAdvisoryID
	}
	fallback := advisory.ProvenanceFallbackAdvisory(provenance, cves)
	if !advisory.IsOSVendorAdvisorySource(fallback.Source) {
		if cveID, ok := advisory.UpstreamCVEKey(cves.CveID); ok {
			return cveID
		}
	}
	return fallback.AdvisoryID
}

var epssPercentileScale = big.NewInt(100)

var epssPercentileMax = big.NewRat(1, 1)

const maxEPSSPercentileLen = 64

const maxEPSSPercentileExponent = 30

// isSafeBoundedDecimal rejects non-decimal forms accepted by big.Rat.SetString
// (rationals like "1/2", hex floats like "0x1p-1", underscores like "0.1_2"),
// non-finite values, overly long strings, and huge scientific exponents like
// "1e-100000000" that would allocate unbounded math/big denominators.
func isSafeBoundedDecimal(s string) bool {
	if len(s) == 0 || len(s) > maxEPSSPercentileLen || strings.ContainsAny(s, "/xXpP_") {
		return false
	}
	if idx := strings.IndexAny(s, "eE"); idx >= 0 {
		exp, err := strconv.Atoi(s[idx+1:])
		if err != nil || exp < -maxEPSSPercentileExponent || exp > maxEPSSPercentileExponent {
			return false
		}
	}
	v, err := strconv.ParseFloat(s, 64)
	return err == nil && !math.IsNaN(v) && !math.IsInf(v, 0)
}

// quantizeEPSSPercentileFloor floors a valid [0, 1] EPSS percentile string to
// two decimal places using exact rational arithmetic (#11598 Option C). Raw
// 9-decimal percentiles drift by ~0.00005 on daily FIRST EPSS refreshes without
// crossing any priority threshold (0.80 / 0.95); flooring preserves exact
// threshold invariance (0.799999 -> "0.79", 0.800000 -> "0.80",
// 0.949999 -> "0.94", 0.950000 -> "0.95") while keeping raw 9-decimal values on
// vulnerability.epss_score source facts and in preferEPSSObservation tie-breaks.
func quantizeEPSSPercentileFloor(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if !isSafeBoundedDecimal(trimmed) {
		return trimmed
	}
	r, ok := new(big.Rat).SetString(trimmed)
	if !ok || r.Sign() < 0 || r.Cmp(epssPercentileMax) > 0 {
		return trimmed
	}
	scaledNum := new(big.Int).Mul(r.Num(), epssPercentileScale)
	q := new(big.Int).Quo(scaledNum, r.Denom()).Int64()
	return fmt.Sprintf("%d.%02d", q/100, q%100)
}

// ApplyRiskSignals executes supply-chain reducer logic in the evaluate package.
func ApplyRiskSignals(finding *scfinding.SupplyChainImpactFinding, signals supplychainmodel.RiskSignals) {
	finding.EPSSProbability = signals.EPSSProbability
	finding.EPSSPercentile = quantizeEPSSPercentileFloor(signals.EPSSPercentile)
	finding.EPSSScoreDate = signals.EPSSScoreDate
	finding.EPSSModelVersion = signals.EPSSModelVersion
	finding.KnownExploited = signals.KnownExploited
	finding.EvidenceFactIDs = append(finding.EvidenceFactIDs, signals.EPSSFactID, signals.KEVFactID)
	var reasons []string
	if finding.CVSSScore > 0 {
		reasons = append(reasons, fmt.Sprintf("cvss=%.1f", finding.CVSSScore))
	}
	if signals.EPSSProbability != "" {
		reasons = append(reasons, "epss="+signals.EPSSProbability)
	}
	if signals.KnownExploited {
		reasons = append(reasons, "kev=true")
	}
	if len(reasons) > 0 {
		finding.PriorityReason = strings.Join(reasons, "; ") + "; signals do not prove reachability"
	}
	finding.EvidenceFactIDs = payloadcore.UniqueSortedStrings(finding.EvidenceFactIDs)
}

type sbomProductImpactPath struct {
	component       supplychainmodel.SBOMComponent
	attachment      supplychainmodel.Attachment
	image           advisory.SupplyChainImageIdentity
	observedVersion string
	evidenceFactIDs []string
}

func matchingSBOMProductImpactPaths(
	product supplychainmodel.AffectedProduct,
	index SupplyChainImpactIndex,
) ([]sbomProductImpactPath, []string) {
	var raw []sbomProductImpactPath
	var missing []string
	for _, component := range index.components {
		if !scversion.ComponentMatchesAffectedProduct(component, product) {
			continue
		}
		attachment := index.attachments[component.DocumentID]
		if IsRejectedSBOMAttachmentStatus(attachment.Status) {
			continue
		}
		var image advisory.SupplyChainImageIdentity
		if !isHostSBOMAttachment(attachment) {
			if attachment.SubjectDigest == "" {
				continue
			}
			image = index.Images[attachment.SubjectDigest]
			if image.Digest == "" {
				missing = append(missing, "image identity evidence missing")
				continue
			}
			if reason := unusableSupplyChainImageIdentityReason(image); reason != "" {
				missing = append(missing, reason)
				continue
			}
		}
		obsVer := payloadcore.FirstNonBlank(component.Version, scversion.VersionFromCPE23Criteria(component.CPE), scversion.VersionFromCPE23Criteria(product.Criteria))
		raw = append(raw, sbomProductImpactPath{
			component:       component,
			attachment:      attachment,
			image:           image,
			observedVersion: obsVer,
			evidenceFactIDs: nonBlankStrings(component.FactID, attachment.FactID, image.FactID),
		})
	}
	if len(raw) == 0 {
		return nil, payloadcore.UniqueSortedStrings(missing)
	}
	slices.SortFunc(raw, func(a, b sbomProductImpactPath) int {
		return cmp.Or(
			cmp.Compare(a.attachment.SubjectDigest, b.attachment.SubjectDigest),
			cmp.Compare(a.attachment.SubjectKind, b.attachment.SubjectKind),
			cmp.Compare(a.attachment.SubjectID, b.attachment.SubjectID),
			cmp.Compare(a.image.RepositoryID, b.image.RepositoryID),
			cmp.Compare(a.observedVersion, b.observedVersion),
			cmp.Compare(a.component.FactID, b.component.FactID),
			cmp.Compare(a.attachment.FactID, b.attachment.FactID),
			cmp.Compare(a.image.FactID, b.image.FactID),
		)
	})
	paths := make([]sbomProductImpactPath, 0, len(raw))
	byKey := make(map[string]int, len(raw))
	for _, item := range raw {
		dedupeKey := item.attachment.SubjectDigest + "\x00" + item.attachment.SubjectKind + "\x00" + item.attachment.SubjectID + "\x00" + item.image.RepositoryID + "\x00" + item.observedVersion
		if idx, dup := byKey[dedupeKey]; dup {
			paths[idx].evidenceFactIDs = append(paths[idx].evidenceFactIDs, item.evidenceFactIDs...)
			continue
		}
		byKey[dedupeKey] = len(paths)
		paths = append(paths, item)
	}
	return paths, nil
}

func formatCPE23(part, vendor, product, version string, tail [7]string) string {
	var b strings.Builder
	b.WriteString("cpe:2.3:")
	b.WriteString(strings.ToLower(part))
	b.WriteByte(':')
	b.WriteString(strings.ToLower(vendor))
	b.WriteByte(':')
	b.WriteString(strings.ToLower(product))
	b.WriteByte(':')
	b.WriteString(version)
	for _, t := range tail {
		b.WriteByte(':')
		b.WriteString(strings.ToLower(t))
	}
	return b.String()
}

// SbomComponentWildcardProductCriteria derives version-wildcarded CPE 2.3 probes
// (#11098); sbomComponentEffectiveVersion's ok is false when the version is "".
func SbomComponentWildcardProductCriteria(envelope facts.Envelope) []string {
	if comp, err := SupplyChainSBOMComponentFromEnvelope(envelope); err == nil {
		if _, ok := scversion.SbomComponentEffectiveVersion(comp); ok {
			return Cpe23WildcardProbes(comp.CPE)
		}
	}
	return nil
}

// Cpe23WildcardProbes executes supply-chain reducer logic in the evaluate package.
func Cpe23WildcardProbes(rawCPE string) []string {
	parsed, ok := scversion.ParseCPE23(rawCPE)
	if !ok {
		return nil
	}
	stars := [7]string{"*", "*", "*", "*", "*", "*", "*"}
	allStar := formatCPE23(parsed.Part, parsed.Vendor, parsed.Product, "*", stars)
	var concreteIdx []int
	for i, val := range parsed.Tail {
		if !scversion.IsCPEWildcard(val) {
			concreteIdx = append(concreteIdx, i)
		}
	}
	candidates := []string{allStar}
	if len(concreteIdx) > 0 {
		withAll := stars
		for _, idx := range concreteIdx {
			withAll[idx] = parsed.Tail[idx]
		}
		candidates = append(candidates, formatCPE23(parsed.Part, parsed.Vendor, parsed.Product, "*", withAll))
	}
	if len(concreteIdx) == 2 {
		withOne := stars
		withOne[concreteIdx[1]] = parsed.Tail[concreteIdx[1]]
		candidates = append(candidates, formatCPE23(parsed.Part, parsed.Vendor, parsed.Product, "*", withOne))
	}
	exactNorm := strings.ToLower(strings.TrimSpace(rawCPE))
	out := make([]string, 0, len(candidates))
	for _, c := range payloadcore.UniqueSortedStrings(candidates) {
		if strings.ToLower(c) == exactNorm {
			continue
		}
		out = append(out, c)
	}
	return out
}
