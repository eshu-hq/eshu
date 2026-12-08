// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestCloudSecurityFindingV1JSONRoundTripAndNoSensitiveTags(t *testing.T) {
	t.Parallel()

	strPtr := func(s string) *string { return &s }
	i64Ptr := func(v int64) *int64 { return &v }
	f64Ptr := func(v float64) *float64 { return &v }
	boolPtr := func(b bool) *bool { return &b }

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
			PrincipalARN:  strPtr("arn:aws:iam::123456789012:role/app-role"),
			PrincipalType: strPtr("AssumedRole"),
			AccessKeyID:   strPtr("ASIAEXAMPLEKEYID1234"),
			RemoteIP:      strPtr("198.51.100.42"),
			RemoteASN:     strPtr("AS64512"),
			RemoteCountry: strPtr("US"),
			UserAgent:     strPtr("aws-cli/2.15.0"),
		},
		AffectedResources: []AffectedResource{
			{
				ResourceType:       strPtr("aws_ec2_instance"),
				ResourceID:         strPtr("i-0123456789abcdef0"),
				ResourceARN:        strPtr("arn:aws:ec2:us-east-1:123456789012:instance/i-0123456789abcdef0"),
				CorrelationAnchors: []string{"i-0123456789abcdef0"},
			},
		},
		ConsoleURL: strPtr("https://console.aws.amazon.com/guardduty/home?region=us-east-1#/findings"),
	}

	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("json.Marshal(CloudSecurityFinding) error = %v", err)
	}
	var got CloudSecurityFinding
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("json.Unmarshal(CloudSecurityFinding) error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round-trip mismatch:\ngot:  %#v\nwant: %#v", got, want)
	}

	forbiddenSubstrings := []string{
		"secret",
		"token",
		"password",
		"credential",
		"api_key",
		"private_key",
		"raw_payload",
		"raw_request",
	}
	for _, structVal := range []any{
		CloudSecurityFinding{},
		ActionSummary{},
		ActorSummary{},
		AffectedResource{},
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
