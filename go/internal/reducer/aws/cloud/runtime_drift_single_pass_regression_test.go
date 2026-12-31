// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/drift/cloudruntime"
	"github.com/eshu-hq/eshu/go/internal/correlation/model"
	"github.com/eshu-hq/eshu/go/internal/correlation/rules"
)

func TestEvaluateAWSCloudRuntimeDriftRulePackAbstainsOnCompetingSameARNCandidates(t *testing.T) {
	t.Parallel()

	const arn = "arn:aws:ec2:us-east-1:123456789012:instance/i-competing"
	rows := []cloudruntime.AddressedRow{
		{
			ARN:         arn,
			FindingKind: cloudruntime.FindingKindOrphanedCloudResource,
			Cloud: &cloudruntime.ResourceRow{
				ARN:     arn,
				ScopeID: "aws:123456789012:us-east-1",
			},
		},
		{
			ARN:         arn,
			FindingKind: cloudruntime.FindingKindUnmanagedCloudResource,
			State: &cloudruntime.ResourceRow{
				ARN:     arn,
				Address: "aws_instance.app",
				ScopeID: "state_snapshot:s3:abc",
			},
		},
	}

	evaluation, totalEvaluated, _, err := evaluateAWSCloudRuntimeDriftRulePack(
		rules.AWSCloudRuntimeDriftRulePack(),
		rows,
		"aws:123456789012:us-east-1",
	)
	if err != nil {
		t.Fatalf("evaluateAWSCloudRuntimeDriftRulePack() error = %v", err)
	}
	if totalEvaluated != 2 {
		t.Fatalf("totalEvaluated = %d, want 2", totalEvaluated)
	}
	if len(evaluation.Results) != 2 {
		t.Fatalf("len(evaluation.Results) = %d, want 2", len(evaluation.Results))
	}
	for _, res := range evaluation.Results {
		if res.Candidate.State != model.CandidateStateAmbiguous {
			t.Fatalf("competing candidate %q state = %q, want %q (abstain_ambiguous, never lexicographic tie-break)",
				res.Candidate.ID, res.Candidate.State, model.CandidateStateAmbiguous)
		}
	}
	if admitted := admittedAWSCloudRuntimeDriftCandidates(evaluation); len(admitted) != 0 {
		t.Fatalf("admitted = %d, want 0 when competing candidates share the same ARN", len(admitted))
	}
}

func TestEvaluateAWSCloudRuntimeDriftRulePackEvaluatesSingleCoherentSortedPass(t *testing.T) {
	t.Parallel()

	const (
		zInstanceARN = "arn:aws:s3:::z-later-bucket"
		aLaunchARN   = "arn:aws:ec2:us-east-1:123456789012:launch-template/a-earlier"
	)
	versionsReg := `[{"version_number":1,"ami_id":"ami-1","ami_creation_date":"2026-03-01T00:00:00Z"},{"version_number":2,"ami_id":"ami-2","ami_creation_date":"2025-01-01T00:00:00Z"}]`

	rows := []cloudruntime.AddressedRow{
		{
			ARN:         zInstanceARN,
			FindingKind: cloudruntime.FindingKindOrphanedCloudResource,
			Cloud: &cloudruntime.ResourceRow{
				ARN:     zInstanceARN,
				ScopeID: "aws:123456789012:us-east-1",
			},
		},
		{
			ARN:          aLaunchARN,
			ResourceType: "aws_ec2_launch_template",
			Cloud: &cloudruntime.ResourceRow{
				ARN:          aLaunchARN,
				ResourceID:   "lt-a-earlier",
				ResourceType: "aws_ec2_launch_template",
				ScopeID:      "aws:123456789012:us-east-1",
				Attributes: map[string]string{
					"default_version_number":   "2",
					"launch_template_versions": versionsReg,
				},
			},
			State: &cloudruntime.ResourceRow{
				ARN:          aLaunchARN,
				Address:      "aws_launch_template.web",
				ResourceType: "aws_launch_template",
				ScopeID:      "state_snapshot:s3:abc",
			},
			Config: &cloudruntime.ResourceRow{
				Address:      "aws_launch_template.web",
				ResourceType: "aws_launch_template",
				ScopeID:      "repo:infra",
			},
		},
	}

	evaluation, totalEvaluated, _, err := evaluateAWSCloudRuntimeDriftRulePack(
		rules.AWSCloudRuntimeDriftRulePack(),
		rows,
		"aws:123456789012:us-east-1",
	)
	if err != nil {
		t.Fatalf("evaluateAWSCloudRuntimeDriftRulePack() error = %v", err)
	}
	if totalEvaluated != 2 || len(evaluation.Results) != 2 {
		t.Fatalf("totalEvaluated=%d len(Results)=%d, want 2/2", totalEvaluated, len(evaluation.Results))
	}
	if evaluation.Results[0].Candidate.CorrelationKey > evaluation.Results[1].Candidate.CorrelationKey {
		t.Fatalf("Results not coherently sorted in single pass: [0]=%q [1]=%q",
			evaluation.Results[0].Candidate.CorrelationKey, evaluation.Results[1].Candidate.CorrelationKey)
	}
}
