// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package schemadecode

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu-sdk/factschema"
	securityfindingv1 "github.com/eshu-hq/eshu-sdk/factschema/securityfinding/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

func TestDecodeCloudSecurityFindingEnrichmentFields(t *testing.T) {
	t.Parallel()

	env := facts.Envelope{
		FactKind:      factschema.FactKindCloudSecurityFinding,
		SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"provider":           "aws",
			"source_service":     "inspector2",
			"account_id":         "123456789012",
			"region":             "us-east-1",
			"finding_id":         "insp-001",
			"dedup_key":          "arn:aws:inspector2:us-east-1:123456789012:finding/insp-001",
			"finding_type":       "PACKAGE_VULNERABILITY",
			"severity_label":     securityfindingv1.SeverityLabelCritical,
			"record_state":       securityfindingv1.RecordStateActive,
			"fix_available":      true,
			"exploit_available":  true,
			"epss_score":         0.91,
			"cve_id":             "CVE-2026-12345",
			"package_name":       "openssl",
			"installed_version":  "3.0.11-1",
			"fixed_version":      "3.0.13-1",
			"remediation_action": "Upgrade openssl to 3.0.13-1",
			"archived_count":     int64(3),
			"affected_resources": []any{
				map[string]any{
					"resource_type":       "aws_ecr_image",
					"resource_id":         "sha256:abcdef0123456789",
					"resource_arn":        "arn:aws:ecr:us-east-1:123456789012:repository/app/sha256:abcdef0123456789",
					"correlation_anchors": []any{"sha256:abcdef0123456789"},
					"platform":            "LINUX_AMD64",
					"image_digest":        "sha256:abcdef0123456789",
					"image_tags":          []any{"v1.2.3", "latest"},
					"repository_name":     "app/backend",
				},
			},
		},
	}

	got, err := DecodeCloudSecurityFinding(env)
	if err != nil {
		t.Fatalf("DecodeCloudSecurityFinding() error = %v", err)
	}
	if got.FixAvailable == nil || !*got.FixAvailable {
		t.Fatalf("FixAvailable = %v, want true", got.FixAvailable)
	}
	if got.ExploitAvailable == nil || !*got.ExploitAvailable {
		t.Fatalf("ExploitAvailable = %v, want true", got.ExploitAvailable)
	}
	if got.EPSSScore == nil || *got.EPSSScore != 0.91 {
		t.Fatalf("EPSSScore = %v, want 0.91", got.EPSSScore)
	}
	if got.CVEID == nil || *got.CVEID != "CVE-2026-12345" {
		t.Fatalf("CVEID = %v, want CVE-2026-12345", got.CVEID)
	}
	if got.PackageName == nil || *got.PackageName != "openssl" {
		t.Fatalf("PackageName = %v, want openssl", got.PackageName)
	}
	if got.InstalledVersion == nil || *got.InstalledVersion != "3.0.11-1" {
		t.Fatalf("InstalledVersion = %v, want 3.0.11-1", got.InstalledVersion)
	}
	if got.FixedVersion == nil || *got.FixedVersion != "3.0.13-1" {
		t.Fatalf("FixedVersion = %v, want 3.0.13-1", got.FixedVersion)
	}
	if got.RemediationAction == nil || *got.RemediationAction != "Upgrade openssl to 3.0.13-1" {
		t.Fatalf("RemediationAction = %v", got.RemediationAction)
	}
	if got.ArchivedCount == nil || *got.ArchivedCount != 3 {
		t.Fatalf("ArchivedCount = %v, want 3", got.ArchivedCount)
	}
	if len(got.AffectedResources) != 1 {
		t.Fatalf("len(AffectedResources) = %d, want 1", len(got.AffectedResources))
	}
	res := got.AffectedResources[0]
	if res.Platform == nil || *res.Platform != "LINUX_AMD64" {
		t.Fatalf("AffectedResource.Platform = %v, want LINUX_AMD64", res.Platform)
	}
	if res.ImageDigest == nil || *res.ImageDigest != "sha256:abcdef0123456789" {
		t.Fatalf("AffectedResource.ImageDigest = %v", res.ImageDigest)
	}
	if len(res.ImageTags) != 2 || res.ImageTags[0] != "v1.2.3" || res.ImageTags[1] != "latest" {
		t.Fatalf("AffectedResource.ImageTags = %v", res.ImageTags)
	}
	if res.RepositoryName == nil || *res.RepositoryName != "app/backend" {
		t.Fatalf("AffectedResource.RepositoryName = %v", res.RepositoryName)
	}
}

func TestDecodeCloudResourceVulnerabilityPosture(t *testing.T) {
	t.Parallel()

	env := facts.Envelope{
		FactKind:      factschema.FactKindCloudResourceVulnerabilityPosture,
		SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"provider":                            "aws",
			"source_service":                      "inspector2",
			"account_id":                          "123456789012",
			"region":                              "us-east-1",
			"resource_type":                       "aws_ec2_instance",
			"resource_id":                         "i-0123456789abcdef0",
			"scan_status":                         securityfindingv1.ScanStatusActive,
			"critical_count":                      int64(2),
			"high_count":                          int64(5),
			"medium_count":                        int64(10),
			"low_count":                           int64(3),
			"informational_count":                 int64(0),
			"total_findings_count":                int64(20),
			"public_exploit_count":                int64(1),
			"critical_with_exploit_and_fix_count": int64(1),
			"fix_os_update":                       int64(4),
			"fix_kernel_reboot":                   int64(1),
			"fix_app_dep":                         int64(2),
			"no_fix_yet":                          int64(1),
			"platform":                            "AMAZON_LINUX_2023",
			"truncated":                           false,
			"last_scanned_at":                     "2026-12-10T12:00:00Z",
			"observed_at":                         "2026-12-10T12:05:00Z",
		},
	}

	got, err := DecodeCloudResourceVulnerabilityPosture(env)
	if err != nil {
		t.Fatalf("DecodeCloudResourceVulnerabilityPosture() error = %v", err)
	}
	if got.ResourceID != "i-0123456789abcdef0" || got.ScanStatus != securityfindingv1.ScanStatusActive {
		t.Fatalf("got = %+v", got)
	}
	if got.CriticalCount != 2 || got.CriticalWithExploitAndFixCount != 1 {
		t.Fatalf("counts = %+v", got)
	}

	// Missing required field dead-letters as input_invalid.
	delete(env.Payload, "scan_status")
	_, err = DecodeCloudResourceVulnerabilityPosture(env)
	requireInputInvalidQuarantine(t, err, factschema.FactKindCloudResourceVulnerabilityPosture, "scan_status")
}

func TestDecodeCloudTrustedAdvisorCheck(t *testing.T) {
	t.Parallel()

	env := facts.Envelope{
		FactKind:      factschema.FactKindCloudTrustedAdvisorCheck,
		SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"provider":           "aws",
			"account_id":         "123456789012",
			"check_id":           "check-s3-public",
			"dedup_key":          "ta:123456789012:check-s3-public",
			"name":               "Amazon S3 Bucket Permissions",
			"status":             securityfindingv1.TrustedAdvisorStatusError,
			"source":             securityfindingv1.TrustedAdvisorSourceTACheck,
			"error_count":        int64(2),
			"warning_count":      int64(1),
			"ok_count":           int64(10),
			"suppressed_count":   int64(0),
			"aws_service":        "s3",
			"recommended_action": "Enable S3 Block Public Access",
			"last_updated_at":    "2026-12-10T12:00:00Z",
		},
	}

	got, err := DecodeCloudTrustedAdvisorCheck(env)
	if err != nil {
		t.Fatalf("DecodeCloudTrustedAdvisorCheck() error = %v", err)
	}
	if got.CheckID != "check-s3-public" || got.Status != securityfindingv1.TrustedAdvisorStatusError {
		t.Fatalf("got = %+v", got)
	}

	// Invalid enum value dead-letters as input_invalid naming the field.
	env.Payload["status"] = "BROKEN"
	_, err = DecodeCloudTrustedAdvisorCheck(env)
	requireInputInvalidQuarantine(t, err, factschema.FactKindCloudTrustedAdvisorCheck, "status")
	if !strings.Contains(err.Error(), "status") {
		t.Fatalf("invalid enum error %q does not mention status", err.Error())
	}

	// Missing required field dead-letters as input_invalid naming the field.
	delete(env.Payload, "status")
	_, err = DecodeCloudTrustedAdvisorCheck(env)
	requireInputInvalidQuarantine(t, err, factschema.FactKindCloudTrustedAdvisorCheck, "status")
}

func TestDecodeCloudTrustedAdvisorResource(t *testing.T) {
	t.Parallel()

	env := facts.Envelope{
		FactKind:      factschema.FactKindCloudTrustedAdvisorResource,
		SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"provider":           "aws",
			"account_id":         "123456789012",
			"check_id":           "check-s3-public",
			"resource_id":        "ta-res-001",
			"dedup_key":          "ta-res:123456789012:check-s3-public:ta-res-001",
			"status":             securityfindingv1.TrustedAdvisorStatusWarning,
			"source":             securityfindingv1.TrustedAdvisorSourceTACheck,
			"aws_service":        "s3",
			"resource_arn":       "arn:aws:s3:::example-bucket",
			"target_resource_id": "example-bucket",
			"is_excluded":        false,
			"metadata":           map[string]any{"region": "us-east-1"},
			"last_updated_at":    "2026-12-10T12:00:00Z",
		},
	}

	got, err := DecodeCloudTrustedAdvisorResource(env)
	if err != nil {
		t.Fatalf("DecodeCloudTrustedAdvisorResource() error = %v", err)
	}
	if got.ResourceID != "ta-res-001" || got.Status != securityfindingv1.TrustedAdvisorStatusWarning {
		t.Fatalf("got = %+v", got)
	}

	// Missing required field dead-letters as input_invalid.
	delete(env.Payload, "resource_id")
	_, err = DecodeCloudTrustedAdvisorResource(env)
	requireInputInvalidQuarantine(t, err, factschema.FactKindCloudTrustedAdvisorResource, "resource_id")
}
