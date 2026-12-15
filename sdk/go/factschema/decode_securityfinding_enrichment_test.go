// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

import (
	"encoding/json"
	"math"
	"reflect"
	"testing"

	securityfindingv1 "github.com/eshu-hq/eshu/sdk/go/factschema/securityfinding/v1"
)

func TestDecodeCloudSecurityFinding_EnrichmentAndAffectedResourceFields(t *testing.T) {
	t.Parallel()

	strPtr := func(s string) *string { return &s }
	i64Ptr := func(v int64) *int64 { return &v }
	f64Ptr := func(v float64) *float64 { return &v }
	boolPtr := func(b bool) *bool { return &b }

	t.Run("full enrichment round trip direct and wire JSON", func(t *testing.T) {
		t.Parallel()

		want := securityfindingv1.CloudSecurityFinding{
			Provider:          "aws",
			SourceService:     "inspector2",
			AccountID:         "123456789012",
			Region:            "us-east-1",
			FindingID:         "insp-finding-001",
			DedupKey:          "arn:aws:inspector2:us-east-1:123456789012:finding/insp-finding-001",
			FindingType:       "PACKAGE_VULNERABILITY",
			SeverityLabel:     securityfindingv1.SeverityLabelCritical,
			RecordState:       securityfindingv1.RecordStateActive,
			Category:          strPtr(securityfindingv1.CategoryVulnerability),
			FixAvailable:      boolPtr(true),
			ExploitAvailable:  boolPtr(true),
			EPSSScore:         f64Ptr(0.942),
			CVEID:             strPtr("CVE-2026-12345"),
			PackageName:       strPtr("openssl"),
			InstalledVersion:  strPtr("3.0.11-1"),
			FixedVersion:      strPtr("3.0.13-1"),
			RemediationAction: strPtr("Upgrade openssl package to 3.0.13-1"),
			ArchivedCount:     i64Ptr(2),
			AffectedResources: []securityfindingv1.AffectedResource{
				{
					ResourceType:       strPtr("aws_ecr_image"),
					ResourceID:         strPtr("sha256:abcdef0123456789"),
					ResourceARN:        strPtr("arn:aws:ecr:us-east-1:123456789012:repository/app/sha256:abcdef0123456789"),
					CorrelationAnchors: []string{"sha256:abcdef0123456789"},
					Platform:           strPtr("LINUX_AMD64"),
					ImageDigest:        strPtr("sha256:abcdef0123456789"),
					ImageTags:          []string{"v1.2.3", "latest"},
					RepositoryName:     strPtr("app/backend"),
				},
			},
		}
		assertSecurityFindingRoundTrip(t, want)
	})

	t.Run("explicit zero enrichment values survive distinct from nil", func(t *testing.T) {
		t.Parallel()

		want := securityfindingv1.CloudSecurityFinding{
			Provider:         "aws",
			SourceService:    "guardduty",
			AccountID:        "123456789012",
			Region:           "us-east-1",
			FindingID:        "gd-finding-zero",
			DedupKey:         "arn:aws:guardduty:us-east-1:123456789012:detector/det-1/finding/gd-finding-zero",
			FindingType:      "Recon:EC2/PortProbeUnprotectedPort",
			SeverityLabel:    securityfindingv1.SeverityLabelLow,
			RecordState:      securityfindingv1.RecordStateArchived,
			FixAvailable:     boolPtr(false),
			ExploitAvailable: boolPtr(false),
			EPSSScore:        f64Ptr(0),
			ArchivedCount:    i64Ptr(0),
		}
		assertSecurityFindingRoundTrip(t, want)
	})

	t.Run("minimal payload omits new optional keys", func(t *testing.T) {
		t.Parallel()

		want := securityfindingv1.CloudSecurityFinding{
			Provider:      "aws",
			SourceService: "guardduty",
			AccountID:     "123456789012",
			Region:        "us-east-1",
			FindingID:     "gd-finding-min",
			DedupKey:      "arn:aws:guardduty:us-east-1:123456789012:detector/det-1/finding/gd-finding-min",
			FindingType:   "Recon:EC2/PortProbeUnprotectedPort",
			SeverityLabel: securityfindingv1.SeverityLabelLow,
			RecordState:   securityfindingv1.RecordStateActive,
		}
		payload, err := EncodeCloudSecurityFinding(want)
		if err != nil {
			t.Fatalf("EncodeCloudSecurityFinding() error = %v", err)
		}
		for _, optKey := range []string{
			"fix_available", "exploit_available", "epss_score", "cve_id",
			"package_name", "installed_version", "fixed_version",
			"remediation_action", "archived_count",
		} {
			if _, present := payload[optKey]; present {
				t.Fatalf("absent optional key %q unexpectedly encoded", optKey)
			}
		}
		got, err := DecodeCloudSecurityFinding(securityFindingEnvelope("1.0.0", payload))
		if err != nil {
			t.Fatalf("DecodeCloudSecurityFinding() error = %v", err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("round-trip mismatch:\ngot:  %#v\nwant: %#v", got, want)
		}
	})

	t.Run("json.Number boundary values for epss_score and archived_count", func(t *testing.T) {
		t.Parallel()

		payload := validSecurityFindingPayload()
		payload["epss_score"] = json.Number("1.0")
		payload["archived_count"] = json.Number("0")
		got, err := DecodeCloudSecurityFinding(securityFindingEnvelope("1.0.0", payload))
		if err != nil {
			t.Fatalf("DecodeCloudSecurityFinding(valid json.Number bounds) error = %v", err)
		}
		if got.EPSSScore == nil || *got.EPSSScore != 1.0 {
			t.Fatalf("EPSSScore = %v, want 1.0", got.EPSSScore)
		}
		if got.ArchivedCount == nil || *got.ArchivedCount != 0 {
			t.Fatalf("ArchivedCount = %v, want 0", got.ArchivedCount)
		}
	})
}

func TestDecodeCloudSecurityFinding_ValidatesEnrichmentNumericBounds(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		field string
		value any
	}{
		{name: "epss_score negative", field: "epss_score", value: -0.01},
		{name: "epss_score above 1", field: "epss_score", value: 1.01},
		{name: "epss_score NaN", field: "epss_score", value: math.NaN()},
		{name: "epss_score +Inf", field: "epss_score", value: math.Inf(1)},
		{name: "epss_score -Inf", field: "epss_score", value: math.Inf(-1)},
		{name: "epss_score json.Number above 1", field: "epss_score", value: json.Number("1.5")},
		{name: "archived_count negative", field: "archived_count", value: int64(-1)},
		{name: "archived_count negative json.Number", field: "archived_count", value: json.Number("-1")},
		{name: "archived_count fractional json.Number", field: "archived_count", value: json.Number("1.5")},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			payload := validSecurityFindingPayload()
			payload[tc.field] = tc.value
			got, err := DecodeCloudSecurityFinding(securityFindingEnvelope("1.0.0", payload))
			assertSecurityFindingInputInvalid(t, err, "", tc.field)
			if !reflect.DeepEqual(got, securityfindingv1.CloudSecurityFinding{}) {
				t.Fatalf("got non-zero struct on error: %#v", got)
			}
		})
	}
}

func TestDecodeCloudSecurityFinding_ActorSessionIdentityAndSampleFlag(t *testing.T) {
	t.Parallel()

	strPtr := func(s string) *string { return &s }
	boolPtr := func(b bool) *bool { return &b }

	base := func() securityfindingv1.CloudSecurityFinding {
		return securityfindingv1.CloudSecurityFinding{
			Provider:      "aws",
			SourceService: "guardduty",
			AccountID:     "123456789012",
			Region:        "us-east-1",
			FindingID:     "gd-finding-session",
			DedupKey:      "arn:aws:guardduty:us-east-1:123456789012:detector/det-1/finding/gd-finding-session",
			FindingType:   "UnauthorizedAccess:IAMUser/InstanceCredentialExfiltration.OutsideAWS",
			SeverityLabel: securityfindingv1.SeverityLabelHigh,
			RecordState:   securityfindingv1.RecordStateActive,
		}
	}

	t.Run("assumed role session identity and is_sample round trip", func(t *testing.T) {
		t.Parallel()
		want := base()
		want.IsSample = boolPtr(true)
		want.ActorSummary = &securityfindingv1.ActorSummary{
			PrincipalARN:    strPtr("arn:aws:sts::123456789012:assumed-role/example-role/alice@example.com"),
			PrincipalType:   strPtr("AssumedRole"),
			PrincipalID:     strPtr("AROAEXAMPLEPRINCIPAL:alice@example.com"),
			RoleSessionName: strPtr("alice@example.com"),
			UserName:        strPtr("example-role"),
		}
		assertSecurityFindingRoundTrip(t, want)
	})

	t.Run("omitted session and sample keys decode to nil and are not re-encoded", func(t *testing.T) {
		t.Parallel()
		payload := validSecurityFindingPayload()
		payload["actor_summary"] = map[string]any{
			"principal_arn":  "arn:aws:iam::123456789012:role/example-app-role",
			"principal_type": "AssumedRole",
		}
		got, err := DecodeCloudSecurityFinding(securityFindingEnvelope("1.0.0", payload))
		if err != nil {
			t.Fatalf("DecodeCloudSecurityFinding() error = %v", err)
		}
		if got.IsSample != nil {
			t.Fatalf("IsSample = %v, want nil", *got.IsSample)
		}
		if got.ActorSummary == nil || got.ActorSummary.PrincipalID != nil || got.ActorSummary.RoleSessionName != nil || got.ActorSummary.UserName != nil {
			t.Fatalf("unexpected ActorSummary = %#v", got.ActorSummary)
		}
		reEncoded, err := EncodeCloudSecurityFinding(got)
		if err != nil {
			t.Fatalf("EncodeCloudSecurityFinding() error = %v", err)
		}
		if _, present := reEncoded["is_sample"]; present {
			t.Fatal("absent is_sample unexpectedly encoded")
		}
	})

	t.Run("wrong types fail closed", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name   string
			mutate func(map[string]any)
		}{
			{"is_sample string", func(p map[string]any) { p["is_sample"] = "true" }},
			{"principal_id number", func(p map[string]any) { p["actor_summary"] = map[string]any{"principal_id": 42} }},
			{"role_session_name bool", func(p map[string]any) { p["actor_summary"] = map[string]any{"role_session_name": true} }},
		} {
			payload := validSecurityFindingPayload()
			tc.mutate(payload)
			if _, err := DecodeCloudSecurityFinding(securityFindingEnvelope("1.0.0", payload)); err == nil {
				t.Fatalf("%s: expected error", tc.name)
			}
		}
	})
}
