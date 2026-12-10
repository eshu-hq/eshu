// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intake

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	awsfreshness "github.com/eshu-hq/eshu/go/internal/coordinator/aws/freshness"
)

// recordingAWSStore stores triggers the way the Postgres store keys them, so
// the test can read the freshness key the coordinator will route on.
type recordingAWSStore struct {
	stored []awsfreshness.StoredTrigger
}

func (r *recordingAWSStore) StoreTrigger(_ context.Context, trigger awsfreshness.Trigger, receivedAt time.Time) (awsfreshness.StoredTrigger, error) {
	stored, err := awsfreshness.NewStoredTrigger(trigger, receivedAt)
	if err != nil {
		return awsfreshness.StoredTrigger{}, err
	}
	r.stored = append(r.stored, stored)
	return stored, nil
}

// TestAWSIntakeAcceptsSatelliteSecurityFindingPayloads is the #12470 / epic
// #12469 D2 contract test. The bodies are the exact JSON the eshu-webhook
// satellite posts for GuardDuty and Security Hub findings, and the shape D2
// fixes for Inspector2, including the finding_ids and resource_ids fields
// core does not read. Core must answer 202 and store the
// account:region:service freshness key the coordinator routes on.
func TestAWSIntakeAcceptsSatelliteSecurityFindingPayloads(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		body    string
		wantKey string
	}{
		{
			name:    "guardduty",
			body:    `{"api_version":"v1","event_id":"gd-evt-ec2-1","kind":"config_change","account_id":"123456789012","region":"us-east-1","service_kind":"guardduty","resource_type":"Instance","resource_id":"i-0abc123456789def0","observed_at":"2026-10-01T00:00:00Z","finding_ids":["arn:aws:guardduty:us-east-1:123456789012:detector/12abc34d/finding/60b8327345201234567890abcdef1234"],"resource_ids":["i-0abc123456789def0","arn:aws:ec2:us-east-1:123456789012:instance/i-0abc123456789def0"]}`,
			wantKey: "123456789012:us-east-1:guardduty",
		},
		{
			name:    "securityhub",
			body:    `{"api_version":"v1","event_id":"sh-evt-cspm-1","kind":"config_change","account_id":"123456789012","region":"us-west-2","service_kind":"securityhub","resource_type":"AwsS3Bucket","resource_id":"arn:aws:s3:::prod-public-bucket","observed_at":"2026-10-01T01:00:00Z","finding_ids":["arn:aws:securityhub:us-west-2:123456789012:subscription/aws-foundational-security-best-practices/v/1.0.0/S3.1/finding/f-cspm-1"],"resource_ids":["arn:aws:s3:::prod-public-bucket"]}`,
			wantKey: "123456789012:us-west-2:securityhub",
		},
		{
			name:    "inspector2",
			body:    `{"api_version":"v1","event_id":"insp-evt-ecr-1","kind":"config_change","account_id":"123456789012","region":"us-east-2","service_kind":"inspector2","resource_type":"AWS_ECR_CONTAINER_IMAGE","resource_id":"arn:aws:ecr:us-east-2:123456789012:repository/app/sha256:3f1c9b2a","observed_at":"2026-10-01T02:00:00Z","finding_ids":["arn:aws:inspector2:us-east-2:123456789012:finding/0123456789abcdef0123456789abcdef"],"resource_ids":["arn:aws:ecr:us-east-2:123456789012:repository/app/sha256:3f1c9b2a"]}`,
			wantKey: "123456789012:us-east-2:inspector2",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			stores := testStores()
			recorder := &recordingAWSStore{}
			set := stores.stores()
			set.AWS = recorder
			mux := NewServer(ServerConfig{Token: "core-intake-token"}, set).Mux()

			req := httptest.NewRequest(http.MethodPost, "/api/v1/webhook/intake/aws", bytes.NewReader([]byte(tc.body)))
			req.Header.Set("Authorization", "Bearer core-intake-token")
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			if rec.Code != http.StatusAccepted {
				t.Fatalf("POST %s = %d (%s), want 202", tc.name, rec.Code, rec.Body.String())
			}
			if len(recorder.stored) != 1 {
				t.Fatalf("stored triggers = %d, want 1", len(recorder.stored))
			}
			if got := recorder.stored[0].FreshnessKey; got != tc.wantKey {
				t.Fatalf("freshness_key = %q, want %q", got, tc.wantKey)
			}
			var response map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if response["trigger_id"] != recorder.stored[0].TriggerID || response["kind"] != string(awsfreshness.EventKindConfigChange) {
				t.Fatalf("response = %v, want the stored trigger id and config_change kind", response)
			}
		})
	}
}
