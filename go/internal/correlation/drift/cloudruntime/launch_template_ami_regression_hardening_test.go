// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudruntime

import (
	"encoding/json"
	"testing"
)

func TestLaunchTemplateAMIRegressionHardening(t *testing.T) {
	t.Parallel()

	const (
		ltID   = "lt-0123456789abcdef0"
		ltARN  = "arn:aws:ec2:us-east-1:123456789012:launch-template/lt-0123456789abcdef0"
		amiOld = "ami-0123456789abcdef0"
		amiMid = "ami-05555555555555555"
		amiNew = "ami-0fedcba9876543210"
	)

	t.Run("$Default and $Latest aliases resolve cleanly and detect rollback when $Default < $Latest", func(t *testing.T) {
		t.Parallel()

		// $Default=1 (old AMI), $Latest=2 (new AMI) -> rollback regression!
		rollback := DetectLaunchTemplateAMIRegression(LaunchTemplateAMIRegressionInput{
			LaunchTemplateID:  ltID,
			LaunchTemplateARN: ltARN,
			DefaultVersion:    1,
			LatestVersion:     2,
			Versions: []LaunchTemplateVersion{
				{VersionNumber: 1, AMIID: amiOld, AMICreationDate: timePtr("2025-10-01T00:00:00Z"), AMICriticalCVECount: intPtr(3)},
				{VersionNumber: 2, AMIID: amiNew, AMICreationDate: timePtr("2026-03-01T00:00:00Z"), AMICriticalCVECount: intPtr(0)},
			},
		})
		if rollback.Status != AMIRegressionStatusRegression || rollback.Reason != AMIRegressionReasonOlderCreationDateAndHigherCVEs {
			t.Fatalf("rollback finding = %+v, want regression/both", rollback)
		}
		if rollback.PriorVersion != 2 || rollback.CurrentVersion != 1 {
			t.Fatalf("rollback versions = (%d -> %d), want (2 -> 1)", rollback.PriorVersion, rollback.CurrentVersion)
		}

		// $Default=2 (clean), $Latest=3 (regressed vs v2) -> detects $Latest regression!
		latestReg := DetectLaunchTemplateAMIRegression(LaunchTemplateAMIRegressionInput{
			LaunchTemplateID:  ltID,
			LaunchTemplateARN: ltARN,
			DefaultVersion:    2,
			LatestVersion:     3,
			Versions: []LaunchTemplateVersion{
				{VersionNumber: 1, AMIID: amiOld, AMICreationDate: timePtr("2025-10-01T00:00:00Z"), AMICriticalCVECount: intPtr(2)},
				{VersionNumber: 2, AMIID: amiNew, AMICreationDate: timePtr("2026-03-01T00:00:00Z"), AMICriticalCVECount: intPtr(0)},
				{VersionNumber: 3, AMIID: amiMid, AMICreationDate: timePtr("2025-12-01T00:00:00Z"), AMICriticalCVECount: intPtr(4)},
			},
		})
		if latestReg.Status != AMIRegressionStatusRegression || latestReg.PriorVersion != 2 || latestReg.CurrentVersion != 3 {
			t.Fatalf("latest regression = %+v, want regression (2 -> 3)", latestReg)
		}

		// $Latest / $Default string aliases resolve to max version.
		aliasRes := DetectLaunchTemplateAMIRegression(LaunchTemplateAMIRegressionInput{
			LaunchTemplateID:  ltID,
			LaunchTemplateARN: ltARN,
			RawDefaultVersion: "$Latest",
			RawLatestVersion:  "$Latest",
			Versions: []LaunchTemplateVersion{
				{VersionNumber: 1, AMIID: amiNew, AMICreationDate: timePtr("2026-03-01T00:00:00Z")},
				{VersionNumber: 2, AMIID: amiOld, AMICreationDate: timePtr("2025-01-01T00:00:00Z")},
			},
		})
		if aliasRes.Status != AMIRegressionStatusRegression || aliasRes.CurrentVersion != 2 {
			t.Fatalf("$Latest alias finding = %+v, want regression at version 2", aliasRes)
		}

		// Valid DefaultVersion + malformed RawLatestVersion must fail closed!
		badLatest := DetectLaunchTemplateAMIRegression(LaunchTemplateAMIRegressionInput{
			LaunchTemplateID:  ltID,
			LaunchTemplateARN: ltARN,
			DefaultVersion:    2,
			RawLatestVersion:  "not-a-number",
			Versions: []LaunchTemplateVersion{
				{VersionNumber: 1, AMIID: amiOld, AMICreationDate: timePtr("2025-01-01T00:00:00Z")},
				{VersionNumber: 2, AMIID: amiNew, AMICreationDate: timePtr("2026-03-01T00:00:00Z")},
			},
		})
		if badLatest.Status != AMIRegressionStatusAmbiguous || badLatest.AmbiguityReason != "malformed_version_number" {
			t.Fatalf("bad latest with valid default = %+v, want ambiguous/malformed_version_number", badLatest)
		}
	})

	t.Run("negative CVE count fails closed even when only one side has CVE count", func(t *testing.T) {
		t.Parallel()
		got := DetectLaunchTemplateAMIRegression(LaunchTemplateAMIRegressionInput{
			LaunchTemplateID: ltID,
			Versions: []LaunchTemplateVersion{
				{VersionNumber: 1, AMIID: amiOld, AMICreationDate: timePtr("2025-01-01T00:00:00Z"), AMICriticalCVECount: intPtr(-2)},
				{VersionNumber: 2, AMIID: amiNew, AMICreationDate: timePtr("2026-03-01T00:00:00Z")},
			},
		})
		if got.Status != AMIRegressionStatusAmbiguous || got.AmbiguityReason != "invalid_negative_cve_count" {
			t.Fatalf("one-sided negative CVE = %+v, want ambiguous/invalid_negative_cve_count", got)
		}
	})

	t.Run("conflicting duplicate date/CVE metadata and VersionNumber vs RawVersion fail closed", func(t *testing.T) {
		t.Parallel()
		dupDate := DetectLaunchTemplateAMIRegression(LaunchTemplateAMIRegressionInput{
			LaunchTemplateID: ltID,
			Versions: []LaunchTemplateVersion{
				{VersionNumber: 1, AMIID: amiOld, AMICreationDate: timePtr("2025-01-01T00:00:00Z")},
				{VersionNumber: 1, AMIID: amiOld, AMICreationDate: timePtr("2025-02-01T00:00:00Z")},
				{VersionNumber: 2, AMIID: amiNew, AMICreationDate: timePtr("2026-01-01T00:00:00Z")},
			},
		})
		if dupDate.Status != AMIRegressionStatusAmbiguous || dupDate.AmbiguityReason != "conflicting_version_metadata" {
			t.Fatalf("duplicate date conflict = %+v, want conflicting_version_metadata", dupDate)
		}

		dupCVE := DetectLaunchTemplateAMIRegression(LaunchTemplateAMIRegressionInput{
			LaunchTemplateID: ltID,
			Versions: []LaunchTemplateVersion{
				{VersionNumber: 1, AMIID: amiOld, AMICriticalCVECount: intPtr(1)},
				{VersionNumber: 1, AMIID: amiOld, AMICriticalCVECount: intPtr(5)},
				{VersionNumber: 2, AMIID: amiNew, AMICriticalCVECount: intPtr(0)},
			},
		})
		if dupCVE.Status != AMIRegressionStatusAmbiguous || dupCVE.AmbiguityReason != "conflicting_version_metadata" {
			t.Fatalf("duplicate CVE conflict = %+v, want conflicting_version_metadata", dupCVE)
		}

		rawMismatch := DetectLaunchTemplateAMIRegression(LaunchTemplateAMIRegressionInput{
			LaunchTemplateID: ltID,
			Versions: []LaunchTemplateVersion{
				{VersionNumber: 1, RawVersion: "2", AMIID: amiOld, AMICreationDate: timePtr("2025-01-01T00:00:00Z")},
				{VersionNumber: 2, AMIID: amiNew, AMICreationDate: timePtr("2026-01-01T00:00:00Z")},
			},
		})
		if rawMismatch.Status != AMIRegressionStatusAmbiguous || rawMismatch.AmbiguityReason != "conflicting_version_metadata" {
			t.Fatalf("VersionNumber vs RawVersion mismatch = %+v, want conflicting_version_metadata", rawMismatch)
		}
	})

	t.Run("empty ami_creation_date string unmarshals as nil and real JSON error reports invalid_versions_json", func(t *testing.T) {
		t.Parallel()
		var ver LaunchTemplateVersion
		if err := json.Unmarshal([]byte(`{"version_number":1,"ami_id":"ami-1","ami_creation_date":"","ami_critical_cve_count":2}`), &ver); err != nil {
			t.Fatalf("Unmarshal empty ami_creation_date returned error: %v", err)
		}
		if ver.AMICreationDate != nil || ver.AMICriticalCVECount == nil || *ver.AMICriticalCVECount != 2 {
			t.Fatalf("unmarshaled version = %+v, want nil AMICreationDate and CVE=2", ver)
		}

		badIn, ok := ExtractLaunchTemplateAMIRegressionInputFromRow(&ResourceRow{
			ARN:          ltARN,
			ResourceID:   ltID,
			ResourceType: "aws_ec2_launch_template",
			Attributes:   map[string]string{"launch_template_versions": "{not-json"},
		}, nil, nil, "")
		if !ok {
			t.Fatal("expected matched=true for bad JSON")
		}
		badFinding := DetectLaunchTemplateAMIRegression(badIn)
		if badFinding.Status != AMIRegressionStatusAmbiguous || badFinding.AmbiguityReason != "invalid_versions_json" {
			t.Fatalf("bad JSON finding = %+v, want ambiguous/invalid_versions_json", badFinding)
		}
	})

	t.Run("AddressedRow supports default_version_number/latest_version_number and propagates ambiguous/unknown ownership", func(t *testing.T) {
		t.Parallel()
		versionsJSON := `[{"version_number":1,"ami_id":"` + amiNew + `","ami_creation_date":"2026-03-01T00:00:00Z","ami_critical_cve_count":0},{"version_number":2,"ami_id":"` + amiOld + `","ami_creation_date":"","ami_critical_cve_count":4}]`

		// Conflicting state owners (even with State row present) must report ambiguous, NEVER verified or unlinked.
		ambigRow := AddressedRow{
			ARN:              ltARN,
			ResourceType:     "aws_ec2_launch_template",
			FindingKind:      FindingKindAmbiguousCloudResource,
			ManagementStatus: ManagementStatusAmbiguous,
			WarningFlags:     []string{"ambiguous_terraform_state_owner"},
			Cloud: &ResourceRow{
				ARN:          ltARN,
				ResourceID:   ltID,
				ResourceType: "aws_ec2_launch_template",
				Attributes: map[string]string{
					"default_version_number":   "2",
					"latest_version_number":    "2",
					"launch_template_versions": versionsJSON,
				},
			},
			State: &ResourceRow{
				ARN:          ltARN,
				Address:      "aws_launch_template.web",
				ResourceType: "aws_launch_template",
				ScopeID:      "state_snapshot:s3:abc",
			},
		}
		in, ok := ExtractLaunchTemplateAMIRegressionInputFromAddressedRow(ambigRow)
		if !ok {
			t.Fatal("expected matched=true")
		}
		finding := DetectLaunchTemplateAMIRegression(in)
		if finding.Status != AMIRegressionStatusRegression || finding.Reason != AMIRegressionReasonHigherCriticalCVECount {
			t.Fatalf("finding = %+v, want regression/higher_critical_cve_count", finding)
		}
		if finding.OwnershipStatus != AMIRegressionOwnershipAmbiguous || finding.LinkedTerraformState != "" {
			t.Fatalf("conflicting state owner ownership = %+v, want ambiguous without linked state", finding)
		}

		// Conflicting state owners with nil State must ALSO report ambiguous (never unlinked).
		ambigNoState := ambigRow
		ambigNoState.State = nil
		inNoState, _ := ExtractLaunchTemplateAMIRegressionInputFromAddressedRow(ambigNoState)
		findingNoState := DetectLaunchTemplateAMIRegression(inNoState)
		if findingNoState.OwnershipStatus != AMIRegressionOwnershipAmbiguous {
			t.Fatalf("ambiguous nil-state ownership = %q, want ambiguous", findingNoState.OwnershipStatus)
		}

		// Ambiguous backend owner must NEVER set Verified: true.
		ambigBackendRow := ambigRow
		ambigBackendRow.WarningFlags = []string{"ambiguous_terraform_backend_owner"}
		inBackend, _ := ExtractLaunchTemplateAMIRegressionInputFromAddressedRow(ambigBackendRow)
		for _, c := range inBackend.IaCOwnershipCandidates {
			if c.Verified {
				t.Fatalf("ambiguous backend owner candidate must never have Verified=true: %+v", c)
			}
		}
	})
}
