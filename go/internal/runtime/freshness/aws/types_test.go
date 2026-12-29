// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package freshness

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestTriggerValidateAcceptsBoundedTarget(t *testing.T) {
	t.Parallel()

	trigger := Trigger{
		EventID:      "evt-123",
		Kind:         EventKindConfigChange,
		AccountID:    "123456789012",
		Region:       "us-east-1",
		ServiceKind:  "lambda",
		ResourceType: "aws_lambda_function",
		ResourceID:   "function-1",
		ObservedAt:   time.Date(2026, time.May, 15, 10, 0, 0, 0, time.UTC),
	}

	if err := trigger.Validate(); err != nil {
		t.Fatalf("Validate() error = %v, want nil", err)
	}
	if got, want := trigger.Target().ScopeID(), "aws:123456789012:us-east-1:lambda"; got != want {
		t.Fatalf("ScopeID() = %q, want %q", got, want)
	}
	encoded, err := trigger.Target().AcceptanceUnitID()
	if err != nil {
		t.Fatalf("AcceptanceUnitID() error = %v, want nil", err)
	}
	var decoded map[string]string
	if err := json.Unmarshal([]byte(encoded), &decoded); err != nil {
		t.Fatalf("AcceptanceUnitID() JSON decode error = %v", err)
	}
	if got, want := decoded["service_kind"], "lambda"; got != want {
		t.Fatalf("service_kind = %q, want %q", got, want)
	}
}

func TestTriggerValidateRejectsWildcardAndUnknownService(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, time.May, 15, 10, 0, 0, 0, time.UTC)
	tests := []struct {
		name    string
		trigger Trigger
		want    string
	}{
		{
			name: "wildcard region",
			trigger: Trigger{
				EventID:     "evt-1",
				Kind:        EventKindConfigChange,
				AccountID:   "123456789012",
				Region:      "*",
				ServiceKind: "lambda",
				ObservedAt:  observedAt,
			},
			want: "region must not contain wildcard",
		},
		{
			name: "unknown service",
			trigger: Trigger{
				EventID:     "evt-2",
				Kind:        EventKindCloudTrailAPI,
				AccountID:   "123456789012",
				Region:      "us-east-1",
				ServiceKind: "unknown-service",
				ObservedAt:  observedAt,
			},
			want: "unsupported service_kind",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := tt.trigger.Validate()
			if err == nil {
				t.Fatal("Validate() error = nil, want non-nil")
			}
			if got := err.Error(); !strings.Contains(got, tt.want) {
				t.Fatalf("Validate() error = %q, want substring %q", got, tt.want)
			}
		})
	}
}

func TestStoredTriggerKeysCoalesceByTarget(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, time.May, 15, 10, 0, 0, 0, time.UTC)
	first := Trigger{
		EventID:      "evt-1",
		Kind:         EventKindConfigChange,
		AccountID:    "123456789012",
		Region:       "us-east-1",
		ServiceKind:  "lambda",
		ResourceType: "aws_lambda_function",
		ResourceID:   "function-a",
		ObservedAt:   observedAt,
	}
	second := first
	second.EventID = "evt-2"
	second.ResourceID = "function-b"

	firstStored, err := NewStoredTrigger(first, observedAt)
	if err != nil {
		t.Fatalf("NewStoredTrigger(first) error = %v, want nil", err)
	}
	secondStored, err := NewStoredTrigger(second, observedAt.Add(time.Second))
	if err != nil {
		t.Fatalf("NewStoredTrigger(second) error = %v, want nil", err)
	}
	if firstStored.FreshnessKey != secondStored.FreshnessKey {
		t.Fatalf("FreshnessKey differs for same target: %q vs %q", firstStored.FreshnessKey, secondStored.FreshnessKey)
	}
	if firstStored.DeliveryKey == secondStored.DeliveryKey {
		t.Fatalf("DeliveryKey = %q, want per-event delivery keys to differ", firstStored.DeliveryKey)
	}
}

func TestTriggerValidateDeltaFieldBounds(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, time.May, 15, 10, 0, 0, 0, time.UTC)
	base := Trigger{
		EventID:      "evt-1",
		Kind:         EventKindConfigChange,
		AccountID:    "123456789012",
		Region:       "us-east-1",
		ServiceKind:  "lambda",
		ResourceType: "AWS::Lambda::Function",
		ResourceID:   "fn-1",
		ObservedAt:   observedAt,
		DeltaAction:  DeltaActionUpsert,
		ResourceARN:  strings.Repeat("a", MaxResourceARNBytes),
		ChangeMarker: strings.Repeat("m", MaxChangeMarkerBytes),
	}
	if err := base.Validate(); err != nil {
		t.Fatalf("Validate() at exact bounds error = %v, want nil", err)
	}

	tests := []struct {
		name   string
		mutate func(*Trigger)
		want   string
	}{
		{
			name:   "unsupported delta action",
			mutate: func(tr *Trigger) { tr.DeltaAction = DeltaAction("patch") },
			want:   "unsupported delta_action",
		},
		{
			name:   "oversized resource arn",
			mutate: func(tr *Trigger) { tr.ResourceARN = strings.Repeat("a", MaxResourceARNBytes+1) },
			want:   "resource_arn exceeds",
		},
		{
			name:   "control byte in resource arn",
			mutate: func(tr *Trigger) { tr.ResourceARN = "arn:aws:lambda:us-east-1:123456789012:function:a\nb" },
			want:   "resource_arn must not contain",
		},
		{
			name:   "oversized change marker",
			mutate: func(tr *Trigger) { tr.ChangeMarker = strings.Repeat("m", MaxChangeMarkerBytes+1) },
			want:   "change_marker exceeds",
		},
		{
			name:   "nul byte in change marker",
			mutate: func(tr *Trigger) { tr.ChangeMarker = "marker\x00bad" },
			want:   "change_marker must not contain",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tr := base
			tt.mutate(&tr)
			err := tr.Validate()
			if err == nil {
				t.Fatal("Validate() error = nil, want non-nil")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Validate() error = %q, want substring %q", err.Error(), tt.want)
			}
		})
	}
}
