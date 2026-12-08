// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"slices"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/packageidentity"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	"github.com/eshu-hq/eshu/go/internal/reducer/sbomattest"
	"github.com/eshu-hq/eshu/go/internal/reducer/ssmhost"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/cpe"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/lifecycle"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

// BuildSupplyChainImpactFindings classifies vulnerability source facts against
// explicit package, SBOM, image, and repository evidence.
//
// Multi-source CVE and affected_package observations for the same advisory
// identity are consolidated into one finding so callers see a single row per
// (cve_id, package_id) anchor with full per-source provenance, instead of one
// row per advisory source overwriting the others at the writer.
//
// A vulnerability.* fact whose payload is missing a required identity field is
// excluded from the index (mirroring the pre-typing behavior of dropping a
// fact with a blank required string), matching this function's fixed,
// error-free signature that the existing table tests already assert against.
// SupplyChainImpactHandler.Handle calls the quarantine-aware
// buildSupplyChainImpactFindingsWithQuarantine instead, so the reducer intent
// path still reports a visible input_invalid dead-letter (counter + structured
// log) for the malformed fact while this function stays a pure,
// table-test-friendly classifier with no telemetry side effects.
func BuildSupplyChainImpactFindings(envelopes []facts.Envelope, configs ...supplyChainAliasGroupConfig) []SupplyChainImpactFinding {
	findings, _, _ := buildSupplyChainImpactFindingsWithQuarantine(envelopes, configs...)
	return findings
}

// negatedProductsExcludedSubSignal is the Result.SubSignals key counting NVD CPE
// matches a pass excluded as negated; 0 when none, so a clean pass is visible (#9696).
const negatedProductsExcludedSubSignal = "negated_affected_products_excluded"

// productsDroppedByNewestCopySubSignal is the Result.SubSignals key counting
// NVD CPE matches the product path's newest-copy admission dropped: a product
// whose own scope and generation holds no admitted NVD copy forms no finding.
// 0 when none, so a clean pass is visible (#10735).
const productsDroppedByNewestCopySubSignal = "products_dropped_by_newest_copy"

// cpeConsumptionMatchesSubSignal is the Result.SubSignals key counting NVD CPE
// matches the product path anchored to Maven consumption or SSM host
// application evidence; 0 when none, so a clean pass is visible (#12310).
const cpeConsumptionMatchesSubSignal = "cpe_consumption_matches"

// countCPEConsumptionMatches counts findings the CPE-consumption bridge
// anchored, by confidence tier, so the pass result shows how many NVD
// CPE-only findings became owned instead of weak_product drops: one per
// anchored repository/host, counted before coalesce, not one per advisory.
func countCPEConsumptionMatches(findings []SupplyChainImpactFinding) int {
	matches := 0
	for _, finding := range findings {
		if finding.Confidence == cpeConsumptionConfidenceExact || finding.Confidence == cpeConsumptionConfidenceMapped {
			matches++
		}
	}
	return matches
}

// buildSupplyChainImpactFindingsWithQuarantine is the quarantine-aware
// counterpart BuildSupplyChainImpactFindings delegates to. It wraps
// buildSupplyChainImpactFindingsAndExclusions, which Handle calls so the intent
// path can report each malformed vulnerability.* fact as a visible input_invalid
// dead-letter via factdecode.RecordQuarantinedFacts. A non-decode error is
// returned so the caller fails the whole intent for durable triage.
func buildSupplyChainImpactFindingsWithQuarantine(envelopes []facts.Envelope, configs ...supplyChainAliasGroupConfig) ([]SupplyChainImpactFinding, []factdecode.QuarantinedFact, error) {
	findings, quarantined, _, err := buildSupplyChainImpactFindingsAndExclusions(envelopes, configs...)
	return findings, quarantined, err
}

// buildSupplyChainImpactFindingsAndExclusions is the quarantine-aware builder plus
// the pass counts in supplyChainImpactBuildStats (negated CPE matches, OS joins).
func buildSupplyChainImpactFindingsAndExclusions(envelopes []facts.Envelope, configs ...supplyChainAliasGroupConfig) ([]SupplyChainImpactFinding, []factdecode.QuarantinedFact, supplyChainImpactBuildStats, error) {
	return buildSupplyChainImpactFindingsAndExclusionsWithNow(envelopes, time.Time{}, configs...)
}

func buildSupplyChainImpactFindingsAndExclusionsWithNow(envelopes []facts.Envelope, asOf time.Time, configs ...supplyChainAliasGroupConfig) ([]SupplyChainImpactFinding, []factdecode.QuarantinedFact, supplyChainImpactBuildStats, error) {
	index, quarantined, err := buildSupplyChainImpactIndexWithQuarantineAt(envelopes, asOf, configs...)
	if err != nil {
		return nil, nil, supplyChainImpactBuildStats{}, err
	}
	index.osRepresentativeOutcomes = make(map[osRepresentativeOutcomeKey]int)
	// The truncated-load kill switch guards the alias graph and the product
	// path's newest-copy admission alike: both must not decide on a partial
	// load (#10407 D2, #10735).
	index.evidenceTruncated = aliasGroupConfigOrDefault(configs).disabled
	findings, productsDropped := appendSupplyChainImpactIndexFindings(nil, index)
	findings, securityAlertQuarantined, err := appendSecurityAlertImpactFindings(findings, envelopes, index)
	if err != nil {
		return nil, nil, supplyChainImpactBuildStats{}, err
	}
	var eolQuarantined []factdecode.QuarantinedFact
	findings, eolQuarantined, err = enrichAndAppendStandaloneEOLFindings(findings, index, asOf)
	if err != nil {
		return nil, nil, supplyChainImpactBuildStats{}, err
	}
	// Merge the security-alert and runtime-declaration decode quarantines with
	// the vulnerability quarantines so Handle records every malformed fact as a
	// per-fact input_invalid dead-letter.
	quarantined = append(quarantined, securityAlertQuarantined...)
	quarantined = append(quarantined, eolQuarantined...)
	cpeConsumptionMatches := countCPEConsumptionMatches(findings)
	findings = coalesceAndSortSupplyChainImpactFindings(findings)
	return findings, quarantined, supplyChainImpactBuildStats{
		cpeConsumptionMatches:        cpeConsumptionMatches,
		negatedProductsExcluded:      index.negatedProductsExcluded,
		productsDroppedByNewestCopy:  productsDropped,
		osAdvisoryJoins:              countOSAdvisoryJoins(index),
		osRepresentativeOutcomes:     index.osRepresentativeOutcomes,
		osAdvisoriesJoinedViaSource:  countOSAdvisoriesJoinedViaSource(findings),
		osReleaseNotInAdvisory:       countOSReleaseNotInAdvisory(findings),
		multiVersionRepositoryGroups: countMultiVersionRepositoryGroups(findings),
		osUpstreamGroups:             index.osUpstream.cells,
		aliasGroups:                  index.aliasStats.cells,
		aliasGroupCount:              index.aliasStats.groups,
		aliasGroupSizes:              index.aliasStats.sizes,
		aliasGroupCompute:            index.aliasStats.compute,
	}, nil
}

func appendSupplyChainImpactFinding(
	findings []SupplyChainImpactFinding,
	finding SupplyChainImpactFinding,
) []SupplyChainImpactFinding {
	if !supplyChainImpactFindingHasOwnedAnchor(finding) {
		return findings
	}
	if supplyChainImpactFindingHasUnsupportedMatcher(finding) {
		return findings
	}
	finding.DetectionProfile = classifySupplyChainImpactDetectionProfile(finding)
	finding = withSupplyChainReachability(finding)
	if finding.Confidence != lifecycle.ConfidenceEOLCatalog {
		finding = withSupplyChainImpactPriority(finding)
	}
	finding.Remediation = BuildSupplyChainImpactRemediation(finding)
	return append(findings, finding)
}

// supplyChainImpactFindingHasOwnedAnchor reports whether finding is backed by
// evidence this reducer actually observed, so appendSupplyChainImpactFinding
// keeps it rather than dropping an unanchored guess. RepositoryID and
// SubjectDigest are the two general anchors every ecosystem can supply. An
// os_package match is its own anchor even when neither of those is set: it
// already required repositoryClass=="vendor" plus a matching
// VendorAdvisorySource (osPackageMatchesAffectedPackage) before
// classifySupplyChainImpactPackage ever reached this finding, so the finding
// is anchored to a real scanned installation, not a guess — its accuracy does
// not depend on whether a sibling scanner_worker.analysis fact happened to
// resolve a real image digest for it (issue #5463 deleted the scope_id
// fallback that used to make SubjectDigest non-blank here as a side effect;
// this keeps the owned-anchor gate independently correct without resurrecting
// scope_id as a fake digest).
func supplyChainImpactFindingHasOwnedAnchor(finding SupplyChainImpactFinding) bool {
	if strings.TrimSpace(finding.RepositoryID) != "" || strings.TrimSpace(finding.SubjectDigest) != "" {
		return true
	}
	if strings.TrimSpace(finding.HostInstanceID) != "" {
		return true
	}
	if sbomattest.IsHostSubjectKind(finding.SubjectKind) && strings.TrimSpace(finding.SubjectID) != "" {
		return true
	}
	// An os_package row anchors on a real scanned installation, and an SSM
	// host application observation anchors on a real reported install: both
	// are evidence this reducer observed, not a guess (#12310).
	return slices.Contains(finding.EvidencePath, chain.VulnerabilityOSPackageFactKind) ||
		slices.Contains(finding.EvidencePath, cloud.SSMHostApplicationFactKind)
}

func isRejectedSBOMAttachmentStatus(status string) bool {
	switch strings.TrimSpace(status) {
	case "subject_mismatch", "unknown_subject", "unparseable", "ambiguous_subject":
		return true
	default:
		return false
	}
}

func isHostSBOMAttachment(attachment supplychainmodel.Attachment) bool {
	if isRejectedSBOMAttachmentStatus(attachment.Status) {
		return false
	}
	return strings.TrimSpace(attachment.SubjectDigest) == "" &&
		sbomattest.IsHostSubjectKind(attachment.SubjectKind) &&
		strings.TrimSpace(attachment.SubjectID) != ""
}

func hostSBOMReachability(attachment supplychainmodel.Attachment) string {
	if strings.EqualFold(attachment.SubjectKind, sbomattest.SubjectKindAMI) {
		return "ami_sbom"
	}
	return "host_sbom"
}

func applySBOMAnchorBase(
	finding *SupplyChainImpactFinding,
	attachment supplychainmodel.Attachment,
	image supplyChainImageIdentity,
	evidenceFactIDs ...string,
) bool {
	finding.SubjectDigest = attachment.SubjectDigest
	finding.SubjectKind = attachment.SubjectKind
	finding.SubjectID = attachment.SubjectID
	finding.ImageRef = image.imageRef
	finding.EvidenceFactIDs = append(finding.EvidenceFactIDs, nonBlankStrings(evidenceFactIDs...)...)
	if isHostSBOMAttachment(attachment) && attachment.SubjectDigest == "" {
		finding.EvidencePath = append(finding.EvidencePath, chain.SBOMComponentFactKind, reducercontract.SBOMAttestationAttachmentFactKind)
		finding.RuntimeReachability = hostSBOMReachability(attachment)
		return true
	}
	finding.EvidencePath = append(finding.EvidencePath, chain.SBOMComponentFactKind, reducercontract.SBOMAttestationAttachmentFactKind, reducercontract.ContainerImageIdentityFactKind)
	return false
}

func applySBOMProductAnchor(
	finding *SupplyChainImpactFinding,
	attachment supplychainmodel.Attachment,
	image supplyChainImageIdentity,
	evidenceFactIDs []string,
) {
	if applySBOMAnchorBase(finding, attachment, image, evidenceFactIDs...) {
		return
	}
	if image.repositoryID != "" {
		finding.RepositoryID = image.repositoryID
	}
	finding.RuntimeReachability = "image_sbom"
}

func nonBlankStrings(items ...string) []string {
	var out []string
	for _, item := range items {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func hostAndManifestWildcardProbes(envelope facts.Envelope) []string {
	if envelope.FactKind == cloud.SSMHostApplicationFactKind {
		app, err := ssmhost.DecodeApplication(envelope)
		if err != nil || app.Name == nil {
			return nil
		}
		ver := ""
		if app.Version != nil {
			ver = *app.Version
		}
		return cpe.WildcardProbesForHostApplication(*app.Name, ver)
	}
	return manifestWildcardProbes(correlation.ExtractPackageManifestDependencies([]facts.Envelope{envelope}))
}

func enrichAndAppendStandaloneEOLFindings(
	findings []SupplyChainImpactFinding,
	index supplyChainImpactIndex,
	asOf time.Time,
) ([]SupplyChainImpactFinding, []factdecode.QuarantinedFact, error) {
	if asOf.IsZero() {
		asOf = time.Now().UTC()
	}
	seen := make(map[string]struct{}, len(findings))
	for i := range findings {
		f := &findings[i]
		risk, ok := lifecycle.ResolveArtifact(f.Ecosystem, f.PackageName, f.PURL, f.ObservedVersion, asOf)
		if !ok && f.ProductCriteria != "" {
			risk, ok = lifecycle.ResolveProductCriteria(f.ProductCriteria, f.ObservedVersion, asOf)
		}
		if ok {
			copyRisk := risk
			f.EOLRisk = &copyRisk
			seen[eolDedupeKey(f.RepositoryID, f.SubjectDigest, f.SubjectKind, f.SubjectID, f.HostInstanceID, risk)] = struct{}{}
		}
	}

	addStandalone := func(spec lifecycle.StandaloneSpec) {
		key := eolDedupeKey(spec.RepositoryID, spec.SubjectDigest, spec.SubjectKind, spec.SubjectID, spec.HostInstanceID, spec.EOLRisk)
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		riskCopy := spec.EOLRisk
		f := SupplyChainImpactFinding{
			AdvisoryID:          spec.AdvisoryID,
			PackageID:           spec.PackageID,
			Ecosystem:           spec.Ecosystem,
			PackageName:         spec.PackageName,
			PURL:                spec.PURL,
			ObservedVersion:     spec.ObservedVersion,
			RequestedRange:      spec.RequestedRange,
			MatchReason:         spec.MatchReason,
			Status:              SupplyChainImpactStatus(spec.Status),
			Confidence:          spec.Confidence,
			PriorityScore:       spec.PriorityScore,
			PriorityBucket:      spec.PriorityBucket,
			PriorityReason:      spec.PriorityReason,
			RepositoryID:        spec.RepositoryID,
			SubjectDigest:       spec.SubjectDigest,
			SubjectKind:         spec.SubjectKind,
			SubjectID:           spec.SubjectID,
			HostInstanceID:      spec.HostInstanceID,
			RuntimeReachability: spec.RuntimeReachability,
			DependencyScope:     spec.DependencyScope,
			DependencyPath:      spec.DependencyPath,
			DependencyDepth:     spec.DependencyDepth,
			DirectDependency:    spec.DirectDependency,
			EvidencePath:        spec.EvidencePath,
			EvidenceFactIDs:     spec.EvidenceFactIDs,
			CanonicalWrites:     1,
			EOLRisk:             &riskCopy,
		}
		findings = appendSupplyChainImpactFinding(findings, f)
	}

	for _, spec := range collectMavenEOLSpecs(index.manifestDeps, asOf) {
		addStandalone(spec)
	}
	for _, spec := range collectSBOMEOLSpecs(index, asOf) {
		addStandalone(spec)
	}
	for _, spec := range collectSSMEOLSpecs(index.ssmApps, asOf) {
		addStandalone(spec)
	}
	var quarantined []factdecode.QuarantinedFact
	for _, env := range index.runtimeDecls {
		spec, ok, err := lifecycle.ResolveRuntimeDeclaration(env, asOf)
		if err != nil {
			q, isQuarantine, fatal := factdecode.PartitionDecodeFailures(env, err)
			if fatal != nil {
				return nil, nil, fatal
			}
			if isQuarantine {
				quarantined = append(quarantined, q)
			}
			continue
		}
		if ok {
			addStandalone(spec)
		}
	}

	return findings, quarantined, nil
}

func newStandaloneEOLSpec(
	risk supplychainmodel.EOLRisk,
	ecosystem, pkgID, pkgName, purl, observedVer, reach string,
	evidencePath, evidenceFactIDs []string,
) lifecycle.StandaloneSpec {
	score, bucket, reason := lifecycle.StandalonePriority(risk)
	return lifecycle.StandaloneSpec{
		AdvisoryID:          lifecycle.StandaloneAdvisoryID(risk),
		Ecosystem:           ecosystem,
		PackageID:           pkgID,
		PackageName:         pkgName,
		PURL:                purl,
		ObservedVersion:     observedVer,
		MatchReason:         "eol_lifecycle_" + risk.Status,
		Status:              lifecycle.StandaloneStatusEOL,
		Confidence:          lifecycle.ConfidenceEOLCatalog,
		PriorityScore:       score,
		PriorityBucket:      bucket,
		PriorityReason:      reason,
		RuntimeReachability: reach,
		EvidencePath:        evidencePath,
		EvidenceFactIDs:     evidenceFactIDs,
		EOLRisk:             risk,
	}
}

func collectMavenEOLSpecs(manifestDeps []correlation.PackageManifestDependency, asOf time.Time) []lifecycle.StandaloneSpec {
	var specs []lifecycle.StandaloneSpec
	for _, dep := range manifestDeps {
		if strings.TrimSpace(dep.RepositoryID) == "" {
			continue
		}
		if packageidentity.NormalizeEcosystem(packageidentity.Ecosystem(dep.PackageManager)) != packageidentity.EcosystemMaven {
			continue
		}
		ver := nonBlankFirst(dep.ObservedVersion, dep.InstalledVersion)
		risk, ok := lifecycle.ResolveArtifact("maven", dep.DependencyName, "", ver, asOf)
		if !ok || !lifecycle.IsActionableEOL(risk) {
			continue
		}
		groupID, artifactID, hasCoord := cpe.SplitMavenCoordinate(dep)
		pkgID := "eol:maven:" + dep.RepositoryID + ":" + dep.DependencyName
		purl := ""
		if hasCoord {
			pkgID = "maven://" + groupID + "/" + artifactID
			if ver != "" {
				purl = "pkg:maven/" + groupID + "/" + artifactID + "@" + ver
			}
		}
		spec := newStandaloneEOLSpec(
			risk, "maven", pkgID, dep.DependencyName, purl, ver, "manifest_dependency",
			[]string{factload.FactKindContentEntity, "eol_catalog"}, []string{dep.FactID},
		)
		spec.RequestedRange = strings.TrimSpace(dep.RequestedRange)
		spec.RepositoryID = strings.TrimSpace(dep.RepositoryID)
		spec.DependencyScope = strings.TrimSpace(dep.DependencyScope)
		spec.DependencyPath = slices.Clone(dep.DependencyPath)
		spec.DependencyDepth = dep.DependencyDepth
		spec.DirectDependency = dep.DirectDependency
		specs = append(specs, spec)
	}
	return specs
}

func collectSBOMEOLSpecs(index supplyChainImpactIndex, asOf time.Time) []lifecycle.StandaloneSpec {
	var specs []lifecycle.StandaloneSpec
	for _, comp := range index.components {
		att := index.attachments[comp.DocumentID]
		if isRejectedSBOMAttachmentStatus(att.Status) {
			continue
		}
		hostAnchored := isHostSBOMAttachment(att)
		img := index.images[att.SubjectDigest]
		if !hostAnchored && (att.SubjectDigest == "" || img.digest == "" || unusableSupplyChainImageIdentityReason(img) != "") {
			continue
		}
		ver := nonBlankFirst(comp.Version, comp.PayloadVersion, comp.PURLVersion)
		risk, ok := lifecycle.ResolveArtifact("sbom", comp.PackageID, comp.PURL, ver, asOf)
		if !ok && comp.CPE != "" {
			risk, ok = lifecycle.ResolveProductCriteria(comp.CPE, ver, asOf)
		}
		if !ok || !lifecycle.IsActionableEOL(risk) {
			continue
		}
		reach := "image_sbom"
		if hostAnchored && att.SubjectDigest == "" {
			reach = hostSBOMReachability(att)
		}
		pkgID := nonBlankFirst(comp.PackageID, comp.PURL)
		spec := newStandaloneEOLSpec(
			risk, "sbom", pkgID, pkgID, comp.PURL, ver, reach,
			[]string{chain.SBOMComponentFactKind, reducercontract.SBOMAttestationAttachmentFactKind, "eol_catalog"},
			nonBlankStrings(comp.FactID, att.FactID, img.factID),
		)
		spec.RepositoryID = img.repositoryID
		spec.SubjectDigest = att.SubjectDigest
		spec.SubjectKind = att.SubjectKind
		spec.SubjectID = att.SubjectID
		specs = append(specs, spec)
	}
	return specs
}

// supplyChainImpactFindingHasUnsupportedMatcher reports a finding with no version
// matcher and nothing else to stand on (#9990): a joined installed row keeps it
// visible as possibly_affected with the matcher reported missing.
func supplyChainImpactFindingHasUnsupportedMatcher(finding SupplyChainImpactFinding) bool {
	if strings.TrimSpace(finding.MatchReason) != supplyChainVersionReasonUnsupportedEcosystem {
		return false
	}
	return normalizedSupplyChainVersionEcosystem(finding.Ecosystem) != "os" &&
		!slices.Contains(finding.EvidencePath, chain.VulnerabilityOSPackageFactKind)
}
