// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestSecurityFindingV1JSONRoundTripAndNoSensitiveTags(t *testing.T) {
	t.Parallel()

	strPtr := func(s string) *string { return &s }
	i64Ptr := func(v int64) *int64 { return &v }
	f64Ptr := func(v float64) *float64 { return &v }
	boolPtr := func(b bool) *bool { return &b }

	t.Run("CloudSecurityFinding", func(t *testing.T) {
		t.Parallel()
		want := CloudSecurityFinding{
			Provider:            "aws",
			SourceService:       "guardduty",
			AccountID:           "123456789012",
			Region:              "us-east-1",
			FindingID:           "finding-001",
			DedupKey:            "arn:aws:guardduty:us-east-1:123456789012:detector/det-1/finding/finding-001",
			FindingType:         "UnauthorizedAccess:IAMUser/InstanceCredentialExfiltration.OutsideAWS",
			SeverityLabel:       SeverityLabelHigh,
			RecordState:         RecordStateActive,
			CollectorInstanceID: strPtr("aws-cloud-prod-1"),
			ProductName:         strPtr("GuardDuty"),
			FindingARN:          strPtr("arn:aws:guardduty:us-east-1:123456789012:detector/det-1/finding/finding-001"),
			DetectorID:          strPtr("det-1"),
			Category:            strPtr(CategoryThreat),
			Title:               strPtr("Instance credentials used outside AWS"),
			SeverityScore:       f64Ptr(80.5),
			WorkflowStatus:      strPtr(WorkflowStatusNew),
			FirstSeenAt:         strPtr("2026-12-08T17:00:00Z"),
			LastSeenAt:          strPtr("2026-12-08T17:30:00Z"),
			EventCount:          i64Ptr(3),
			ActionType:          strPtr("AWS_API_CALL"),
			ActionSummary: &ActionSummary{
				ServiceName: strPtr("s3"),
				Operation:   strPtr("ListBuckets"),
				Direction:   strPtr("OUTBOUND"),
				Protocol:    strPtr("TCP"),
				RemotePort:  i64Ptr(443),
				Domain:      strPtr("s3.us-east-1.amazonaws.com"),
				Blocked:     boolPtr(false),
			},
			ActorSummary: &ActorSummary{
				PrincipalARN:    strPtr("arn:aws:iam::123456789012:role/app-role"),
				PrincipalType:   strPtr("AssumedRole"),
				PrincipalID:     strPtr("AROAEXAMPLEPRINCIPAL:alice@example.com"),
				RoleSessionName: strPtr("alice@example.com"),
				UserName:        strPtr("app-role"),
				AccessKeyID:     strPtr("ASIAEXAMPLEKEYID1234"),
				RemoteIP:        strPtr("198.51.100.42"),
				RemoteASN:       strPtr("AS64512"),
				RemoteCountry:   strPtr("US"),
				UserAgent:       strPtr("aws-cli/2.15.0"),
			},
			AffectedResources: []AffectedResource{
				{
					ResourceType:       strPtr("aws_ecr_image"),
					ResourceID:         strPtr("sha256:abcdef0123456789"),
					ResourceARN:        strPtr("arn:aws:ecr:us-east-1:123456789012:repository/app/sha256:abcdef0123456789"),
					CorrelationAnchors: []string{"sha256:abcdef0123456789"},
					Platform:           strPtr("LINUX_AMD64"),
					ImageDigest:        strPtr("sha256:abcdef0123456789"),
					ImageTags:          []string{"v1.2.3"},
					RepositoryName:     strPtr("app/backend"),
				},
			},
			ConsoleURL:        strPtr("https://console.aws.amazon.com/guardduty/home?region=us-east-1#/findings"),
			FixAvailable:      boolPtr(true),
			ExploitAvailable:  boolPtr(true),
			EPSSScore:         f64Ptr(0.87),
			CVEID:             strPtr("CVE-2026-12345"),
			PackageName:       strPtr("openssl"),
			InstalledVersion:  strPtr("3.0.11-1"),
			FixedVersion:      strPtr("3.0.13-1"),
			RemediationAction: strPtr("Upgrade openssl to 3.0.13-1"),
			ArchivedCount:     i64Ptr(1),
			IsSample:          boolPtr(true),
		}
		assertJSONRoundTrip(t, want)
	})

	t.Run("CloudResourceVulnerabilityPosture", func(t *testing.T) {
		t.Parallel()
		want := CloudResourceVulnerabilityPosture{
			Provider:                       "aws",
			SourceService:                  "inspector2",
			AccountID:                      "123456789012",
			Region:                         "us-east-1",
			ResourceType:                   "aws_ecr_image",
			ResourceID:                     "sha256:abcdef0123456789",
			ScanStatus:                     ScanStatusActive,
			CriticalCount:                  1,
			HighCount:                      4,
			MediumCount:                    8,
			LowCount:                       2,
			InformationalCount:             0,
			TotalFindingsCount:             15,
			PublicExploitCount:             1,
			CriticalWithExploitAndFixCount: 1,
			FixOSUpdate:                    6,
			FixKernelReboot:                0,
			FixAppDep:                      5,
			NoFixYet:                       4,
			CollectorInstanceID:            strPtr("aws-cloud-prod-1"),
			ResourceARN:                    strPtr("arn:aws:ecr:us-east-1:123456789012:repository/app/sha256:abcdef0123456789"),
			ImageDigest:                    strPtr("sha256:abcdef0123456789"),
			ImageTags:                      []string{"v1.2.3"},
			RepositoryName:                 strPtr("app/backend"),
			Platform:                       strPtr("LINUX_AMD64"),
			ScanStatusReason:               strPtr("SUCCESSFUL"),
			LastScannedAt:                  strPtr("2026-12-10T10:00:00Z"),
			ObservedAt:                     strPtr("2026-12-10T10:05:00Z"),
			Truncated:                      boolPtr(false),
		}
		assertJSONRoundTrip(t, want)
	})

	t.Run("CloudTrustedAdvisorCheck", func(t *testing.T) {
		t.Parallel()
		want := CloudTrustedAdvisorCheck{
			Provider:            "aws",
			AccountID:           "123456789012",
			CheckID:             "check-s3-public-access",
			DedupKey:            "aws:123456789012:ta_check:check-s3-public-access",
			Name:                "Amazon S3 Bucket Permissions",
			Status:              TrustedAdvisorStatusError,
			Source:              TrustedAdvisorSourceTACheck,
			ErrorCount:          2,
			WarningCount:        1,
			OKCount:             10,
			SuppressedCount:     0,
			CollectorInstanceID: strPtr("aws-cloud-prod-1"),
			Region:              strPtr("us-east-1"),
			RecommendationARN:   strPtr("arn:aws:trustedadvisor::123456789012:recommendation/rec-001"),
			AWSService:          strPtr("s3"),
			Category:            strPtr("security"),
			Pillars:             []string{"security"},
			Description:         strPtr("Checks S3 bucket ACL and policy exposure."),
			RecommendedAction:   strPtr("Restrict bucket public access."),
			LastUpdatedAt:       strPtr("2026-12-10T10:00:00Z"),
			ConsoleURL:          strPtr("https://console.aws.amazon.com/trustedadvisor/home"),
		}
		assertJSONRoundTrip(t, want)
	})

	t.Run("CloudTrustedAdvisorResource", func(t *testing.T) {
		t.Parallel()
		want := CloudTrustedAdvisorResource{
			Provider:            "aws",
			AccountID:           "123456789012",
			CheckID:             "check-s3-public-access",
			ResourceID:          "ta-res-001",
			DedupKey:            "aws:123456789012:check-s3-public-access:ta-res-001",
			Status:              TrustedAdvisorStatusWarning,
			CollectorInstanceID: strPtr("aws-cloud-prod-1"),
			Region:              strPtr("us-east-1"),
			RecommendationARN:   strPtr("arn:aws:trustedadvisor::123456789012:recommendation/rec-001"),
			Source:              strPtr(TrustedAdvisorSourceTACheck),
			AWSService:          strPtr("s3"),
			ResourceType:        strPtr("aws_s3_bucket"),
			ResourceARN:         strPtr("arn:aws:s3:::example-bucket"),
			TargetResourceID:    strPtr("example-bucket"),
			ExclusionStatus:     strPtr("INCLUDED"),
			IsExcluded:          boolPtr(false),
			CorrelationAnchors:  []string{"arn:aws:s3:::example-bucket"},
			Metadata:            map[string]string{"bucket_name": "example-bucket"},
			LastUpdatedAt:       strPtr("2026-12-10T10:05:00Z"),
		}
		assertJSONRoundTrip(t, want)
	})

	forbiddenSubstrings := []string{
		"secret",
		"token",
		"password",
		"credential",
		"api_key",
		"private_key",
		"raw_payload",
		"raw_request",
		"raw_response",
	}
	for _, structVal := range []any{
		CloudSecurityFinding{},
		ActionSummary{},
		ActorSummary{},
		AffectedResource{},
		CloudResourceVulnerabilityPosture{},
		CloudTrustedAdvisorCheck{},
		CloudTrustedAdvisorResource{},
	} {
		typ := reflect.TypeOf(structVal)
		for i := 0; i < typ.NumField(); i++ {
			tagName := strings.ToLower(strings.Split(typ.Field(i).Tag.Get("json"), ",")[0])
			for _, bad := range forbiddenSubstrings {
				if strings.Contains(tagName, bad) {
					t.Fatalf("struct %s field %s has forbidden sensitive json tag %q", typ.Name(), typ.Field(i).Name, tagName)
				}
			}
		}
	}
}

func assertJSONRoundTrip[T any](t *testing.T, want T) {
	t.Helper()
	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("json.Marshal(%T) error = %v", want, err)
	}
	var got T
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("json.Unmarshal(%T) error = %v", want, err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%T round-trip mismatch:\ngot:  %#v\nwant: %#v", want, got, want)
	}
}
