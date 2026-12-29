// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package freshness

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestNormalizeEventBridgeConfigChangeTargetsServiceTuple(t *testing.T) {
	t.Parallel()

	payload := []byte(`{
		"version": "0",
		"id": "config-event-1",
		"detail-type": "Config Configuration Item Change",
		"source": "aws.config",
		"account": "123456789012",
		"region": "us-east-1",
		"time": "2026-05-15T10:11:12Z",
		"resources": ["arn:aws:lambda:us-east-1:123456789012:function:orders-api"],
		"detail": {
			"configurationItem": {
				"awsAccountId": "123456789012",
				"awsRegion": "us-east-1",
				"resourceType": "AWS::Lambda::Function",
				"resourceId": "orders-api",
				"configurationItemCaptureTime": "2026-05-15T10:10:59Z"
			}
		}
	}`)

	trigger, err := NormalizeEventBridge(payload)
	if err != nil {
		t.Fatalf("NormalizeEventBridge() error = %v, want nil", err)
	}
	if trigger.Kind != EventKindConfigChange {
		t.Fatalf("Kind = %q, want %q", trigger.Kind, EventKindConfigChange)
	}
	if trigger.EventID != "config-event-1" {
		t.Fatalf("EventID = %q, want config-event-1", trigger.EventID)
	}
	if trigger.AccountID != "123456789012" {
		t.Fatalf("AccountID = %q, want 123456789012", trigger.AccountID)
	}
	if trigger.Region != "us-east-1" {
		t.Fatalf("Region = %q, want us-east-1", trigger.Region)
	}
	if trigger.ServiceKind != "lambda" {
		t.Fatalf("ServiceKind = %q, want %q", trigger.ServiceKind, "lambda")
	}
	if trigger.ResourceType != "AWS::Lambda::Function" {
		t.Fatalf("ResourceType = %q, want AWS::Lambda::Function", trigger.ResourceType)
	}
	if trigger.ResourceID != "orders-api" {
		t.Fatalf("ResourceID = %q, want orders-api", trigger.ResourceID)
	}
	wantObserved := time.Date(2026, 5, 15, 10, 10, 59, 0, time.UTC)
	if !trigger.ObservedAt.Equal(wantObserved) {
		t.Fatalf("ObservedAt = %s, want %s", trigger.ObservedAt, wantObserved)
	}
}

func TestNormalizeEventBridgeCloudTrailAPITargetsServiceTuple(t *testing.T) {
	t.Parallel()

	payload := []byte(`{
		"version": "0",
		"id": "cloudtrail-event-1",
		"detail-type": "AWS API Call via CloudTrail",
		"source": "aws.ec2",
		"account": "123456789012",
		"region": "us-west-2",
		"time": "2026-05-15T11:12:13Z",
		"detail": {
			"eventSource": "ec2.amazonaws.com",
			"eventName": "AuthorizeSecurityGroupIngress",
			"requestParameters": {
				"groupId": "sg-0123456789abcdef0"
			}
		}
	}`)

	trigger, err := NormalizeEventBridge(payload)
	if err != nil {
		t.Fatalf("NormalizeEventBridge() error = %v, want nil", err)
	}
	if trigger.Kind != EventKindCloudTrailAPI {
		t.Fatalf("Kind = %q, want %q", trigger.Kind, EventKindCloudTrailAPI)
	}
	if trigger.ServiceKind != "ec2" {
		t.Fatalf("ServiceKind = %q, want %q", trigger.ServiceKind, "ec2")
	}
	if trigger.Region != "us-west-2" {
		t.Fatalf("Region = %q, want us-west-2", trigger.Region)
	}
	if trigger.ResourceID != "sg-0123456789abcdef0" {
		t.Fatalf("ResourceID = %q, want sg-0123456789abcdef0", trigger.ResourceID)
	}
	wantObserved := time.Date(2026, 5, 15, 11, 12, 13, 0, time.UTC)
	if !trigger.ObservedAt.Equal(wantObserved) {
		t.Fatalf("ObservedAt = %s, want %s", trigger.ObservedAt, wantObserved)
	}
}

func TestNormalizeEventBridgeCloudTrailAPITargetsSecurityHub(t *testing.T) {
	t.Parallel()

	payload := []byte(`{
		"version": "0",
		"id": "cloudtrail-securityhub-1",
		"detail-type": "AWS API Call via CloudTrail",
		"source": "aws.securityhub",
		"account": "123456789012",
		"region": "us-east-1",
		"time": "2026-05-27T11:12:13Z",
		"detail": {
			"eventSource": "securityhub.amazonaws.com",
			"eventName": "DescribeStandardsControls",
			"requestParameters": {
				"standardsSubscriptionArn": "arn:aws:securityhub:us-east-1:123456789012:subscription/aws-foundational-security-best-practices/v/1.0.0"
			}
		}
	}`)

	trigger, err := NormalizeEventBridge(payload)
	if err != nil {
		t.Fatalf("NormalizeEventBridge() error = %v, want nil", err)
	}
	if trigger.ServiceKind != "securityhub" {
		t.Fatalf("ServiceKind = %q, want %q", trigger.ServiceKind, "securityhub")
	}
	if trigger.Region != "us-east-1" {
		t.Fatalf("Region = %q, want us-east-1", trigger.Region)
	}
	if trigger.ResourceID != "arn:aws:securityhub:us-east-1:123456789012:subscription/aws-foundational-security-best-practices/v/1.0.0" {
		t.Fatalf("ResourceID = %q, want Security Hub standards subscription ARN", trigger.ResourceID)
	}
}

func TestNormalizeEventBridgeConfigChangeTargetsAPIGatewayV2(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name         string
		resourceType string
	}{
		{name: "api", resourceType: "AWS::ApiGatewayV2::Api"},
		{name: "stage", resourceType: "AWS::ApiGatewayV2::Stage"},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			payload := []byte(`{
				"version": "0",
				"id": "config-apigatewayv2-1",
				"detail-type": "Config Configuration Item Change",
				"source": "aws.config",
				"account": "123456789012",
				"region": "us-east-1",
				"time": "2026-05-29T10:11:12Z",
				"detail": {
					"configurationItem": {
						"awsAccountId": "123456789012",
						"awsRegion": "us-east-1",
						"resourceType": "` + tc.resourceType + `",
						"resourceId": "abc123",
						"configurationItemCaptureTime": "2026-05-29T10:10:59Z"
					}
				}
			}`)

			trigger, err := NormalizeEventBridge(payload)
			if err != nil {
				t.Fatalf("NormalizeEventBridge() error = %v, want nil", err)
			}
			if trigger.ServiceKind != "apigatewayv2" {
				t.Fatalf("ServiceKind = %q, want %q", trigger.ServiceKind, "apigatewayv2")
			}
			if trigger.ResourceType != tc.resourceType {
				t.Fatalf("ResourceType = %q, want %q", trigger.ResourceType, tc.resourceType)
			}
		})
	}
}

func TestNormalizeEventBridgeCloudTrailAPITargetsAPIGatewayV2(t *testing.T) {
	t.Parallel()

	payload := []byte(`{
		"version": "0",
		"id": "cloudtrail-apigatewayv2-1",
		"detail-type": "AWS API Call via CloudTrail",
		"source": "aws.apigateway",
		"account": "123456789012",
		"region": "us-east-1",
		"time": "2026-05-29T11:12:13Z",
		"detail": {
			"eventSource": "apigatewayv2.amazonaws.com",
			"eventName": "CreateRoute",
			"requestParameters": {
				"apiId": "abc123"
			}
		}
	}`)

	trigger, err := NormalizeEventBridge(payload)
	if err != nil {
		t.Fatalf("NormalizeEventBridge() error = %v, want nil", err)
	}
	if trigger.ServiceKind != "apigatewayv2" {
		t.Fatalf("ServiceKind = %q, want %q", trigger.ServiceKind, "apigatewayv2")
	}
}

// TestNormalizeEventBridgeConfigChangeTargetsCloudWatch proves an AWS Config
// change for a CloudWatch alarm normalizes to the cloudwatch service kind
// (#12977): without the mapping, alarm changes are rejected and the
// cloudwatch slice never gets an event-driven rescan.
func TestNormalizeEventBridgeConfigChangeTargetsCloudWatch(t *testing.T) {
	t.Parallel()

	payload := []byte(`{
		"version": "0",
		"id": "config-cloudwatch-1",
		"detail-type": "Config Configuration Item Change",
		"source": "aws.config",
		"account": "123456789012",
		"region": "us-east-1",
		"time": "2026-12-18T10:11:12Z",
		"detail": {
			"configurationItem": {
				"awsAccountId": "123456789012",
				"awsRegion": "us-east-1",
				"resourceType": "AWS::CloudWatch::Alarm",
				"resourceId": "lambda-errors-high",
				"configurationItemCaptureTime": "2026-12-18T10:10:59Z"
			}
		}
	}`)

	trigger, err := NormalizeEventBridge(payload)
	if err != nil {
		t.Fatalf("NormalizeEventBridge() error = %v, want nil", err)
	}
	if trigger.ServiceKind != "cloudwatch" {
		t.Fatalf("ServiceKind = %q, want %q", trigger.ServiceKind, "cloudwatch")
	}
	if trigger.ResourceID != "lambda-errors-high" {
		t.Fatalf("ResourceID = %q, want lambda-errors-high", trigger.ResourceID)
	}
}

// TestNormalizeEventBridgeCloudTrailAPITargetsCloudWatch proves a CloudTrail
// PutMetricAlarm call (event source monitoring.amazonaws.com) normalizes to
// the cloudwatch service kind with the alarm name as provenance (#12977).
func TestNormalizeEventBridgeCloudTrailAPITargetsCloudWatch(t *testing.T) {
	t.Parallel()

	payload := []byte(`{
		"version": "0",
		"id": "cloudtrail-cloudwatch-1",
		"detail-type": "AWS API Call via CloudTrail",
		"source": "aws.monitoring",
		"account": "123456789012",
		"region": "us-east-1",
		"time": "2026-12-18T11:12:13Z",
		"detail": {
			"eventSource": "monitoring.amazonaws.com",
			"eventName": "PutMetricAlarm",
			"requestParameters": {
				"alarmName": "lambda-errors-high"
			}
		}
	}`)

	trigger, err := NormalizeEventBridge(payload)
	if err != nil {
		t.Fatalf("NormalizeEventBridge() error = %v, want nil", err)
	}
	if trigger.ServiceKind != "cloudwatch" {
		t.Fatalf("ServiceKind = %q, want %q", trigger.ServiceKind, "cloudwatch")
	}
	if trigger.ResourceID != "lambda-errors-high" {
		t.Fatalf("ResourceID = %q, want lambda-errors-high", trigger.ResourceID)
	}
}

func TestNormalizeEventBridgeRejectsUnsupportedService(t *testing.T) {
	t.Parallel()

	payload := []byte(`{
		"id": "cloudtrail-event-2",
		"detail-type": "AWS API Call via CloudTrail",
		"source": "aws.support",
		"account": "123456789012",
		"region": "us-east-1",
		"time": "2026-05-15T11:12:13Z",
		"detail": {
			"eventSource": "support.amazonaws.com",
			"eventName": "CreateCase"
		}
	}`)

	if _, err := NormalizeEventBridge(payload); err == nil {
		t.Fatal("NormalizeEventBridge() error = nil, want unsupported service error")
	}
}

func TestNormalizeEventBridgeConfigChangeParsesDeltaFieldsAndDropsConfigBody(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name             string
		status           string
		arn              string
		stateID          string
		md5Hash          string
		wantAction       DeltaAction
		wantARN          string
		wantChangeMarker string
	}{
		{
			name:             "OK maps to upsert with stateId",
			status:           "OK",
			arn:              "arn:aws:lambda:us-east-1:123456789012:function:orders-api",
			stateID:          "1715767859000",
			md5Hash:          "md5-ignored-when-state-present",
			wantAction:       DeltaActionUpsert,
			wantARN:          "arn:aws:lambda:us-east-1:123456789012:function:orders-api",
			wantChangeMarker: "1715767859000",
		},
		{
			name:             "ResourceDiscovered maps to upsert with md5 fallback",
			status:           "ResourceDiscovered",
			arn:              "arn:aws:lambda:us-east-1:123456789012:function:orders-api",
			md5Hash:          "d41d8cd98f00b204e9800998ecf8427e",
			wantAction:       DeltaActionUpsert,
			wantARN:          "arn:aws:lambda:us-east-1:123456789012:function:orders-api",
			wantChangeMarker: "d41d8cd98f00b204e9800998ecf8427e",
		},
		{
			name:             "ResourceDeleted maps to delete with event id fallback",
			status:           "ResourceDeleted",
			arn:              "arn:aws:lambda:us-east-1:123456789012:function:orders-api",
			wantAction:       DeltaActionDelete,
			wantARN:          "arn:aws:lambda:us-east-1:123456789012:function:orders-api",
			wantChangeMarker: "config-delta-evt-1",
		},
		{
			name:             "ResourceDeletedNotRecorded maps to delete",
			status:           "ResourceDeletedNotRecorded",
			wantAction:       DeltaActionDelete,
			wantARN:          "",
			wantChangeMarker: "config-delta-evt-1",
		},
		{
			name:             "unrecognized status defaults to unknown and oversized ARN/stateId are dropped",
			status:           "ResourceNotRecorded",
			arn:              "arn:aws:lambda:us-east-1:123456789012:function:" + strings.Repeat("x", MaxResourceARNBytes),
			stateID:          strings.Repeat("s", MaxChangeMarkerBytes+1),
			md5Hash:          "md5-fallback-ok",
			wantAction:       DeltaActionUnknown,
			wantARN:          "",
			wantChangeMarker: "md5-fallback-ok",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			item := map[string]any{
				"awsAccountId":                 "123456789012",
				"awsRegion":                    "us-east-1",
				"resourceType":                 "AWS::Lambda::Function",
				"resourceId":                   "orders-api",
				"configurationItemStatus":      tt.status,
				"configurationItemCaptureTime": "2026-05-15T10:10:59Z",
				"configuration": map[string]any{
					"environment": map[string]any{"variables": map[string]string{"SECRET_TOKEN": "must-not-leak"}},
				},
			}
			if tt.arn != "" {
				item["ARN"] = tt.arn
			}
			if tt.stateID != "" {
				item["configurationStateId"] = tt.stateID
			}
			if tt.md5Hash != "" {
				item["configurationItemMD5Hash"] = tt.md5Hash
			}
			payload, err := json.Marshal(map[string]any{
				"version":     "0",
				"id":          "config-delta-evt-1",
				"detail-type": "Config Configuration Item Change",
				"source":      "aws.config",
				"account":     "123456789012",
				"region":      "us-east-1",
				"time":        "2026-05-15T10:11:12Z",
				"detail": map[string]any{
					"configurationItem": item,
				},
			})
			if err != nil {
				t.Fatalf("marshal payload: %v", err)
			}

			trigger, err := NormalizeEventBridge(payload)
			if err != nil {
				t.Fatalf("NormalizeEventBridge() error = %v, want nil", err)
			}
			if trigger.DeltaAction != tt.wantAction {
				t.Fatalf("DeltaAction = %q, want %q", trigger.DeltaAction, tt.wantAction)
			}
			if trigger.ResourceARN != tt.wantARN {
				t.Fatalf("ResourceARN = %q, want %q", trigger.ResourceARN, tt.wantARN)
			}
			if trigger.ChangeMarker != tt.wantChangeMarker {
				t.Fatalf("ChangeMarker = %q, want %q", trigger.ChangeMarker, tt.wantChangeMarker)
			}
			encoded, err := json.Marshal(trigger)
			if err != nil {
				t.Fatalf("marshal trigger: %v", err)
			}
			if strings.Contains(string(encoded), "must-not-leak") {
				t.Fatalf("Trigger leaked raw AWS Config configuration body: %s", encoded)
			}
		})
	}
}

func TestNormalizeEventBridgeCloudTrailDeltaActionClassification(t *testing.T) {
	t.Parallel()

	tests := []struct {
		eventName  string
		wantAction DeltaAction
	}{
		{eventName: "CreateFunction", wantAction: DeltaActionUpsert},
		{eventName: "UpdateFunctionConfiguration", wantAction: DeltaActionUpsert},
		{eventName: "PutFunctionConcurrency", wantAction: DeltaActionUpsert},
		{eventName: "ModifyDBInstance", wantAction: DeltaActionUpsert},
		{eventName: "DeleteFunction", wantAction: DeltaActionDelete},
		{eventName: "TerminateInstances", wantAction: DeltaActionDelete},
		{eventName: "DeregisterTaskDefinition", wantAction: DeltaActionDelete},
		{eventName: "AuthorizeSecurityGroupIngress", wantAction: DeltaActionUnknown},
		{eventName: "DescribeFunctions", wantAction: DeltaActionUnknown},
		{eventName: "Invoke", wantAction: DeltaActionUnknown},
		{eventName: "PublishLayerVersion", wantAction: DeltaActionUnknown},
		{eventName: "CreatedCustomThing", wantAction: DeltaActionUnknown},
		{eventName: "", wantAction: DeltaActionUnknown},
	}

	for _, tt := range tests {
		t.Run("verb_"+tt.eventName, func(t *testing.T) {
			t.Parallel()

			payload := []byte(`{
				"version": "0",
				"id": "ct-verb-1",
				"detail-type": "AWS API Call via CloudTrail",
				"source": "aws.lambda",
				"account": "123456789012",
				"region": "us-east-1",
				"time": "2026-05-15T11:12:13Z",
				"detail": {
					"eventSource": "lambda.amazonaws.com",
					"eventName": "` + tt.eventName + `",
					"requestParameters": {"functionName": "orders-api"}
				}
			}`)
			trigger, err := NormalizeEventBridge(payload)
			if err != nil {
				t.Fatalf("NormalizeEventBridge() error = %v, want nil", err)
			}
			if trigger.DeltaAction != tt.wantAction {
				t.Fatalf("DeltaAction(%q) = %q, want %q", tt.eventName, trigger.DeltaAction, tt.wantAction)
			}
			if trigger.ChangeMarker != "ct-verb-1" {
				t.Fatalf("ChangeMarker = %q, want ct-verb-1", trigger.ChangeMarker)
			}
		})
	}
}
