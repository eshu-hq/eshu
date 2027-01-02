// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudruntime

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/correlation/model"
	"github.com/eshu-hq/eshu/go/internal/correlation/rules"
)

// UnmarshalJSON parses a LaunchTemplateVersion while treating an empty or
// whitespace-only ami_creation_date string as nil rather than a parse error.
func (v *LaunchTemplateVersion) UnmarshalJSON(data []byte) error {
	type wire struct {
		VersionNumber       int64           `json:"version_number"`
		RawVersion          string          `json:"raw_version,omitempty"`
		AMIID               string          `json:"ami_id"`
		AMICreationDate     json.RawMessage `json:"ami_creation_date,omitempty"`
		AMICriticalCVECount *int            `json:"ami_critical_cve_count,omitempty"`
	}
	var w wire
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	var createdAt *time.Time
	rawDate := strings.TrimSpace(string(w.AMICreationDate))
	if rawDate != "" && rawDate != "null" && rawDate != `""` {
		var s string
		if err := json.Unmarshal(w.AMICreationDate, &s); err != nil {
			return err
		}
		s = strings.TrimSpace(s)
		if s != "" {
			parsed, err := time.Parse(time.RFC3339, s)
			if err != nil {
				return err
			}
			createdAt = &parsed
		}
	}
	v.VersionNumber = w.VersionNumber
	v.RawVersion = w.RawVersion
	v.AMIID = w.AMIID
	v.AMICreationDate = createdAt
	v.AMICriticalCVECount = w.AMICriticalCVECount
	return nil
}

func normalizeLaunchTemplateVersions(versions []LaunchTemplateVersion) (map[int64]LaunchTemplateVersion, string) {
	out := make(map[int64]LaunchTemplateVersion, len(versions))
	for _, v := range versions {
		if v.VersionNumber < 0 {
			return nil, "malformed_version_number"
		}
		num := v.VersionNumber
		if raw := strings.TrimSpace(v.RawVersion); raw != "" {
			parsed, ok := parsePositiveVersion(raw)
			if !ok {
				return nil, "malformed_version_number"
			}
			if v.VersionNumber > 0 && v.VersionNumber != parsed {
				return nil, "conflicting_version_metadata"
			}
			num = parsed
		}
		if num <= 0 {
			return nil, "malformed_version_number"
		}
		if v.AMICriticalCVECount != nil && *v.AMICriticalCVECount < 0 {
			return nil, "invalid_negative_cve_count"
		}
		v.VersionNumber = num
		v.AMIID = strings.TrimSpace(v.AMIID)
		if existing, exists := out[num]; exists && !launchTemplateVersionMetadataEqual(existing, v) {
			return nil, "conflicting_version_metadata"
		}
		out[num] = v
	}
	return out, ""
}

func launchTemplateVersionMetadataEqual(a, b LaunchTemplateVersion) bool {
	if a.AMIID != b.AMIID {
		return false
	}
	if !equalTimePtr(a.AMICreationDate, b.AMICreationDate) {
		return false
	}
	return equalIntPtr(a.AMICriticalCVECount, b.AMICriticalCVECount)
}

func equalTimePtr(a, b *time.Time) bool {
	aEmpty := a == nil || a.IsZero()
	bEmpty := b == nil || b.IsZero()
	if aEmpty && bEmpty {
		return true
	}
	if aEmpty || bEmpty {
		return false
	}
	return a.Equal(*b)
}

func equalIntPtr(a, b *int) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func parsePositiveVersion(raw string) (int64, bool) {
	n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

func applyIaCOwnership(finding *AMIRegressionFinding, input LaunchTemplateAMIRegressionInput) {
	if input.OwnershipAmbiguous {
		finding.OwnershipStatus = AMIRegressionOwnershipAmbiguous
		finding.OwnershipAmbiguityReason = strings.TrimSpace(input.OwnershipAmbiguityReason)
		if finding.OwnershipAmbiguityReason == "" {
			finding.OwnershipAmbiguityReason = "ambiguous_iac_ownership"
		}
		return
	}
	candidates := input.IaCOwnershipCandidates
	if len(candidates) == 0 {
		finding.OwnershipStatus = AMIRegressionOwnershipUnlinked
		return
	}
	verified := make(map[string]IaCOwnershipLink)
	unverifiedCount := 0
	for _, cand := range candidates {
		norm := IaCOwnershipLink{
			TerraformStateAddress: strings.TrimSpace(cand.TerraformStateAddress),
			TerraformStateScopeID: strings.TrimSpace(cand.TerraformStateScopeID),
			GitRepoURL:            strings.TrimSpace(cand.GitRepoURL),
			GitRepoID:             strings.TrimSpace(cand.GitRepoID),
			Verified:              cand.Verified,
		}
		if norm.TerraformStateAddress == "" && norm.GitRepoURL == "" && norm.GitRepoID == "" {
			continue
		}
		if !norm.Verified {
			unverifiedCount++
			continue
		}
		key := norm.TerraformStateAddress + "\x00" + norm.TerraformStateScopeID + "\x00" + norm.GitRepoURL + "\x00" + norm.GitRepoID
		verified[key] = norm
	}

	switch {
	case len(verified) == 1:
		for _, link := range verified {
			finding.OwnershipStatus = AMIRegressionOwnershipVerified
			finding.LinkedTerraformState = link.TerraformStateAddress
			finding.LinkedTerraformScopeID = link.TerraformStateScopeID
			finding.LinkedGitRepo = link.GitRepoURL
			finding.LinkedGitRepoID = link.GitRepoID
		}
	case len(verified) > 1:
		finding.OwnershipStatus = AMIRegressionOwnershipAmbiguous
		finding.OwnershipAmbiguityReason = "multiple_iac_ownership_candidates"
	case unverifiedCount > 0:
		finding.OwnershipStatus = AMIRegressionOwnershipAmbiguous
		finding.OwnershipAmbiguityReason = "unverified_iac_ownership_candidates"
	default:
		finding.OwnershipStatus = AMIRegressionOwnershipUnlinked
	}
}

func sortedInt64Keys[V any](m map[int64]V) []int64 {
	keys := make([]int64, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	return keys
}

// ExtractLaunchTemplateAMIRegressionInputFromAddressedRow extracts a Launch
// Template AMI regression input from an AWS runtime drift AddressedRow,
// propagating conflicting/unresolved Terraform state and backend ownership
// signals so ambiguous ownership never reports unlinked or verified.
func ExtractLaunchTemplateAMIRegressionInputFromAddressedRow(row AddressedRow) (LaunchTemplateAMIRegressionInput, bool) {
	in, matched := ExtractLaunchTemplateAMIRegressionInputFromRow(row.Cloud, row.State, row.Config, "")
	if !matched {
		return LaunchTemplateAMIRegressionInput{}, false
	}
	if in.LaunchTemplateARN == "" {
		in.LaunchTemplateARN = strings.TrimSpace(rowARN(row))
	}

	ambiguousOwner, unknownOwner, ambigReason := classifyRowOwnershipIssues(row)
	switch {
	case ambiguousOwner:
		in.IaCOwnershipCandidates = markOwnershipCandidatesUnverified(in.IaCOwnershipCandidates)
		in.OwnershipAmbiguous = true
		in.OwnershipAmbiguityReason = ambigReason
		in.ManagementStatus = ManagementStatusAmbiguous
	case unknownOwner:
		in.IaCOwnershipCandidates = markOwnershipCandidatesUnverified(in.IaCOwnershipCandidates)
		if len(in.IaCOwnershipCandidates) == 0 {
			in.OwnershipAmbiguous = true
			in.OwnershipAmbiguityReason = ambigReason
		}
		in.ManagementStatus = ManagementStatusUnknown
	default:
		if status := strings.TrimSpace(row.ManagementStatus); status != "" {
			in.ManagementStatus = status
		} else if row.State != nil && row.Config != nil {
			in.ManagementStatus = ManagementStatusManagedByTerraform
		} else if row.State != nil {
			in.ManagementStatus = ManagementStatusTerraformStateOnly
		} else {
			in.ManagementStatus = ManagementStatusCloudOnly
		}
	}
	return in, true
}

// ExtractLaunchTemplateAMIRegressionInputFromRow extracts a Launch Template
// AMI regression input from joined cloud/state/config ResourceRows when
// launch_template_versions metadata is present. Supports both
// default_version_number/latest_version_number and default_version/latest_version.
func ExtractLaunchTemplateAMIRegressionInputFromRow(
	cloudRow, stateRow, configRow *ResourceRow,
	cloudResourceUID string,
) (LaunchTemplateAMIRegressionInput, bool) {
	if cloudRow == nil || !IsLaunchTemplateResourceType(cloudRow.ResourceType) {
		return LaunchTemplateAMIRegressionInput{}, false
	}
	rawVersions := strings.TrimSpace(cloudRow.Attributes["launch_template_versions"])
	if rawVersions == "" {
		return LaunchTemplateAMIRegressionInput{}, false
	}

	base := LaunchTemplateAMIRegressionInput{
		LaunchTemplateID:  cloudRow.ResourceID,
		LaunchTemplateARN: cloudRow.ARN,
		CloudResourceUID:  cloudResourceUID,
		ResourceType:      cloudRow.ResourceType,
	}

	var versions []LaunchTemplateVersion
	if err := json.Unmarshal([]byte(rawVersions), &versions); err != nil {
		base.VersionsJSONInvalid = true
		return base, true
	}

	rawDefault, defConflict := resolveRowVersionAttribute(cloudRow.Attributes, "default_version_number", "default_version")
	rawLatest, latConflict := resolveRowVersionAttribute(cloudRow.Attributes, "latest_version_number", "latest_version")
	if defConflict || latConflict {
		base.VersionMetadataConflict = true
		return base, true
	}

	var owners []IaCOwnershipLink
	if stateRow != nil && strings.TrimSpace(stateRow.Address) != "" {
		gitRepoURL := strings.TrimSpace(stateRow.Attributes["git_repo_url"])
		gitRepoID := strings.TrimSpace(stateRow.Attributes["git_repo_id"])
		if configRow != nil {
			if gitRepoURL == "" {
				gitRepoURL = strings.TrimSpace(configRow.Attributes["git_repo_url"])
			}
			if gitRepoID == "" {
				gitRepoID = strings.TrimSpace(configRow.Attributes["git_repo_id"])
			}
		}
		owners = append(owners, IaCOwnershipLink{
			TerraformStateAddress: stateRow.Address,
			TerraformStateScopeID: stateRow.ScopeID,
			GitRepoURL:            gitRepoURL,
			GitRepoID:             gitRepoID,
			Verified:              true,
		})
	}

	base.RawDefaultVersion = rawDefault
	base.RawLatestVersion = rawLatest
	base.Versions = versions
	base.IaCOwnershipCandidates = owners
	return base, true
}

func resolveRowVersionAttribute(attrs map[string]string, primaryKey, aliasKey string) (value string, conflict bool) {
	primary := strings.TrimSpace(attrs[primaryKey])
	alias := strings.TrimSpace(attrs[aliasKey])
	if primary != "" && alias != "" && !strings.EqualFold(primary, alias) {
		return "", true
	}
	if primary != "" {
		return primary, false
	}
	return alias, false
}

func classifyRowOwnershipIssues(row AddressedRow) (ambiguous, unknown bool, reason string) {
	for _, flag := range row.WarningFlags {
		switch strings.TrimSpace(flag) {
		case "ambiguous_terraform_state_owner":
			return true, false, "ambiguous_terraform_state_owner"
		case "ambiguous_terraform_backend_owner":
			return true, false, "ambiguous_terraform_backend_owner"
		case "unresolved_terraform_backend_owner":
			unknown = true
			reason = "unresolved_terraform_backend_owner"
		}
	}
	if row.FindingKind == FindingKindAmbiguousCloudResource || row.ManagementStatus == ManagementStatusAmbiguous {
		return true, false, "ambiguous_terraform_state_owner"
	}
	if row.FindingKind == FindingKindUnknownCloudResource || row.ManagementStatus == ManagementStatusUnknown {
		if reason == "" {
			reason = "unresolved_terraform_backend_owner"
		}
		return false, true, reason
	}
	return false, unknown, reason
}

func markOwnershipCandidatesUnverified(in []IaCOwnershipLink) []IaCOwnershipLink {
	if len(in) == 0 {
		return nil
	}
	out := make([]IaCOwnershipLink, len(in))
	for i, c := range in {
		c.Verified = false
		out[i] = c
	}
	return out
}

// BuildLaunchTemplateAMIRegressionCandidate builds an AWS cloud-runtime drift
// rule pack candidate for a confirmed AMIRegressionStatusRegression finding.
func BuildLaunchTemplateAMIRegressionCandidate(finding AMIRegressionFinding, scopeID string) (model.Candidate, bool) {
	if finding.Status != AMIRegressionStatusRegression {
		return model.Candidate{}, false
	}
	corrKey := strings.TrimSpace(finding.LaunchTemplateARN)
	if corrKey == "" {
		corrKey = strings.TrimSpace(finding.CloudResourceUID)
	}
	if corrKey == "" {
		return model.Candidate{}, false
	}
	candidateID := fmt.Sprintf("aws_cloud_runtime_drift:%s:%s", corrKey, FindingKindLaunchTemplateAMIRegression)
	atom := func(suffix, evType, key, value string) model.EvidenceAtom {
		return model.EvidenceAtom{
			ID:           candidateID + suffix,
			SourceSystem: launchTemplateSourceSystem,
			EvidenceType: evType,
			ScopeID:      scopeID,
			Key:          key,
			Value:        value,
			Confidence:   driftConfidence,
		}
	}

	managementStatus := strings.TrimSpace(finding.ManagementStatus)
	if managementStatus == "" {
		switch finding.OwnershipStatus {
		case AMIRegressionOwnershipVerified:
			managementStatus = ManagementStatusManagedByTerraform
		case AMIRegressionOwnershipAmbiguous:
			managementStatus = ManagementStatusAmbiguous
		default:
			managementStatus = ManagementStatusCloudOnly
		}
	}

	evidence := []model.EvidenceAtom{
		atom("/arn", EvidenceTypeCloudResourceARN, evidenceKeyARN, corrKey),
		atom("/uid", rules.MultiCloudRuntimeDriftEvidenceType, rules.MultiCloudRuntimeDriftEvidenceType, corrKey),
		atom("/finding_kind", EvidenceTypeFindingKind, evidenceKeyFindingKind, string(FindingKindLaunchTemplateAMIRegression)),
		atom("/management_status", EvidenceTypeManagementStatus, evidenceKeyStatus, managementStatus),
		atom("/reason", EvidenceTypeLaunchTemplateAMIRegression, "regression_reason", string(finding.Reason)),
		atom("/prior_version", EvidenceTypeLaunchTemplateAMIRegression, "prior_version", strconv.FormatInt(finding.PriorVersion, 10)),
		atom("/current_version", EvidenceTypeLaunchTemplateAMIRegression, "current_version", strconv.FormatInt(finding.CurrentVersion, 10)),
		atom("/prior_ami", EvidenceTypeLaunchTemplateAMIRegression, "prior_ami_id", finding.PriorAMIID),
		atom("/current_ami", EvidenceTypeLaunchTemplateAMIRegression, "current_ami_id", finding.CurrentAMIID),
		atom("/ownership_status", EvidenceTypeLaunchTemplateAMIRegression, "ownership_status", string(finding.OwnershipStatus)),
	}
	if uid := strings.TrimSpace(finding.CloudResourceUID); uid != "" {
		evidence = append(evidence, atom("/cloud_resource_uid", EvidenceTypeLaunchTemplateAMIRegression, "cloud_resource_uid", uid))
	}
	if finding.OwnershipStatus == AMIRegressionOwnershipVerified {
		if finding.LinkedTerraformState != "" {
			evidence = append(evidence, atom("/state", EvidenceTypeStateResource, evidenceKeyAddress, finding.LinkedTerraformState))
		}
		if finding.LinkedGitRepo != "" {
			evidence = append(evidence, atom("/git_repo", EvidenceTypeLaunchTemplateAMIRegression, "linked_git_repo", finding.LinkedGitRepo))
		}
		if finding.LinkedGitRepoID != "" {
			evidence = append(evidence, atom("/git_repo_id", EvidenceTypeLaunchTemplateAMIRegression, "linked_git_repo_id", finding.LinkedGitRepoID))
		}
	} else if finding.OwnershipStatus == AMIRegressionOwnershipAmbiguous && finding.OwnershipAmbiguityReason != "" {
		evidence = append(evidence, atom("/warning/ownership", EvidenceTypeAmbiguousManagement, "warning_flag", finding.OwnershipAmbiguityReason))
	}

	return model.Candidate{
		ID:             candidateID,
		Kind:           rules.AWSCloudRuntimeDriftPackName,
		CorrelationKey: corrKey,
		Confidence:     driftConfidence,
		State:          model.CandidateStateProvisional,
		Evidence:       evidence,
	}, true
}
