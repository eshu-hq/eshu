// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"slices"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/packageidentity"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core/cvss"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

// classifyAdvisorySource maps the source-fact payload's collector source name
// and the advisory identifier prefix to a logical advisory source name. OSV
// transports advisories from many upstream feeds (GHSA, PYSEC, MAL, RUSTSEC,
// GO, etc.), so the prefix decides which logical source we attribute to.
func classifyAdvisorySource(payloadSource string, advisoryID string) string {
	source := strings.ToLower(strings.TrimSpace(payloadSource))
	id := strings.ToUpper(strings.TrimSpace(advisoryID))
	switch source {
	case "osv":
		switch {
		case strings.HasPrefix(id, "GHSA-"):
			return "ghsa"
		case strings.HasPrefix(id, "PYSEC-"):
			return "pysec"
		case strings.HasPrefix(id, "GO-"):
			return "osv-go"
		case strings.HasPrefix(id, "RUSTSEC-"):
			return "rustsec"
		case strings.HasPrefix(id, "MAL-"):
			return "osv-malicious"
		default:
			return "osv"
		}
	case "":
		// Default to nvd for the legacy test envelopes that did not stamp a
		// source field. The reducer must still classify them rather than
		// emitting an empty provenance row.
		return "nvd"
	default:
		return source
	}
}

// advisorySourcePriority returns the rank for one logical advisory source in
// one ecosystem. Lower numbers beat higher numbers; sources without a
// configured rank fall back to a stable terminal rank so selection remains
// deterministic. The priority table follows the principle that
// ecosystem-native or vendor-curated advisories outrank generic NVD records:
//
//   - For OS package classes (rpm, deb, apk, alpine, debian, ubuntu, rhel,
//     redhat, ...) the matching vendor advisory beats GHSA, OSV, and NVD.
//   - For language ecosystems (npm, pypi, go, maven, ...) GHSA beats OSV
//     and NVD.
func advisorySourcePriority(ecosystem string, source string) int {
	ecosystem = packageidentity.LowerASCII(strings.TrimSpace(ecosystem))
	source = packageidentity.LowerASCII(strings.TrimSpace(source))
	if vendor, ok := vendorForOSPackageClass(ecosystem); ok {
		return vendorClassPriorityRank(vendor, source)
	}
	if ecosystem == "os" && isOSVendorAdvisorySource(source) {
		return 1
	}
	return languageClassPriorityRank(source)
}

// languageClassPriorityRank returns the rank for one advisory source under
// the language ecosystem priority table (npm, pypi, maven, ...). Inlined as a
// switch so sort comparators do not allocate a fresh map per comparison.
// The CVE List v5 (cve_list, eshu-hq/eshu#9880) sits below the curated
// advisory sources and above NVD: CNA-published severity is primary-source
// truth for the CVE, so it wins a scored tie with NVD and supplies severity
// NVD has deferred, while curated fix and range evidence keeps precedence.
func languageClassPriorityRank(source string) int {
	switch source {
	case "ghsa":
		return 1
	case "osv", "pysec", "osv-go", "rustsec":
		return 3
	case "osv-malicious":
		return 4
	case "cve_list":
		return 5
	case "nvd":
		return 6
	default:
		// Unknown source: rank after every known source but before missing
		// observations so the selector still produces a deterministic answer.
		return 999
	}
}

// vendorClassPriorityRank returns the rank for one advisory source under an
// OS-vendor ecosystem priority table, where the matching vendor advisory
// outranks GHSA, OSV, and NVD because vendor backports change
// applicability. Inlined as a switch so sort comparators stay allocation-free.
func vendorClassPriorityRank(vendor string, source string) int {
	if source == vendor {
		return 1
	}
	switch source {
	case "ghsa":
		return 3
	case "osv", "pysec", "osv-go", "rustsec":
		return 4
	case "cve_list":
		return 5
	case "nvd":
		return 6
	default:
		return 999
	}
}

func isOSVendorAdvisorySource(source string) bool {
	switch source {
	case "redhat", "fedora", "centos", "rocky", "alma", "amazonlinux",
		"debian", "ubuntu", "alpine", "suse", "wolfi", "chainguard", "oracle":
		return true
	default:
		return false
	}
}

// vendorForOSPackageClass returns the vendor advisory source name expected
// for one OS package class, when the ecosystem maps to a known vendor.
func vendorForOSPackageClass(ecosystem string) (string, bool) {
	switch ecosystem {
	case "rpm", "rhel", "redhat", "centos", "rockylinux", "rocky":
		return "redhat", true
	case "deb", "debian", "dpkg":
		return "debian", true
	case "ubuntu":
		return "ubuntu", true
	case "alpine", "apk":
		return "alpine", true
	case "amazonlinux", "amazon":
		return "amazonlinux", true
	case "suse", "opensuse":
		return "suse", true
	case "wolfi":
		return "wolfi", true
	case "chainguard":
		return "chainguard", true
	case "oracle", "oraclelinux":
		return "oracle", true
	default:
		return "", false
	}
}

// selectAdvisoryProvenance applies ecosystem-aware source priority to a set
// of per-source observations and returns the consolidated selection along
// with alternate severities, fixed-version branches, and advisory-source
// rows for downstream serialization.
func selectAdvisoryProvenance(
	ecosystem string,
	observations []AdvisoryProvenanceObservation,
) advisoryProvenanceSelection {
	if len(observations) == 0 {
		return advisoryProvenanceSelection{}
	}

	sorted := append([]AdvisoryProvenanceObservation(nil), observations...)
	sort.SliceStable(sorted, func(i, j int) bool {
		ri := advisorySourcePriority(ecosystem, sorted[i].Source)
		rj := advisorySourcePriority(ecosystem, sorted[j].Source)
		if ri != rj {
			return ri < rj
		}
		if sorted[i].Source != sorted[j].Source {
			return sorted[i].Source < sorted[j].Source
		}
		if sorted[i].releaseTier != sorted[j].releaseTier {
			return sorted[i].releaseTier < sorted[j].releaseTier
		}
		if sorted[i].AdvisoryID != sorted[j].AdvisoryID {
			return sorted[i].AdvisoryID < sorted[j].AdvisoryID
		}
		if sorted[i].WithdrawnAt != sorted[j].WithdrawnAt {
			return sorted[i].WithdrawnAt < sorted[j].WithdrawnAt
		}
		return sorted[i].Status < sorted[j].Status
	})

	selection := advisoryProvenanceSelection{}
	// Identity is chosen before, and apart from, the retraction-aware selection
	// below. A rejected record keeps naming the finding exactly as it did before
	// the status field existed, so rejecting or restoring a record never moves
	// advisory_id or finding_id (#9695). Only a withdrawn timestamp excludes a
	// record from identity, as it always has.
	for _, observation := range sorted {
		if observation.WithdrawnAt != "" {
			continue
		}
		if observation.SeverityScore > 0 && observation.SeverityScoreSource == "" {
			selection.IdentitySource = observation.Source
			break
		}
	}
	deciding, holding := -1, false
	if osPackageClassEcosystem(ecosystem) {
		deciding, holding = decidingObservation(sorted)
		if deciding >= 0 {
			selection.DecidingAdvisoryID = sorted[deciding].AdvisoryID
		}
	}
	for at, observation := range sorted {
		if observation.retracted() {
			continue
		}
		if selection.SeveritySource == "" && observation.SeverityScore > 0 && observation.SeverityScoreSource == "" {
			selection.SeveritySource = observation.Source
			selection.SeverityScore = observation.SeverityScore
			selection.SeverityScoreSource = observation.SeverityScoreSource
			selection.SeverityVector = observation.SeverityVector
			selection.SeverityLabel = observation.SeverityLabel
		}
		// A holder's own fix and range are the only ones offered: another record's
		// lower fix would tell a host still inside this range to upgrade to where it
		// already is (#9914).
		if holding && at != deciding {
			continue
		}
		if selection.FixedVersionSource == "" && len(observation.FixedVersions) > 0 {
			selection.FixedVersionSource = observation.Source
			selection.FixedVersion = singleFixedVersion(observation.FixedVersions)
		}
		if selection.RangeSource == "" && strings.TrimSpace(observation.AffectedRange) != "" {
			selection.RangeSource = observation.Source
			selection.VulnerableRange = strings.TrimSpace(observation.AffectedRange)
		}
	}

	selectFallbackSeverity(&selection, sorted)

	for _, observation := range sorted {
		if !observation.retracted() && observation.Source == selection.SeveritySource {
			continue
		}
		if observation.SeverityScore == 0 && strings.TrimSpace(observation.SeverityVector) == "" && strings.TrimSpace(observation.SeverityLabel) == "" {
			continue
		}
		selection.AlternateSeverities = append(selection.AlternateSeverities, AlternateSeverity{
			Source:      observation.Source,
			Score:       observation.SeverityScore,
			ScoreSource: observation.SeverityScoreSource,
			Vector:      observation.SeverityVector,
			Label:       observation.SeverityLabel,
		})
	}

	branches := make([]FixedVersionBranch, 0)
	seenBranch := make(map[string]struct{})
	for _, observation := range sorted {
		if observation.retracted() {
			continue
		}
		for _, version := range observation.FixedVersions {
			version = strings.TrimSpace(version)
			if version == "" {
				continue
			}
			key := observation.Source + "|" + version
			if _, ok := seenBranch[key]; ok {
				continue
			}
			seenBranch[key] = struct{}{}
			branches = append(branches, FixedVersionBranch{Version: version, Source: observation.Source})
		}
	}
	if len(branches) > 0 {
		selection.FixedVersionBranches = branches
	}

	advisories := make([]AdvisorySourceObservation, 0, len(sorted))
	seenAdvisory := make(map[string]struct{}, len(sorted))
	for _, observation := range sorted {
		key := observation.Source + "|" + observation.AdvisoryID
		if _, ok := seenAdvisory[key]; ok {
			continue
		}
		seenAdvisory[key] = struct{}{}
		advisories = append(advisories, AdvisorySourceObservation{
			Source:          observation.Source,
			AdvisoryID:      observation.AdvisoryID,
			SourceUpdatedAt: observation.SourceUpdatedAt,
			WithdrawnAt:     observation.WithdrawnAt,
			Status:          observation.Status,
			ReplacedBy:      observation.ReplacedBy,
		})
	}
	selection.AdvisorySources = advisories

	for _, observation := range sorted {
		if observation.CVEFactID != "" {
			selection.EvidenceFactIDs = append(selection.EvidenceFactIDs, observation.CVEFactID)
		}
		if observation.AffectedFactID != "" {
			selection.EvidenceFactIDs = append(selection.EvidenceFactIDs, observation.AffectedFactID)
		}
	}
	selection.EvidenceFactIDs = payloadcore.UniqueSortedStrings(selection.EvidenceFactIDs)
	return selection
}

// osPackageClassEcosystem reports whether ecosystem is an OS package class: one
// of the vendor classes advisorySourcePriority ranks, or the "os" ecosystem the
// OSV converter emits for a distro package.
func osPackageClassEcosystem(ecosystem string) bool {
	ecosystem = packageidentity.LowerASCII(strings.TrimSpace(ecosystem))
	if ecosystem == "os" {
		return true
	}
	_, ok := vendorForOSPackageClass(ecosystem)
	return ok
}

// singleFixedVersion returns the observation's fixed version only when it
// names exactly one distinct fix. A multi-line advisory unions one fix per
// release line into fixed_versions (#9421); no single entry answers "the"
// fixed version without the observed version, and publishing
// fixed_versions[0] as the scalar feeds a cross-line fix into the version
// matcher (#9430). Callers read the per-line fix from FixedVersionBranches
// (remediation) or from the release line containing the observation (impact
// explanations) instead.
func singleFixedVersion(versions []string) string {
	var out string
	for _, version := range versions {
		version = strings.TrimSpace(version)
		if version == "" {
			continue
		}
		if out == "" {
			out = version
			continue
		}
		if version != out {
			return ""
		}
	}
	return out
}

// derivedScoreSource returns the score-source marker a finding or observation
// carries: cvss.ScoreSourceDerivedFromVector when the reducer computed the
// score, and empty for a source-reported score or no score. Reported scores
// stay unmarked so an absent marker reads as "the source said so" and existing
// payloads do not change shape.
func derivedScoreSource(severity cvss.Severity) string {
	if severity.ScoreSource == cvss.ScoreSourceDerivedFromVector {
		return cvss.ScoreSourceDerivedFromVector
	}
	return ""
}

// selectFallbackSeverity picks the severity source when no non-withdrawn
// observation carries a source-reported score. Severity selection has three
// tiers, each walked in source-priority order:
//
//  1. a source-reported score (the first loop in selectAdvisoryProvenance,
//     unchanged from before #9693);
//  2. a score derived from the observation's own CVSS vector;
//  3. a recognized severity label, which sets the bucket only and never a
//     score.
//
// A reported score therefore outranks every derived score even from a
// lower-priority source, because it is the source's own number and the
// pre-#9693 selection already preferred it. A derived score outranks a label,
// and a lower-priority source with a score still beats a higher-priority
// source with only a label.
func selectFallbackSeverity(selection *advisoryProvenanceSelection, sorted []AdvisoryProvenanceObservation) {
	if selection.SeveritySource != "" {
		return
	}
	for _, observation := range sorted {
		if observation.retracted() || observation.SeverityScore <= 0 {
			continue
		}
		selection.SeveritySource = observation.Source
		selection.SeverityScore = observation.SeverityScore
		selection.SeverityScoreSource = observation.SeverityScoreSource
		selection.SeverityVector = observation.SeverityVector
		selection.SeverityLabel = observation.SeverityLabel
		return
	}
	for _, observation := range sorted {
		if observation.retracted() || cvss.LabelBucket(observation.SeverityLabel) == cvss.BucketNone {
			continue
		}
		selection.SeveritySource = observation.Source
		selection.SeverityVector = observation.SeverityVector
		selection.SeverityLabel = observation.SeverityLabel
		return
	}
}

// productAdvisoryID names a non-OS product finding after its canonical CVE id
// when CVE-keyed, keeping the record's own advisory id for OS advisories and
// non-CVE records (#11103).
func productAdvisoryID(cve supplychainmodel.ImpactCVE) string {
	if !isOSVendorAdvisorySource(classifyAdvisorySource(cve.Source, cve.AdvisoryID)) && osAdvisoryUpstreamSource(cve) == "" {
		if cveID, ok := upstreamCVEKey(cve.CVEID); ok {
			return cveID
		}
	}
	return payloadcore.FirstNonBlank(cve.AdvisoryID, cve.CVEID)
}

// provenanceFallbackAdvisory returns the non-canonical advisory source and id
// selected by IdentitySource, AdvisorySources[0], or the group representative.
func provenanceFallbackAdvisory(provenance advisoryProvenanceSelection, cves supplyChainCVEGroup) AdvisorySourceObservation {
	if provenance.IdentitySource != "" {
		for _, advisory := range provenance.AdvisorySources {
			if advisory.Source == provenance.IdentitySource {
				return advisory
			}
		}
	}
	if len(provenance.AdvisorySources) > 0 {
		return provenance.AdvisorySources[0]
	}
	rep := cves.representative()
	return AdvisorySourceObservation{
		Source:     classifyAdvisorySource(rep.Source, rep.AdvisoryID),
		AdvisoryID: payloadcore.FirstNonBlank(rep.AdvisoryID, rep.CVEID),
	}
}

// preserveCanonicalSourceAdvisoryMembers records native source advisory ids
// (such as GHSA-..., GO-..., PYSEC-...) in AdvisoryGroupMembers whenever a
// non-OS finding is canonically named by its CVE id (#11103), so source-id
// query filters (#11116) and advisory-scoped suppressions (#10409) match even
// when alias grouping did not form a multi-record component. Upstream copies
// and quarantined findings are excluded.
func preserveCanonicalSourceAdvisoryMembers(
	finding *SupplyChainImpactFinding,
	cves []supplychainmodel.ImpactCVE,
	pkgs []supplychainmodel.AffectedPackage,
	index supplyChainImpactIndex,
) {
	if finding.AdvisoryID != finding.CVEID {
		return
	}
	if _, isCVE := upstreamCVEKey(finding.CVEID); !isCVE {
		return
	}
	if index.aliasGroups[finding.CVEID].missingEvidence != "" {
		return
	}
	var foreign []string
	for _, cve := range cves {
		if !cve.UpstreamCopy && cve.AdvisoryID != "" && cve.AdvisoryID != finding.AdvisoryID {
			foreign = append(foreign, cve.AdvisoryID)
		}
	}
	for _, pkg := range pkgs {
		if !pkg.UpstreamCopy && pkg.AdvisoryID != "" && pkg.AdvisoryID != finding.AdvisoryID {
			foreign = append(foreign, pkg.AdvisoryID)
		}
	}
	if len(foreign) == 0 {
		return
	}
	members := append([]string{finding.CVEID}, finding.AdvisoryGroupMembers...)
	members = append(members, foreign...)
	sort.Strings(members)
	finding.AdvisoryGroupMembers = slices.Compact(members)
}
