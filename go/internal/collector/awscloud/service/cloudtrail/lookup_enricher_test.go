// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudtrail

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema"
	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	securityfindingv1 "github.com/eshu-hq/eshu-sdk/factschema/securityfinding/v1"
	"github.com/eshu-hq/eshu/go/internal/collector/awscloud"
	"github.com/eshu-hq/eshu/go/internal/collector/awscloud/catalog"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

type fakeActivityLookupClient struct {
	fn    func(context.Context, ActivityLookupRequest) (ActivityLookupResult, error)
	calls []ActivityLookupRequest
}

func (f *fakeActivityLookupClient) LookupActivity(
	ctx context.Context,
	req ActivityLookupRequest,
) (ActivityLookupResult, error) {
	f.calls = append(f.calls, req)
	if f.fn != nil {
		return f.fn(ctx, req)
	}
	return ActivityLookupResult{}, nil
}

func testLookupBoundary() awscloud.Boundary {
	return awscloud.Boundary{
		AccountID:           "123456789012",
		Region:              "us-east-1",
		ServiceKind:         catalog.ServiceCloudTrail,
		ScopeID:             "aws:123456789012:us-east-1:cloudtrail",
		GenerationID:        "gen-1",
		CollectorInstanceID: "collector-1",
		FencingToken:        5,
		ObservedAt:          time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC),
	}
}

func makeGuardDutyFindingEnvelope(
	t *testing.T,
	id, sourceService, severity string,
	isSample *bool,
	accessKeyID, principalARN, firstSeen, lastSeen string,
) facts.Envelope {
	t.Helper()
	var actor *securityfindingv1.ActorSummary
	if accessKeyID != "" || principalARN != "" {
		actor = &securityfindingv1.ActorSummary{}
		if accessKeyID != "" {
			v := accessKeyID
			actor.AccessKeyID = &v
		}
		if principalARN != "" {
			v := principalARN
			actor.PrincipalARN = &v
		}
	}
	var fs, ls *string
	if firstSeen != "" {
		fs = &firstSeen
	}
	if lastSeen != "" {
		ls = &lastSeen
	}
	payload, err := factschema.EncodeCloudSecurityFinding(securityfindingv1.CloudSecurityFinding{
		Provider:      "aws",
		SourceService: sourceService,
		AccountID:     "123456789012",
		Region:        "us-east-1",
		FindingID:     id,
		DedupKey:      id,
		FindingType:   "UnauthorizedAccess:IAMUser/InstanceCredentialExfiltration",
		SeverityLabel: severity,
		RecordState:   securityfindingv1.RecordStateActive,
		FirstSeenAt:   fs,
		LastSeenAt:    ls,
		ActorSummary:  actor,
		IsSample:      isSample,
	})
	if err != nil {
		t.Fatalf("EncodeCloudSecurityFinding: %v", err)
	}
	return facts.Envelope{
		FactKind:      cloud.SecurityFindingFactKind,
		SchemaVersion: "1.0.0",
		ObservedAt:    time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC),
		Payload:       payload,
	}
}

func TestActivityLookupClientInterfaceHasOnlyLookupActivity(t *testing.T) {
	t.Parallel()
	typ := reflect.TypeOf((*ActivityLookupClient)(nil)).Elem()
	if typ.NumMethod() != 1 || typ.Method(0).Name != "LookupActivity" {
		t.Fatalf("ActivityLookupClient methods != [LookupActivity], got count=%d", typ.NumMethod())
	}
}

func TestDualOptInRequiresBothTargetAndEnvFlags(t *testing.T) {
	t.Parallel()

	sampleFalse := false
	findingEnv := makeGuardDutyFindingEnvelope(
		t, "f-1", "guardduty", "HIGH", &sampleFalse,
		"ASIAEXAMPLE123456789", "", "2026-12-15T10:00:00Z", "2026-12-15T11:00:00Z",
	)

	cases := []struct {
		name          string
		targetEnabled bool
		envEnabled    bool
		wantCalls     int
	}{
		{"both_false", false, false, 0},
		{"only_target_true", true, false, 0},
		{"only_env_true", false, true, 0},
		{"both_true", true, true, 1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			client := &fakeActivityLookupClient{}
			enricher := &ActivityEnricher{
				Client:       client,
				TargetConfig: LookupConfig{Enabled: tc.targetEnabled},
				EnvEnabled:   tc.envEnabled,
			}
			envs, err := enricher.EnrichFromEnvelopes(context.Background(), testLookupBoundary(), []facts.Envelope{findingEnv})
			if err != nil {
				t.Fatalf("EnrichFromEnvelopes() error = %v", err)
			}
			if len(client.calls) != tc.wantCalls {
				t.Fatalf("lookup calls = %d, want %d", len(client.calls), tc.wantCalls)
			}
			if tc.wantCalls == 0 && len(envs) != 0 {
				t.Fatalf("expected 0 envelopes when disabled, got %d", len(envs))
			}
		})
	}

	if got, err := ParseLookupEnvEnabled(func(string) string { return "" }); err != nil || got {
		t.Fatalf("unset env = (%v, %v), want (false, nil)", got, err)
	}
	if got, err := ParseLookupEnvEnabled(func(string) string { return "true" }); err != nil || !got {
		t.Fatalf("true env = (%v, %v), want (true, nil)", got, err)
	}
	if _, err := ParseLookupEnvEnabled(func(string) string { return "definitely" }); err == nil || !strings.Contains(err.Error(), EnvAWSCloudTrailLookupEnabled) {
		t.Fatalf("invalid env error = %v, want error naming %s", err, EnvAWSCloudTrailLookupEnabled)
	}
}

func TestExtractGuardDutyAnchorsFiltersAndWindowClamping(t *testing.T) {
	t.Parallel()

	sampleTrue := true
	sampleFalse := false
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

	envelopes := []facts.Envelope{
		// Eligible CRITICAL with >24h span -> window must clamp to 24h ending at last_seen+1h.
		makeGuardDutyFindingEnvelope(t, "f-crit", "guardduty", "CRITICAL", &sampleFalse,
			"ASIAKEYCRIT123456789", "arn:aws:iam::123456789012:role/r",
			"2026-12-10T00:00:00Z", "2026-12-15T10:00:00Z"),
		// Eligible HIGH with principal_arn only, nil is_sample.
		makeGuardDutyFindingEnvelope(t, "f-high", "guardduty", "HIGH", nil,
			"", "arn:aws:sts::123456789012:assumed-role/app/alice",
			"2026-12-15T08:00:00Z", "2026-12-15T09:00:00Z"),
		// Excluded: sample finding.
		makeGuardDutyFindingEnvelope(t, "f-sample", "guardduty", "CRITICAL", &sampleTrue,
			"ASIAKEYSAMPLE1234567", "", "2026-12-15T08:00:00Z", "2026-12-15T09:00:00Z"),
		// Excluded: MEDIUM severity.
		makeGuardDutyFindingEnvelope(t, "f-med", "guardduty", "MEDIUM", &sampleFalse,
			"ASIAKEYMED1234567890", "", "2026-12-15T08:00:00Z", "2026-12-15T09:00:00Z"),
		// Excluded: SecurityHub, not GuardDuty.
		makeGuardDutyFindingEnvelope(t, "f-sh", "securityhub", "CRITICAL", &sampleFalse,
			"ASIAKEYSH12345678901", "", "2026-12-15T08:00:00Z", "2026-12-15T09:00:00Z"),
		// Excluded: no actor key or principal ARN.
		makeGuardDutyFindingEnvelope(t, "f-noactor", "guardduty", "HIGH", &sampleFalse,
			"", "", "2026-12-15T08:00:00Z", "2026-12-15T09:00:00Z"),
	}

	anchors := ExtractGuardDutyAnchors(envelopes, now)
	if len(anchors) != 2 {
		t.Fatalf("len(anchors) = %d, want 2: %+v", len(anchors), anchors)
	}
	if anchors[0].FindingUID != "f-crit" || anchors[0].AnchorKind != awsv1.CloudTrailAnchorKindAccessKeyID {
		t.Fatalf("anchors[0] = %+v, want f-crit with access_key_id", anchors[0])
	}
	if got := anchors[0].WindowEnd.Sub(anchors[0].WindowStart); got != awsv1.CloudTrailActivityMaxWindow {
		t.Fatalf("clamped window = %s, want %s", got, awsv1.CloudTrailActivityMaxWindow)
	}
	if anchors[1].FindingUID != "f-high" || anchors[1].AnchorKind != awsv1.CloudTrailAnchorKindPrincipalARN {
		t.Fatalf("anchors[1] = %+v, want f-high with principal_arn", anchors[1])
	}
	if got := anchors[1].WindowEnd.Sub(anchors[1].WindowStart); got != 3*time.Hour {
		t.Fatalf("padded window = %s, want 3h ([first_seen-1h, last_seen+1h])", got)
	}
}

func TestEnrichEnforcesCapsDeduplicationWarningsAndGracefulDegradation(t *testing.T) {
	t.Parallel()

	t.Run("anchor cap at 20 and unchanged finding deduplication", func(t *testing.T) {
		t.Parallel()
		anchors := make([]FindingAnchor, 0, 25)
		base := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
		for i := 0; i < 25; i++ {
			anchors = append(anchors, FindingAnchor{
				FindingUID:    fmt.Sprintf("finding-%02d", i),
				UpdatedAt:     "2026-12-15T11:00:00Z",
				SeverityLabel: "HIGH",
				AnchorKind:    awsv1.CloudTrailAnchorKindAccessKeyID,
				AnchorValue:   fmt.Sprintf("ASIAKEY%012d", i),
				WindowStart:   base,
				WindowEnd:     base.Add(2 * time.Hour),
			})
		}
		client := &fakeActivityLookupClient{}
		seen := map[AnchorKey]struct{}{}
		enricher := &ActivityEnricher{
			Client:       client,
			TargetConfig: LookupConfig{Enabled: true},
			EnvEnabled:   true,
			SeenAnchors:  seen,
		}
		envs, err := enricher.Enrich(context.Background(), testLookupBoundary(), anchors)
		if err != nil {
			t.Fatalf("Enrich() error = %v", err)
		}
		if len(client.calls) != DefaultMaxAnchorsPerGeneration {
			t.Fatalf("lookup calls = %d, want %d", len(client.calls), DefaultMaxAnchorsPerGeneration)
		}
		var summaries, capWarnings int
		for _, env := range envs {
			switch env.FactKind {
			case cloud.AWSCloudTrailActivitySummaryFactKind:
				summaries++
			case cloud.AWSWarningFactKind:
				if env.Payload["warning_kind"] == WarningKindCloudTrailLookupCapped {
					capWarnings++
				}
			}
		}
		if summaries != 20 || capWarnings != 1 {
			t.Fatalf("summaries=%d capWarnings=%d, want 20 and 1", summaries, capWarnings)
		}

		// Re-running with the first 20 unchanged anchors must skip all 20.
		client.calls = nil
		second, err := enricher.Enrich(context.Background(), testLookupBoundary(), anchors[:20])
		if err != nil {
			t.Fatalf("second Enrich() error = %v", err)
		}
		if len(client.calls) != 0 || len(second) != 0 {
			t.Fatalf("unchanged anchors re-queried: calls=%d envs=%d", len(client.calls), len(second))
		}
	})

	t.Run("AccessDenied emits permission_denied warning and never fails claim", func(t *testing.T) {
		t.Parallel()
		client := &fakeActivityLookupClient{
			fn: func(context.Context, ActivityLookupRequest) (ActivityLookupResult, error) {
				return ActivityLookupResult{}, fmt.Errorf("aws: %w", ErrLookupPermissionDenied)
			},
		}
		base := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
		anchors := []FindingAnchor{
			{FindingUID: "f-1", UpdatedAt: "2026-12-15T11:00:00Z", SeverityLabel: "HIGH", AnchorKind: awsv1.CloudTrailAnchorKindAccessKeyID, AnchorValue: "ASIA1", WindowStart: base, WindowEnd: base.Add(time.Hour)},
			{FindingUID: "f-2", UpdatedAt: "2026-12-15T11:00:00Z", SeverityLabel: "HIGH", AnchorKind: awsv1.CloudTrailAnchorKindAccessKeyID, AnchorValue: "ASIA2", WindowStart: base, WindowEnd: base.Add(time.Hour)},
		}
		enricher := &ActivityEnricher{
			Client:       client,
			TargetConfig: LookupConfig{Enabled: true},
			EnvEnabled:   true,
		}
		envs, err := enricher.Enrich(context.Background(), testLookupBoundary(), anchors)
		if err != nil {
			t.Fatalf("Enrich() error = %v, want nil on AccessDenied", err)
		}
		if len(client.calls) != 1 {
			t.Fatalf("calls = %d, want 1 (short-circuit after AccessDenied)", len(client.calls))
		}
		if len(envs) != 1 || envs[0].FactKind != cloud.AWSWarningFactKind {
			t.Fatalf("envelopes = %+v, want 1 aws_warning", envs)
		}
		if envs[0].Payload["warning_kind"] != awsv1.WarningKindPermissionDenied {
			t.Fatalf("warning_kind = %v, want %s", envs[0].Payload["warning_kind"], awsv1.WarningKindPermissionDenied)
		}
		attrs, _ := envs[0].Payload["attributes"].(map[string]any)
		if attrs["operation"] != lookupOperationName {
			t.Fatalf("attributes.operation = %v, want LookupEvents", attrs["operation"])
		}
	})

	t.Run("throttling and 50-event truncation emit warnings and never fail claim", func(t *testing.T) {
		t.Parallel()
		callIdx := 0
		events := make([]awsv1.CloudTrailActivityEvent, 50)
		for i := range events {
			events[i] = awsv1.CloudTrailActivityEvent{
				EventID:     fmt.Sprintf("ev-%d", i),
				EventTime:   "2026-12-15T10:30:00Z",
				EventSource: "s3.amazonaws.com",
				EventName:   "GetObject",
				AWSRegion:   "us-east-1",
			}
		}
		client := &fakeActivityLookupClient{
			fn: func(context.Context, ActivityLookupRequest) (ActivityLookupResult, error) {
				callIdx++
				if callIdx == 1 {
					return ActivityLookupResult{Events: events, Truncated: true}, nil
				}
				return ActivityLookupResult{}, fmt.Errorf("aws: %w", ErrLookupThrottled)
			},
		}
		base := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
		anchors := []FindingAnchor{
			{FindingUID: "f-1", UpdatedAt: "2026-12-15T11:00:00Z", SeverityLabel: "CRITICAL", AnchorKind: awsv1.CloudTrailAnchorKindAccessKeyID, AnchorValue: "ASIA1", WindowStart: base, WindowEnd: base.Add(time.Hour)},
			{FindingUID: "f-2", UpdatedAt: "2026-12-15T11:00:00Z", SeverityLabel: "HIGH", AnchorKind: awsv1.CloudTrailAnchorKindAccessKeyID, AnchorValue: "ASIA2", WindowStart: base, WindowEnd: base.Add(time.Hour)},
		}
		enricher := &ActivityEnricher{
			Client:       client,
			TargetConfig: LookupConfig{Enabled: true},
			EnvEnabled:   true,
		}
		envs, err := enricher.Enrich(context.Background(), testLookupBoundary(), anchors)
		if err != nil {
			t.Fatalf("Enrich() error = %v, want nil", err)
		}
		var sawSummary, sawCapWarn, sawThrottleWarn bool
		for _, env := range envs {
			switch env.FactKind {
			case cloud.AWSCloudTrailActivitySummaryFactKind:
				sawSummary = true
				if env.Payload["truncated"] != true {
					t.Fatalf("truncated = %v, want true", env.Payload["truncated"])
				}
			case cloud.AWSWarningFactKind:
				switch env.Payload["warning_kind"] {
				case WarningKindCloudTrailLookupCapped:
					sawCapWarn = true
				case awscloud.WarningThrottleSustained:
					sawThrottleWarn = true
				}
			}
		}
		if !sawSummary || !sawCapWarn || !sawThrottleWarn {
			t.Fatalf("sawSummary=%v sawCapWarn=%v sawThrottleWarn=%v, want all true", sawSummary, sawCapWarn, sawThrottleWarn)
		}
	})
}
