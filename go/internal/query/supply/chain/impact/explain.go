// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
)

// ExplanationStore reads one reducer-owned vulnerability
// impact finding and the bounded evidence facts referenced by that finding.
type ExplanationStore interface {
	ExplainSupplyChainImpact(
		context.Context,
		packet.ExplanationFilter,
	) (ExplanationRow, error)
}

// ExplanationRow contains the durable impact finding and only
// the source or reducer facts referenced by that finding's evidence ids.
type ExplanationRow struct {
	Finding       FindingRow
	EvidenceFacts []EvidenceFact
	// EvidenceFactsTruncated is true when the finding references more active
	// evidence facts than ExplanationListLimit, so EvidenceFacts holds only the
	// first ExplanationListLimit by fact id.
	EvidenceFactsTruncated bool
}

// ExplanationListLimit caps every list in one explain response that grows with
// a finding's evidence: the evidence fact read, the evidence previews, the
// advisory sources and references, the anchors, the dependency and impact
// paths, and the missing-evidence and remediation lists. Kept lists keep their
// deterministic order, and ExplanationResult.Truncated reports any cut.
const ExplanationListLimit = 100

// explanationEvidenceFactIDScanLimit caps how many referenced evidence fact ids
// one explain read sends to Postgres. It is wider than ExplanationListLimit so
// an inactive or unauthorized id among the first ids does not shrink the
// returned facts below the cap.
const explanationEvidenceFactIDScanLimit = 10 * ExplanationListLimit

// boundedExplanationFactIDs returns the unique referenced evidence fact ids in
// sorted order, cut to explanationEvidenceFactIDScanLimit so the id array sent
// to Postgres stays bounded. The bool is true when ids were dropped.
func boundedExplanationFactIDs(factIDs []string) ([]string, bool) {
	ids := explanationUniqueStrings(factIDs)
	if len(ids) <= explanationEvidenceFactIDScanLimit {
		return ids, false
	}
	return ids[:explanationEvidenceFactIDScanLimit], true
}

// explanationListCap records whether any list was cut to ExplanationListLimit.
type explanationListCap struct{ truncated bool }

// capExplanationList returns values cut to ExplanationListLimit, preserving
// order, and records the cut. The result never shares spare capacity with
// values, so a later append cannot write into the caller's backing array.
func capExplanationList[T any](c *explanationListCap, values []T) []T {
	if len(values) <= ExplanationListLimit {
		return values
	}
	c.truncated = true
	return values[:ExplanationListLimit:ExplanationListLimit]
}

// EvidenceFact is a bounded fact preview used to explain one
// reducer-owned vulnerability impact finding without returning raw graph paths
// or whole advisory bodies.
type EvidenceFact struct {
	FactID           string
	FactKind         string
	SourceSystem     string
	SourceConfidence string
	ObservedAt       time.Time
	// SchemaVersion is the fact row's persisted schema_version, threaded into
	// the typed factschema decode seam so a non-1.x (future/unsupported major)
	// evidence fact dead-letters instead of being decoded as v1. An empty
	// value normalizes to decode.DefaultSchemaMajorVersion in
	// supplyChainSchemaEnvelope, matching the version-less legacy default.
	SchemaVersion string
	Payload       map[string]any
}

// BuildExplanation shapes a durable impact finding and its
// referenced evidence facts into one bounded explain response.
func BuildExplanation(
	filter packet.ExplanationFilter,
	row ExplanationRow,
	readiness packet.ReadinessEnvelope,
) packet.ExplanationResult {
	finding := BuildFindingResult(&row.Finding)
	advisory := buildSupplyChainAdvisoryExplanation(row)
	component := buildSupplyChainComponentExplanation(row)
	version := buildSupplyChainVersionExplanation(row, advisory, component)
	anchors := buildSupplyChainExplanationAnchors(row)
	dependencyChain := buildSupplyChainDependencyChain(row.Finding, row.EvidenceFacts)
	missing := explanationMissingEvidence(row.Finding, readiness, advisory, component, version, dependencyChain, anchors)
	impactPath := buildSupplyChainImpactPath(row, supplyChainImpactPathMissingEvidence(normalizedSupplyChainImpactMissingEvidence(&row.Finding)))
	remediation := buildSupplyChainRemediationExplanation(row, advisory, version, component, dependencyChain)
	result := packet.ExplanationResult{
		Outcome:              "finding_explained",
		EvidencePacketHandle: supplyChainImpactEvidencePacketHandle(filter, row.Finding.FindingID),
		Input:                filter,
		Finding:              &finding,
		Advisory:             advisory,
		Component:            component,
		Version:              version,
		DependencyChain:      dependencyChain,
		Anchors:              anchors,
		Path:                 impactPath,
		Evidence:             summarizeSupplyChainEvidenceFacts(row.EvidenceFacts),
		Readiness:            readiness,
		MissingEvidence:      missing,
		Freshness:            supplyChainExplanationFreshness(row.EvidenceFacts, readiness.Freshness),
		Remediation:          remediation,
		Truncated:            row.EvidenceFactsTruncated,
	}
	capExplanationLists(&result)
	return result
}

// capExplanationLists cuts every evidence-derived list on result to
// ExplanationListLimit and sets result.Truncated when any list was cut. It runs
// after the builders so derived values, such as the remediation parent package,
// still read the whole dependency chain.
func capExplanationLists(result *packet.ExplanationResult) {
	var c explanationListCap
	capExplanationFinding(&c, result.Finding)
	result.Evidence = capExplanationList(&c, result.Evidence)
	result.MissingEvidence = capExplanationList(&c, result.MissingEvidence)
	result.Advisory.References = capExplanationList(&c, result.Advisory.References)
	result.Advisory.Sources = capExplanationList(&c, result.Advisory.Sources)
	for i := range result.Advisory.Sources {
		result.Advisory.Sources[i].ReplacedBy = capExplanationList(&c, result.Advisory.Sources[i].ReplacedBy)
	}
	anchors := &result.Anchors
	anchors.ManifestPaths = capExplanationList(&c, anchors.ManifestPaths)
	anchors.LockfilePaths = capExplanationList(&c, anchors.LockfilePaths)
	anchors.SBOMDocuments = capExplanationList(&c, anchors.SBOMDocuments)
	anchors.ImageDigests = capExplanationList(&c, anchors.ImageDigests)
	anchors.ImageRefs = capExplanationList(&c, anchors.ImageRefs)
	anchors.Workloads = capExplanationList(&c, anchors.Workloads)
	anchors.Deployments = capExplanationList(&c, anchors.Deployments)
	anchors.Services = capExplanationList(&c, anchors.Services)
	anchors.Environments = capExplanationList(&c, anchors.Environments)
	anchors.CatalogEntities = capExplanationList(&c, anchors.CatalogEntities)
	anchors.CatalogOwners = capExplanationList(&c, anchors.CatalogOwners)
	anchors.ProviderAlerts = capExplanationList(&c, anchors.ProviderAlerts)
	anchors.EvidenceFactIDs = capExplanationList(&c, anchors.EvidenceFactIDs)
	if result.DependencyChain != nil {
		result.DependencyChain.Path = capExplanationList(&c, result.DependencyChain.Path)
	}
	result.Path = capExplanationList(&c, result.Path)
	for i := range result.Path {
		result.Path[i].EvidenceFactIDs = capExplanationList(&c, result.Path[i].EvidenceFactIDs)
		result.Path[i].MissingEvidence = capExplanationList(&c, result.Path[i].MissingEvidence)
	}
	if result.Remediation != nil {
		result.Remediation.PatchedVersionBranches = capExplanationList(&c, result.Remediation.PatchedVersionBranches)
		result.Remediation.MissingEvidence = capExplanationList(&c, result.Remediation.MissingEvidence)
	}
	if c.truncated {
		result.Truncated = true
	}
}

// capExplanationFinding cuts every data-driven list on the embedded finding,
// and on its nested remediation, reachability, runtime-context, and
// provenance structs, to ExplanationListLimit. BuildFindingResult copies the
// row shallowly, so each nested pointer is cloned before it is changed and
// the caller's row is never mutated.
func capExplanationFinding(c *explanationListCap, f *packet.FindingResult) {
	if f == nil {
		return
	}
	f.PriorityReasonCodes = capExplanationList(c, f.PriorityReasonCodes)
	f.PriorityContributions = capExplanationList(c, f.PriorityContributions)
	f.WorkloadIDs = capExplanationList(c, f.WorkloadIDs)
	f.DeploymentIDs = capExplanationList(c, f.DeploymentIDs)
	f.ServiceIDs = capExplanationList(c, f.ServiceIDs)
	f.Environments = capExplanationList(c, f.Environments)
	f.CloudRuntimeResourceRefs = capExplanationList(c, f.CloudRuntimeResourceRefs)
	f.KubernetesRuntimeWorkloadRefs = capExplanationList(c, f.KubernetesRuntimeWorkloadRefs)
	f.CatalogEntityRefs = capExplanationList(c, f.CatalogEntityRefs)
	f.CatalogOwnerRefs = capExplanationList(c, f.CatalogOwnerRefs)
	f.DependencyPath = capExplanationList(c, f.DependencyPath)
	f.MissingEvidence = capExplanationList(c, f.MissingEvidence)
	f.EvidencePath = capExplanationList(c, f.EvidencePath)
	f.EvidenceFactIDs = capExplanationList(c, f.EvidenceFactIDs)
	f.VersionResolutionCorroboration = capExplanationList(c, f.VersionResolutionCorroboration)
	if f.Reachability != nil {
		reach := *f.Reachability
		reach.MissingEvidence = capExplanationList(c, reach.MissingEvidence)
		f.Reachability = &reach
	}
	if f.RuntimeContext != nil {
		rt := *f.RuntimeContext
		rt.WorkloadIDs = capExplanationList(c, rt.WorkloadIDs)
		rt.ServiceIDs = capExplanationList(c, rt.ServiceIDs)
		rt.DeploymentIDs = capExplanationList(c, rt.DeploymentIDs)
		rt.Environments = capExplanationList(c, rt.Environments)
		rt.CatalogEntityRefs = capExplanationList(c, rt.CatalogEntityRefs)
		rt.CatalogOwnerRefs = capExplanationList(c, rt.CatalogOwnerRefs)
		f.RuntimeContext = &rt
	}
	if f.Remediation != nil {
		rem := *f.Remediation
		rem.PatchedVersionBranches = capExplanationList(c, rem.PatchedVersionBranches)
		rem.MissingEvidence = capExplanationList(c, rem.MissingEvidence)
		f.Remediation = &rem
	}
	if f.Provenance != nil {
		f.Provenance = capExplanationProvenance(c, *f.Provenance)
	}
}

// capExplanationProvenance returns a capped copy of p. Element slices whose
// entries are themselves changed are copied first, so no write reaches the
// source finding's backing arrays.
func capExplanationProvenance(c *explanationListCap, p packet.Provenance) *packet.Provenance {
	p.AlternateSeverities = capExplanationList(c, p.AlternateSeverities)
	p.FixedVersionBranches = capExplanationList(c, p.FixedVersionBranches)
	p.AdvisorySources = append([]packet.AdvisorySource(nil), capExplanationList(c, p.AdvisorySources)...)
	for i := range p.AdvisorySources {
		p.AdvisorySources[i].ReplacedBy = capExplanationList(c, p.AdvisorySources[i].ReplacedBy)
	}
	if p.AdvisoryRetraction != nil {
		ret := *p.AdvisoryRetraction
		ret.ReplacedBy = capExplanationList(c, ret.ReplacedBy)
		ret.Sources = append([]packet.RetractionSource(nil), capExplanationList(c, ret.Sources)...)
		for i := range ret.Sources {
			ret.Sources[i].ReplacedBy = capExplanationList(c, ret.Sources[i].ReplacedBy)
		}
		p.AdvisoryRetraction = &ret
	}
	return &p
}

// BuildNoEvidenceExplanation returns a bounded explanation for
// a valid scope where no reducer-owned impact finding currently exists.
func BuildNoEvidenceExplanation(
	filter packet.ExplanationFilter,
	readiness packet.ReadinessEnvelope,
) packet.ExplanationResult {
	missing := explanationUniqueStrings(append([]string{"impact_finding"}, readiness.MissingEvidence...))
	return packet.ExplanationResult{
		Outcome:              "no_finding",
		EvidencePacketHandle: supplyChainImpactEvidencePacketHandle(filter, ""),
		Input:                filter,
		Advisory:             packet.AdvisoryExplanation{CVEID: filter.CVEID, AdvisoryID: filter.AdvisoryID},
		Component:            packet.ComponentExplanation{PackageID: filter.PackageID},
		Version:              packet.VersionExplanation{VersionEvidence: "missing"},
		Anchors: packet.ExplanationAnchors{
			RepositoryID:  filter.RepositoryID,
			SubjectDigest: filter.SubjectDigest,
			ImageRefs:     compactStrings([]string{filter.ImageRef}),
			Workloads:     compactStrings([]string{filter.WorkloadID}),
			Services:      compactStrings([]string{filter.ServiceID}),
		},
		Evidence:        []packet.EvidenceFactSummary{},
		Readiness:       readiness,
		MissingEvidence: missing,
		Freshness:       packet.ExplanationFreshness{State: explanationFreshnessState(readiness.Freshness)},
	}
}

// BuildAmbiguousExplanation returns a bounded refusal envelope
// for a valid scope that matches multiple reducer-owned impact findings.
func BuildAmbiguousExplanation(
	filter packet.ExplanationFilter,
	readiness packet.ReadinessEnvelope,
	candidateCount int,
) packet.ExplanationResult {
	readiness = supplyChainImpactAmbiguousReadiness(readiness, candidateCount)
	body := buildSupplyChainImpactRefusalExplanation(filter, readiness)
	body.Outcome = "ambiguous_scope"
	body.MissingEvidence = explanationUniqueStrings(append([]string{"ambiguous_scope"}, readiness.MissingEvidence...))
	return body
}

func supplyChainImpactAmbiguousReadiness(
	readiness packet.ReadinessEnvelope,
	candidateCount int,
) packet.ReadinessEnvelope {
	if readiness.State != packet.ReadinessStateReadinessUnavailable {
		readiness.State = packet.ReadinessStateAmbiguousScope
	}
	if candidateCount < 2 {
		candidateCount = 2
	}
	if readiness.Counts.FindingsReturned < candidateCount {
		readiness.Counts.FindingsReturned = candidateCount
	}
	readiness.MissingEvidence = explanationUniqueStrings(append(readiness.MissingEvidence, "ambiguous_scope"))
	return readiness
}

func buildSupplyChainImpactRefusalExplanation(
	filter packet.ExplanationFilter,
	readiness packet.ReadinessEnvelope,
) packet.ExplanationResult {
	return packet.ExplanationResult{
		EvidencePacketHandle: supplyChainImpactEvidencePacketHandle(filter, ""),
		Input:                filter,
		Advisory:             packet.AdvisoryExplanation{CVEID: filter.CVEID, AdvisoryID: filter.AdvisoryID},
		Component:            packet.ComponentExplanation{PackageID: filter.PackageID},
		Version:              packet.VersionExplanation{VersionEvidence: "missing"},
		Anchors: packet.ExplanationAnchors{
			RepositoryID:  filter.RepositoryID,
			SubjectDigest: filter.SubjectDigest,
			ImageRefs:     compactStrings([]string{filter.ImageRef}),
			Workloads:     compactStrings([]string{filter.WorkloadID}),
			Services:      compactStrings([]string{filter.ServiceID}),
		},
		Evidence:  []packet.EvidenceFactSummary{},
		Readiness: readiness,
		Freshness: packet.ExplanationFreshness{State: explanationFreshnessState(readiness.Freshness)},
	}
}

func supplyChainImpactEvidencePacketHandle(filter packet.ExplanationFilter, findingID string) string {
	if findingID = strings.TrimSpace(findingID); findingID != "" {
		return "supply-chain-impact-explanation:finding:" + findingID
	}
	scope := strings.Join([]string{
		"finding_id=" + strings.TrimSpace(filter.FindingID),
		"advisory_id=" + strings.TrimSpace(filter.AdvisoryID),
		"cve_id=" + strings.TrimSpace(filter.CVEID),
		"package_id=" + strings.TrimSpace(filter.PackageID),
		"repository_id=" + strings.TrimSpace(filter.RepositoryID),
		"subject_digest=" + strings.TrimSpace(filter.SubjectDigest),
		"image_ref=" + strings.TrimSpace(filter.ImageRef),
		"workload_id=" + strings.TrimSpace(filter.WorkloadID),
		"service_id=" + strings.TrimSpace(filter.ServiceID),
	}, "\x00")
	sum := sha256.Sum256([]byte(scope))
	return "supply-chain-impact-explanation:scope:" + hex.EncodeToString(sum[:])
}

// FindingReadinessScope builds the readiness target scope for row, starting
// from fallback's ReadinessScope and filling in any field fallback left empty
// from row's own anchors.
func FindingReadinessScope(row FindingRow, fallback packet.ExplanationFilter) packet.TargetScope {
	scope := fallback.ReadinessScope()
	if scope.CVEID == "" {
		scope.CVEID = row.CVEID
	}
	if scope.AdvisoryID == "" {
		scope.AdvisoryID = row.AdvisoryID
	}
	if scope.PackageID == "" {
		scope.PackageID = row.PackageID
	}
	if scope.RepositoryID == "" {
		scope.RepositoryID = row.RepositoryID
	}
	if scope.SubjectDigest == "" {
		scope.SubjectDigest = row.SubjectDigest
	}
	if scope.ImageRef == "" {
		scope.ImageRef = row.ImageRef
	}
	if scope.WorkloadID == "" && len(row.WorkloadIDs) == 1 {
		scope.WorkloadID = row.WorkloadIDs[0]
	}
	if scope.ServiceID == "" && len(row.ServiceIDs) == 1 {
		scope.ServiceID = row.ServiceIDs[0]
	}
	return scope
}

// TrimExplanationFilter trims whitespace from every scope-anchor field on
// filter, so a caller-supplied value with leading or trailing space does not
// silently miss an exact-match anchor.
func TrimExplanationFilter(
	filter packet.ExplanationFilter,
) packet.ExplanationFilter {
	filter.FindingID = strings.TrimSpace(filter.FindingID)
	filter.AdvisoryID = strings.TrimSpace(filter.AdvisoryID)
	filter.CVEID = strings.TrimSpace(filter.CVEID)
	filter.PackageID = strings.TrimSpace(filter.PackageID)
	filter.RepositoryID = strings.TrimSpace(filter.RepositoryID)
	filter.SubjectDigest = strings.TrimSpace(filter.SubjectDigest)
	filter.ImageRef = strings.TrimSpace(filter.ImageRef)
	filter.WorkloadID = strings.TrimSpace(filter.WorkloadID)
	filter.ServiceID = strings.TrimSpace(filter.ServiceID)
	return filter
}
