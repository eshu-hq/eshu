// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudruntime

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/correlation/engine"
	"github.com/eshu-hq/eshu/go/internal/correlation/model"
	"github.com/eshu-hq/eshu/go/internal/correlation/rules"
)

func timePtr(s string) *time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return &t
}

func intPtr(v int) *int { return &v }

func TestDetectLaunchTemplateAMIRegressionPositiveNegativeAndAmbiguous(t *testing.T) {
	t.Parallel()

	const (
		ltID   = "lt-0123456789abcdef0"
		ltARN  = "arn:aws:ec2:us-east-1:123456789012:launch-template/lt-0123456789abcdef0"
		amiOld = "ami-0123456789abcdef0"
		amiNew = "ami-0fedcba9876543210"
	)

	tests := []struct {
		name              string
		input             LaunchTemplateAMIRegressionInput
		wantStatus        AMIRegressionStatus
		wantReason        AMIRegressionReason
		wantAmbigReason   string
		wantOwnerStatus   AMIRegressionOwnershipStatus
		wantTFState       string
		wantGitRepo       string
		wantOwnerAmbigRes string
	}{
		{
			name: "positive: older AMI creation_date regression with verified TF state and Git repo",
			input: LaunchTemplateAMIRegressionInput{
				LaunchTemplateID:  ltID,
				LaunchTemplateARN: ltARN,
				AccountID:         "123456789012",
				Region:            "us-east-1",
				ResourceType:      "aws_ec2_launch_template",
				DefaultVersion:    3,
				LatestVersion:     3,
				Versions: []LaunchTemplateVersion{
					{VersionNumber: 2, AMIID: amiNew, AMICreationDate: timePtr("2026-03-01T00:00:00Z"), AMICriticalCVECount: intPtr(0)},
					{VersionNumber: 3, AMIID: amiOld, AMICreationDate: timePtr("2025-11-15T00:00:00Z"), AMICriticalCVECount: intPtr(0)},
				},
				IaCOwnershipCandidates: []IaCOwnershipLink{
					{
						TerraformStateAddress: "module.web.aws_launch_template.app",
						TerraformStateScopeID: "tfstate:prod:web",
						GitRepoURL:            "https://github.com/example-org/infra-web",
						GitRepoID:             "repo-infra-web",
						Verified:              true,
					},
				},
			},
			wantStatus:      AMIRegressionStatusRegression,
			wantReason:      AMIRegressionReasonOlderCreationDate,
			wantOwnerStatus: AMIRegressionOwnershipVerified,
			wantTFState:     "module.web.aws_launch_template.app",
			wantGitRepo:     "https://github.com/example-org/infra-web",
		},
		{
			name: "positive: higher critical CVE count regression even when creation_date is newer",
			input: LaunchTemplateAMIRegressionInput{
				LaunchTemplateID:  ltID,
				LaunchTemplateARN: ltARN,
				ResourceType:      "aws_launch_template",
				LatestVersion:     4,
				Versions: []LaunchTemplateVersion{
					{VersionNumber: 3, AMIID: amiOld, AMICreationDate: timePtr("2026-01-01T00:00:00Z"), AMICriticalCVECount: intPtr(1)},
					{VersionNumber: 4, AMIID: amiNew, AMICreationDate: timePtr("2026-02-01T00:00:00Z"), AMICriticalCVECount: intPtr(5)},
				},
			},
			wantStatus:      AMIRegressionStatusRegression,
			wantReason:      AMIRegressionReasonHigherCriticalCVECount,
			wantOwnerStatus: AMIRegressionOwnershipUnlinked,
		},
		{
			name: "positive: both older creation_date and higher critical CVE count",
			input: LaunchTemplateAMIRegressionInput{
				LaunchTemplateID:  ltID,
				LaunchTemplateARN: ltARN,
				DefaultVersion:    2,
				Versions: []LaunchTemplateVersion{
					{VersionNumber: 1, AMIID: amiNew, AMICreationDate: timePtr("2026-03-01T00:00:00Z"), AMICriticalCVECount: intPtr(0)},
					{VersionNumber: 2, AMIID: amiOld, AMICreationDate: timePtr("2025-10-01T00:00:00Z"), AMICriticalCVECount: intPtr(3)},
				},
			},
			wantStatus:      AMIRegressionStatusRegression,
			wantReason:      AMIRegressionReasonOlderCreationDateAndHigherCVEs,
			wantOwnerStatus: AMIRegressionOwnershipUnlinked,
		},
		{
			name: "negative: newer patched AMI with newer creation_date and <= critical CVEs is NOT a regression",
			input: LaunchTemplateAMIRegressionInput{
				LaunchTemplateID:  ltID,
				LaunchTemplateARN: ltARN,
				DefaultVersion:    2,
				Versions: []LaunchTemplateVersion{
					{VersionNumber: 1, AMIID: amiOld, AMICreationDate: timePtr("2026-01-01T00:00:00Z"), AMICriticalCVECount: intPtr(4)},
					{VersionNumber: 2, AMIID: amiNew, AMICreationDate: timePtr("2026-03-01T00:00:00Z"), AMICriticalCVECount: intPtr(1)},
				},
			},
			wantStatus:      AMIRegressionStatusNoRegression,
			wantOwnerStatus: AMIRegressionOwnershipUnlinked,
		},
		{
			name: "negative: same AMI across versions is NOT a regression",
			input: LaunchTemplateAMIRegressionInput{
				LaunchTemplateID:  ltID,
				LaunchTemplateARN: ltARN,
				DefaultVersion:    2,
				Versions: []LaunchTemplateVersion{
					{VersionNumber: 1, AMIID: amiNew, AMICreationDate: timePtr("2026-03-01T00:00:00Z"), AMICriticalCVECount: intPtr(2)},
					{VersionNumber: 2, AMIID: amiNew, AMICreationDate: timePtr("2026-03-01T00:00:00Z"), AMICriticalCVECount: intPtr(2)},
				},
			},
			wantStatus:      AMIRegressionStatusNoRegression,
			wantOwnerStatus: AMIRegressionOwnershipUnlinked,
		},
		{
			name: "ambiguous: missing both creation_date and critical_cve_count fails closed",
			input: LaunchTemplateAMIRegressionInput{
				LaunchTemplateID:  ltID,
				LaunchTemplateARN: ltARN,
				DefaultVersion:    2,
				Versions: []LaunchTemplateVersion{
					{VersionNumber: 1, AMIID: amiOld},
					{VersionNumber: 2, AMIID: amiNew},
				},
			},
			wantStatus:      AMIRegressionStatusAmbiguous,
			wantAmbigReason: "missing_ami_creation_date_and_cve_count",
			wantOwnerStatus: AMIRegressionOwnershipUnlinked,
		},
		{
			name: "ambiguous: malformed version number fails closed",
			input: LaunchTemplateAMIRegressionInput{
				LaunchTemplateID:  ltID,
				LaunchTemplateARN: ltARN,
				RawDefaultVersion: "not-a-version",
				Versions: []LaunchTemplateVersion{
					{VersionNumber: 1, AMIID: amiOld, AMICreationDate: timePtr("2026-03-01T00:00:00Z")},
					{VersionNumber: 2, AMIID: amiNew, AMICreationDate: timePtr("2025-01-01T00:00:00Z")},
				},
			},
			wantStatus:      AMIRegressionStatusAmbiguous,
			wantAmbigReason: "malformed_version_number",
			wantOwnerStatus: AMIRegressionOwnershipUnlinked,
		},
		{
			name: "positive regression with multiple unverified TF candidates never fabricates ownership link",
			input: LaunchTemplateAMIRegressionInput{
				LaunchTemplateID:  ltID,
				LaunchTemplateARN: ltARN,
				DefaultVersion:    2,
				Versions: []LaunchTemplateVersion{
					{VersionNumber: 1, AMIID: amiNew, AMICreationDate: timePtr("2026-03-01T00:00:00Z")},
					{VersionNumber: 2, AMIID: amiOld, AMICreationDate: timePtr("2025-01-01T00:00:00Z")},
				},
				IaCOwnershipCandidates: []IaCOwnershipLink{
					{TerraformStateAddress: "module.a.aws_launch_template.x", GitRepoURL: "https://github.com/example-org/a", Verified: false},
					{TerraformStateAddress: "module.b.aws_launch_template.y", GitRepoURL: "https://github.com/example-org/b", Verified: false},
				},
			},
			wantStatus:        AMIRegressionStatusRegression,
			wantReason:        AMIRegressionReasonOlderCreationDate,
			wantOwnerStatus:   AMIRegressionOwnershipAmbiguous,
			wantTFState:       "",
			wantGitRepo:       "",
			wantOwnerAmbigRes: "unverified_iac_ownership_candidates",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := DetectLaunchTemplateAMIRegression(tc.input)
			if got.Status != tc.wantStatus {
				t.Fatalf("Status = %q, want %q (ambig=%q)", got.Status, tc.wantStatus, got.AmbiguityReason)
			}
			if tc.wantReason != "" && got.Reason != tc.wantReason {
				t.Fatalf("Reason = %q, want %q", got.Reason, tc.wantReason)
			}
			if tc.wantAmbigReason != "" && got.AmbiguityReason != tc.wantAmbigReason {
				t.Fatalf("AmbiguityReason = %q, want %q", got.AmbiguityReason, tc.wantAmbigReason)
			}
			if got.OwnershipStatus != tc.wantOwnerStatus {
				t.Fatalf("OwnershipStatus = %q, want %q", got.OwnershipStatus, tc.wantOwnerStatus)
			}
			if got.LinkedTerraformState != tc.wantTFState {
				t.Fatalf("LinkedTerraformState = %q, want %q", got.LinkedTerraformState, tc.wantTFState)
			}
			if got.LinkedGitRepo != tc.wantGitRepo {
				t.Fatalf("LinkedGitRepo = %q, want %q", got.LinkedGitRepo, tc.wantGitRepo)
			}
			if tc.wantOwnerAmbigRes != "" && got.OwnershipAmbiguityReason != tc.wantOwnerAmbigRes {
				t.Fatalf("OwnershipAmbiguityReason = %q, want %q", got.OwnershipAmbiguityReason, tc.wantOwnerAmbigRes)
			}
		})
	}
}

func TestLaunchTemplateAMIRegressionEdgeCasesAndRowExtraction(t *testing.T) {
	t.Parallel()

	// Single version -> no regression.
	single := DetectLaunchTemplateAMIRegression(LaunchTemplateAMIRegressionInput{
		LaunchTemplateID: "lt-01",
		Versions:         []LaunchTemplateVersion{{VersionNumber: 1, AMIID: "ami-0123456789abcdef0"}},
	})
	if single.Status != AMIRegressionStatusNoRegression {
		t.Fatalf("single version Status = %q, want no_regression", single.Status)
	}

	// Conflicting version records -> ambiguous.
	conflict := DetectLaunchTemplateAMIRegression(LaunchTemplateAMIRegressionInput{
		LaunchTemplateID: "lt-02",
		Versions: []LaunchTemplateVersion{
			{VersionNumber: 1, AMIID: "ami-0123456789abcdef0"},
			{VersionNumber: 1, AMIID: "ami-0fedcba9876543210"},
			{VersionNumber: 2, AMIID: "ami-0123456789abcdef0"},
		},
	})
	if conflict.Status != AMIRegressionStatusAmbiguous || conflict.AmbiguityReason != "conflicting_version_metadata" {
		t.Fatalf("conflict = %+v, want ambiguous/conflicting_version_metadata", conflict)
	}

	// Missing AMI ID -> ambiguous.
	missingAMI := DetectLaunchTemplateAMIRegression(LaunchTemplateAMIRegressionInput{
		LaunchTemplateID: "lt-03",
		Versions: []LaunchTemplateVersion{
			{VersionNumber: 1, AMIID: "ami-0123456789abcdef0"},
			{VersionNumber: 2, AMIID: ""},
		},
	})
	if missingAMI.Status != AMIRegressionStatusAmbiguous || missingAMI.AmbiguityReason != "missing_ami_id" {
		t.Fatalf("missingAMI = %+v, want ambiguous/missing_ami_id", missingAMI)
	}

	// Negative CVE count -> ambiguous.
	negCVE := DetectLaunchTemplateAMIRegression(LaunchTemplateAMIRegressionInput{
		LaunchTemplateID: "lt-04",
		Versions: []LaunchTemplateVersion{
			{VersionNumber: 1, AMIID: "ami-0123456789abcdef0", AMICriticalCVECount: intPtr(1)},
			{VersionNumber: 2, AMIID: "ami-0fedcba9876543210", AMICriticalCVECount: intPtr(-1)},
		},
	})
	if negCVE.Status != AMIRegressionStatusAmbiguous || negCVE.AmbiguityReason != "invalid_negative_cve_count" {
		t.Fatalf("negCVE = %+v, want ambiguous/invalid_negative_cve_count", negCVE)
	}

	// Multiple conflicting verified TF owners -> ambiguous ownership, zero fabricated links.
	multiVerified := DetectLaunchTemplateAMIRegression(LaunchTemplateAMIRegressionInput{
		LaunchTemplateID: "lt-05",
		Versions: []LaunchTemplateVersion{
			{VersionNumber: 1, AMIID: "ami-0fedcba9876543210", AMICreationDate: timePtr("2026-03-01T00:00:00Z")},
			{VersionNumber: 2, AMIID: "ami-0123456789abcdef0", AMICreationDate: timePtr("2025-01-01T00:00:00Z")},
		},
		IaCOwnershipCandidates: []IaCOwnershipLink{
			{TerraformStateAddress: "module.a.aws_launch_template.one", Verified: true},
			{TerraformStateAddress: "module.b.aws_launch_template.two", Verified: true},
		},
	})
	if multiVerified.OwnershipStatus != AMIRegressionOwnershipAmbiguous ||
		multiVerified.OwnershipAmbiguityReason != "multiple_iac_ownership_candidates" ||
		multiVerified.LinkedTerraformState != "" {
		t.Fatalf("multiVerified ownership = %+v, want ambiguous without fabricated links", multiVerified)
	}

	// Batch sorting is deterministic by ARN.
	batch := DetectLaunchTemplateAMIRegressions([]LaunchTemplateAMIRegressionInput{
		{LaunchTemplateID: "lt-b", LaunchTemplateARN: "arn:aws:ec2:us-east-1:123456789012:launch-template/lt-b"},
		{LaunchTemplateID: "lt-a", LaunchTemplateARN: "arn:aws:ec2:us-east-1:123456789012:launch-template/lt-a"},
	})
	if len(batch) != 2 || batch[0].LaunchTemplateID != "lt-a" || batch[1].LaunchTemplateID != "lt-b" {
		t.Fatalf("batch order = %+v, want [lt-a lt-b]", batch)
	}

	// Invalid JSON on ResourceRow fails closed as ambiguous, never fabricated regression.
	badInput, ok := ExtractLaunchTemplateAMIRegressionInputFromRow(&ResourceRow{
		ARN:          "arn:aws:ec2:us-east-1:123456789012:launch-template/lt-bad",
		ResourceID:   "lt-bad",
		ResourceType: "aws_ec2_launch_template",
		Attributes:   map[string]string{"launch_template_versions": "{not-json"},
	}, nil, nil, "aws:123456789012:us-east-1:aws_ec2_launch_template:lt-bad")
	if !ok {
		t.Fatal("expected matched=true for launch template with malformed JSON")
	}
	badFinding := DetectLaunchTemplateAMIRegression(badInput)
	if badFinding.Status != AMIRegressionStatusAmbiguous {
		t.Fatalf("malformed JSON Status = %q, want ambiguous", badFinding.Status)
	}
	if _, emitted := BuildLaunchTemplateAMIRegressionCandidate(badFinding, "scope-1"); emitted {
		t.Fatal("ambiguous finding must NOT emit a regression candidate")
	}

	// Single-sided missing evidence: when one axis is comparable and clean while
	// the other axis is absent (e.g., unscanned AMI with newer creation_date, or
	// lower CVE count without creation_date), the comparable axis decides
	// NoRegression rather than false Ambiguous.
	dateOnlyClean := DetectLaunchTemplateAMIRegression(LaunchTemplateAMIRegressionInput{
		LaunchTemplateID: "lt-06-date-only",
		Versions: []LaunchTemplateVersion{
			{VersionNumber: 1, AMIID: "ami-01111111111111111", AMICreationDate: timePtr("2026-01-01T00:00:00Z")},
			{VersionNumber: 2, AMIID: "ami-02222222222222222", AMICreationDate: timePtr("2026-03-01T00:00:00Z")},
		},
	})
	if dateOnlyClean.Status != AMIRegressionStatusNoRegression {
		t.Fatalf("dateOnlyClean Status = %q, want no_regression", dateOnlyClean.Status)
	}
	cveOnlyClean := DetectLaunchTemplateAMIRegression(LaunchTemplateAMIRegressionInput{
		LaunchTemplateID: "lt-07-cve-only",
		Versions: []LaunchTemplateVersion{
			{VersionNumber: 1, AMIID: "ami-01111111111111111", AMICriticalCVECount: intPtr(4)},
			{VersionNumber: 2, AMIID: "ami-02222222222222222", AMICriticalCVECount: intPtr(1)},
		},
	})
	if cveOnlyClean.Status != AMIRegressionStatusNoRegression {
		t.Fatalf("cveOnlyClean Status = %q, want no_regression", cveOnlyClean.Status)
	}
}

func TestBuildLaunchTemplateAMIRegressionCandidateNoDuplicateCloudResourceUID(t *testing.T) {
	t.Parallel()

	const (
		ltARN = "arn:aws:ec2:us-east-1:123456789012:launch-template/lt-0123456789abcdef0"
		ltUID = "aws:123456789012:us-east-1:aws_ec2_launch_template:lt-0123456789abcdef0"
	)

	t.Run("with_canonical_cloud_resource_uid", func(t *testing.T) {
		t.Parallel()

		finding := AMIRegressionFinding{
			LaunchTemplateID:  "lt-0123456789abcdef0",
			LaunchTemplateARN: ltARN,
			CloudResourceUID:  ltUID,
			Status:            AMIRegressionStatusRegression,
			Reason:            AMIRegressionReasonOlderCreationDate,
			PriorVersion:      1,
			CurrentVersion:    2,
			PriorAMIID:        "ami-new",
			CurrentAMIID:      "ami-old",
			OwnershipStatus:   AMIRegressionOwnershipUnlinked,
		}
		cand, ok := BuildLaunchTemplateAMIRegressionCandidate(finding, "aws:123456789012:us-east-1")
		if !ok {
			t.Fatal("BuildLaunchTemplateAMIRegressionCandidate() ok = false, want true")
		}

		var uidAtoms []model.EvidenceAtom
		for _, atom := range cand.Evidence {
			if atom.Key == rules.MultiCloudRuntimeDriftEvidenceType {
				uidAtoms = append(uidAtoms, atom)
			}
		}
		if len(uidAtoms) != 1 {
			t.Fatalf("cloud_resource_uid evidence atoms = %+v, want exactly 1 canonical atom", uidAtoms)
		}
		if uidAtoms[0].Value != ltUID {
			t.Fatalf("cloud_resource_uid atom value = %q, want canonical %q (not raw ARN)", uidAtoms[0].Value, ltUID)
		}

		eval, err := engine.Evaluate(rules.MultiCloudRuntimeDriftRulePack(), []model.Candidate{cand})
		if err != nil {
			t.Fatalf("engine.Evaluate() error = %v", err)
		}
		if len(eval.Results) != 1 || eval.Results[0].Candidate.State != model.CandidateStateAdmitted {
			t.Fatalf("engine.Evaluate() results = %+v, want 1 admitted candidate", eval.Results)
		}
	})

	t.Run("without_canonical_cloud_resource_uid", func(t *testing.T) {
		t.Parallel()

		finding := AMIRegressionFinding{
			LaunchTemplateID:  "lt-0123456789abcdef0",
			LaunchTemplateARN: ltARN,
			Status:            AMIRegressionStatusRegression,
			Reason:            AMIRegressionReasonOlderCreationDate,
			PriorVersion:      1,
			CurrentVersion:    2,
			PriorAMIID:        "ami-new",
			CurrentAMIID:      "ami-old",
			OwnershipStatus:   AMIRegressionOwnershipUnlinked,
		}
		cand, ok := BuildLaunchTemplateAMIRegressionCandidate(finding, "aws:123456789012:us-east-1")
		if !ok {
			t.Fatal("BuildLaunchTemplateAMIRegressionCandidate() ok = false, want true")
		}
		for _, atom := range cand.Evidence {
			if atom.Key == rules.MultiCloudRuntimeDriftEvidenceType {
				t.Fatalf("finding without canonical UID must not emit ARN-valued cloud_resource_uid atom: %+v", atom)
			}
		}

		eval, err := engine.Evaluate(rules.MultiCloudRuntimeDriftRulePack(), []model.Candidate{cand})
		if err != nil {
			t.Fatalf("engine.Evaluate() error = %v", err)
		}
		if len(eval.Results) != 1 || eval.Results[0].Candidate.State != model.CandidateStateAdmitted {
			t.Fatalf("engine.Evaluate() results = %+v, want 1 admitted candidate", eval.Results)
		}
	})
}
