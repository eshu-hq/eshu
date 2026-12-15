// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

import (
	"encoding/json"
	"reflect"
	"testing"

	securityfindingv1 "github.com/eshu-hq/eshu/sdk/go/factschema/securityfinding/v1"
)

// TestDecodeCloudSecurityFinding_ActorSessionIdentityAndSampleFlag covers the
// additive optional ActorSummary session-identity fields and the
// CloudSecurityFinding.IsSample flag (eshu-hq/eshu-sdk#133).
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

	t.Run("assumed role session identity round trips", func(t *testing.T) {
		t.Parallel()
		want := base()
		want.ActorSummary = &securityfindingv1.ActorSummary{
			PrincipalARN:    strPtr("arn:aws:sts::123456789012:assumed-role/example-role/alice@example.com"),
			PrincipalType:   strPtr("AssumedRole"),
			PrincipalID:     strPtr("AROAEXAMPLEPRINCIPAL:alice@example.com"),
			RoleSessionName: strPtr("alice@example.com"),
			UserName:        strPtr("example-role"),
		}
		assertSecurityFindingRoundTrip(t, want)
	})

	t.Run("iam user principal id without session name round trips", func(t *testing.T) {
		t.Parallel()
		want := base()
		want.ActorSummary = &securityfindingv1.ActorSummary{
			PrincipalType: strPtr("IAMUser"),
			PrincipalID:   strPtr("AIDAEXAMPLEPRINCIPAL"),
			UserName:      strPtr("alice"),
		}
		assertSecurityFindingRoundTrip(t, want)
		payload, err := EncodeCloudSecurityFinding(want)
		if err != nil {
			t.Fatalf("EncodeCloudSecurityFinding() error = %v", err)
		}
		actor, ok := payload["actor_summary"].(map[string]any)
		if !ok {
			t.Fatalf("actor_summary = %T, want map[string]any", payload["actor_summary"])
		}
		if _, present := actor["role_session_name"]; present {
			t.Fatalf("absent role_session_name unexpectedly encoded: %#v", actor)
		}
	})

	t.Run("is_sample true and false survive distinct from nil", func(t *testing.T) {
		t.Parallel()
		for _, flag := range []bool{true, false} {
			want := base()
			want.IsSample = boolPtr(flag)
			assertSecurityFindingRoundTrip(t, want)

			payload, err := EncodeCloudSecurityFinding(want)
			if err != nil {
				t.Fatalf("EncodeCloudSecurityFinding() error = %v", err)
			}
			if got, present := payload["is_sample"]; !present || got != flag {
				t.Fatalf("payload[is_sample] = %v (present=%v), want %v", got, present, flag)
			}
		}
	})

	t.Run("omitted keys decode to nil and are not re-encoded", func(t *testing.T) {
		t.Parallel()
		payload := validSecurityFindingPayload()
		payload["actor_summary"] = map[string]any{
			"principal_arn":  "arn:aws:iam::123456789012:role/example-app-role",
			"principal_type": "AssumedRole",
		}
		got, err := DecodeCloudSecurityFinding(securityFindingEnvelope("1.0.0", payload))
		if err != nil {
			t.Fatalf("DecodeCloudSecurityFinding(pre-#133 payload) error = %v", err)
		}
		if got.IsSample != nil {
			t.Fatalf("IsSample = %v, want nil", *got.IsSample)
		}
		if got.ActorSummary == nil {
			t.Fatal("ActorSummary = nil, want populated")
		}
		if got.ActorSummary.PrincipalID != nil || got.ActorSummary.RoleSessionName != nil || got.ActorSummary.UserName != nil {
			t.Fatalf("new ActorSummary fields = %#v, want all nil", got.ActorSummary)
		}
		reEncoded, err := EncodeCloudSecurityFinding(got)
		if err != nil {
			t.Fatalf("EncodeCloudSecurityFinding() error = %v", err)
		}
		if _, present := reEncoded["is_sample"]; present {
			t.Fatal("absent is_sample unexpectedly encoded")
		}
		actor := reEncoded["actor_summary"].(map[string]any)
		for _, key := range []string{"principal_id", "role_session_name", "user_name"} {
			if _, present := actor[key]; present {
				t.Fatalf("absent actor_summary.%s unexpectedly encoded", key)
			}
		}
	})

	t.Run("wire JSON payload decodes", func(t *testing.T) {
		t.Parallel()
		raw := `{
			"provider": "aws", "source_service": "guardduty", "account_id": "123456789012",
			"region": "us-east-1", "finding_id": "f1", "dedup_key": "d1",
			"finding_type": "Recon:EC2/PortProbeUnprotectedPort",
			"severity_label": "LOW", "record_state": "ACTIVE",
			"is_sample": true,
			"actor_summary": {"principal_id": "AROAEXAMPLE:bob", "role_session_name": "bob", "user_name": "role-x"}
		}`
		var payload map[string]any
		if err := json.Unmarshal([]byte(raw), &payload); err != nil {
			t.Fatalf("json.Unmarshal() error = %v", err)
		}
		got, err := DecodeCloudSecurityFinding(securityFindingEnvelope("1.0.0", payload))
		if err != nil {
			t.Fatalf("DecodeCloudSecurityFinding() error = %v", err)
		}
		want := &securityfindingv1.ActorSummary{
			PrincipalID:     strPtr("AROAEXAMPLE:bob"),
			RoleSessionName: strPtr("bob"),
			UserName:        strPtr("role-x"),
		}
		if got.IsSample == nil || !*got.IsSample || !reflect.DeepEqual(got.ActorSummary, want) {
			t.Fatalf("decoded = %#v / %#v, want is_sample=true and %#v", got.IsSample, got.ActorSummary, want)
		}
	})
}

// TestDecodeCloudSecurityFinding_RejectsWrongTypedSessionFields proves that
// the new optional keys fail closed with a classified *DecodeError when the
// payload carries the wrong JSON type, instead of coercing or dropping them.
func TestDecodeCloudSecurityFinding_RejectsWrongTypedSessionFields(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		mutate func(map[string]any)
	}{
		{"is_sample string", func(p map[string]any) { p["is_sample"] = "true" }},
		{"is_sample number", func(p map[string]any) { p["is_sample"] = 1 }},
		{"principal_id number", func(p map[string]any) {
			p["actor_summary"] = map[string]any{"principal_id": 42}
		}},
		{"role_session_name bool", func(p map[string]any) {
			p["actor_summary"] = map[string]any{"role_session_name": true}
		}},
		{"user_name object", func(p map[string]any) {
			p["actor_summary"] = map[string]any{"user_name": map[string]any{"name": "x"}}
		}},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			payload := validSecurityFindingPayload()
			tc.mutate(payload)
			got, err := DecodeCloudSecurityFinding(securityFindingEnvelope("1.0.0", payload))
			assertSecurityFindingInputInvalid(t, err, "", "")
			if !reflect.DeepEqual(got, securityfindingv1.CloudSecurityFinding{}) {
				t.Fatalf("got non-zero struct on error: %#v", got)
			}
		})
	}
}
