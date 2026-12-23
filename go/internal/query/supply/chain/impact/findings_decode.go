// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
)

// DecodeFindingRow decodes one reducer_supply_chain_impact_finding
// fact payload (findings_queries.go's
// FindingFactKind) into the query-side row shape.
//
// The reducer writer now emits a governed factschema payload for #4810/W1h.
// This query-side decoder remains the W2 consumer seam: it preserves the
// existing row projection until the Postgres selection and explanation paths can
// hydrate through sdk/go/factschema without changing filter/index behavior.
func DecodeFindingRow(
	factID string,
	sourceConfidence string,
	payloadBytes []byte,
) (FindingRow, error) {
	payload, err := payloadstore.UnmarshalFactPayload(payloadBytes)
	if err != nil {
		return FindingRow{}, fmt.Errorf("decode supply chain impact finding: %w", err)
	}
	row := FindingRow{
		FindingID:           factID,
		CVEID:               querycontract.StringVal(payload, "cve_id"),
		AdvisoryID:          querycontract.StringVal(payload, "advisory_id"),
		PackageID:           querycontract.StringVal(payload, "package_id"),
		Ecosystem:           querycontract.StringVal(payload, "ecosystem"),
		PackageName:         querycontract.StringVal(payload, "package_name"),
		PURL:                querycontract.StringVal(payload, "purl"),
		ProductCriteria:     querycontract.StringVal(payload, "product_criteria"),
		MatchCriteriaID:     querycontract.StringVal(payload, "match_criteria_id"),
		ObservedVersion:     querycontract.StringVal(payload, "observed_version"),
		RequestedRange:      querycontract.StringVal(payload, "requested_range"),
		FixedVersion:        querycontract.StringVal(payload, "fixed_version"),
		VulnerableRange:     querycontract.StringVal(payload, "vulnerable_range"),
		MatchReason:         querycontract.StringVal(payload, "match_reason"),
		Status:              querycontract.StringVal(payload, "impact_status"),
		Confidence:          querycontract.StringVal(payload, "confidence"),
		CVSSScore:           querycontract.FloatVal(payload, "cvss_score"),
		AdvisoryPublishedAt: querycontract.StringVal(payload, "advisory_published_at"),
		AdvisoryUpdatedAt:   querycontract.StringVal(payload, "advisory_updated_at"),
		EPSSProbability:     querycontract.StringVal(payload, "epss_probability"),
		EPSSPercentile:      querycontract.StringVal(payload, "epss_percentile"),
		KnownExploited:      querycontract.BoolVal(payload, "known_exploited"),
		PriorityReason:      querycontract.StringVal(payload, "priority_reason"),
		PriorityScore:       int(querycontract.FloatVal(payload, "priority_score")),
		PriorityBucket:      querycontract.StringVal(payload, "priority_bucket"),
		PriorityReasonCodes: querycontract.StringSliceVal(payload, "priority_reason_codes"),
		PriorityContributions: decodeSupplyChainImpactPriorityContributions(
			payload["priority_contributions"],
		),
		ExploitedTier:            querycontract.StringVal(payload, "exploited_tier"),
		RuntimeReachability:      querycontract.StringVal(payload, "runtime_reachability"),
		Reachability:             decodeSupplyChainReachability(payload),
		RepositoryID:             querycontract.StringVal(payload, "repository_id"),
		SubjectDigest:            querycontract.StringVal(payload, "subject_digest"),
		ImageRef:                 querycontract.StringVal(payload, "image_ref"),
		DependencyScope:          querycontract.StringVal(payload, "dependency_scope"),
		WorkloadIDs:              querycontract.StringSliceVal(payload, "workload_ids"),
		DeploymentIDs:            querycontract.StringSliceVal(payload, "deployment_ids"),
		ServiceIDs:               querycontract.StringSliceVal(payload, "service_ids"),
		Environments:             querycontract.StringSliceVal(payload, "environments"),
		EnvironmentEvidence:      stringMapVal(payload, "environment_evidence"),
		CIDeclaredArtifactDigest: querycontract.StringVal(payload, "ci_declared_artifact_digest"),
		CIDeclaredImageRef:       querycontract.StringVal(payload, "ci_declared_image_ref"),
		CatalogEntityRefs:        querycontract.StringSliceVal(payload, "catalog_entity_refs"),
		CatalogOwnerRefs:         querycontract.StringSliceVal(payload, "catalog_owner_refs"),
		DependencyPath:           querycontract.StringSliceVal(payload, "dependency_path"),
		DependencyDepth:          int(querycontract.FloatVal(payload, "dependency_depth")),
		DirectDependency:         boolPointerVal(payload, "direct_dependency"),
		MissingEvidence:          querycontract.StringSliceVal(payload, "missing_evidence"),
		EvidencePath:             querycontract.StringSliceVal(payload, "evidence_path"),
		EvidenceFactIDs:          querycontract.StringSliceVal(payload, "evidence_fact_ids"),
		SourceFreshness:          "active",
		SourceConfidence:         sourceConfidence,
		Provenance:               decodeSupplyChainImpactProvenance(payload),
		DetectionProfile:         querycontract.StringVal(payload, "detection_profile"),
		Suppression:              decodeSupplyChainSuppressionDecision(payload),
		Remediation:              DecodeRemediation(payload),
		SubjectKind:              firstNonEmptyString(querycontract.StringVal(payload, "subject_kind"), decodeProvenanceString(payload, "subject_kind")),
		SubjectID:                firstNonEmptyString(querycontract.StringVal(payload, "subject_id"), decodeProvenanceString(payload, "subject_id")),
		HostInstanceID:           firstNonEmptyString(querycontract.StringVal(payload, "host_instance_id"), decodeProvenanceString(payload, "host_instance_id")),
		EOLRisk:                  decodeSupplyChainEOLRisk(payload),
	}
	if row.DetectionProfile == "" {
		row.DetectionProfile = inferLegacyDetectionProfile(row.Status, row.ObservedVersion, row.MatchReason)
	}
	return row, nil
}

func decodeSupplyChainReachability(payload map[string]any) *packet.ReachabilityResult {
	raw, ok := payload["reachability"].(map[string]any)
	if !ok {
		return nil
	}
	state := querycontract.StringVal(raw, "state")
	if state == "" {
		return nil
	}
	return &packet.ReachabilityResult{
		State:            state,
		Confidence:       querycontract.StringVal(raw, "confidence"),
		Source:           querycontract.StringVal(raw, "source"),
		Evidence:         querycontract.StringVal(raw, "evidence"),
		Reason:           querycontract.StringVal(raw, "reason"),
		LanguageMaturity: querycontract.StringVal(raw, "language_maturity"),
		MissingEvidence:  querycontract.StringSliceVal(raw, "missing_evidence"),
		ScanLevel:        querycontract.StringVal(raw, "scan_level"),
		ScanMode:         querycontract.StringVal(raw, "scan_mode"),
		ScannerVersion:   querycontract.StringVal(raw, "scanner_version"),
		TraceCount:       intPointerVal(raw, "trace_count"),
	}
}

// intPointerVal decodes an optional JSON number (float64 after a decode
// round trip, or a Go int in an in-memory map) into a nil-when-absent
// *int, so a reported 0 stays distinct from a missing key.
func intPointerVal(raw map[string]any, key string) *int {
	switch v := raw[key].(type) {
	case float64:
		n := int(v)
		return &n
	case int:
		n := v
		return &n
	case int64:
		n := int(v)
		return &n
	default:
		return nil
	}
}

// inferLegacyDetectionProfile classifies pre-profile findings written before
// the reducer tagged detection_profile using the same rule the reducer applies
// live. Range-only, derived, product-only, malformed, and missing-version rows
// still land in comprehensive.
func inferLegacyDetectionProfile(impactStatus string, observedVersion string, matchReason string) string {
	switch impactStatus {
	case "affected_exact", "not_affected_known_fixed":
	default:
		return ProfileComprehensive
	}
	if strings.TrimSpace(observedVersion) == "" {
		return ProfileComprehensive
	}
	switch matchReason {
	case "npm_semver_affected_range",
		"npm_semver_known_fixed",
		"nuget_semver_affected_range",
		"nuget_semver_known_fixed",
		"cargo_semver_affected_range",
		"cargo_semver_known_fixed",
		"hex_semver_affected_range",
		"hex_semver_known_fixed",
		"maven_range_match",
		"maven_known_fixed",
		"swift_semver_affected_range",
		"swift_semver_known_fixed":
		return ProfilePrecise
	default:
		return ProfileComprehensive
	}
}

func decodeSupplyChainSuppressionDecision(payload map[string]any) *packet.SuppressionDecisionRow {
	raw, ok := payload["suppression"].(map[string]any)
	if !ok || len(raw) == 0 {
		state := querycontract.StringVal(payload, "suppression_state")
		if state == "" {
			return nil
		}
		return &packet.SuppressionDecisionRow{State: state}
	}
	row := packet.SuppressionDecisionRow{
		State:          querycontract.StringVal(raw, "state"),
		SuppressionID:  querycontract.StringVal(raw, "suppression_id"),
		Source:         querycontract.StringVal(raw, "source"),
		Justification:  querycontract.StringVal(raw, "justification"),
		Author:         querycontract.StringVal(raw, "author"),
		AuthoredAt:     querycontract.StringVal(raw, "authored_at"),
		ExpiresAt:      querycontract.StringVal(raw, "expires_at"),
		Reason:         querycontract.StringVal(raw, "reason"),
		EvidenceRef:    querycontract.StringVal(raw, "evidence_ref"),
		VEXDocumentID:  querycontract.StringVal(raw, "vex_document_id"),
		VEXStatementID: querycontract.StringVal(raw, "vex_statement_id"),
		MatchedID:      querycontract.StringVal(raw, "matched_id"),
		MatchedField:   querycontract.StringVal(raw, "matched_field"),
		MatchedVia:     querycontract.StringVal(raw, "matched_via"),
	}
	if row.State == "" {
		row.State = querycontract.StringVal(payload, "suppression_state")
	}
	if row.State == "" {
		return nil
	}
	return &row
}

func decodeSupplyChainImpactProvenance(payload map[string]any) *packet.Provenance {
	raw, ok := payload["provenance"].(map[string]any)
	if !ok || len(raw) == 0 {
		return nil
	}
	provenance := packet.Provenance{
		SelectedSeveritySource:      querycontract.StringVal(raw, "selected_severity_source"),
		SelectedSeverityScore:       querycontract.FloatVal(raw, "selected_severity_score"),
		SelectedSeverityScoreSource: querycontract.StringVal(raw, "selected_severity_score_source"),
		SelectedSeverityVector:      querycontract.StringVal(raw, "selected_severity_vector"),
		SelectedSeverityLabel:       querycontract.StringVal(raw, "selected_severity_label"),
		SelectedFixedVersionSource:  querycontract.StringVal(raw, "selected_fixed_version_source"),
		SelectedRangeSource:         querycontract.StringVal(raw, "selected_range_source"),
		SelectedEPSSScoreDate:       querycontract.StringVal(raw, "selected_epss_score_date"),
		SelectedEPSSModelVersion:    querycontract.StringVal(raw, "selected_epss_model_version"),
	}
	provenance.AlternateSeverities = decodeAlternateSeverities(raw["alternate_severities"])
	provenance.FixedVersionBranches = decodeFixedVersionBranches(raw["fixed_version_branches"])
	provenance.AdvisorySources = decodeAdvisorySources(raw["advisory_sources"])
	provenance.AdvisoryRetraction = decodeAdvisoryRetraction(raw["advisory_retraction"])
	if provenance.IsEmpty() {
		return nil
	}
	return &provenance
}

func decodeAlternateSeverities(raw any) []packet.AlternateSeverity {
	items, ok := raw.([]any)
	if !ok || len(items) == 0 {
		return nil
	}
	out := make([]packet.AlternateSeverity, 0, len(items))
	for _, item := range items {
		row, ok := item.(map[string]any)
		if !ok {
			continue
		}
		out = append(out, packet.AlternateSeverity{
			Source:      querycontract.StringVal(row, "source"),
			Score:       querycontract.FloatVal(row, "score"),
			ScoreSource: querycontract.StringVal(row, "score_source"),
			Vector:      querycontract.StringVal(row, "vector"),
			Label:       querycontract.StringVal(row, "label"),
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func decodeFixedVersionBranches(raw any) []packet.FixedVersionBranch {
	items, ok := raw.([]any)
	if !ok || len(items) == 0 {
		return nil
	}
	out := make([]packet.FixedVersionBranch, 0, len(items))
	for _, item := range items {
		row, ok := item.(map[string]any)
		if !ok {
			continue
		}
		out = append(out, packet.FixedVersionBranch{
			Version: querycontract.StringVal(row, "version"),
			Source:  querycontract.StringVal(row, "source"),
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func decodeAdvisorySources(raw any) []packet.AdvisorySource {
	items, ok := raw.([]any)
	if !ok || len(items) == 0 {
		return nil
	}
	out := make([]packet.AdvisorySource, 0, len(items))
	for _, item := range items {
		row, ok := item.(map[string]any)
		if !ok {
			continue
		}
		out = append(out, packet.AdvisorySource{
			Source:          querycontract.StringVal(row, "source"),
			AdvisoryID:      querycontract.StringVal(row, "advisory_id"),
			SourceUpdatedAt: querycontract.StringVal(row, "source_updated_at"),
			WithdrawnAt:     querycontract.StringVal(row, "withdrawn_at"),
			Status:          querycontract.StringVal(row, "status"),
			ReplacedBy:      querycontract.StringSliceVal(row, "replaced_by"),
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func decodeAdvisoryRetraction(raw any) *packet.AdvisoryRetraction {
	row, ok := raw.(map[string]any)
	if !ok || len(row) == 0 {
		return nil
	}
	retraction := packet.AdvisoryRetraction{
		ReasonCode: querycontract.StringVal(row, "reason_code"),
		Reason:     querycontract.StringVal(row, "reason"),
		ReplacedBy: querycontract.StringSliceVal(row, "replaced_by"),
	}
	if items, ok := row["sources"].([]any); ok {
		for _, item := range items {
			source, ok := item.(map[string]any)
			if !ok {
				continue
			}
			retraction.Sources = append(retraction.Sources, packet.RetractionSource{
				Source:      querycontract.StringVal(source, "source"),
				AdvisoryID:  querycontract.StringVal(source, "advisory_id"),
				ReasonCode:  querycontract.StringVal(source, "reason_code"),
				Status:      querycontract.StringVal(source, "status"),
				WithdrawnAt: querycontract.StringVal(source, "withdrawn_at"),
				ReplacedBy:  querycontract.StringSliceVal(source, "replaced_by"),
			})
		}
	}
	return &retraction
}

func decodeProvenanceString(payload map[string]any, key string) string {
	prov, ok := payload["provenance"].(map[string]any)
	if !ok {
		return ""
	}
	return querycontract.StringVal(prov, key)
}

func decodeSupplyChainEOLRisk(payload map[string]any) *packet.EOLRisk {
	var raw map[string]any
	if top, ok := payload["eol_risk"].(map[string]any); ok && len(top) > 0 {
		raw = top
	} else if prov, ok := payload["provenance"].(map[string]any); ok {
		if nested, ok := prov["eol_risk"].(map[string]any); ok && len(nested) > 0 {
			raw = nested
		}
	}
	if len(raw) == 0 {
		return nil
	}
	status := querycontract.StringVal(raw, "status")
	if status == "" {
		return nil
	}
	return &packet.EOLRisk{
		Status:            status,
		Cycle:             querycontract.StringVal(raw, "cycle"),
		EOLDate:           querycontract.StringVal(raw, "eol_date"),
		SupportDate:       querycontract.StringVal(raw, "support_date"),
		MaintenanceStatus: querycontract.StringVal(raw, "maintenance_status"),
		Product:           querycontract.StringVal(raw, "product"),
		Vendor:            querycontract.StringVal(raw, "vendor"),
		Reason:            querycontract.StringVal(raw, "reason"),
		SnapshotDate:      querycontract.StringVal(raw, "snapshot_date"),
		SnapshotAgeDays:   int(querycontract.FloatVal(raw, "snapshot_age_days")),
		Stale:             querycontract.BoolVal(raw, "stale"),
	}
}
