// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudruntime

import (
	"cmp"
	"fmt"
	"slices"
	"sort"
	"strings"

	clouddrift "github.com/eshu-hq/eshu/go/internal/contract/drift/cloud"
	"github.com/eshu-hq/eshu/go/internal/correlation/model"
	"github.com/eshu-hq/eshu/go/internal/correlation/rules"
)

const (
	// EvidenceTypeCloudResourceARN marks the ARN atom required by the AWS
	// cloud-runtime drift rule pack.
	EvidenceTypeCloudResourceARN = "aws_cloud_resource_arn"
	// EvidenceTypeCloudResource marks the AWS-observed resource side.
	EvidenceTypeCloudResource = "aws_cloud_resource"
	// EvidenceTypeStateResource marks the Terraform-state side.
	EvidenceTypeStateResource = "terraform_state_resource"
	// EvidenceTypeConfigResource marks the Terraform-config side.
	EvidenceTypeConfigResource = "terraform_config_resource"
	// EvidenceTypeFindingKind marks the classifier output atom.
	EvidenceTypeFindingKind = "aws_cloud_runtime_finding_kind"
	// EvidenceTypeRawTag marks raw AWS tag evidence for DSL normalization.
	EvidenceTypeRawTag = "aws_raw_tag"
	// EvidenceTypeManagementStatus marks the query-facing management status
	// derived from deterministic evidence matching.
	EvidenceTypeManagementStatus = "iac_management_status"
	// EvidenceTypeCoverageGap marks missing collector coverage or permissions
	// that prevent ownership proof.
	EvidenceTypeCoverageGap = "collector_coverage_gap"
	// EvidenceTypeAmbiguousManagement marks conflicting deterministic ownership
	// evidence for one stable cloud identity.
	EvidenceTypeAmbiguousManagement = "ambiguous_management_conflict"
	// EvidenceTypeWarningFlag carries reducer warning flags for the read model.
	EvidenceTypeWarningFlag = "iac_management_warning"
	// EvidenceTypeDeclaredValue marks one Terraform-declared comparable value
	// atom emitted for an image_version_drift finding (#5453). The atom Key
	// is "declared_<attribute>" (e.g. "declared_ami").
	EvidenceTypeDeclaredValue = "declared_attribute_value"
	// EvidenceTypeObservedValue marks one AWS-observed comparable value atom
	// emitted for an image_version_drift finding (#5453). The atom Key is
	// "observed_<attribute>" (e.g. "observed_ami").
	EvidenceTypeObservedValue = "observed_attribute_value"
)

const (
	evidenceKeyARN         = "arn"
	evidenceKeyAddress     = "resource_address"
	evidenceKeyFindingKind = "finding_kind"
	evidenceKeyStatus      = "management_status"
	driftSourceSystem      = "reducer/aws_cloud_runtime_drift"
	driftConfidence        = 1.0
)

// AddressedRow aliases the Layer 0 addressed cloud-runtime drift row.
type AddressedRow = clouddrift.AddressedRow

// BuildCandidates produces one candidate per AWS runtime finding, keyed by
// canonical ARN. Rows where cloud, state, and config converge produce no
// candidate because there is no runtime drift to admit.
func BuildCandidates(rows []AddressedRow, scopeID string) []model.Candidate {
	if len(rows) == 0 {
		return nil
	}

	ordered := slices.Clone(rows)
	slices.SortFunc(ordered, func(a, b AddressedRow) int {
		return cmp.Compare(rowARN(a), rowARN(b))
	})

	candidates := make([]model.Candidate, 0, len(ordered))
	for _, row := range ordered {
		arn := rowARN(row)
		if arn == "" {
			continue
		}
		kind := row.FindingKind
		if kind == "" {
			kind = Classify(row.Cloud, row.State, row.Config)
		}
		if kind == "" {
			continue
		}
		candidates = append(candidates, buildOneCandidate(row, arn, kind, scopeID))
	}
	return candidates
}

func buildOneCandidate(row AddressedRow, arn string, kind FindingKind, scopeID string) model.Candidate {
	candidateID := fmt.Sprintf("aws_cloud_runtime_drift:%s:%s", arn, kind)
	evidence := []model.EvidenceAtom{
		{
			ID:           candidateID + "/arn",
			SourceSystem: driftSourceSystem,
			EvidenceType: EvidenceTypeCloudResourceARN,
			ScopeID:      scopeFor(row.Cloud, scopeID),
			Key:          evidenceKeyARN,
			Value:        arn,
			Confidence:   driftConfidence,
		},
		{
			ID:           candidateID + "/cloud_resource_uid",
			SourceSystem: driftSourceSystem,
			EvidenceType: rules.MultiCloudRuntimeDriftEvidenceType,
			ScopeID:      scopeFor(row.Cloud, scopeID),
			Key:          rules.MultiCloudRuntimeDriftEvidenceType,
			Value:        arn,
			Confidence:   driftConfidence,
		},
		{
			ID:           candidateID + "/finding_kind",
			SourceSystem: driftSourceSystem,
			EvidenceType: EvidenceTypeFindingKind,
			ScopeID:      scopeFor(row.Cloud, scopeID),
			Key:          evidenceKeyFindingKind,
			Value:        string(kind),
			Confidence:   driftConfidence,
		},
	}
	evidence = appendResourceEvidence(evidence, candidateID, "/cloud", row.Cloud, EvidenceTypeCloudResource, scopeID)
	evidence = appendResourceEvidence(evidence, candidateID, "/state", row.State, EvidenceTypeStateResource, scopeID)
	evidence = appendResourceEvidence(evidence, candidateID, "/config", row.Config, EvidenceTypeConfigResource, scopeID)
	evidence = appendRawTagEvidence(evidence, candidateID, row.Cloud, scopeID)
	evidence = appendManagementEvidence(evidence, candidateID, row, kind, scopeID)
	// One comparison feeds both value-evidence appenders. They previously
	// classified independently, which was two runs of the same deterministic
	// function per candidate and left open the possibility of the drift atoms
	// and the coverage-gap atoms describing different comparisons.
	comparison := ClassifyValueComparison(row.Cloud, row.State)
	evidence = appendValueDriftEvidence(evidence, candidateID, comparison, row.Cloud, row.State, scopeID)
	evidence = appendValueComparisonGapEvidence(evidence, candidateID, kind, comparison, row.State, scopeID)

	return model.Candidate{
		ID:             candidateID,
		Kind:           rules.AWSCloudRuntimeDriftPackName,
		CorrelationKey: arn,
		Confidence:     driftConfidence,
		State:          model.CandidateStateProvisional,
		Evidence:       evidence,
	}
}

func appendManagementEvidence(
	evidence []model.EvidenceAtom,
	candidateID string,
	row AddressedRow,
	kind FindingKind,
	fallbackScopeID string,
) []model.EvidenceAtom {
	status := strings.TrimSpace(row.ManagementStatus)
	if status == "" {
		status = managementStatusForFinding(kind)
	}
	if status != "" {
		evidence = append(evidence, model.EvidenceAtom{
			ID:           candidateID + "/management_status",
			SourceSystem: driftSourceSystem,
			EvidenceType: EvidenceTypeManagementStatus,
			ScopeID:      scopeFor(row.Cloud, fallbackScopeID),
			Key:          evidenceKeyStatus,
			Value:        status,
			Confidence:   driftConfidence,
		})
	}

	for _, missing := range sortedNonEmpty(row.MissingEvidence) {
		evidenceType := "missing_evidence"
		if status == ManagementStatusUnknown {
			evidenceType = EvidenceTypeCoverageGap
		}
		evidence = append(evidence, model.EvidenceAtom{
			ID:           candidateID + "/missing/" + missing,
			SourceSystem: driftSourceSystem,
			EvidenceType: evidenceType,
			ScopeID:      scopeFor(row.Cloud, fallbackScopeID),
			Key:          "missing_evidence",
			Value:        missing,
			Confidence:   driftConfidence,
		})
	}

	for _, warning := range sortedNonEmpty(row.WarningFlags) {
		evidenceType := EvidenceTypeWarningFlag
		if status == ManagementStatusAmbiguous {
			evidenceType = EvidenceTypeAmbiguousManagement
		}
		evidence = append(evidence, model.EvidenceAtom{
			ID:           candidateID + "/warning/" + warning,
			SourceSystem: driftSourceSystem,
			EvidenceType: evidenceType,
			ScopeID:      scopeFor(row.Cloud, fallbackScopeID),
			Key:          "warning_flag",
			Value:        warning,
			Confidence:   driftConfidence,
		})
	}
	return evidence
}

func appendResourceEvidence(
	evidence []model.EvidenceAtom,
	candidateID string,
	suffix string,
	row *ResourceRow,
	evidenceType string,
	fallbackScopeID string,
) []model.EvidenceAtom {
	if row == nil {
		return evidence
	}
	key, value := evidenceKeyARN, strings.TrimSpace(row.ARN)
	if value == "" && strings.TrimSpace(row.Address) != "" {
		key, value = evidenceKeyAddress, strings.TrimSpace(row.Address)
	}
	if value == "" {
		return evidence
	}
	return append(evidence, model.EvidenceAtom{
		ID:           candidateID + suffix,
		SourceSystem: driftSourceSystem,
		EvidenceType: evidenceType,
		ScopeID:      scopeFor(row, fallbackScopeID),
		Key:          key,
		Value:        value,
		Confidence:   driftConfidence,
	})
}

// appendValueDriftEvidence emits one declared_<attr>/observed_<attr>
// evidence-atom pair per attribute the comparison found to differ between
// cloud and state. It is the sole producer of value-drift evidence atoms and
// reads the same ValueComparison Classify used to pick the finding kind, so
// the emitted evidence can never disagree with the candidate's own
// finding_kind atom. Safe to call for every finding kind: Drifted is empty
// whenever cloud or state is nil (orphaned and unmanaged findings), so it
// never emits an atom for those cases.
func appendValueDriftEvidence(
	evidence []model.EvidenceAtom,
	candidateID string,
	comparison ValueComparison,
	cloud, state *ResourceRow,
	fallbackScopeID string,
) []model.EvidenceAtom {
	for _, attr := range comparison.Drifted {
		evidence = append(
			evidence,
			model.EvidenceAtom{
				ID:           candidateID + "/declared/" + attr.Key,
				SourceSystem: driftSourceSystem,
				EvidenceType: EvidenceTypeDeclaredValue,
				ScopeID:      scopeFor(state, fallbackScopeID),
				Key:          "declared_" + attr.Key,
				Value:        attr.Declared,
				Confidence:   driftConfidence,
			},
			model.EvidenceAtom{
				ID:           candidateID + "/observed/" + attr.Key,
				SourceSystem: driftSourceSystem,
				EvidenceType: EvidenceTypeObservedValue,
				ScopeID:      scopeFor(cloud, fallbackScopeID),
				Key:          "observed_" + attr.Key,
				Value:        attr.Observed,
				Confidence:   driftConfidence,
			},
		)
	}
	return evidence
}

// appendValueComparisonGapEvidence names the comparable attributes that could
// NOT be compared, for a value_comparison_inconclusive finding only (#5837).
//
// Without it the finding says "I could not compare" and nothing else, which is
// not actionable: the operator cannot tell an unreadable ECS
// container_definitions from a redacted aws_instance ami. The atoms use the
// same "missing_evidence" key the loader's own coverage atoms use, so they land
// in the payload's missing_evidence list and reach every read surface without a
// new field. Values are prefixed to keep them distinguishable from the
// existence-axis values (terraform_state_resource, terraform_config_resource).
//
// An image_version_drift finding names a NARROWER set: the comparables that
// were UNREADABLE on this pass, not every one that went uncompared (#5861).
// Such a finding now reaches a verdict on partial evidence -- one attribute
// proved drift while another could not be read -- and an operator reading it
// has to know the pass was partial to judge whether the drift is the whole
// story. Merely absent comparables stay silent there: a zip-packaged Lambda has
// no image_uri by design, so naming one on its version drift would send every
// zip function's finding chasing collector coverage that is working correctly.
//
// It emits nothing for any other finding kind: an existence finding's missing
// evidence is the missing LAYER, not a comparable attribute.
//
// The kind-to-attribute rule itself lives in ValueComparisonGapAttributes,
// because the provider-neutral multicloud route builds its own candidates and
// has to make the same promise. Two copies of the switch would let the AWS and
// multi-cloud read models disagree about what a finding names.
func appendValueComparisonGapEvidence(
	evidence []model.EvidenceAtom,
	candidateID string,
	kind FindingKind,
	comparison ValueComparison,
	state *ResourceRow,
	fallbackScopeID string,
) []model.EvidenceAtom {
	for _, attr := range ValueComparisonGapAttributes(kind, comparison) {
		evidence = append(evidence, model.EvidenceAtom{
			ID:           candidateID + "/uncomparable/" + attr,
			SourceSystem: driftSourceSystem,
			EvidenceType: EvidenceTypeCoverageGap,
			ScopeID:      scopeFor(state, fallbackScopeID),
			Key:          "missing_evidence",
			Value:        "comparable_attribute:" + attr,
			Confidence:   driftConfidence,
		})
	}
	return evidence
}

// ValueComparisonGapAttributes returns the comparable attributes a finding of
// this kind must name in its missing_evidence, in allowlist order. It is the
// single authority on that rule, shared by the AWS candidate builder and the
// provider-neutral multicloud one so the two read models cannot promise
// different things.
//
// The two kinds name different sets, and the difference is the point:
//
//   - value_comparison_inconclusive names EVERY uncompared comparable. The
//     finding says only "I could not decide", so without the names an operator
//     cannot tell an unreadable ECS container_definitions from a redacted
//     aws_instance ami.
//   - image_version_drift names only the UNREADABLE ones. It already carries a
//     declared_/observed_ pair for what it proved; what it must add is that the
//     pass was partial. Naming merely absent comparables here would put a
//     coverage gap on every zip-packaged Lambda that drifts on version, sending
//     operators after collector coverage that is working correctly (#5861).
//
// Returns nil for every other kind: an existence finding's missing evidence is
// the missing LAYER, not a comparable attribute.
func ValueComparisonGapAttributes(kind FindingKind, comparison ValueComparison) []string {
	switch kind {
	case FindingKindValueComparisonInconclusive:
		return comparison.Uncomparable
	case FindingKindImageVersionDrift:
		return comparison.Degraded
	default:
		return nil
	}
}

func appendRawTagEvidence(
	evidence []model.EvidenceAtom,
	candidateID string,
	row *ResourceRow,
	fallbackScopeID string,
) []model.EvidenceAtom {
	if row == nil || len(row.Tags) == 0 {
		return evidence
	}
	keys := make([]string, 0, len(row.Tags))
	for key := range row.Tags {
		if strings.TrimSpace(key) != "" {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	for _, key := range keys {
		evidence = append(evidence, model.EvidenceAtom{
			ID:           candidateID + "/tag/" + key,
			SourceSystem: driftSourceSystem,
			EvidenceType: EvidenceTypeRawTag,
			ScopeID:      scopeFor(row, fallbackScopeID),
			Key:          "tag:" + key,
			Value:        row.Tags[key],
			Confidence:   driftConfidence,
		})
	}
	return evidence
}

func rowARN(row AddressedRow) string {
	if arn := strings.TrimSpace(row.ARN); arn != "" {
		return arn
	}
	for _, resource := range []*ResourceRow{row.Cloud, row.State, row.Config} {
		if resource == nil {
			continue
		}
		if arn := strings.TrimSpace(resource.ARN); arn != "" {
			return arn
		}
	}
	return ""
}

func scopeFor(row *ResourceRow, fallback string) string {
	if row != nil {
		if scopeID := strings.TrimSpace(row.ScopeID); scopeID != "" {
			return scopeID
		}
	}
	return strings.TrimSpace(fallback)
}

func managementStatusForFinding(kind FindingKind) string {
	switch kind {
	case FindingKindOrphanedCloudResource:
		return ManagementStatusCloudOnly
	case FindingKindUnmanagedCloudResource:
		return ManagementStatusTerraformStateOnly
	case FindingKindUnknownCloudResource:
		return ManagementStatusUnknown
	case FindingKindAmbiguousCloudResource:
		return ManagementStatusAmbiguous
	case FindingKindValueComparisonInconclusive:
		// Ownership is PROVEN here (cloud, state, and config all matched), so
		// this is not an ownership verdict -- it is the coverage verdict, and
		// unknown_management is the vocabulary's only honest answer for "the
		// evidence needed to decide was not collectable". It also routes the
		// finding to the right operator action: expand_collector_coverage_or_permissions
		// is exactly what a redacted declared attribute or an unobserved cloud
		// attribute needs (#5837).
		return ManagementStatusUnknown
	default:
		return ""
	}
}

func sortedNonEmpty(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	out := make([]string, 0, len(values))
	seen := map[string]struct{}{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}
