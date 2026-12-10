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

const (
	// FindingKindLaunchTemplateAMIRegression marks a Launch Template whose newer
	// default/latest version references an AMI that regressed relative to the
	// prior version (older AMI creation_date or higher critical_cve_count).
	FindingKindLaunchTemplateAMIRegression = "launch_template_ami_regression"

	// EvidenceTypeLaunchTemplateAMIRegression marks structured evidence atoms
	// attached to a Launch Template AMI regression candidate.
	EvidenceTypeLaunchTemplateAMIRegression = "launch_template_ami_regression"

	launchTemplateSourceSystem = "reducer/launch_template_ami_regression"
)

// AMIRegressionStatus is the closed evaluation outcome for one Launch Template.
type AMIRegressionStatus string

const (
	// AMIRegressionStatusRegression indicates a confirmed AMI patch regression.
	AMIRegressionStatusRegression AMIRegressionStatus = "regression"
	// AMIRegressionStatusNoRegression indicates no regression was detected.
	AMIRegressionStatusNoRegression AMIRegressionStatus = "no_regression"
	// AMIRegressionStatusAmbiguous indicates missing or malformed evidence; fail closed.
	AMIRegressionStatusAmbiguous AMIRegressionStatus = "ambiguous"
)

// AMIRegressionReason classifies why a Launch Template AMI regression fired.
type AMIRegressionReason string

const (
	// AMIRegressionReasonOlderCreationDate marks a newer version pointing to an older AMI.
	AMIRegressionReasonOlderCreationDate AMIRegressionReason = "older_ami_creation_date"
	// AMIRegressionReasonHigherCriticalCVECount marks a newer version pointing to an AMI with more Critical CVEs.
	AMIRegressionReasonHigherCriticalCVECount AMIRegressionReason = "higher_critical_cve_count"
	// AMIRegressionReasonOlderCreationDateAndHigherCVEs marks both regressions simultaneously.
	AMIRegressionReasonOlderCreationDateAndHigherCVEs AMIRegressionReason = "older_ami_creation_date_and_higher_critical_cve_count"
)

// AMIRegressionOwnershipStatus classifies IaC ownership correlation for a Launch Template.
type AMIRegressionOwnershipStatus string

const (
	// AMIRegressionOwnershipVerified indicates one unique verified Terraform state / Git repo owner.
	AMIRegressionOwnershipVerified AMIRegressionOwnershipStatus = "verified"
	// AMIRegressionOwnershipUnlinked indicates no IaC ownership evidence was observed.
	AMIRegressionOwnershipUnlinked AMIRegressionOwnershipStatus = "unlinked"
	// AMIRegressionOwnershipAmbiguous indicates unverified or conflicting IaC ownership candidates.
	AMIRegressionOwnershipAmbiguous AMIRegressionOwnershipStatus = "ambiguous"
)

// LaunchTemplateVersion describes one version of an EC2 Launch Template and
// its referenced AMI posture.
type LaunchTemplateVersion struct {
	VersionNumber       int64      `json:"version_number"`
	RawVersion          string     `json:"raw_version,omitempty"`
	AMIID               string     `json:"ami_id"`
	AMICreationDate     *time.Time `json:"ami_creation_date,omitempty"`
	AMICriticalCVECount *int       `json:"ami_critical_cve_count,omitempty"`
}

// IaCOwnershipLink represents one candidate Terraform state / Git repository
// owner for a Launch Template. Only Verified links may be promoted.
type IaCOwnershipLink struct {
	TerraformStateAddress string `json:"terraform_state_address,omitempty"`
	TerraformStateScopeID string `json:"terraform_state_scope_id,omitempty"`
	GitRepoURL            string `json:"git_repo_url,omitempty"`
	GitRepoID             string `json:"git_repo_id,omitempty"`
	Verified              bool   `json:"verified"`
}

// LaunchTemplateAMIRegressionInput supplies version history and IaC ownership
// evidence for one aws_ec2_launch_template / aws_launch_template.
type LaunchTemplateAMIRegressionInput struct {
	LaunchTemplateID       string
	LaunchTemplateARN      string
	CloudResourceUID       string
	AccountID              string
	Region                 string
	ResourceType           string
	DefaultVersion         int64
	LatestVersion          int64
	RawDefaultVersion      string
	RawLatestVersion       string
	Versions               []LaunchTemplateVersion
	IaCOwnershipCandidates []IaCOwnershipLink
}

// AMIRegressionFinding is the deterministic evaluation result for one Launch Template.
type AMIRegressionFinding struct {
	LaunchTemplateID         string
	LaunchTemplateARN        string
	CloudResourceUID         string
	AccountID                string
	Region                   string
	Status                   AMIRegressionStatus
	Reason                   AMIRegressionReason
	AmbiguityReason          string
	PriorVersion             int64
	CurrentVersion           int64
	PriorAMIID               string
	CurrentAMIID             string
	PriorAMICreationDate     *time.Time
	CurrentAMICreationDate   *time.Time
	PriorCriticalCVECount    *int
	CurrentCriticalCVECount  *int
	OwnershipStatus          AMIRegressionOwnershipStatus
	OwnershipAmbiguityReason string
	LinkedTerraformState     string
	LinkedTerraformScopeID   string
	LinkedGitRepo            string
	LinkedGitRepoID          string
}

// IsLaunchTemplateResourceType reports whether resourceType is an EC2 Launch
// Template (AWS or Terraform naming).
func IsLaunchTemplateResourceType(resourceType string) bool {
	switch strings.ToLower(strings.TrimSpace(resourceType)) {
	case "aws_ec2_launch_template", "aws_launch_template":
		return true
	default:
		return false
	}
}

// DetectLaunchTemplateAMIRegressions evaluates a batch of Launch Template
// inputs in deterministic order by ARN/ID.
func DetectLaunchTemplateAMIRegressions(inputs []LaunchTemplateAMIRegressionInput) []AMIRegressionFinding {
	if len(inputs) == 0 {
		return nil
	}
	findings := make([]AMIRegressionFinding, 0, len(inputs))
	for _, in := range inputs {
		findings = append(findings, DetectLaunchTemplateAMIRegression(in))
	}
	sort.SliceStable(findings, func(i, j int) bool {
		if findings[i].LaunchTemplateARN != findings[j].LaunchTemplateARN {
			return findings[i].LaunchTemplateARN < findings[j].LaunchTemplateARN
		}
		return findings[i].LaunchTemplateID < findings[j].LaunchTemplateID
	})
	return findings
}

// DetectLaunchTemplateAMIRegression checks whether a Launch Template's newer
// default/latest version regressed to an older AMI creation_date or a higher
// critical_cve_count compared with the immediately prior version. Missing,
// malformed, or conflicting evidence fails closed as AMIRegressionStatusAmbiguous.
func DetectLaunchTemplateAMIRegression(input LaunchTemplateAMIRegressionInput) AMIRegressionFinding {
	finding := AMIRegressionFinding{
		LaunchTemplateID:  strings.TrimSpace(input.LaunchTemplateID),
		LaunchTemplateARN: strings.TrimSpace(input.LaunchTemplateARN),
		CloudResourceUID:  strings.TrimSpace(input.CloudResourceUID),
		AccountID:         strings.TrimSpace(input.AccountID),
		Region:            strings.TrimSpace(input.Region),
	}
	applyIaCOwnership(&finding, input.IaCOwnershipCandidates)

	targetVer, errReason := resolveTargetVersionNumber(input)
	if errReason != "" {
		finding.Status = AMIRegressionStatusAmbiguous
		finding.AmbiguityReason = errReason
		return finding
	}

	versionsByNum, verErr := normalizeLaunchTemplateVersions(input.Versions)
	if verErr != "" {
		finding.Status = AMIRegressionStatusAmbiguous
		finding.AmbiguityReason = verErr
		return finding
	}
	if len(versionsByNum) < 2 {
		finding.Status = AMIRegressionStatusNoRegression
		return finding
	}

	orderedNums := sortedInt64Keys(versionsByNum)
	currentNum := targetVer
	if currentNum == 0 {
		currentNum = orderedNums[len(orderedNums)-1]
	}
	currentVer, ok := versionsByNum[currentNum]
	if !ok {
		finding.Status = AMIRegressionStatusAmbiguous
		finding.AmbiguityReason = "target_version_not_found"
		return finding
	}

	var priorNum int64
	for _, num := range orderedNums {
		if num < currentNum {
			priorNum = num
		}
	}
	if priorNum == 0 {
		finding.Status = AMIRegressionStatusNoRegression
		return finding
	}
	priorVer := versionsByNum[priorNum]

	finding.PriorVersion = priorVer.VersionNumber
	finding.CurrentVersion = currentVer.VersionNumber
	finding.PriorAMIID = strings.TrimSpace(priorVer.AMIID)
	finding.CurrentAMIID = strings.TrimSpace(currentVer.AMIID)
	finding.PriorAMICreationDate = priorVer.AMICreationDate
	finding.CurrentAMICreationDate = currentVer.AMICreationDate
	finding.PriorCriticalCVECount = priorVer.AMICriticalCVECount
	finding.CurrentCriticalCVECount = currentVer.AMICriticalCVECount

	if finding.PriorAMIID == "" || finding.CurrentAMIID == "" {
		finding.Status = AMIRegressionStatusAmbiguous
		finding.AmbiguityReason = "missing_ami_id"
		return finding
	}
	if finding.PriorAMIID == finding.CurrentAMIID {
		finding.Status = AMIRegressionStatusNoRegression
		return finding
	}

	dateComparable := priorVer.AMICreationDate != nil && !priorVer.AMICreationDate.IsZero() &&
		currentVer.AMICreationDate != nil && !currentVer.AMICreationDate.IsZero()
	cveComparable := priorVer.AMICriticalCVECount != nil && currentVer.AMICriticalCVECount != nil
	if cveComparable && (*priorVer.AMICriticalCVECount < 0 || *currentVer.AMICriticalCVECount < 0) {
		finding.Status = AMIRegressionStatusAmbiguous
		finding.AmbiguityReason = "invalid_negative_cve_count"
		return finding
	}

	olderDate := dateComparable && currentVer.AMICreationDate.Before(*priorVer.AMICreationDate)
	higherCVEs := cveComparable && *currentVer.AMICriticalCVECount > *priorVer.AMICriticalCVECount

	switch {
	case olderDate && higherCVEs:
		finding.Status = AMIRegressionStatusRegression
		finding.Reason = AMIRegressionReasonOlderCreationDateAndHigherCVEs
	case olderDate:
		finding.Status = AMIRegressionStatusRegression
		finding.Reason = AMIRegressionReasonOlderCreationDate
	case higherCVEs:
		finding.Status = AMIRegressionStatusRegression
		finding.Reason = AMIRegressionReasonHigherCriticalCVECount
	case !dateComparable && !cveComparable:
		finding.Status = AMIRegressionStatusAmbiguous
		finding.AmbiguityReason = "missing_ami_creation_date_and_cve_count"
	default:
		finding.Status = AMIRegressionStatusNoRegression
	}
	return finding
}

func resolveTargetVersionNumber(input LaunchTemplateAMIRegressionInput) (int64, string) {
	if raw := strings.TrimSpace(input.RawDefaultVersion); raw != "" {
		num, ok := parsePositiveVersion(raw)
		if !ok {
			return 0, "malformed_version_number"
		}
		return num, ""
	}
	if input.DefaultVersion < 0 || input.LatestVersion < 0 {
		return 0, "malformed_version_number"
	}
	if input.DefaultVersion > 0 {
		return input.DefaultVersion, ""
	}
	if raw := strings.TrimSpace(input.RawLatestVersion); raw != "" {
		num, ok := parsePositiveVersion(raw)
		if !ok {
			return 0, "malformed_version_number"
		}
		return num, ""
	}
	return input.LatestVersion, ""
}

func normalizeLaunchTemplateVersions(versions []LaunchTemplateVersion) (map[int64]LaunchTemplateVersion, string) {
	out := make(map[int64]LaunchTemplateVersion, len(versions))
	for _, v := range versions {
		num := v.VersionNumber
		if raw := strings.TrimSpace(v.RawVersion); raw != "" {
			parsed, ok := parsePositiveVersion(raw)
			if !ok {
				return nil, "malformed_version_number"
			}
			num = parsed
		}
		if num <= 0 {
			return nil, "malformed_version_number"
		}
		v.VersionNumber = num
		v.AMIID = strings.TrimSpace(v.AMIID)
		if existing, exists := out[num]; exists && existing.AMIID != v.AMIID {
			return nil, "conflicting_version_metadata"
		}
		out[num] = v
	}
	return out, ""
}

func parsePositiveVersion(raw string) (int64, bool) {
	n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

func applyIaCOwnership(finding *AMIRegressionFinding, candidates []IaCOwnershipLink) {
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

// ExtractLaunchTemplateAMIRegressionInputFromRow extracts a Launch Template
// AMI regression input from joined cloud/state/config ResourceRows when
// launch_template_versions metadata is present.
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
	var versions []LaunchTemplateVersion
	if err := json.Unmarshal([]byte(rawVersions), &versions); err != nil {
		return LaunchTemplateAMIRegressionInput{
			LaunchTemplateID:  cloudRow.ResourceID,
			LaunchTemplateARN: cloudRow.ARN,
			CloudResourceUID:  cloudResourceUID,
			ResourceType:      cloudRow.ResourceType,
			RawDefaultVersion: "invalid-versions-json",
		}, true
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

	return LaunchTemplateAMIRegressionInput{
		LaunchTemplateID:       cloudRow.ResourceID,
		LaunchTemplateARN:      cloudRow.ARN,
		CloudResourceUID:       cloudResourceUID,
		ResourceType:           cloudRow.ResourceType,
		RawDefaultVersion:      strings.TrimSpace(cloudRow.Attributes["default_version"]),
		RawLatestVersion:       strings.TrimSpace(cloudRow.Attributes["latest_version"]),
		Versions:               versions,
		IaCOwnershipCandidates: owners,
	}, true
}

// BuildLaunchTemplateAMIRegressionCandidate builds a multi-cloud drift rule
// pack candidate for a confirmed AMIRegressionStatusRegression finding.
func BuildLaunchTemplateAMIRegressionCandidate(finding AMIRegressionFinding, scopeID string) (model.Candidate, bool) {
	if finding.Status != AMIRegressionStatusRegression {
		return model.Candidate{}, false
	}
	uid := strings.TrimSpace(finding.CloudResourceUID)
	if uid == "" {
		uid = strings.TrimSpace(finding.LaunchTemplateARN)
	}
	if uid == "" {
		return model.Candidate{}, false
	}
	candidateID := fmt.Sprintf("multi_cloud_runtime_drift:%s:%s", uid, FindingKindLaunchTemplateAMIRegression)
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
	evidence := []model.EvidenceAtom{
		atom("/uid", rules.MultiCloudRuntimeDriftEvidenceType, "cloud_resource_uid", uid),
		atom("/finding_kind", "cloud_runtime_finding_kind", "finding_kind", string(FindingKindLaunchTemplateAMIRegression)),
		atom("/provider", "cloud_provider", "provider", "aws"),
		atom("/reason", EvidenceTypeLaunchTemplateAMIRegression, "regression_reason", string(finding.Reason)),
		atom("/prior_version", EvidenceTypeLaunchTemplateAMIRegression, "prior_version", strconv.FormatInt(finding.PriorVersion, 10)),
		atom("/current_version", EvidenceTypeLaunchTemplateAMIRegression, "current_version", strconv.FormatInt(finding.CurrentVersion, 10)),
		atom("/prior_ami", EvidenceTypeLaunchTemplateAMIRegression, "prior_ami_id", finding.PriorAMIID),
		atom("/current_ami", EvidenceTypeLaunchTemplateAMIRegression, "current_ami_id", finding.CurrentAMIID),
		atom("/ownership_status", EvidenceTypeLaunchTemplateAMIRegression, "ownership_status", string(finding.OwnershipStatus)),
	}
	if finding.LaunchTemplateARN != "" {
		evidence = append(evidence, atom("/raw_identity", "cloud_raw_identity", "raw_identity", finding.LaunchTemplateARN))
	}
	if finding.OwnershipStatus == AMIRegressionOwnershipVerified {
		if finding.LinkedTerraformState != "" {
			evidence = append(evidence, atom("/state", EvidenceTypeStateResource, "resource_address", finding.LinkedTerraformState))
		}
		if finding.LinkedGitRepo != "" {
			evidence = append(evidence, atom("/git_repo", EvidenceTypeLaunchTemplateAMIRegression, "linked_git_repo", finding.LinkedGitRepo))
		}
	}
	return model.Candidate{
		ID:             candidateID,
		Kind:           rules.MultiCloudRuntimeDriftPackName,
		CorrelationKey: uid,
		Confidence:     driftConfidence,
		State:          model.CandidateStateProvisional,
		Evidence:       evidence,
	}, true
}
