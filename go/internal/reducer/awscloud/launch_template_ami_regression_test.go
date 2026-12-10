// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscloud

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/correlation/drift/cloudruntime"
	"github.com/eshu-hq/eshu/go/internal/correlation/rules"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

func TestAWSCloudRuntimeDriftHandlerLaunchTemplateAMIRegressionEndToEndWithRealWriter(t *testing.T) {
	t.Parallel()

	const (
		ltARN    = "arn:aws:ec2:us-east-1:123456789012:launch-template/lt-0123456789abcdef0"
		ltBadARN = "arn:aws:ec2:us-east-1:123456789012:launch-template/lt-0bad0bad0bad0bad0"
		ltAmbARN = "arn:aws:ec2:us-east-1:123456789012:launch-template/lt-0amb0amb0amb0amb0"
	)

	versionsReg := `[{"version_number":1,"ami_id":"ami-0fedcba9876543210","ami_creation_date":"2026-03-01T00:00:00Z","ami_critical_cve_count":0},{"version_number":2,"ami_id":"ami-0123456789abcdef0","ami_creation_date":"2025-10-01T00:00:00Z","ami_critical_cve_count":4}]`

	rows := []cloudruntime.AddressedRow{
		{
			ARN:          ltARN,
			ResourceType: "aws_ec2_launch_template",
			Cloud: &cloudruntime.ResourceRow{
				ARN:          ltARN,
				ResourceID:   "lt-0123456789abcdef0",
				ResourceType: "aws_ec2_launch_template",
				ScopeID:      "aws:123456789012:us-east-1",
				Attributes: map[string]string{
					"default_version_number":   "2",
					"latest_version_number":    "2",
					"launch_template_versions": versionsReg,
				},
			},
			State: &cloudruntime.ResourceRow{
				ARN:          ltARN,
				ResourceID:   "lt-0123456789abcdef0",
				Address:      "module.web.aws_launch_template.app",
				ResourceType: "aws_launch_template",
				ScopeID:      "state_snapshot:s3:abc123",
				Attributes: map[string]string{
					"git_repo_url": "https://github.com/example-org/infra-web",
				},
			},
			Config: &cloudruntime.ResourceRow{
				Address:      "module.web.aws_launch_template.app",
				ResourceType: "aws_launch_template",
				ScopeID:      "repo:infra-web",
				Attributes: map[string]string{
					"git_repo_id": "repo-infra-web",
				},
			},
		},
		{
			ARN:              ltAmbARN,
			ResourceType:     "aws_ec2_launch_template",
			FindingKind:      cloudruntime.FindingKindAmbiguousCloudResource,
			ManagementStatus: cloudruntime.ManagementStatusAmbiguous,
			WarningFlags:     []string{"ambiguous_terraform_state_owner"},
			Cloud: &cloudruntime.ResourceRow{
				ARN:          ltAmbARN,
				ResourceID:   "lt-0amb0amb0amb0amb0",
				ResourceType: "aws_ec2_launch_template",
				ScopeID:      "aws:123456789012:us-east-1",
				Attributes: map[string]string{
					"default_version":          "2",
					"launch_template_versions": versionsReg,
				},
			},
			State: &cloudruntime.ResourceRow{
				ARN:          ltAmbARN,
				Address:      "module.conflict.aws_launch_template.dup",
				ResourceType: "aws_launch_template",
				ScopeID:      "state_snapshot:s3:conflict",
			},
		},
		{
			ARN:          ltBadARN,
			ResourceType: "aws_ec2_launch_template",
			Cloud: &cloudruntime.ResourceRow{
				ARN:          ltBadARN,
				ResourceID:   "lt-0bad0bad0bad0bad0",
				ResourceType: "aws_ec2_launch_template",
				ScopeID:      "aws:123456789012:us-east-1",
				Attributes: map[string]string{
					"default_version":          "2",
					"launch_template_versions": "{not-json",
				},
			},
			State: &cloudruntime.ResourceRow{
				ARN:          ltBadARN,
				Address:      "module.web.aws_launch_template.bad",
				ResourceType: "aws_launch_template",
				ScopeID:      "state_snapshot:s3:abc123",
			},
			Config: &cloudruntime.ResourceRow{
				Address:      "module.web.aws_launch_template.bad",
				ResourceType: "aws_launch_template",
				ScopeID:      "repo:infra-web",
			},
		},
	}

	execer := &fakeAWSCloudRuntimeDriftExecer{}
	var logBuf bytes.Buffer
	handler := AWSCloudRuntimeDriftHandler{
		EvidenceLoader:     &stubAWSCloudRuntimeDriftEvidenceLoader{rows: rows},
		Writer:             PostgresAWSCloudRuntimeDriftWriter{DB: execer},
		FencingTokenIssuer: &stubAWSCloudRuntimeDriftFencingTokenIssuer{tokens: []int64{42}},
		Logger:             slog.New(slog.NewJSONHandler(&logBuf, nil)),
		Now:                func() time.Time { return time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC) },
	}

	res, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-lt-1",
		Domain:       reducercontract.DomainAWSCloudRuntimeDrift,
		ScopeID:      "aws:123456789012:us-east-1",
		GenerationID: "gen-lt-1",
		SourceSystem: "aws",
		Cause:        "launch_template_test",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if !strings.Contains(res.EvidenceSummary, "evaluated=3") || !strings.Contains(res.EvidenceSummary, "launch_template_ami_regression=2") {
		t.Fatalf("EvidenceSummary = %q, want evaluated=3 and launch_template_ami_regression=2", res.EvidenceSummary)
	}

	// Verify real PostgresAWSCloudRuntimeDriftWriter emitted factschema-valid payloads.
	// execer.execs[0] is admission check, middle call(s) are batched inserts, last call is retire.
	if len(execer.execs) < 3 {
		t.Fatalf("expected >= 3 execs (admission, insert, retire), got %d", len(execer.execs))
	}
	writtenRows := decodeBatchedVersionedFactCalls(t, execer.execs[1:len(execer.execs)-1])
	var decodedFindings []map[string]any
	for _, row := range writtenRows {
		var rawMap map[string]any
		if err := json.Unmarshal([]byte(row.Payload), &rawMap); err != nil {
			t.Fatalf("unmarshal written payload: %v", err)
		}
		typed, err := factschema.DecodeReducerAWSCloudRuntimeDriftFinding(factschema.Envelope{
			FactKind:      factschema.FactKindReducerAWSCloudRuntimeDriftFinding,
			SchemaVersion: "1.0.0",
			Payload:       rawMap,
		})
		if err != nil {
			t.Fatalf("DecodeReducerAWSCloudRuntimeDriftFinding() error = %v (payload=%s)", err, row.Payload)
		}
		if typed.FindingKind != string(cloudruntime.FindingKindLaunchTemplateAMIRegression) {
			continue
		}
		decodedFindings = append(decodedFindings, rawMap)
		if typed.ARN == ltARN {
			if typed.ManagementStatus != cloudruntime.ManagementStatusManagedByTerraform {
				t.Fatalf("verified LT management_status = %q, want %q", typed.ManagementStatus, cloudruntime.ManagementStatusManagedByTerraform)
			}
			if typed.MatchedTerraformStateAddress != "module.web.aws_launch_template.app" {
				t.Fatalf("verified LT matched_terraform_state_address = %q", typed.MatchedTerraformStateAddress)
			}
		}
		if typed.ARN == ltAmbARN {
			if typed.ManagementStatus != cloudruntime.ManagementStatusAmbiguous {
				t.Fatalf("ambiguous LT management_status = %q, want %q", typed.ManagementStatus, cloudruntime.ManagementStatusAmbiguous)
			}
			if typed.MatchedTerraformStateAddress != "" {
				t.Fatalf("ambiguous LT must NOT link terraform state, got %q", typed.MatchedTerraformStateAddress)
			}
		}
	}
	if len(decodedFindings) != 2 {
		t.Fatalf("written launch_template_ami_regression findings = %d, want 2", len(decodedFindings))
	}

	// Verify structured log line emitted AFTER durable write succeeded.
	logText := logBuf.String()
	if !strings.Contains(logText, `"msg":"launch template ami regression evaluation completed"`) ||
		!strings.Contains(logText, `"evaluated":3`) ||
		!strings.Contains(logText, `"regressions_detected":2`) ||
		!strings.Contains(logText, `"ambiguous_count":1`) ||
		!strings.Contains(logText, `"verified_iac_linked_count":1`) {
		t.Fatalf("missing expected launch template log fields:\n%s", logText)
	}
}

func TestAWSCloudRuntimeDriftHandlerDoesNotLogLaunchTemplateCompletionOnWriteError(t *testing.T) {
	t.Parallel()

	const ltARN = "arn:aws:ec2:us-east-1:123456789012:launch-template/lt-fail"
	rows := []cloudruntime.AddressedRow{{
		ARN:          ltARN,
		ResourceType: "aws_ec2_launch_template",
		Cloud: &cloudruntime.ResourceRow{
			ARN:          ltARN,
			ResourceID:   "lt-fail",
			ResourceType: "aws_ec2_launch_template",
			Attributes: map[string]string{
				"default_version_number":   "2",
				"launch_template_versions": `[{"version_number":1,"ami_id":"ami-1","ami_creation_date":"2026-03-01T00:00:00Z"},{"version_number":2,"ami_id":"ami-2","ami_creation_date":"2025-01-01T00:00:00Z"}]`,
			},
		},
	}}

	var logBuf bytes.Buffer
	handler := AWSCloudRuntimeDriftHandler{
		EvidenceLoader:     &stubAWSCloudRuntimeDriftEvidenceLoader{rows: rows},
		Writer:             &stubAWSCloudRuntimeDriftFindingWriter{err: errors.New("db write failed")},
		FencingTokenIssuer: &stubAWSCloudRuntimeDriftFencingTokenIssuer{tokens: []int64{7}},
		Logger:             slog.New(slog.NewJSONHandler(&logBuf, nil)),
	}

	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-lt-fail",
		Domain:       reducercontract.DomainAWSCloudRuntimeDrift,
		ScopeID:      "aws:123456789012:us-east-1",
		GenerationID: "gen-lt-fail",
	})
	if err == nil {
		t.Fatal("Handle() error = nil, want write error")
	}
	if strings.Contains(logBuf.String(), "launch template ami regression evaluation completed") {
		t.Fatalf("launch template completion log must NOT be emitted when durable write fails:\n%s", logBuf.String())
	}

	if _, _, _, err := evaluateAWSCloudRuntimeDriftRulePack(rules.RulePack{}, rows, "scope-1"); err == nil {
		t.Fatal("evaluateAWSCloudRuntimeDriftRulePack(invalid pack) error = nil, want error")
	}
}

func TestEvaluateLaunchTemplateAMIRegressionsCountsVerifiedSeparatelyFromUnverified(t *testing.T) {
	t.Parallel()

	const versionsReg = `[{"version_number":1,"ami_id":"ami-1","ami_creation_date":"2026-03-01T00:00:00Z"},{"version_number":2,"ami_id":"ami-2","ami_creation_date":"2025-01-01T00:00:00Z"}]`
	rows := []cloudruntime.AddressedRow{
		{
			ARN:          "arn:aws:ec2:us-east-1:123456789012:launch-template/lt-unverified-1",
			ResourceType: "aws_ec2_launch_template",
			Cloud: &cloudruntime.ResourceRow{
				ARN:          "arn:aws:ec2:us-east-1:123456789012:launch-template/lt-unverified-1",
				ResourceID:   "lt-unverified-1",
				ResourceType: "aws_ec2_launch_template",
				Attributes: map[string]string{
					"default_version_number":   "2",
					"launch_template_versions": versionsReg,
				},
			},
		},
		{
			ARN:          "arn:aws:ec2:us-east-1:123456789012:launch-template/lt-unverified-2",
			ResourceType: "aws_ec2_launch_template",
			Cloud: &cloudruntime.ResourceRow{
				ARN:          "arn:aws:ec2:us-east-1:123456789012:launch-template/lt-unverified-2",
				ResourceID:   "lt-unverified-2",
				ResourceType: "aws_ec2_launch_template",
				Attributes: map[string]string{
					"default_version_number":   "2",
					"launch_template_versions": versionsReg,
				},
			},
		},
	}

	cands, summary := evaluateLaunchTemplateAMIRegressions(rows, "aws:123456789012:us-east-1")
	if len(cands) != 2 || summary.evaluated != 2 || summary.regressionsDetected != 2 || summary.verifiedIaCLinked != 0 {
		t.Fatalf("unverified regressions: len(cands)=%d summary=%+v, want 2 regressions and 0 verifiedIaCLinked", len(cands), summary)
	}
}
