// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudruntime

import (
	"sort"
	"strings"
	"time"
)

const (
	// ManagementStatusManagedByTerraform marks cloud+state+config resources
	// with verified Terraform ownership.
	ManagementStatusManagedByTerraform = "managed_by_terraform"

	// FindingKindLaunchTemplateAMIRegression marks a Launch Template whose
	// default/latest version references an AMI that regressed relative to a
	// baseline version (older AMI creation_date or higher critical_cve_count).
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
	// AMIRegressionReasonOlderCreationDate marks a version pointing to an older AMI.
	AMIRegressionReasonOlderCreationDate AMIRegressionReason = "older_ami_creation_date"
	// AMIRegressionReasonHigherCriticalCVECount marks a version pointing to an AMI with more Critical CVEs.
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
	LaunchTemplateID         string
	LaunchTemplateARN        string
	CloudResourceUID         string
	AccountID                string
	Region                   string
	ResourceType             string
	DefaultVersion           int64
	LatestVersion            int64
	RawDefaultVersion        string
	RawLatestVersion         string
	Versions                 []LaunchTemplateVersion
	VersionsJSONInvalid      bool
	VersionMetadataConflict  bool
	IaCOwnershipCandidates   []IaCOwnershipLink
	OwnershipAmbiguous       bool
	OwnershipAmbiguityReason string
	ManagementStatus         string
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
	ManagementStatus         string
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

// DetectLaunchTemplateAMIRegression checks whether a Launch Template's default
// or latest version regressed to an older AMI creation_date or a higher
// critical_cve_count compared with the baseline version (including $Default
// rollback relative to $Latest). Missing AMI IDs, malformed or conflicting
// version metadata, or absence of both comparison axes (creation_date and
// critical_cve_count) fail closed as AMIRegressionStatusAmbiguous; when one
// comparison axis is present and shows no regression while the other axis is
// absent, the comparable axis decides (AMIRegressionStatusNoRegression).
func DetectLaunchTemplateAMIRegression(input LaunchTemplateAMIRegressionInput) AMIRegressionFinding {
	finding := AMIRegressionFinding{
		LaunchTemplateID:  strings.TrimSpace(input.LaunchTemplateID),
		LaunchTemplateARN: strings.TrimSpace(input.LaunchTemplateARN),
		CloudResourceUID:  strings.TrimSpace(input.CloudResourceUID),
		AccountID:         strings.TrimSpace(input.AccountID),
		Region:            strings.TrimSpace(input.Region),
		ManagementStatus:  strings.TrimSpace(input.ManagementStatus),
	}
	applyIaCOwnership(&finding, input)

	if input.VersionsJSONInvalid {
		finding.Status = AMIRegressionStatusAmbiguous
		finding.AmbiguityReason = "invalid_versions_json"
		return finding
	}
	if input.VersionMetadataConflict {
		finding.Status = AMIRegressionStatusAmbiguous
		finding.AmbiguityReason = "conflicting_version_metadata"
		return finding
	}

	versionsByNum, verErr := normalizeLaunchTemplateVersions(input.Versions)
	if verErr != "" {
		finding.Status = AMIRegressionStatusAmbiguous
		finding.AmbiguityReason = verErr
		return finding
	}
	orderedNums := sortedInt64Keys(versionsByNum)

	defaultNum, latestNum, targetErr := resolveDefaultAndLatestVersions(input, orderedNums)
	if targetErr != "" {
		finding.Status = AMIRegressionStatusAmbiguous
		finding.AmbiguityReason = targetErr
		return finding
	}
	if defaultNum > 0 {
		if _, ok := versionsByNum[defaultNum]; !ok {
			finding.Status = AMIRegressionStatusAmbiguous
			finding.AmbiguityReason = "target_version_not_found"
			return finding
		}
	}
	if latestNum > 0 {
		if _, ok := versionsByNum[latestNum]; !ok {
			finding.Status = AMIRegressionStatusAmbiguous
			finding.AmbiguityReason = "target_version_not_found"
			return finding
		}
	}
	if len(versionsByNum) < 2 {
		finding.Status = AMIRegressionStatusNoRegression
		return finding
	}

	pairs := buildLaunchTemplateComparisonPairs(orderedNums, defaultNum, latestNum)
	if len(pairs) == 0 {
		finding.Status = AMIRegressionStatusNoRegression
		return finding
	}

	var firstAmbiguous *AMIRegressionFinding
	var firstClean *AMIRegressionFinding
	for _, pair := range pairs {
		res := evaluateLaunchTemplateVersionPair(finding, versionsByNum[pair.prior], versionsByNum[pair.current])
		switch res.Status {
		case AMIRegressionStatusRegression:
			return res
		case AMIRegressionStatusAmbiguous:
			if firstAmbiguous == nil {
				cp := res
				firstAmbiguous = &cp
			}
		default:
			if firstClean == nil {
				cp := res
				firstClean = &cp
			}
		}
	}
	if firstAmbiguous != nil {
		return *firstAmbiguous
	}
	if firstClean != nil {
		return *firstClean
	}
	finding.Status = AMIRegressionStatusNoRegression
	return finding
}

type versionComparisonPair struct {
	prior   int64
	current int64
}

func buildLaunchTemplateComparisonPairs(orderedNums []int64, defaultNum, latestNum int64) []versionComparisonPair {
	var raw []versionComparisonPair
	if defaultNum > 0 {
		if prev := immediatelyPriorVersion(orderedNums, defaultNum); prev > 0 {
			raw = append(raw, versionComparisonPair{prior: prev, current: defaultNum})
		}
		if latestNum > defaultNum {
			// Rollback check: $Default points behind $Latest.
			raw = append(raw, versionComparisonPair{prior: latestNum, current: defaultNum})
		}
	}
	if latestNum > 0 && latestNum != defaultNum {
		if prev := immediatelyPriorVersion(orderedNums, latestNum); prev > 0 {
			raw = append(raw, versionComparisonPair{prior: prev, current: latestNum})
		}
	}
	if defaultNum == 0 && latestNum == 0 && len(orderedNums) >= 2 {
		raw = append(raw, versionComparisonPair{
			prior:   orderedNums[len(orderedNums)-2],
			current: orderedNums[len(orderedNums)-1],
		})
	}
	seen := make(map[versionComparisonPair]struct{}, len(raw))
	out := make([]versionComparisonPair, 0, len(raw))
	for _, p := range raw {
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	return out
}

func immediatelyPriorVersion(orderedNums []int64, target int64) int64 {
	var prior int64
	for _, num := range orderedNums {
		if num < target {
			prior = num
		}
	}
	return prior
}

func evaluateLaunchTemplateVersionPair(
	base AMIRegressionFinding,
	priorVer, currentVer LaunchTemplateVersion,
) AMIRegressionFinding {
	finding := base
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

func resolveVersionSpec(num int64, raw string) (resolved int64, alias string, errReason string) {
	if num < 0 {
		return 0, "", "malformed_version_number"
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return num, "", ""
	}
	switch {
	case strings.EqualFold(trimmed, "$Default"):
		return num, "$Default", ""
	case strings.EqualFold(trimmed, "$Latest"):
		return num, "$Latest", ""
	}
	parsed, ok := parsePositiveVersion(trimmed)
	if !ok {
		return 0, "", "malformed_version_number"
	}
	if num > 0 && num != parsed {
		return 0, "", "conflicting_version_metadata"
	}
	return parsed, "", ""
}

func resolveDefaultAndLatestVersions(input LaunchTemplateAMIRegressionInput, orderedNums []int64) (defaultNum, latestNum int64, errReason string) {
	defNum, defAlias, defErr := resolveVersionSpec(input.DefaultVersion, input.RawDefaultVersion)
	if defErr != "" {
		return 0, 0, defErr
	}
	latNum, latAlias, latErr := resolveVersionSpec(input.LatestVersion, input.RawLatestVersion)
	if latErr != "" {
		return 0, 0, latErr
	}

	var maxNum int64
	if len(orderedNums) > 0 {
		maxNum = orderedNums[len(orderedNums)-1]
	}
	if latAlias == "$Latest" && latNum == 0 {
		latNum = maxNum
	}
	if latAlias == "$Default" && latNum == 0 {
		latNum = defNum
	}
	if defAlias == "$Latest" && defNum == 0 {
		if latNum > 0 {
			defNum = latNum
		} else {
			defNum = maxNum
		}
	}
	if defAlias == "$Default" && defNum == 0 {
		defNum = maxNum
	}
	return defNum, latNum, ""
}
