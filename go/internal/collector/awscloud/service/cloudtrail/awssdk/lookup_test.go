// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awssdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/aws"
	awscloudtrail "github.com/aws/aws-sdk-go-v2/service/cloudtrail"
	cttypes "github.com/aws/aws-sdk-go-v2/service/cloudtrail/types"
	"github.com/aws/smithy-go"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/collector/awscloud"
	"github.com/eshu-hq/eshu/go/internal/collector/awscloud/catalog"
	cloudtrailservice "github.com/eshu-hq/eshu/go/internal/collector/awscloud/service/cloudtrail"
)

type fakeLookupEventsAPI struct {
	pages  []*awscloudtrail.LookupEventsOutput
	err    error
	inputs []*awscloudtrail.LookupEventsInput
}

func (f *fakeLookupEventsAPI) LookupEvents(
	_ context.Context,
	input *awscloudtrail.LookupEventsInput,
	_ ...func(*awscloudtrail.Options),
) (*awscloudtrail.LookupEventsOutput, error) {
	f.inputs = append(f.inputs, input)
	if f.err != nil {
		return nil, f.err
	}
	idx := len(f.inputs) - 1
	if idx >= len(f.pages) {
		return &awscloudtrail.LookupEventsOutput{}, nil
	}
	return f.pages[idx], nil
}

type countingLimiter struct {
	calls int
}

func (l *countingLimiter) Wait(_ context.Context) error {
	l.calls++
	return nil
}

// TestLookupEventsAPIClientInterfaceAllowsOnlyLookupEvents is the reflection
// guard on the dedicated lookup adapter interface. It proves the interface
// exposes ONLY LookupEvents — never Lake query APIs (StartQuery,
// GetQueryResults) and never mutation APIs.
func TestLookupEventsAPIClientInterfaceAllowsOnlyLookupEvents(t *testing.T) {
	t.Parallel()

	typ := reflect.TypeOf((*lookupEventsAPIClient)(nil)).Elem()
	if got := typ.NumMethod(); got != 1 {
		names := make([]string, 0, got)
		for i := 0; i < got; i++ {
			names = append(names, typ.Method(i).Name)
		}
		t.Fatalf("lookupEventsAPIClient has %d methods (%v), want ONLY [LookupEvents]", got, names)
	}
	if got := typ.Method(0).Name; got != "LookupEvents" {
		t.Fatalf("lookupEventsAPIClient.Method(0) = %q, want LookupEvents", got)
	}
	for _, forbidden := range []string{
		"StartQuery", "GetQueryResults", "CancelQuery", "DescribeQuery",
		"GenerateQuery", "ListQueries", "CreateTrail", "UpdateTrail",
		"DeleteTrail", "StartLogging", "StopLogging", "PutEventSelectors",
		"CreateEventDataStore", "DeleteEventDataStore",
	} {
		if _, ok := typ.MethodByName(forbidden); ok {
			t.Fatalf("lookupEventsAPIClient exposes forbidden method %q", forbidden)
		}
	}
}

// TestLookupClientCanaryRedactionDropsSensitivePayloadFields seeds unique
// canary secrets into requestParameters, responseElements,
// additionalEventData, errorMessage, and raw CloudTrailEvent fields, runs the
// adapter into NewCloudTrailActivitySummaryEnvelope, and proves NONE reach the
// emitted CloudTrailActivitySummary fact.
func TestLookupClientCanaryRedactionDropsSensitivePayloadFields(t *testing.T) {
	t.Parallel()

	canaries := []string{
		"CANARY_REQ_PARAM_SECRET_9911",
		"CANARY_RESP_ELEM_TOKEN_8822",
		"CANARY_ADDITIONAL_DATA_7733",
		"CANARY_ERROR_MESSAGE_BODY_6644",
		"CANARY_RAW_SESSION_SECRET_5555",
	}

	rawJSON := fmt.Sprintf(`{
		"eventVersion": "1.09",
		"eventID": "evt-canary-1",
		"eventTime": "2026-12-15T11:15:00Z",
		"eventSource": "secretsmanager.amazonaws.com",
		"eventName": "GetSecretValue",
		"awsRegion": "us-east-1",
		"sourceIPAddress": "198.51.100.77",
		"userAgent": %q,
		"errorCode": "AccessDenied",
		"errorMessage": "User is not authorized because %s",
		"readOnly": true,
		"userIdentity": {
			"type": "AssumedRole",
			"principalId": "AROAEXAMPLE:alice@example.com",
			"arn": "arn:aws:sts::123456789012:assumed-role/app-role/alice@example.com",
			"accessKeyId": "ASIAEXAMPLEKEYID1234",
			"sessionToken": "%s"
		},
		"requestParameters": {"secretId": "%s", "password": "top-secret"},
		"responseElements": {"secretString": "%s"},
		"additionalEventData": {"rawPayload": "%s"},
		"resources": [
			{"ARN": "arn:aws:secretsmanager:us-east-1:123456789012:secret:db-creds"},
			{"ARN": "not-an-arn-should-be-dropped"}
		]
	}`, strings.Repeat("é", 300), canaries[3], canaries[4], canaries[0], canaries[1], canaries[2])

	sdkResources := make([]cttypes.Resource, 0, 14)
	sdkResources = append(sdkResources, cttypes.Resource{ResourceName: aws.String("bare-non-arn-name")})
	for i := 0; i < 12; i++ {
		sdkResources = append(sdkResources, cttypes.Resource{
			ResourceName: aws.String(fmt.Sprintf("arn:aws:s3:::bucket-%02d", i)),
		})
	}

	evTime := time.Date(2026, 12, 15, 11, 15, 0, 0, time.UTC)
	api := &fakeLookupEventsAPI{
		pages: []*awscloudtrail.LookupEventsOutput{{
			Events: []cttypes.Event{{
				EventId:         aws.String("evt-canary-1"),
				EventTime:       aws.Time(evTime),
				EventSource:     aws.String("secretsmanager.amazonaws.com"),
				EventName:       aws.String("GetSecretValue"),
				AccessKeyId:     aws.String("ASIAEXAMPLEKEYID1234"),
				ReadOnly:        aws.String("true"),
				Resources:       sdkResources,
				CloudTrailEvent: aws.String(rawJSON),
			}},
		}},
	}
	boundary := awscloud.Boundary{
		AccountID:           "123456789012",
		Region:              "us-east-1",
		ServiceKind:         catalog.ServiceCloudTrail,
		ScopeID:             "aws:123456789012:us-east-1:cloudtrail",
		GenerationID:        "gen-canary",
		CollectorInstanceID: "collector-1",
		FencingToken:        1,
		ObservedAt:          evTime,
	}
	limiter := &countingLimiter{}
	client := &LookupClient{
		client:   api,
		boundary: boundary,
		limiter:  limiter,
	}

	res, err := client.LookupActivity(context.Background(), cloudtrailservice.ActivityLookupRequest{
		AnchorKind:  awsv1.CloudTrailAnchorKindAccessKeyID,
		AnchorValue: "ASIAEXAMPLEKEYID1234",
		WindowStart: evTime.Add(-time.Hour),
		WindowEnd:   evTime.Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("LookupActivity() error = %v", err)
	}
	if limiter.calls != 1 {
		t.Fatalf("limiter calls = %d, want 1", limiter.calls)
	}
	if len(res.Events) != 1 {
		t.Fatalf("len(Events) = %d, want 1", len(res.Events))
	}
	ev := res.Events[0]
	if ev.UserAgent == nil || utf8.RuneCountInString(*ev.UserAgent) != awsv1.CloudTrailActivityMaxUserAgentRunes {
		t.Fatalf("UserAgent rune count = %d, want %d", utf8.RuneCountInString(aws.ToString(ev.UserAgent)), awsv1.CloudTrailActivityMaxUserAgentRunes)
	}
	if len(ev.ResourceARNs) != awsv1.CloudTrailActivityMaxResourceARNs {
		t.Fatalf("len(ResourceARNs) = %d, want %d", len(ev.ResourceARNs), awsv1.CloudTrailActivityMaxResourceARNs)
	}
	for _, arn := range ev.ResourceARNs {
		if !strings.HasPrefix(arn, "arn:") {
			t.Fatalf("non-arn leaked into ResourceARNs: %q", arn)
		}
	}
	if ev.ErrorCode == nil || *ev.ErrorCode != "AccessDenied" {
		t.Fatalf("ErrorCode = %v, want AccessDenied", ev.ErrorCode)
	}

	env, err := awscloud.NewCloudTrailActivitySummaryEnvelope(awscloud.CloudTrailActivitySummaryObservation{
		Boundary:               boundary,
		AnchorFindingUID:       "gd-finding-1",
		AnchorFindingUpdatedAt: "2026-12-15T11:30:00Z",
		AnchorKind:             awsv1.CloudTrailAnchorKindAccessKeyID,
		AnchorValue:            "ASIAEXAMPLEKEYID1234",
		WindowStart:            evTime.Add(-time.Hour).Format(time.RFC3339),
		WindowEnd:              evTime.Add(time.Hour).Format(time.RFC3339),
		Events:                 res.Events,
		Truncated:              res.Truncated,
		SourceService:          "guardduty",
	})
	if err != nil {
		t.Fatalf("NewCloudTrailActivitySummaryEnvelope() error = %v", err)
	}
	serialized, err := json.Marshal(env)
	if err != nil {
		t.Fatalf("marshal emitted envelope: %v", err)
	}
	wire := string(serialized)
	for _, canary := range canaries {
		if strings.Contains(wire, canary) {
			t.Fatalf("redaction breach: canary %q appeared in emitted CloudTrailActivitySummary fact", canary)
		}
	}
	for _, forbiddenKey := range []string{"requestParameters", "responseElements", "additionalEventData", "errorMessage", "CloudTrailEvent"} {
		if strings.Contains(wire, forbiddenKey) {
			t.Fatalf("redaction breach: forbidden key %q appeared in emitted CloudTrailActivitySummary fact", forbiddenKey)
		}
	}
}

func TestLookupClientPrincipalARNFilteringAndErrorClassification(t *testing.T) {
	t.Parallel()

	evTime := time.Date(2026, 12, 15, 11, 0, 0, 0, time.UTC)
	boundary := awscloud.Boundary{AccountID: "123456789012", Region: "us-east-1", ServiceKind: catalog.ServiceCloudTrail}

	t.Run("principal_arn filters mismatched identities sharing username", func(t *testing.T) {
		t.Parallel()
		api := &fakeLookupEventsAPI{
			pages: []*awscloudtrail.LookupEventsOutput{{
				Events: []cttypes.Event{
					{
						EventId:         aws.String("evt-match"),
						EventTime:       aws.Time(evTime),
						EventSource:     aws.String("s3.amazonaws.com"),
						EventName:       aws.String("ListBuckets"),
						CloudTrailEvent: aws.String(`{"awsRegion":"us-east-1","userIdentity":{"arn":"arn:aws:sts::123456789012:assumed-role/target-role/alice"}}`),
					},
					{
						EventId:         aws.String("evt-other-role"),
						EventTime:       aws.Time(evTime),
						EventSource:     aws.String("s3.amazonaws.com"),
						EventName:       aws.String("ListBuckets"),
						CloudTrailEvent: aws.String(`{"awsRegion":"us-east-1","userIdentity":{"arn":"arn:aws:sts::123456789012:assumed-role/other-role/alice"}}`),
					},
				},
			}},
		}
		client := &LookupClient{client: api, boundary: boundary}
		res, err := client.LookupActivity(context.Background(), cloudtrailservice.ActivityLookupRequest{
			AnchorKind:  awsv1.CloudTrailAnchorKindPrincipalARN,
			AnchorValue: "arn:aws:sts::123456789012:assumed-role/target-role/alice",
			WindowStart: evTime.Add(-time.Hour),
			WindowEnd:   evTime.Add(time.Hour),
		})
		if err != nil {
			t.Fatalf("LookupActivity() error = %v", err)
		}
		if len(res.Events) != 1 || res.Events[0].EventID != "evt-match" {
			t.Fatalf("Events = %+v, want only evt-match", res.Events)
		}
		if len(api.inputs) != 1 || len(api.inputs[0].LookupAttributes) != 1 ||
			api.inputs[0].LookupAttributes[0].AttributeKey != cttypes.LookupAttributeKeyUsername ||
			aws.ToString(api.inputs[0].LookupAttributes[0].AttributeValue) != "alice" {
			t.Fatalf("unexpected lookup attributes: %+v", api.inputs)
		}
	})

	t.Run("AccessDenied maps to ErrLookupPermissionDenied", func(t *testing.T) {
		t.Parallel()
		api := &fakeLookupEventsAPI{err: &smithy.GenericAPIError{Code: "AccessDeniedException", Message: "denied"}}
		client := &LookupClient{client: api, boundary: boundary}
		_, err := client.LookupActivity(context.Background(), cloudtrailservice.ActivityLookupRequest{
			AnchorKind:  awsv1.CloudTrailAnchorKindAccessKeyID,
			AnchorValue: "ASIAEXAMPLE123456789",
			WindowStart: evTime.Add(-time.Hour),
			WindowEnd:   evTime.Add(time.Hour),
		})
		if !errors.Is(err, cloudtrailservice.ErrLookupPermissionDenied) {
			t.Fatalf("error = %v, want ErrLookupPermissionDenied", err)
		}
	})

	t.Run("ThrottlingException maps to ErrLookupThrottled", func(t *testing.T) {
		t.Parallel()
		api := &fakeLookupEventsAPI{err: &smithy.GenericAPIError{Code: "ThrottlingException", Message: "rate exceeded"}}
		client := &LookupClient{client: api, boundary: boundary}
		_, err := client.LookupActivity(context.Background(), cloudtrailservice.ActivityLookupRequest{
			AnchorKind:  awsv1.CloudTrailAnchorKindAccessKeyID,
			AnchorValue: "ASIAEXAMPLE123456789",
			WindowStart: evTime.Add(-time.Hour),
			WindowEnd:   evTime.Add(time.Hour),
		})
		if !errors.Is(err, cloudtrailservice.ErrLookupThrottled) {
			t.Fatalf("error = %v, want ErrLookupThrottled", err)
		}
	})

	t.Run("principal_arn fails closed on malformed JSON, missing userIdentity, and empty ARN", func(t *testing.T) {
		t.Parallel()
		targetARN := "arn:aws:iam::123456789012:role/target-role"
		api := &fakeLookupEventsAPI{
			pages: []*awscloudtrail.LookupEventsOutput{{
				Events: []cttypes.Event{
					{
						EventId:         aws.String("evt-malformed-json"),
						EventTime:       aws.Time(evTime),
						EventSource:     aws.String("s3.amazonaws.com"),
						EventName:       aws.String("ListBuckets"),
						CloudTrailEvent: aws.String(`{"userIdentity": {not-valid-json`),
					},
					{
						EventId:         aws.String("evt-missing-user-identity"),
						EventTime:       aws.Time(evTime),
						EventSource:     aws.String("s3.amazonaws.com"),
						EventName:       aws.String("ListBuckets"),
						CloudTrailEvent: aws.String(`{"awsRegion":"us-east-1"}`),
					},
					{
						EventId:         aws.String("evt-empty-arn"),
						EventTime:       aws.Time(evTime),
						EventSource:     aws.String("s3.amazonaws.com"),
						EventName:       aws.String("ListBuckets"),
						CloudTrailEvent: aws.String(`{"awsRegion":"us-east-1","userIdentity":{"arn":"   "}}`),
					},
					{
						EventId:     aws.String("evt-empty-body"),
						EventTime:   aws.Time(evTime),
						EventSource: aws.String("s3.amazonaws.com"),
						EventName:   aws.String("ListBuckets"),
					},
					{
						EventId:         aws.String("evt-issuer-match"),
						EventTime:       aws.Time(evTime),
						EventSource:     aws.String("s3.amazonaws.com"),
						EventName:       aws.String("ListBuckets"),
						CloudTrailEvent: aws.String(`{"awsRegion":"us-east-1","userIdentity":{"arn":"","sessionContext":{"sessionIssuer":{"arn":"arn:aws:iam::123456789012:role/target-role"}}}}`),
					},
				},
			}},
		}
		client := &LookupClient{client: api, boundary: boundary}
		res, err := client.LookupActivity(context.Background(), cloudtrailservice.ActivityLookupRequest{
			AnchorKind:  awsv1.CloudTrailAnchorKindPrincipalARN,
			AnchorValue: targetARN,
			WindowStart: evTime.Add(-time.Hour),
			WindowEnd:   evTime.Add(time.Hour),
		})
		if err != nil {
			t.Fatalf("LookupActivity() error = %v", err)
		}
		if len(res.Events) != 1 || res.Events[0].EventID != "evt-issuer-match" {
			t.Fatalf("Events = %+v, want ONLY evt-issuer-match (malformed/missing/empty must fail closed)", res.Events)
		}
	})
}
