// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
)

// explainOversizedFinding returns a finding row whose every data-driven slice,
// including the nested remediation, provenance, reachability, and runtime
// context lists, holds total entries.
func explainOversizedFinding(total int) FindingRow {
	finding := explainBuildTestRow().Finding
	finding.EvidenceFactIDs = explainBoundedStrings("fact", total)
	finding.DependencyPath = explainBoundedStrings("dep", total)
	finding.MissingEvidence = explainBoundedStrings("gap", total)
	finding.WorkloadIDs = explainBoundedStrings("workload", total)
	finding.DeploymentIDs = explainBoundedStrings("deployment", total)
	finding.ServiceIDs = explainBoundedStrings("service", total)
	finding.Environments = explainBoundedStrings("env", total)
	finding.CatalogEntityRefs = explainBoundedStrings("entity", total)
	finding.CatalogOwnerRefs = explainBoundedStrings("owner", total)
	finding.CloudRuntimeResourceRefs = explainBoundedStrings("cloud", total)
	finding.EvidencePath = explainBoundedStrings("path", total)
	finding.PriorityReasonCodes = explainBoundedStrings("reason", total)
	finding.Remediation = &packet.Remediation{Reason: "upgrade", MissingEvidence: explainBoundedStrings("rem-gap", total)}
	finding.Reachability = &packet.ReachabilityResult{State: "unknown", MissingEvidence: explainBoundedStrings("reach-gap", total)}
	finding.RuntimeContext = &packet.RuntimeContextResult{
		WorkloadIDs:       explainBoundedStrings("rt-workload", total),
		ServiceIDs:        explainBoundedStrings("rt-service", total),
		DeploymentIDs:     explainBoundedStrings("rt-deployment", total),
		Environments:      explainBoundedStrings("rt-env", total),
		CatalogEntityRefs: explainBoundedStrings("rt-entity", total),
		CatalogOwnerRefs:  explainBoundedStrings("rt-owner", total),
	}
	finding.Provenance = &packet.Provenance{
		AdvisoryRetraction: &packet.AdvisoryRetraction{ReasonCode: "withdrawn", ReplacedBy: explainBoundedStrings("CVE-R", total)},
	}
	for i := 0; i < total; i++ {
		finding.Remediation.PatchedVersionBranches = append(finding.Remediation.PatchedVersionBranches,
			packet.FixedVersionBranch{Version: fmt.Sprintf("1.%d.0", i), Source: "ghsa"})
		finding.Provenance.AdvisorySources = append(finding.Provenance.AdvisorySources,
			packet.AdvisorySource{Source: fmt.Sprintf("src-%04d", i), ReplacedBy: explainBoundedStrings("CVE", total)})
		finding.Provenance.AlternateSeverities = append(finding.Provenance.AlternateSeverities,
			packet.AlternateSeverity{Source: fmt.Sprintf("sev-%04d", i)})
		finding.Provenance.FixedVersionBranches = append(finding.Provenance.FixedVersionBranches,
			packet.FixedVersionBranch{Version: fmt.Sprintf("2.%d.0", i), Source: "osv"})
		finding.Provenance.AdvisoryRetraction.Sources = append(finding.Provenance.AdvisoryRetraction.Sources,
			packet.RetractionSource{Source: fmt.Sprintf("ret-%04d", i), ReplacedBy: explainBoundedStrings("CVE-S", total)})
	}
	return finding
}

// TestBuildExplanationCapsEmbeddedFindingLists proves the embedded finding's
// slices, and those of its nested structs, are cut to ExplanationListLimit
// with Truncated set, and that the source row is never mutated.
func TestBuildExplanationCapsEmbeddedFindingLists(t *testing.T) {
	t.Parallel()

	total := ExplanationListLimit + 25
	row := ExplanationRow{Finding: explainOversizedFinding(total)}
	got := BuildExplanation(packet.ExplanationFilter{FindingID: "finding-1"}, row, packet.ReadinessEnvelope{})

	if !got.Truncated {
		t.Fatal("Truncated = false, want true when finding lists exceed the cap")
	}
	f := got.Finding
	p := f.Provenance
	lists := map[string]int{
		"finding.evidence_fact_ids":                       len(f.EvidenceFactIDs),
		"finding.dependency_path":                         len(f.DependencyPath),
		"finding.missing_evidence":                        len(f.MissingEvidence),
		"finding.workload_ids":                            len(f.WorkloadIDs),
		"finding.deployment_ids":                          len(f.DeploymentIDs),
		"finding.service_ids":                             len(f.ServiceIDs),
		"finding.environments":                            len(f.Environments),
		"finding.catalog_entity_refs":                     len(f.CatalogEntityRefs),
		"finding.catalog_owner_refs":                      len(f.CatalogOwnerRefs),
		"finding.cloud_runtime_resource_refs":             len(f.CloudRuntimeResourceRefs),
		"finding.evidence_path":                           len(f.EvidencePath),
		"finding.priority_reason_codes":                   len(f.PriorityReasonCodes),
		"finding.remediation.patched_version_branches":    len(f.Remediation.PatchedVersionBranches),
		"finding.remediation.missing_evidence":            len(f.Remediation.MissingEvidence),
		"finding.reachability.missing_evidence":           len(f.Reachability.MissingEvidence),
		"finding.runtime_context.workload_ids":            len(f.RuntimeContext.WorkloadIDs),
		"finding.runtime_context.service_ids":             len(f.RuntimeContext.ServiceIDs),
		"finding.runtime_context.deployment_ids":          len(f.RuntimeContext.DeploymentIDs),
		"finding.runtime_context.environments":            len(f.RuntimeContext.Environments),
		"finding.runtime_context.catalog_entity_refs":     len(f.RuntimeContext.CatalogEntityRefs),
		"finding.runtime_context.catalog_owner_refs":      len(f.RuntimeContext.CatalogOwnerRefs),
		"finding.provenance.advisory_sources":             len(p.AdvisorySources),
		"finding.provenance.advisory_sources.replaced_by": len(p.AdvisorySources[0].ReplacedBy),
		"finding.provenance.alternate_severities":         len(p.AlternateSeverities),
		"finding.provenance.fixed_version_branches":       len(p.FixedVersionBranches),
		"finding.provenance.retraction.replaced_by":       len(p.AdvisoryRetraction.ReplacedBy),
		"finding.provenance.retraction.sources":           len(p.AdvisoryRetraction.Sources),
		"finding.provenance.retraction.sources.replaced":  len(p.AdvisoryRetraction.Sources[0].ReplacedBy),
	}
	for name, n := range lists {
		if n > ExplanationListLimit {
			t.Errorf("%s len = %d, want <= %d", name, n, ExplanationListLimit)
		}
	}
	src := row.Finding
	if len(src.EvidenceFactIDs) != total || len(src.Remediation.MissingEvidence) != total ||
		len(src.Provenance.AdvisorySources) != total || len(src.Provenance.AdvisorySources[0].ReplacedBy) != total ||
		len(src.Provenance.AdvisoryRetraction.Sources[0].ReplacedBy) != total ||
		len(src.RuntimeContext.WorkloadIDs) != total || len(src.Reachability.MissingEvidence) != total {
		t.Error("BuildExplanation mutated the source row's finding lists")
	}
	if f.Provenance == src.Provenance || f.Remediation == src.Remediation ||
		f.RuntimeContext == src.RuntimeContext || f.Reachability == src.Reachability {
		t.Error("explained finding shares a nested pointer with the source row")
	}
}
