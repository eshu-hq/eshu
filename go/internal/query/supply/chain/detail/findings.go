// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package detail

import (
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
)

const (
	// ModeHandles emits compact ~1 KiB handle rows with core identifiers,
	// repository name, package, CVE, severity/priority, and status.
	ModeHandles = "handles"
	// ModeSummary keeps handle fields plus compact EPSS, workload/service/env,
	// suppression, and remediation fields while omitting bulky evidence arrays.
	ModeSummary = "summary"
	// ModeFull returns unmodified packet.FindingResult rows.
	ModeFull = "full"

	// InvalidMessage is the fixed 400 error message returned when the detail
	// query parameter is outside handles|summary|full.
	InvalidMessage = "detail must be one of: handles, summary, full"
)

// ParseFindingsDetail validates the exact lowercase detail query parameter.
// An omitted or whitespace-only value defaults to ModeFull for backward compatibility.
func ParseFindingsDetail(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ModeFull, true
	}
	switch trimmed {
	case ModeHandles, ModeSummary, ModeFull:
		return trimmed, true
	default:
		return "", false
	}
}

// Drilldown returns the drilldown hint attached to non-full responses when
// omissions were applied.
func Drilldown() map[string]string {
	return map[string]string{
		"http": "GET /api/v0/supply-chain/impact/findings (detail=full)",
	}
}

// FindingHandleRow is the compact detail=handles projection (~1 KiB/row).
type FindingHandleRow struct {
	FindingID           string  `json:"finding_id"`
	CVEID               string  `json:"cve_id,omitempty"`
	AdvisoryID          string  `json:"advisory_id,omitempty"`
	RepositoryID        string  `json:"repository_id,omitempty"`
	RepositoryName      string  `json:"repository_name,omitempty"`
	PackageID           string  `json:"package_id,omitempty"`
	Ecosystem           string  `json:"ecosystem,omitempty"`
	PackageName         string  `json:"package_name,omitempty"`
	ObservedVersion     string  `json:"observed_version,omitempty"`
	FixedVersion        string  `json:"fixed_version,omitempty"`
	Status              string  `json:"impact_status"`
	Confidence          string  `json:"confidence,omitempty"`
	CVSSScore           float64 `json:"cvss_score,omitempty"`
	KnownExploited      bool    `json:"known_exploited"`
	PriorityBucket      string  `json:"priority_bucket,omitempty"`
	PriorityScore       int     `json:"priority_score,omitempty"`
	ExploitedTier       string  `json:"exploited_tier,omitempty"`
	RuntimeReachability string  `json:"runtime_reachability,omitempty"`
	DeploymentTruthTier string  `json:"deployment_truth_tier,omitempty"`
	SubjectDigest       string  `json:"subject_digest,omitempty"`
	ImageRef            string  `json:"image_ref,omitempty"`
	DetectionProfile    string  `json:"detection_profile,omitempty"`
}

// FindingSummaryRow is the detail=summary projection omitting bulky evidence
// and trace arrays while keeping triage metadata and runtime/remediation summaries.
type FindingSummaryRow struct {
	FindingHandleRow
	PURL                string          `json:"purl,omitempty"`
	VulnerableRange     string          `json:"vulnerable_range,omitempty"`
	EPSSProbability     string          `json:"epss_probability,omitempty"`
	EPSSPercentile      string          `json:"epss_percentile,omitempty"`
	DirectDependency    *bool           `json:"direct_dependency,omitempty"`
	WorkloadIDs         []string        `json:"workload_ids,omitempty"`
	ServiceIDs          []string        `json:"service_ids,omitempty"`
	Environments        []string        `json:"environments,omitempty"`
	SuppressionState    string          `json:"suppression_state,omitempty"`
	FirstPatchedVersion string          `json:"first_patched_version,omitempty"`
	RemediationReason   string          `json:"remediation_reason,omitempty"`
	EOLRisk             *packet.EOLRisk `json:"eol_risk,omitempty"`
	EvidenceFactCount   int             `json:"evidence_fact_count"`
	EvidencePathCount   int             `json:"evidence_path_count"`
	DependencyDepth     int             `json:"dependency_depth,omitempty"`
}

// ProjectFindingResults shapes an already-paged slice of packet.FindingResult
// for the requested detail mode and returns canonical truth.omissions entries.
func ProjectFindingResults(results []packet.FindingResult, mode string) (any, []querycontract.TruthOmission) {
	if mode == ModeFull {
		return results, nil
	}

	var (
		evidenceFactTotal   int
		evidencePathTotal   int
		depPathTotal        int
		priorityContribTot  int
		provenanceCount     int
		remediationCount    int
		runtimeContextCount int
		corroborationTotal  int
		k8sRefsTotal        int
	)
	for _, r := range results {
		evidenceFactTotal += len(r.EvidenceFactIDs)
		evidencePathTotal += len(r.EvidencePath)
		depPathTotal += len(r.DependencyPath)
		priorityContribTot += len(r.PriorityContributions)
		if r.Provenance != nil && !r.Provenance.IsEmpty() {
			provenanceCount++
		}
		if r.Remediation != nil {
			remediationCount++
		}
		if r.RuntimeContext != nil {
			runtimeContextCount++
		}
		corroborationTotal += len(r.VersionResolutionCorroboration)
		k8sRefsTotal += len(r.KubernetesRuntimeWorkloadRefs)
	}

	if mode == ModeHandles {
		rows := make([]FindingHandleRow, 0, len(results))
		for _, r := range results {
			rows = append(rows, toHandleRow(r))
		}
		omissions := buildOmissions(ModeHandles, []omissionCount{
			{"findings.evidence_fact_ids", evidenceFactTotal},
			{"findings.evidence_path", evidencePathTotal},
			{"findings.dependency_path", depPathTotal},
			{"findings.priority_contributions", priorityContribTot},
			{"findings.provenance", provenanceCount},
			{"findings.remediation", remediationCount},
			{"findings.runtime_context", runtimeContextCount},
			{"findings.version_resolution_corroboration", corroborationTotal},
			{"findings.kubernetes_runtime_workload_refs", k8sRefsTotal},
		})
		return rows, omissions
	}

	rows := make([]FindingSummaryRow, 0, len(results))
	for _, r := range results {
		rows = append(rows, toSummaryRow(r))
	}
	omissions := buildOmissions(ModeSummary, []omissionCount{
		{"findings.evidence_fact_ids", evidenceFactTotal},
		{"findings.evidence_path", evidencePathTotal},
		{"findings.dependency_path", depPathTotal},
		{"findings.priority_contributions", priorityContribTot},
		{"findings.provenance", provenanceCount},
		{"findings.runtime_context", runtimeContextCount},
		{"findings.version_resolution_corroboration", corroborationTotal},
		{"findings.kubernetes_runtime_workload_refs", k8sRefsTotal},
	})
	return rows, omissions
}

func toHandleRow(r packet.FindingResult) FindingHandleRow {
	return FindingHandleRow{
		FindingID:           r.FindingID,
		CVEID:               r.CVEID,
		AdvisoryID:          r.AdvisoryID,
		RepositoryID:        r.RepositoryID,
		RepositoryName:      r.RepositoryName,
		PackageID:           r.PackageID,
		Ecosystem:           r.Ecosystem,
		PackageName:         r.PackageName,
		ObservedVersion:     r.ObservedVersion,
		FixedVersion:        r.FixedVersion,
		Status:              r.Status,
		Confidence:          r.Confidence,
		CVSSScore:           r.CVSSScore,
		KnownExploited:      r.KnownExploited,
		PriorityBucket:      r.PriorityBucket,
		PriorityScore:       r.PriorityScore,
		ExploitedTier:       r.ExploitedTier,
		RuntimeReachability: r.RuntimeReachability,
		DeploymentTruthTier: r.DeploymentTruthTier,
		SubjectDigest:       r.SubjectDigest,
		ImageRef:            r.ImageRef,
		DetectionProfile:    r.DetectionProfile,
	}
}

func toSummaryRow(r packet.FindingResult) FindingSummaryRow {
	row := FindingSummaryRow{
		FindingHandleRow:  toHandleRow(r),
		PURL:              r.PURL,
		VulnerableRange:   r.VulnerableRange,
		EPSSProbability:   r.EPSSProbability,
		EPSSPercentile:    r.EPSSPercentile,
		DirectDependency:  r.DirectDependency,
		WorkloadIDs:       slices.Clone(r.WorkloadIDs),
		ServiceIDs:        slices.Clone(r.ServiceIDs),
		Environments:      slices.Clone(r.Environments),
		EOLRisk:           r.EOLRisk,
		EvidenceFactCount: len(r.EvidenceFactIDs),
		EvidencePathCount: len(r.EvidencePath),
		DependencyDepth:   r.DependencyDepth,
	}
	if r.Suppression != nil {
		row.SuppressionState = r.Suppression.State
	}
	if r.Remediation != nil {
		row.FirstPatchedVersion = r.Remediation.FirstPatchedVersion
		row.RemediationReason = r.Remediation.Reason
	}
	return row
}

type omissionCount struct {
	section string
	total   int
}

func buildOmissions(mode string, items []omissionCount) []querycontract.TruthOmission {
	var omissions []querycontract.TruthOmission
	for _, item := range items {
		if item.total > 0 {
			omissions = append(omissions, querycontract.TruthOmission{
				Section: item.section,
				Detail:  mode,
				Total:   item.total,
			})
		}
	}
	return omissions
}
