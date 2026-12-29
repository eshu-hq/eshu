// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscarry

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"log/slog"
	"reflect"
	"slices"
	"testing"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/factschema"
	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

func warningFactWithClaimRegions(
	t *testing.T, service, region, errorClass string, claimRegions any, includeAttr bool,
) facts.Envelope {
	t.Helper()
	svc, class := service, errorClass
	attrs := map[string]any{
		"operation": "Load", "resource": "region:" + region, "effect": loaderFailedEffect,
	}
	if includeAttr {
		attrs["claim_regions"] = claimRegions
	}
	payload, err := factschema.EncodeAWSWarning(awsv1.Warning{
		AccountID:   "123456789012",
		Region:      region,
		ServiceKind: &svc,
		WarningKind: awsv1.WarningKindLoaderFailed,
		ErrorClass:  &class,
		Attributes:  attrs,
	})
	if err != nil {
		t.Fatalf("encode warning: %v", err)
	}
	return envelopeFor(sdkcollector.Fact{
		Kind: cloud.AWSWarningFactKind, SchemaVersion: "1.0.0",
		StableKey:        "warn-" + service + "-" + region + "-" + errorClass,
		SourceConfidence: sdkcollector.SourceConfidenceReported, ObservedAt: testObservedAt,
		SourceRef: sdkcollector.SourceRef{
			SourceSystem: "aws", FactKey: "warn-" + service, URI: "aws://warn", RecordID: service + ":" + region,
		},
		Payload: payload,
	})
}

func trustedAdvisorCheckFact(key string, region any) facts.Envelope {
	payload := map[string]any{
		"provider": "aws", "account_id": "123456789012",
		"check_id": key, "dedup_key": "aws:123456789012:ta_check:" + key,
		"name": "Check " + key, "status": "WARNING", "source": "ta_check",
		"error_count": 0, "warning_count": 1, "ok_count": 0, "suppressed_count": 0,
	}
	if region != nil {
		payload["region"] = region
	}
	return envelopeFor(sdkcollector.Fact{
		Kind: cloud.TrustedAdvisorCheckFactKind, SchemaVersion: "1.0.0", StableKey: key,
		SourceConfidence: sdkcollector.SourceConfidenceReported, ObservedAt: testObservedAt,
		SourceRef: sdkcollector.SourceRef{SourceSystem: "aws", FactKey: key, URI: "aws://ta", RecordID: key},
		Payload:   payload,
	})
}

func trustedAdvisorResourceFact(key string, region any) facts.Envelope {
	payload := map[string]any{
		"provider": "aws", "account_id": "123456789012",
		"check_id": "check-1", "resource_id": key, "dedup_key": "aws:123456789012:check-1:" + key,
		"status": "WARNING",
	}
	if region != nil {
		payload["region"] = region
	}
	return envelopeFor(sdkcollector.Fact{
		Kind: cloud.TrustedAdvisorResourceFactKind, SchemaVersion: "1.0.0", StableKey: key,
		SourceConfidence: sdkcollector.SourceConfidenceReported, ObservedAt: testObservedAt,
		SourceRef: sdkcollector.SourceRef{SourceSystem: "aws", FactKey: key, URI: "aws://ta", RecordID: key},
		Payload:   payload,
	})
}

func TestDecideSlicesSoleLoaderClaimRegions(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name           string
		service        string
		region         string
		claimRegions   any
		includeAttr    bool
		wantService    string
		wantSoleLoader bool
	}{
		{"securityhub sole-loader exact match", "securityhub", "us-east-1", []string{"us-east-1"}, true, "securityhub", true},
		{"securityhub sole-loader trims, folds case, and deduplicates", "securityhub", "us-east-1", []string{" US-EAST-1 ", "us-east-1"}, true, "securityhub", true},
		{"securityhub multi-region falls back to non-sole-loader", "securityhub", "us-east-1", []string{"us-east-1", "us-west-2"}, true, "securityhub", false},
		{"securityhub mismatched region fails closed", "securityhub", "us-east-1", []string{"us-west-2"}, true, "securityhub", false},
		{"securityhub absent claim_regions fails closed", "securityhub", "us-east-1", nil, false, "securityhub", false},
		{"securityhub nil claim_regions fails closed", "securityhub", "us-east-1", nil, true, "securityhub", false},
		{"securityhub empty array fails closed", "securityhub", "us-east-1", []string{}, true, "securityhub", false},
		{"securityhub non-array string fails closed", "securityhub", "us-east-1", "us-east-1", true, "securityhub", false},
		{"securityhub non-array object fails closed", "securityhub", "us-east-1", map[string]any{"0": "us-east-1"}, true, "securityhub", false},
		{"securityhub array with non-string fails closed", "securityhub", "us-east-1", []any{"us-east-1", 42}, true, "securityhub", false},
		{"securityhub array with null element fails closed", "securityhub", "us-east-1", []any{"us-east-1", nil}, true, "securityhub", false},
		{"securityhub array with blank element fails closed", "securityhub", "us-east-1", []string{"us-east-1", "   "}, true, "securityhub", false},
		{"trustedadvisor sole-loader in us-east-1", ServiceTrustedAdvisor, "us-east-1", []string{"us-east-1"}, true, ServiceTrustedAdvisor, true},
		{"trustedadvisor sole-loader in non-us-east-1 claim region", ServiceTrustedAdvisor, "us-west-2", []string{"us-west-2"}, true, ServiceTrustedAdvisor, true},
		{"trusted_advisor alias sole-loader canonicalizes service kind", "trusted_advisor", "us-east-1", []string{"us-east-1"}, true, ServiceTrustedAdvisor, true},
		{"trustedadvisor multi-region stays non-sole-loader", ServiceTrustedAdvisor, "us-east-1", []string{"us-east-1", "us-west-2"}, true, ServiceTrustedAdvisor, false},
		{"trustedadvisor aws-global warning with us-east-1 claim_regions fails closed", ServiceTrustedAdvisor, GlobalRegion, []string{"us-east-1"}, true, ServiceTrustedAdvisor, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			warn := warningFactWithClaimRegions(t, tc.service, tc.region, awsv1.ErrorClassThrottled, tc.claimRegions, tc.includeAttr)
			got, rejected := DecideSlices([]facts.Envelope{warn})
			if rejected != 0 {
				t.Fatalf("rejected = %d, want 0", rejected)
			}
			want := []Slice{{
				ServiceKind: tc.wantService,
				Region:      tc.region,
				ErrorClass:  awsv1.ErrorClassThrottled,
				SoleLoader:  tc.wantSoleLoader,
			}}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("DecideSlices() = %+v, want %+v", got, want)
			}
		})
	}
}

func TestDecideSlicesSoleLoaderDuplicateWarningsFailClosed(t *testing.T) {
	t.Parallel()
	sole := warningFactWithClaimRegions(t, "securityhub", "us-east-1", awsv1.ErrorClassThrottled, []string{"us-east-1"}, true)
	nonSole := warningFactWithClaimRegions(t, "securityhub", "us-east-1", awsv1.ErrorClassNetworkTimeout, []string{"us-east-1", "us-west-2"}, true)
	want := []Slice{{
		ServiceKind: "securityhub", Region: "us-east-1",
		ErrorClass: awsv1.ErrorClassNetworkTimeout, SoleLoader: false,
	}}
	for name, envs := range map[string][]facts.Envelope{
		"sole then non-sole": {sole, nonSole},
		"non-sole then sole": {nonSole, sole},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, _ := DecideSlices(envs)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("DecideSlices() = %+v, want %+v", got, want)
			}
		})
	}
}

func TestDecideSlicesSoleLoaderOwnership(t *testing.T) {
	t.Parallel()

	t.Run("securityhub sole-loader is blocked by own finding in another region", func(t *testing.T) {
		t.Parallel()
		own := []facts.Envelope{
			warningFactWithClaimRegions(t, "securityhub", "us-east-1", awsv1.ErrorClassThrottled, []string{"us-east-1"}, true),
			findingFact("securityhub", "us-west-2", "sh-west-1"),
		}
		if got, _ := DecideSlices(own); len(got) != 0 {
			t.Fatalf("DecideSlices() = %+v, want none when sole-loader service has own row in another region", got)
		}
	})

	t.Run("securityhub multi-region is not blocked by own finding in another region", func(t *testing.T) {
		t.Parallel()
		own := []facts.Envelope{
			warningFactWithClaimRegions(t, "securityhub", "us-east-1", awsv1.ErrorClassThrottled, []string{"us-east-1", "us-west-2"}, true),
			findingFact("securityhub", "us-west-2", "sh-west-1"),
		}
		want := []Slice{{ServiceKind: "securityhub", Region: "us-east-1", ErrorClass: awsv1.ErrorClassThrottled, SoleLoader: false}}
		if got, _ := DecideSlices(own); !reflect.DeepEqual(got, want) {
			t.Fatalf("DecideSlices() = %+v, want %+v", got, want)
		}
	})

	t.Run("trustedadvisor sole-loader is blocked by own check with null region or resource in any region", func(t *testing.T) {
		t.Parallel()
		warn := warningFactWithClaimRegions(t, ServiceTrustedAdvisor, "us-east-1", awsv1.ErrorClassThrottled, []string{"us-east-1"}, true)
		for name, row := range map[string]facts.Envelope{
			"check with null region":    trustedAdvisorCheckFact("chk-1", nil),
			"check with empty region":   trustedAdvisorCheckFact("chk-2", ""),
			"resource in other region":  trustedAdvisorResourceFact("res-1", "eu-west-1"),
			"resource with null region": trustedAdvisorResourceFact("res-2", nil),
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				if got, _ := DecideSlices([]facts.Envelope{warn, row}); len(got) != 0 {
					t.Fatalf("DecideSlices() = %+v, want none when own TA row exists", got)
				}
			})
		}
	})

	t.Run("other service own rows do not block sole-loader slices", func(t *testing.T) {
		t.Parallel()
		own := []facts.Envelope{
			warningFactWithClaimRegions(t, "securityhub", "us-east-1", awsv1.ErrorClassThrottled, []string{"us-east-1"}, true),
			warningFactWithClaimRegions(t, ServiceTrustedAdvisor, "us-east-1", awsv1.ErrorClassNetworkTimeout, []string{"us-east-1"}, true),
			findingFact("guardduty", "us-east-1", "gd-1"),
			resourceFact("s3", "us-west-2", "bucket-1"),
		}
		want := []Slice{
			{ServiceKind: "securityhub", Region: "us-east-1", ErrorClass: awsv1.ErrorClassThrottled, SoleLoader: true},
			{ServiceKind: ServiceTrustedAdvisor, Region: "us-east-1", ErrorClass: awsv1.ErrorClassNetworkTimeout, SoleLoader: true},
		}
		if got, _ := DecideSlices(own); !reflect.DeepEqual(got, want) {
			t.Fatalf("DecideSlices() = %+v, want %+v", got, want)
		}
	})
}

func TestCarrySoleLoaderSecurityHubAndTrustedAdvisor(t *testing.T) {
	t.Parallel()

	older := testObservedAt.Add(-2 * time.Hour)
	store := &fakeStore{source: Source{
		GenerationID: "gen-old",
		Facts: []StoredFact{
			{
				SliceIndex: 0, FactKind: cloud.SecurityFindingFactKind, StableFactKey: "sh-east", SchemaVersion: "1.0.0",
				ObservedAt: older, Payload: map[string]any{"source_service": "securityhub", "region": "us-east-1"},
			},
			{
				SliceIndex: 0, FactKind: cloud.SecurityFindingFactKind, StableFactKey: "sh-west", SchemaVersion: "1.0.0",
				ObservedAt: older, Payload: map[string]any{"source_service": "securityhub", "region": "us-west-2"},
			},
			{
				SliceIndex: 0, FactKind: cloud.SecurityFindingFactKind, StableFactKey: "sh-eu", SchemaVersion: "1.0.0",
				ObservedAt: older, Payload: map[string]any{"source_service": "securityhub", "region": "eu-west-1"},
			},
			{
				SliceIndex: 1, FactKind: cloud.TrustedAdvisorCheckFactKind, StableFactKey: "ta-chk-1", SchemaVersion: "1.0.0",
				ObservedAt: older, Payload: map[string]any{"account_id": "123456789012", "check_id": "c1", "region": nil},
			},
			{
				SliceIndex: 1, FactKind: cloud.TrustedAdvisorResourceFactKind, StableFactKey: "ta-res-1", SchemaVersion: "1.0.0",
				ObservedAt: older, Payload: map[string]any{"account_id": "123456789012", "check_id": "c1", "resource_id": "r1", "region": "eu-west-1"},
			},
		},
	}}
	var logBuf bytes.Buffer
	carrier, err := NewCarrier(CarrierConfig{
		Store: store, ComponentID: testComponentID, MaxAge: testMaxAge,
		Now:    func() time.Time { return testObservedAt },
		Logger: slog.New(slog.NewJSONHandler(&logBuf, nil)),
	})
	if err != nil {
		t.Fatalf("NewCarrier() error = %v", err)
	}
	own := []facts.Envelope{
		warningFactWithClaimRegions(t, "securityhub", "us-east-1", awsv1.ErrorClassThrottled, []string{"us-east-1"}, true),
		warningFactWithClaimRegions(t, ServiceTrustedAdvisor, "us-east-1", awsv1.ErrorClassNetworkTimeout, []string{"us-east-1"}, true),
	}
	result, err := carrier.Carry(context.Background(), testItem(), own, nil)
	if err != nil {
		t.Fatalf("Carry() error = %v", err)
	}
	if len(result.Facts) != 5 {
		t.Fatalf("carried %d facts, want 5", len(result.Facts))
	}
	if len(store.verifications) != 1 || len(store.verifications[0].Markers) != 2 {
		t.Fatalf("verifications = %+v, want 1 verification with 2 markers", store.verifications)
	}
	for i, m := range store.verifications[0].Markers {
		if !m.SoleLoader {
			t.Errorf("marker[%d] (%s) SoleLoader = false, want true", i, m.ServiceKind)
		}
	}
	// Verify structured logs carry sole_loader=true.
	dec := json.NewDecoder(&logBuf)
	soleLogged := 0
	for dec.More() {
		var rec map[string]any
		if err := dec.Decode(&rec); err != nil {
			t.Fatalf("decode log: %v", err)
		}
		if rec["msg"] == "aws carry-forward slice decided" && rec["sole_loader"] == true {
			soleLogged++
		}
	}
	if soleLogged != 2 {
		t.Fatalf("sole_loader=true slice logs = %d, want 2", soleLogged)
	}
}

func TestNonCarriedFailureObserverSoleLoaderTrustedAdvisor(t *testing.T) {
	t.Parallel()

	t.Run("sole-loader trustedadvisor is carried and stays out of NonCarriedFailureObserver", func(t *testing.T) {
		t.Parallel()
		for _, svc := range []string{ServiceTrustedAdvisor, "trusted_advisor"} {
			obs := NewNonCarriedFailureObserver()
			observeNonCarried(obs, warningFactWithClaimRegions(t, svc, "us-east-1", awsv1.ErrorClassThrottled, []string{"us-east-1"}, true))
			if obs.HasFailedSlices() || len(obs.FailedSlices()) != 0 {
				t.Fatalf("%s sole-loader FailedSlices() = %+v, want empty", svc, obs.FailedSlices())
			}
			if got := obs.WarningCount(); got != 1 {
				t.Fatalf("%s WarningCount() = %d, want 1", svc, got)
			}
		}
	})

	t.Run("non-sole-loader trustedadvisor remains in NonCarriedFailureObserver", func(t *testing.T) {
		t.Parallel()
		cases := map[string]facts.Envelope{
			"absent":       warningFactWithClaimRegions(t, ServiceTrustedAdvisor, "us-east-1", awsv1.ErrorClassThrottled, nil, false),
			"multi-region": warningFactWithClaimRegions(t, ServiceTrustedAdvisor, "us-east-1", awsv1.ErrorClassThrottled, []string{"us-east-1", "us-west-2"}, true),
			"mismatched":   warningFactWithClaimRegions(t, ServiceTrustedAdvisor, "us-east-1", awsv1.ErrorClassThrottled, []string{"us-west-2"}, true),
			"malformed":    warningFactWithClaimRegions(t, ServiceTrustedAdvisor, "us-east-1", awsv1.ErrorClassThrottled, "us-east-1", true),
		}
		for name, warn := range cases {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				obs := NewNonCarriedFailureObserver()
				observeNonCarried(obs, warn)
				got := obs.FailedSlices()
				if !obs.HasFailedSlices() || len(got) != 1 || got[0].ServiceKind != ServiceTrustedAdvisor || got[0].Regional {
					t.Fatalf("FailedSlices() = %+v, want global trustedadvisor slice", got)
				}
			})
		}
	})

	t.Run("sole-loader ssm_host_inventory remains non-carried", func(t *testing.T) {
		t.Parallel()
		obs := NewNonCarriedFailureObserver()
		observeNonCarried(obs, warningFactWithClaimRegions(t, ServiceSSMHostInventory, "us-east-1", awsv1.ErrorClassThrottled, []string{"us-east-1"}, true))
		got := obs.FailedSlices()
		if !obs.HasFailedSlices() || len(got) != 1 || got[0].ServiceKind != ServiceSSMHostInventory || !got[0].Regional || got[0].Region != "us-east-1" {
			t.Fatalf("FailedSlices() = %+v, want regional ssm_host_inventory slice", got)
		}
	})

	t.Run("Selectors includes Trusted Advisor fixed-service selectors sorted", func(t *testing.T) {
		t.Parallel()
		byKind := make(map[string]KindSelector)
		for _, sel := range Selectors() {
			byKind[sel.FactKind] = sel
		}
		for _, kind := range []string{cloud.TrustedAdvisorCheckFactKind, cloud.TrustedAdvisorResourceFactKind} {
			sel, ok := byKind[kind]
			if !ok {
				t.Fatalf("Selectors() missing %q", kind)
			}
			if sel.ServiceKeyField != "" || sel.FixedService != ServiceTrustedAdvisor {
				t.Errorf("selector %q = %+v, want FixedService=%q ServiceKeyField=\"\"", kind, sel, ServiceTrustedAdvisor)
			}
		}
		// Permanently excluded kinds remain absent.
		for _, excluded := range []string{
			cloud.AWSWarningFactKind, cloud.AWSTagObservationFactKind,
			cloud.SSMHostApplicationFactKind, cloud.SSMHostPlatformFactKind,
		} {
			if _, ok := byKind[excluded]; ok {
				t.Errorf("Selectors() unexpectedly includes excluded kind %q", excluded)
			}
		}
		if !slices.IsSortedFunc(Selectors(), func(a, b KindSelector) int { return cmp.Compare(a.FactKind, b.FactKind) }) {
			t.Fatal("Selectors() is not sorted by FactKind")
		}
	})
}

func TestTrustedAdvisorMixedSoleAndNonSoleAgree(t *testing.T) {
	t.Parallel()
	soleEast := warningFactWithClaimRegions(t, ServiceTrustedAdvisor, "us-east-1", awsv1.ErrorClassThrottled, []string{"us-east-1"}, true)
	nonSoleEast := warningFactWithClaimRegions(t, ServiceTrustedAdvisor, "us-east-1", awsv1.ErrorClassNetworkTimeout, []string{"us-east-1", "us-west-2"}, true)
	nonSoleEU := warningFactWithClaimRegions(t, ServiceTrustedAdvisor, "eu-west-1", awsv1.ErrorClassNetworkTimeout, []string{"eu-west-1", "us-east-1"}, true)
	wantNonCarried := []NonCarriedSlice{{
		ServiceKind: ServiceTrustedAdvisor,
		Region:      "",
		Regional:    false,
		FactKinds:   []string{cloud.TrustedAdvisorCheckFactKind, cloud.TrustedAdvisorResourceFactKind},
	}}
	cases := []struct {
		name       string
		envs       []facts.Envelope
		wantSlices []Slice
	}{
		{
			name: "same-region sole then non-sole",
			envs: []facts.Envelope{soleEast, nonSoleEast},
			wantSlices: []Slice{
				{ServiceKind: ServiceTrustedAdvisor, Region: "us-east-1", ErrorClass: awsv1.ErrorClassNetworkTimeout, SoleLoader: false},
			},
		},
		{
			name: "same-region non-sole then sole",
			envs: []facts.Envelope{nonSoleEast, soleEast},
			wantSlices: []Slice{
				{ServiceKind: ServiceTrustedAdvisor, Region: "us-east-1", ErrorClass: awsv1.ErrorClassNetworkTimeout, SoleLoader: false},
			},
		},
		{
			name: "cross-region sole-east then non-sole-eu",
			envs: []facts.Envelope{soleEast, nonSoleEU},
			wantSlices: []Slice{
				{ServiceKind: ServiceTrustedAdvisor, Region: "eu-west-1", ErrorClass: awsv1.ErrorClassNetworkTimeout, SoleLoader: false},
				{ServiceKind: ServiceTrustedAdvisor, Region: "us-east-1", ErrorClass: awsv1.ErrorClassThrottled, SoleLoader: false},
			},
		},
		{
			name: "cross-region non-sole-eu then sole-east",
			envs: []facts.Envelope{nonSoleEU, soleEast},
			wantSlices: []Slice{
				{ServiceKind: ServiceTrustedAdvisor, Region: "eu-west-1", ErrorClass: awsv1.ErrorClassNetworkTimeout, SoleLoader: false},
				{ServiceKind: ServiceTrustedAdvisor, Region: "us-east-1", ErrorClass: awsv1.ErrorClassThrottled, SoleLoader: false},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotSlices, rejected := DecideSlices(tc.envs)
			if rejected != 0 || !reflect.DeepEqual(gotSlices, tc.wantSlices) {
				t.Fatalf("DecideSlices() = (%+v, %d), want (%+v, 0)", gotSlices, rejected, tc.wantSlices)
			}
			obs := NewNonCarriedFailureObserver()
			for _, env := range tc.envs {
				observeNonCarried(obs, env)
			}
			if !obs.HasFailedSlices() || !reflect.DeepEqual(obs.FailedSlices(), wantNonCarried) {
				t.Fatalf("Observer = (has=%v, slices=%+v), want (true, %+v)", obs.HasFailedSlices(), obs.FailedSlices(), wantNonCarried)
			}
		})
	}
}
