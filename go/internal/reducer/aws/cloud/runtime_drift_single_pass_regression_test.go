// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"bytes"
	"context"
	"log/slog"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/drift/cloudruntime"
	"github.com/eshu-hq/eshu/go/internal/correlation/model"
	"github.com/eshu-hq/eshu/go/internal/correlation/rules"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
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
		rules.MultiCloudRuntimeDriftRulePack(),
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
		rules.MultiCloudRuntimeDriftRulePack(),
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

func TestUnifiedMultiCloudPackSeparatesFindingAxesOnSameARN(t *testing.T) {
	t.Parallel()

	const launchARN = "arn:aws:ec2:us-east-1:123456789012:launch-template/lt-axis-sep"
	versionsReg := `[{"version_number":1,"ami_id":"ami-1","ami_creation_date":"2026-03-01T00:00:00Z"},{"version_number":2,"ami_id":"ami-2","ami_creation_date":"2025-01-01T00:00:00Z"}]`

	rows := []cloudruntime.AddressedRow{
		{
			ARN:          launchARN,
			ResourceType: "aws_ec2_launch_template",
			FindingKind:  cloudruntime.FindingKindOrphanedCloudResource,
			Cloud: &cloudruntime.ResourceRow{
				ARN:          launchARN,
				ResourceID:   "lt-axis-sep",
				ResourceType: "aws_ec2_launch_template",
				ScopeID:      "aws:123456789012:us-east-1",
				Attributes: map[string]string{
					"default_version_number":   "2",
					"launch_template_versions": versionsReg,
				},
			},
		},
	}

	evaluation, totalEvaluated, _, err := evaluateAWSCloudRuntimeDriftRulePack(
		rules.MultiCloudRuntimeDriftRulePack(),
		rows,
		"aws:123456789012:us-east-1",
	)
	if err != nil {
		t.Fatalf("evaluateAWSCloudRuntimeDriftRulePack() error = %v", err)
	}
	if totalEvaluated != 2 {
		t.Fatalf("totalEvaluated = %d, want 2 (runtime_drift + launch_template_ami_regression)", totalEvaluated)
	}
	admitted := admittedAWSCloudRuntimeDriftCandidates(evaluation)
	if len(admitted) != 2 {
		t.Fatalf("admitted = %d, want 2 (finding_axis group_by must keep runtime_drift and launch_template_ami_regression distinct on same ARN)", len(admitted))
	}
}

func TestAWSCloudRuntimeDriftHandlerWritesAdmittedAndAbstainsZeroWritesOnCompetingARN(t *testing.T) {
	t.Parallel()

	const (
		scopeID = "aws:123456789012:us-east-1"
		arn     = "arn:aws:ec2:us-east-1:123456789012:instance/i-handle-regression"
	)

	t.Run("positive_admitted_writes_finding", func(t *testing.T) {
		t.Parallel()

		var logs bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
		writer := &stubAWSCloudRuntimeDriftFindingWriter{}
		handler := AWSCloudRuntimeDriftHandler{
			EvidenceLoader: &stubAWSCloudRuntimeDriftEvidenceLoader{
				rows: []cloudruntime.AddressedRow{{
					ARN:          arn,
					ResourceType: "aws_ec2_instance",
					FindingKind:  cloudruntime.FindingKindOrphanedCloudResource,
					Cloud: &cloudruntime.ResourceRow{
						ARN:          arn,
						ResourceID:   "i-handle-regression",
						ResourceType: "aws_ec2_instance",
						ScopeID:      scopeID,
					},
				}},
			},
			Writer:             writer,
			Logger:             logger,
			FencingTokenIssuer: &stubAWSCloudRuntimeDriftFencingTokenIssuer{tokens: []int64{1}},
		}

		res, err := handler.Handle(context.Background(), reducercontract.Intent{
			IntentID:        "intent-aws-positive",
			Domain:          reducercontract.DomainAWSCloudRuntimeDrift,
			ScopeID:         scopeID,
			GenerationID:    "gen-aws-1",
			SourceSystem:    "aws",
			Cause:           "positive_regression_test",
			RelatedScopeIDs: []string{scopeID},
		})
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if res.Status != reducercontract.ResultStatusSucceeded {
			t.Fatalf("Status = %q, want succeeded", res.Status)
		}
		if res.CanonicalWrites != 1 {
			t.Fatalf("CanonicalWrites = %d, want 1", res.CanonicalWrites)
		}
		if writer.calls != 1 {
			t.Fatalf("writer calls = %d, want 1", writer.calls)
		}
		if len(writer.write.Candidates) != 1 {
			t.Fatalf("written candidates = %d, want 1", len(writer.write.Candidates))
		}
		if writer.write.Candidates[0].CorrelationKey != arn {
			t.Fatalf("written candidate key = %q, want %q", writer.write.Candidates[0].CorrelationKey, arn)
		}
		if entries := decodeJSONLogLines(t, logs.String()); len(entries) != 0 {
			t.Fatalf("WARN logs = %d, want 0 when no ambiguous candidates abstained:\n%s", len(entries), logs.String())
		}
	})

	t.Run("ambiguous_competing_candidates_write_zero_findings", func(t *testing.T) {
		t.Parallel()

		var logs bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
		writer := &stubAWSCloudRuntimeDriftFindingWriter{}
		handler := AWSCloudRuntimeDriftHandler{
			EvidenceLoader: &stubAWSCloudRuntimeDriftEvidenceLoader{
				rows: []cloudruntime.AddressedRow{
					{
						ARN:         arn,
						FindingKind: cloudruntime.FindingKindOrphanedCloudResource,
						Cloud: &cloudruntime.ResourceRow{
							ARN:     arn,
							ScopeID: scopeID,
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
				},
			},
			Writer:             writer,
			Logger:             logger,
			FencingTokenIssuer: &stubAWSCloudRuntimeDriftFencingTokenIssuer{tokens: []int64{2}},
		}

		res, err := handler.Handle(context.Background(), reducercontract.Intent{
			IntentID:        "intent-aws-ambiguous",
			Domain:          reducercontract.DomainAWSCloudRuntimeDrift,
			ScopeID:         scopeID,
			GenerationID:    "gen-aws-2",
			SourceSystem:    "aws",
			Cause:           "ambiguous_regression_test",
			RelatedScopeIDs: []string{scopeID},
		})
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if res.Status != reducercontract.ResultStatusSucceeded {
			t.Fatalf("Status = %q, want succeeded", res.Status)
		}
		if res.CanonicalWrites != 0 {
			t.Fatalf("CanonicalWrites = %d, want 0 on ambiguous competing ARN", res.CanonicalWrites)
		}
		if writer.calls != 1 {
			t.Fatalf("writer calls = %d, want 1", writer.calls)
		}
		if got := len(writer.write.Candidates); got != 0 {
			t.Fatalf("written candidates = %d, want 0 (abstain_ambiguous, zero findings written)", got)
		}
		entries := decodeJSONLogLines(t, logs.String())
		if len(entries) != 1 {
			t.Fatalf("WARN logs = %d, want 1:\n%s", len(entries), logs.String())
		}
		if got, want := entries[0]["msg"], "aws cloud runtime drift candidates abstained as ambiguous"; got != want {
			t.Fatalf("WARN msg = %v, want %q", got, want)
		}
		if got, want := entries[0]["ambiguous_abstained"], float64(2); got != want {
			t.Fatalf("WARN ambiguous_abstained = %v, want %v", got, want)
		}
		if got, want := entries[0]["drift.pack"], rules.AWSCloudRuntimeDriftPackName; got != want {
			t.Fatalf("WARN drift.pack = %v, want %q", got, want)
		}
	})
}
