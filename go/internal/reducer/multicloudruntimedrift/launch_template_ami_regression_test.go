// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package multicloudruntimedrift

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/cloudinventory"
	"github.com/eshu-hq/eshu/go/internal/correlation/drift/cloudruntime"
	"github.com/eshu-hq/eshu/go/internal/correlation/drift/multicloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

func TestMultiCloudRuntimeDriftHandlerEmitsLaunchTemplateAMIRegression(t *testing.T) {
	t.Parallel()

	const (
		ltARN = "arn:aws:ec2:us-east-1:123456789012:launch-template/lt-0123456789abcdef0"
		ltUID = "aws:123456789012:us-east-1:aws_ec2_launch_template:lt-0123456789abcdef0"
	)

	versionsJSON, err := json.Marshal([]map[string]any{
		{
			"version_number":         1,
			"ami_id":                 "ami-0fedcba9876543210",
			"ami_creation_date":      "2026-03-01T00:00:00Z",
			"ami_critical_cve_count": 0,
		},
		{
			"version_number":         2,
			"ami_id":                 "ami-0123456789abcdef0",
			"ami_creation_date":      "2025-11-01T00:00:00Z",
			"ami_critical_cve_count": 3,
		},
	})
	if err != nil {
		t.Fatalf("marshal versions: %v", err)
	}

	patchedJSON, err := json.Marshal([]map[string]any{
		{
			"version_number":         1,
			"ami_id":                 "ami-0123456789abcdef0",
			"ami_creation_date":      "2025-11-01T00:00:00Z",
			"ami_critical_cve_count": 3,
		},
		{
			"version_number":         2,
			"ami_id":                 "ami-0fedcba9876543210",
			"ami_creation_date":      "2026-03-01T00:00:00Z",
			"ami_critical_cve_count": 0,
		},
	})
	if err != nil {
		t.Fatalf("marshal patched versions: %v", err)
	}

	rows := []multicloud.Row{
		{
			Provider:         cloudinventory.ProviderAWS,
			RawIdentity:      ltARN,
			CloudResourceUID: ltUID,
			ResourceType:     "aws_ec2_launch_template",
			ScopeID:          "aws:123456789012:us-east-1:ec2",
			Cloud: &cloudruntime.ResourceRow{
				ARN:          ltARN,
				ResourceID:   "lt-0123456789abcdef0",
				ResourceType: "aws_ec2_launch_template",
				ScopeID:      "aws:123456789012:us-east-1:ec2",
				Attributes: map[string]string{
					"default_version":          "2",
					"latest_version":           "2",
					"launch_template_versions": string(versionsJSON),
				},
			},
			State: &cloudruntime.ResourceRow{
				ARN:          ltARN,
				ResourceType: "aws_launch_template",
				Address:      "module.web.aws_launch_template.app",
				ScopeID:      "tfstate:prod:web",
				Attributes: map[string]string{
					"git_repo_url": "https://github.com/example-org/infra-web",
				},
			},
			Config: &cloudruntime.ResourceRow{
				ResourceType: "aws_launch_template",
				Address:      "module.web.aws_launch_template.app",
				ScopeID:      "git:example-org/infra-web",
			},
		},
		{
			Provider:         cloudinventory.ProviderAWS,
			RawIdentity:      "arn:aws:ec2:us-east-1:123456789012:launch-template/lt-00000000000000002",
			CloudResourceUID: "aws:123456789012:us-east-1:aws_ec2_launch_template:lt-00000000000000002",
			ResourceType:     "aws_ec2_launch_template",
			ScopeID:          "aws:123456789012:us-east-1:ec2",
			Cloud: &cloudruntime.ResourceRow{
				ARN:          "arn:aws:ec2:us-east-1:123456789012:launch-template/lt-00000000000000002",
				ResourceID:   "lt-00000000000000002",
				ResourceType: "aws_ec2_launch_template",
				Attributes: map[string]string{
					"default_version":          "2",
					"launch_template_versions": string(patchedJSON),
				},
			},
		},
		{
			Provider:         cloudinventory.ProviderAWS,
			RawIdentity:      "arn:aws:ec2:us-east-1:123456789012:launch-template/lt-00000000000000003",
			CloudResourceUID: "aws:123456789012:us-east-1:aws_ec2_launch_template:lt-00000000000000003",
			ResourceType:     "aws_ec2_launch_template",
			ScopeID:          "aws:123456789012:us-east-1:ec2",
			Cloud: &cloudruntime.ResourceRow{
				ARN:          "arn:aws:ec2:us-east-1:123456789012:launch-template/lt-00000000000000003",
				ResourceID:   "lt-00000000000000003",
				ResourceType: "aws_ec2_launch_template",
				Attributes: map[string]string{
					"default_version":          "bad-version",
					"launch_template_versions": string(versionsJSON),
				},
			},
		},
		{
			Provider:     cloudinventory.ProviderAWS,
			ResourceType: "aws_ec2_launch_template",
		},
	}

	var logBuf bytes.Buffer
	writer := &stubMultiCloudRuntimeDriftFindingWriter{}
	handler := MultiCloudRuntimeDriftHandler{
		EvidenceLoader: &stubMultiCloudRuntimeDriftEvidenceLoader{rows: rows},
		Writer:         writer,
		Logger:         slog.New(slog.NewJSONHandler(&logBuf, nil)),
	}

	res, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-lt-reg-1",
		Domain:       reducercontract.DomainMultiCloudRuntimeDrift,
		ScopeID:      "aws:123456789012:us-east-1:ec2",
		GenerationID: "gen-lt-1",
		SourceSystem: "aws-collector",
		Cause:        "fact_ingested",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if res.CanonicalWrites != 1 {
		t.Fatalf("CanonicalWrites = %d, want 1", res.CanonicalWrites)
	}
	if len(writer.write.Candidates) != 1 {
		t.Fatalf("len(Candidates) = %d, want 1", len(writer.write.Candidates))
	}
	cand := writer.write.Candidates[0]
	if got := multicloud.FindingKindFromCandidate(cand); got != string(cloudruntime.FindingKindLaunchTemplateAMIRegression) {
		t.Fatalf("finding_kind = %q, want %q", got, cloudruntime.FindingKindLaunchTemplateAMIRegression)
	}
	if cand.CorrelationKey != ltUID {
		t.Fatalf("CorrelationKey = %q, want %q", cand.CorrelationKey, ltUID)
	}
	if got := multiCloudRuntimeEvidenceValue(cand, multicloud.EvidenceTypeStateResource, "resource_address"); got != "module.web.aws_launch_template.app" {
		t.Fatalf("linked terraform state = %q, want module.web.aws_launch_template.app", got)
	}
	if got := multiCloudRuntimeEvidenceValue(cand, cloudruntime.EvidenceTypeLaunchTemplateAMIRegression, "linked_git_repo"); got != "https://github.com/example-org/infra-web" {
		t.Fatalf("linked_git_repo = %q, want https://github.com/example-org/infra-web", got)
	}
	logged := logBuf.String()
	for _, want := range []string{
		`"msg":"launch template ami regression evaluation completed"`,
		`"evaluated":3`,
		`"regressions_detected":1`,
		`"ambiguous_count":1`,
		`"verified_iac_linked_count":1`,
	} {
		if !strings.Contains(logged, want) {
			t.Fatalf("structured log missing %s:\n%s", want, logged)
		}
	}
}
