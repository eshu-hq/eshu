// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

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
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core/cvss"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

func classifySupplyChainImpactProducts(
	cve supplychainmodel.ImpactCVE,
	severityObservation supplychainmodel.ImpactCVE,
	product supplychainmodel.AffectedProduct,
	index supplyChainImpactIndex,
) []SupplyChainImpactFinding {
	paths, imagePathMissing := matchingSBOMProductImpactPaths(product, index)
	if len(paths) > 0 {
		out := make([]SupplyChainImpactFinding, 0, len(paths))
		for _, path := range paths {
			finding := baseSupplyChainImpactProductFinding(cve, severityObservation, product, index)
			finding.ObservedVersion = path.observedVersion
			finding.SubjectDigest = path.attachment.SubjectDigest
			finding.ImageRef = path.image.imageRef
			finding.EvidenceFactIDs = append(finding.EvidenceFactIDs, path.evidenceFactIDs...)
			finding.EvidencePath = append(finding.EvidencePath, chain.SBOMComponentFactKind, reducercontract.SBOMAttestationAttachmentFactKind, reducercontract.ContainerImageIdentityFactKind)
			if path.image.repositoryID != "" {
				finding.RepositoryID = path.image.repositoryID
			}
			finding.Status = SupplyChainImpactAffectedDerived
			finding.Confidence = "derived_product"
			finding.RuntimeReachability = "image_sbom"
			finding.CanonicalWrites = 1
			finalizeSupplyChainImpactFinding(&finding, index, nil, aliasGroupMissingEvidence(finding.CVEID, index))
			out = append(out, finding)
		}
		return out
	}
	// AMI-baked SBOM components resolve after image subjects and before the
	// CPE-consumption bridge (host_sbom_match.go).
	hostFindings, hostPathMissing := hostSBOMProductImpactFindings(cve, severityObservation, product, index)
	if len(hostFindings) > 0 {
		return hostFindings
	}
	productPathMissing := payloadcore.UniqueSortedStrings(append(imagePathMissing, hostPathMissing...))
	if cpeFindings, ok := appendConsumptionProductImpactFindings(cve, severityObservation, product, index, productPathMissing); ok {
		return cpeFindings
	}
	finding := baseSupplyChainImpactProductFinding(cve, severityObservation, product, index)
	finding.ObservedVersion = versionFromCPE23Criteria(product.Criteria)
	finding.Status = SupplyChainImpactPossiblyAffected
	finding.Confidence = "weak_product"
	finding.RuntimeReachability = "unknown"
	finding.CanonicalWrites = 1
	finalizeSupplyChainImpactFinding(&finding, index, productPathMissing, aliasGroupMissingEvidence(finding.CVEID, index))
	return []SupplyChainImpactFinding{finding}
}

// baseSupplyChainImpactProductFinding names the finding from cve, the ranked
// representative, and reports severity from severityObservation, the group's
// best-scored row (#10717). They are the same record unless the ranked row is
// the less informative one.
func baseSupplyChainImpactProductFinding(
	cve supplychainmodel.ImpactCVE,
	severityObservation supplychainmodel.ImpactCVE,
	product supplychainmodel.AffectedProduct,
	index supplyChainImpactIndex,
) SupplyChainImpactFinding {
	severity := cvss.DeriveSeverity(severityObservation.CVSSScore, severityObservation.CVSSVector, severityObservation.SeverityLabel)
	finding := SupplyChainImpactFinding{
		CVEID:                 cve.CVEID,
		AdvisoryID:            payloadcore.FirstNonBlank(cve.AdvisoryID, cve.CVEID),
		ProductCriteria:       product.Criteria,
		MatchCriteriaID:       product.MatchCriteriaID,
		CVSSScore:             severity.Score,
		SeverityScoreSource:   derivedScoreSource(severity),
		SeverityVector:        strings.TrimSpace(severityObservation.CVSSVector),
		SeverityLabel:         strings.TrimSpace(severityObservation.SeverityLabel),
		AdvisoryPublishedAt:   cve.PublishedAt,
		AdvisoryUpdatedAt:     cve.SourceUpdatedAt,
		AdvisoryPublishSource: strings.ToLower(strings.TrimSpace(cve.Source)),
		EvidencePath:          []string{chain.VulnerabilityCVEFactKind, chain.VulnerabilityAffectedProductFactKind},
		EvidenceFactIDs:       []string{cve.FactID, severityObservation.FactID, product.FactID},
	}
	applyRiskSignals(&finding, index.riskSignals[cve.CVEID])
	applyAliasGroupOutcome(&finding, index)
	return finding
}

// applyAliasGroupOutcome carries the alias-connected grouping pass outcome
// onto a finding: the sorted member-id set and enrichment provenance on
// grouped keys. Ungrouped keys read no entry and keep per-record keys with
// no marker. Quarantine markers ride finalizeSupplyChainImpactFinding's
// extras (see aliasGroupMissingEvidence): finalize recomputes MissingEvidence
// from scratch, so a marker set here would not survive.
func applyAliasGroupOutcome(finding *SupplyChainImpactFinding, index supplyChainImpactIndex) {
	group, ok := index.aliasGroups[finding.CVEID]
	if !ok || !group.grouped {
		return
	}
	finding.AdvisoryGroupMembers = append([]string(nil), group.members...)
	finding.AdvisoryGroupEPSSSource = group.epssSource
	finding.AdvisoryGroupKEVSource = group.kevSource
}

// aliasGroupMissingEvidence returns the quarantine marker for the finding's
// group key as a finalizeSupplyChainImpactFinding extra, or nil. A fallback
// finding keeps its per-record key with the marker instead of a
// partial-component group id (#10407).
func aliasGroupMissingEvidence(cveID string, index supplyChainImpactIndex) []string {
	if group, ok := index.aliasGroups[cveID]; ok && group.missingEvidence != "" {
		return []string{group.missingEvidence}
	}
	return nil
}

func baseSupplyChainImpactFinding(
	cves supplyChainCVEGroup,
	pkgs []supplychainmodel.AffectedPackage,
	holders []osHoldingFact,
	index supplyChainImpactIndex,
) SupplyChainImpactFinding {
	// Newest copy first (#10042): version matching, remediation, and
	// reachability read the same reduced group the provenance builder
	// below reads, so a superseded copy decides nothing anywhere on the
	// finding. The builder re-applies the same idempotent reduction for
	// its direct CPE-path caller (retraction.go).
	cves.observations, pkgs = newestCopyAdvisoryInputs(cves.observations, pkgs)
	pkg := representativeAffectedPackage(pkgs)
	observations := buildAdvisoryProvenanceObservations(cves.observations, pkgs)
	markOSHoldingObservations(observations, holders)
	provenance := selectAdvisoryProvenance(pkg.Ecosystem, observations)
	advisoryID := provenanceAdvisoryID(provenance, cves)

	finding := SupplyChainImpactFinding{
		CVEID:                 cves.cveID,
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
		AdvisoryPublishedAt:   cves.representative().PublishedAt,
		AdvisoryUpdatedAt:     cves.representative().SourceUpdatedAt,
		AdvisoryPublishSource: strings.ToLower(strings.TrimSpace(cves.representative().Source)),
		AlternateSeverities:   provenance.AlternateSeverities,
		FixedVersionSource:    provenance.FixedVersionSource,
		FixedVersionBranches:  provenance.FixedVersionBranches,
		RangeSource:           provenance.RangeSource,
		VulnerableRange:       provenance.VulnerableRange,
		AdvisorySources:       provenance.AdvisorySources,
		EvidencePath:          []string{chain.VulnerabilityCVEFactKind, chain.VulnerabilityAffectedPackageFactKind},
		EvidenceFactIDs:       append(provenance.EvidenceFactIDs, cves.retiredAffectedFactIDs...),
	}
	retractionSources := observations
	if osPackageClassEcosystem(pkg.Ecosystem) {
		retractionSources = recordsListingThePackage(observations)
	}
	finding.AdvisoryRetraction = index.retractionFor(cves.cveID, retractionSources)
	applyRiskSignals(&finding, index.riskSignals[cves.cveID])
	applyAliasGroupOutcome(&finding, index)
	return finding
}

// provenanceAdvisoryID picks the advisory identifier surfaced on the finding
// row. The selected severity source's advisory identifier wins so the row
// matches the source the operator sees as the primary signal; falling back
// to the first advisory observation keeps the row populated when no source
// reported a CVSS score. Only a source-reported score (IdentitySource) picks
// the identity: a score derived from a vector or a label selects the severity
// source but must not move advisory_id, which feeds finding_id and
// advisory-scoped suppression matching (#9693). An OS-class finding is named by
// its deciding record instead and never consults IdentitySource (#9914): its
// severity may come from an NVD or GHSA record in the group, but the name must not
// depend on whether this pass loaded one.
func provenanceAdvisoryID(provenance advisoryProvenanceSelection, cves supplyChainCVEGroup) string {
	if provenance.DecidingAdvisoryID != "" {
		return provenance.DecidingAdvisoryID
	}
	if provenance.IdentitySource != "" {
		for _, advisory := range provenance.AdvisorySources {
			if advisory.Source == provenance.IdentitySource {
				return advisory.AdvisoryID
			}
		}
	}
	if len(provenance.AdvisorySources) > 0 {
		return provenance.AdvisorySources[0].AdvisoryID
	}
	rep := cves.representative()
	return payloadcore.FirstNonBlank(rep.AdvisoryID, rep.CVEID)
}

var (
	epssPercentileScale = big.NewInt(100)
	epssPercentileMax   = big.NewRat(1, 1)
)

const (
	maxEPSSPercentileLen      = 64
	maxEPSSPercentileExponent = 30
)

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

func applyRiskSignals(finding *SupplyChainImpactFinding, signals supplychainmodel.RiskSignals) {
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

// severityObservation returns the observation whose severity the product path
// reports, given the representative that names the finding. The product path
// reads one row, and the representative is chosen by source rank alone; the CVE
// List ranks above NVD, so an unscored cve_list row would otherwise hide NVD's
// score (eshu-hq/eshu#10717). This mirrors the package path's severity
// fallback: a source-reported score beats a vector-derived score, which beats a
// label, and source rank orders observations within one tier. A withdrawn or
// rejected record lends no severity, so a group whose every record is retracted
// returns its representative with the score, vector, and label blanked (a
// record's superseded copies are reduced away first, so a stale live copy never
// outvotes a newer retracted one, #10764): the
// finding keeps its identity and evidence ids but reports no severity, the same
// outcome the package path reaches. Identity never reads this row: the
// finding's advisory id, dates, and key stay the representative's. With no
// better-tiered observation the representative itself is returned, so a group
// whose ranked row already carries the best severity is unchanged.
func (g supplyChainCVEGroup) severityObservation(representative supplychainmodel.ImpactCVE) supplychainmodel.ImpactCVE {
	// Newest copy first, as baseSupplyChainImpactFinding does for the package
	// path and the retraction read does for this group: a superseded live copy
	// of a record whose newest copy is withdrawn or Rejected must not lend its
	// severity. The reduction is idempotent and allocation-free when no record
	// has two copies and the group holds four records or fewer, which is
	// every typical group (one record per source); a larger group pays one
	// key set to find out.
	observations, _ := newestCopyAdvisoryInputs(g.observations, nil)
	best := representative
	bestTier := observationSeverityTier(representative)
	bestRank := observationSourceRank(representative)
	if !slices.ContainsFunc(observations, func(o supplychainmodel.ImpactCVE) bool {
		return o.FactID == representative.FactID
	}) {
		// The ranked representative is a superseded copy: it still names the
		// finding, but it earns no severity or tier of its own, exactly as a
		// retracted representative earns none.
		best.CVSSScore, best.CVSSVector, best.SeverityLabel = 0, "", ""
		bestTier = 4
	}
	for _, observation := range observations {
		if advisoryRetractionCode(observation.Status, observation.WithdrawnAt) != "" {
			continue
		}
		tier := observationSeverityTier(observation)
		if tier > bestTier {
			continue
		}
		rank := observationSourceRank(observation)
		if tier < bestTier || rank < bestRank || (rank == bestRank && observation.FactID < best.FactID) {
			best, bestTier, bestRank = observation, tier, rank
		}
	}
	if advisoryRetractionCode(best.Status, best.WithdrawnAt) != "" {
		// Every observation is retracted, so the representative still names
		// the finding but lends no severity: a rejected record's CVSS must not
		// score (eshu-hq/eshu#10764). FactID and every identity field stay, so
		// the finding id and evidence fact ids do not move.
		best.CVSSScore, best.CVSSVector, best.SeverityLabel = 0, "", ""
	}
	return best
}

// observationSeverityTier orders what an observation says about severity, the
// lowest tier winning: a reported score, a score derived from its vector, a
// recognized label, then nothing. It is the tiering of selectFallbackSeverity,
// read through the same cvss.DeriveSeverity the finding uses.
func observationSeverityTier(observation supplychainmodel.ImpactCVE) int {
	// A retracted representative still names the finding, but it earns no tier
	// of its own, so any live observation with a severity replaces it.
	if advisoryRetractionCode(observation.Status, observation.WithdrawnAt) != "" {
		return 4
	}
	severity := cvss.DeriveSeverity(observation.CVSSScore, observation.CVSSVector, observation.SeverityLabel)
	switch {
	case severity.Score > 0 && severity.ScoreSource == cvss.ScoreSourceReported:
		return 0
	case severity.Score > 0:
		return 1
	case severity.Bucket != cvss.BucketNone:
		return 2
	default:
		return 3
	}
}

func observationSourceRank(observation supplychainmodel.ImpactCVE) int {
	return advisorySourcePriority("", classifyAdvisorySource(observation.Source, observation.AdvisoryID))
}

type sbomProductImpactPath struct {
	component       supplychainmodel.SBOMComponent
	attachment      supplychainmodel.Attachment
	image           supplyChainImageIdentity
	observedVersion string
	evidenceFactIDs []string
}

func matchingSBOMProductImpactPaths(
	product supplychainmodel.AffectedProduct,
	index supplyChainImpactIndex,
) ([]sbomProductImpactPath, []string) {
	var raw []sbomProductImpactPath
	var missing []string
	for _, component := range index.components {
		if !componentMatchesAffectedProduct(component, product) {
			continue
		}
		attachment := index.attachments[component.DocumentID]
		if attachment.SubjectDigest == "" || attachment.Status == "subject_mismatch" || attachment.Status == "unknown_subject" {
			continue
		}
		image := index.images[attachment.SubjectDigest]
		if image.digest == "" {
			missing = append(missing, "image identity evidence missing")
			continue
		}
		if reason := unusableSupplyChainImageIdentityReason(image); reason != "" {
			missing = append(missing, reason)
			continue
		}
		obsVer := payloadcore.FirstNonBlank(component.Version, versionFromCPE23Criteria(component.CPE), versionFromCPE23Criteria(product.Criteria))
		raw = append(raw, sbomProductImpactPath{
			component:       component,
			attachment:      attachment,
			image:           image,
			observedVersion: obsVer,
			evidenceFactIDs: []string{component.FactID, attachment.FactID, image.factID},
		})
	}
	if len(raw) == 0 {
		return nil, payloadcore.UniqueSortedStrings(missing)
	}
	slices.SortFunc(raw, func(a, b sbomProductImpactPath) int {
		return cmp.Or(
			cmp.Compare(a.attachment.SubjectDigest, b.attachment.SubjectDigest),
			cmp.Compare(a.image.repositoryID, b.image.repositoryID),
			cmp.Compare(a.observedVersion, b.observedVersion),
			cmp.Compare(a.component.FactID, b.component.FactID),
			cmp.Compare(a.attachment.FactID, b.attachment.FactID),
			cmp.Compare(a.image.factID, b.image.factID),
		)
	})
	paths := make([]sbomProductImpactPath, 0, len(raw))
	byKey := make(map[string]int, len(raw))
	for _, item := range raw {
		dedupeKey := item.attachment.SubjectDigest + "\x00" + item.image.repositoryID + "\x00" + item.observedVersion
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

// sbomComponentWildcardProductCriteria derives version-wildcarded CPE 2.3
// probe strings from an SBOM component carrying a concrete version (#11098).
func sbomComponentWildcardProductCriteria(envelope facts.Envelope) []string {
	comp := supplyChainSBOMComponentFromEnvelope(envelope)
	if ver, ok := sbomComponentEffectiveVersion(comp); !ok || ver == "" {
		return nil
	}
	return cpe23WildcardProbes(comp.CPE)
}

func cpe23WildcardProbes(rawCPE string) []string {
	parsed, ok := parseCPE23(rawCPE)
	if !ok {
		return nil
	}
	stars := [7]string{"*", "*", "*", "*", "*", "*", "*"}
	allStar := formatCPE23(parsed.part, parsed.vendor, parsed.product, "*", stars)
	var concreteIdx []int
	for i, val := range parsed.tail {
		if !isCPEWildcard(val) {
			concreteIdx = append(concreteIdx, i)
		}
	}
	candidates := []string{allStar}
	if len(concreteIdx) > 0 {
		withAll := stars
		for _, idx := range concreteIdx {
			withAll[idx] = parsed.tail[idx]
		}
		candidates = append(candidates, formatCPE23(parsed.part, parsed.vendor, parsed.product, "*", withAll))
	}
	if len(concreteIdx) == 2 {
		withOne := stars
		withOne[concreteIdx[1]] = parsed.tail[concreteIdx[1]]
		candidates = append(candidates, formatCPE23(parsed.part, parsed.vendor, parsed.product, "*", withOne))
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
