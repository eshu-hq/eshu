// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscarry

import (
	"slices"
	"testing"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/facts/envelope"
)

func observeNonCarried(obs *NonCarriedFailureObserver, env facts.Envelope) {
	obs.ObserveEnvelope(factenvelope.FactSchemaFromInternal(env))
}

// TestNonCarriedServicesAlignWithKindRules pins NonCarriedServices to kindRules:
// every non-carried service kind must be excluded from carry-forward, and every
// excluded kind must be accounted for as either a non-service exclusion
// (aws_warning, aws_tag_observation) or a NonCarriedServiceSpec.
func TestNonCarriedServicesAlignWithKindRules(t *testing.T) {
	t.Parallel()
	specs := NonCarriedServices()
	if len(specs) == 0 {
		t.Fatal("NonCarriedServices() is empty")
	}
	covered := make(map[string]string)
	for i, spec := range specs {
		if i > 0 && specs[i-1].ServiceKind >= spec.ServiceKind {
			t.Errorf("NonCarriedServices() not strictly sorted at %d: %q then %q", i, specs[i-1].ServiceKind, spec.ServiceKind)
		}
		for _, kind := range spec.FactKinds {
			rule, ok := kindRules[kind]
			if !ok || rule.key != "" {
				t.Errorf("non-carried service %q kind %q is not excluded in kindRules: %+v", spec.ServiceKind, kind, rule)
			}
			if prev, dup := covered[kind]; dup {
				t.Errorf("kind %q claimed by both %q and %q", kind, prev, spec.ServiceKind)
			}
			covered[kind] = spec.ServiceKind
		}
	}
	nonServiceExcluded := map[string]struct{}{
		cloud.AWSWarningFactKind:                   {},
		cloud.AWSServiceAttemptFactKind:            {},
		cloud.AWSCloudTrailActivitySummaryFactKind: {},
		cloud.AWSTagObservationFactKind:            {},
		cloud.ResourceFactKind:                     {},
		cloud.RelationshipFactKind:                 {},
		cloud.DNSRecordFactKind:                    {},
		cloud.TagObservationFactKind:               {},
		cloud.WarningFactKind:                      {},
	}
	for kind, rule := range kindRules {
		if rule.key != "" {
			continue
		}
		if _, ok := nonServiceExcluded[kind]; ok {
			continue
		}
		if _, ok := covered[kind]; !ok {
			t.Errorf("excluded kind %q has no NonCarriedServiceSpec; classify it for the successor guard (#12590)", kind)
		}
	}
}

func TestNonCarriedFailureObserver(t *testing.T) {
	t.Parallel()

	taRow := func(region any) facts.Envelope {
		payload := map[string]any{"account_id": "123456789012", "dedup_key": "check-1"}
		if region != nil {
			payload["region"] = region
		}
		return envelopeFor(sdkcollector.Fact{
			Kind:             cloud.TrustedAdvisorCheckFactKind,
			SchemaVersion:    "1.0.0",
			StableKey:        "ta:check-1",
			SourceConfidence: sdkcollector.SourceConfidenceReported,
			ObservedAt:       testObservedAt,
			SourceRef:        sdkcollector.SourceRef{SourceSystem: "aws", FactKey: "ta:check-1"},
			Payload:          payload,
		})
	}

	t.Run("nil observer is safe", func(t *testing.T) {
		t.Parallel()
		var obs *NonCarriedFailureObserver
		observeNonCarried(obs, ssmDiscoveryThrottledWarning(t, "us-east-1"))
		if obs.HasFailedSlices() || len(obs.FailedSlices()) != 0 || obs.WarningCount() != 0 {
			t.Fatalf("nil observer reported non-zero state")
		}
	})

	t.Run("ssm throttled discovery records regional slice and ignores other regions own rows", func(t *testing.T) {
		t.Parallel()
		obs := NewNonCarriedFailureObserver()
		observeNonCarried(obs, ssmDiscoveryThrottledWarning(t, "us-east-1"))
		for _, env := range ssmHostEnvelopes("us-west-2", "i-00000000000000002") {
			observeNonCarried(obs, env)
		}
		if !obs.HasFailedSlices() {
			t.Fatal("HasFailedSlices() = false, want true")
		}
		if got := obs.WarningCount(); got != 1 {
			t.Fatalf("WarningCount() = %d, want 1", got)
		}
		want := []NonCarriedSlice{{
			ServiceKind: ServiceSSMHostInventory,
			Region:      "us-east-1",
			Regional:    true,
			FactKinds:   []string{cloud.SSMHostApplicationFactKind, cloud.SSMHostPlatformFactKind},
		}}
		got := obs.FailedSlices()
		if len(got) != 1 || got[0].ServiceKind != want[0].ServiceKind || got[0].Region != want[0].Region ||
			got[0].Regional != want[0].Regional || !slices.Equal(got[0].FactKinds, want[0].FactKinds) {
			t.Fatalf("FailedSlices() = %+v, want %+v", got, want)
		}
	})

	t.Run("own ssm rows in the same region suppress that regions failed slice", func(t *testing.T) {
		t.Parallel()
		obs := NewNonCarriedFailureObserver()
		observeNonCarried(obs, ssmDiscoveryThrottledWarning(t, "us-east-1"))
		for _, env := range ssmHostEnvelopes("us-east-1", "i-00000000000000003") {
			observeNonCarried(obs, env)
		}
		if obs.HasFailedSlices() || len(obs.FailedSlices()) != 0 {
			t.Fatalf("FailedSlices() = %+v, want empty when own SSM rows exist in us-east-1", obs.FailedSlices())
		}
	})

	t.Run("own region-less, non-string-region, and aws-global ssm rows suppress every regional ssm slice", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name   string
			mutate func(payload map[string]any)
		}{
			{
				name:   "missing region",
				mutate: func(p map[string]any) { delete(p, regionField) },
			},
			{
				name:   "empty region",
				mutate: func(p map[string]any) { p[regionField] = "" },
			},
			{
				name:   "non-string region",
				mutate: func(p map[string]any) { p[regionField] = 123 },
			},
			{
				name:   "aws-global region",
				mutate: func(p map[string]any) { p[regionField] = GlobalRegion },
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				obs := NewNonCarriedFailureObserver()
				observeNonCarried(obs, ssmDiscoveryThrottledWarning(t, "us-east-1"))
				observeNonCarried(obs, ssmDiscoveryThrottledWarning(t, "us-west-2"))
				observeNonCarried(obs, warningFact(t, ServiceTrustedAdvisor, "us-east-1", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassThrottled, "loader-failed"))

				env := ssmHostEnvelopes("us-east-1", "i-00000000000000004")[0]
				tc.mutate(env.Payload)
				observeNonCarried(obs, env)

				got := obs.FailedSlices()
				if len(got) != 1 || got[0].ServiceKind != ServiceTrustedAdvisor {
					t.Fatalf("FailedSlices() = %+v, want only trustedadvisor (all regional ssm_host_inventory slices suppressed)", got)
				}

				ssmOnly := NewNonCarriedFailureObserver()
				observeNonCarried(ssmOnly, ssmDiscoveryThrottledWarning(t, "us-east-1"))
				observeNonCarried(ssmOnly, ssmDiscoveryThrottledWarning(t, "us-west-2"))
				observeNonCarried(ssmOnly, env)
				if ssmOnly.HasFailedSlices() || len(ssmOnly.FailedSlices()) != 0 {
					t.Fatalf("ssmOnly HasFailedSlices=%v FailedSlices=%+v, want false/empty", ssmOnly.HasFailedSlices(), ssmOnly.FailedSlices())
				}
			})
		}
	})

	t.Run("tombstone ssm rows with missing or aws-global region never suppress failed slices", func(t *testing.T) {
		t.Parallel()
		obs := NewNonCarriedFailureObserver()
		observeNonCarried(obs, ssmDiscoveryThrottledWarning(t, "us-east-1"))
		missing := ssmHostEnvelopes("us-east-1", "i-00000000000000005")[0]
		delete(missing.Payload, regionField)
		missing.IsTombstone = true
		global := ssmHostEnvelopes(GlobalRegion, "i-00000000000000006")[0]
		global.IsTombstone = true
		observeNonCarried(obs, missing)
		observeNonCarried(obs, global)
		if !obs.HasFailedSlices() || len(obs.FailedSlices()) != 1 {
			t.Fatalf("FailedSlices() = %+v, want 1 slice when only tombstones observed", obs.FailedSlices())
		}
	})

	t.Run("network timeout and trustedadvisor alias both qualify", func(t *testing.T) {
		t.Parallel()
		obs := NewNonCarriedFailureObserver()
		observeNonCarried(obs, warningFact(t, ServiceSSMHostInventory, "us-west-2", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassNetworkTimeout, "loader-failed"))
		observeNonCarried(obs, warningFact(t, "trusted_advisor", "us-east-1", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassThrottled, "loader-failed"))
		got := obs.FailedSlices()
		if len(got) != 2 {
			t.Fatalf("FailedSlices() = %+v, want 2 slices", got)
		}
		if got[0].ServiceKind != ServiceSSMHostInventory || got[0].Region != "us-west-2" || !got[0].Regional {
			t.Fatalf("slice[0] = %+v, want regional ssm_host_inventory us-west-2", got[0])
		}
		if got[1].ServiceKind != ServiceTrustedAdvisor || got[1].Region != "" || got[1].Regional {
			t.Fatalf("slice[1] = %+v, want global trustedadvisor", got[1])
		}
	})

	t.Run("own trustedadvisor row in any region suppresses global failed slice", func(t *testing.T) {
		t.Parallel()
		obs := NewNonCarriedFailureObserver()
		observeNonCarried(obs, warningFact(t, ServiceTrustedAdvisor, "us-east-1", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassThrottled, "loader-failed"))
		observeNonCarried(obs, taRow("eu-west-1"))
		if obs.HasFailedSlices() {
			t.Fatalf("FailedSlices() = %+v, want empty when own trustedadvisor row exists", obs.FailedSlices())
		}
	})

	t.Run("non-transient warnings, wrong effects, tombstones, malformed warnings, and carried services never qualify", func(t *testing.T) {
		t.Parallel()
		obs := NewNonCarriedFailureObserver()
		tombstoneWarn := ssmDiscoveryThrottledWarning(t, "us-east-1")
		tombstoneWarn.IsTombstone = true
		observeNonCarried(obs, tombstoneWarn)
		observeNonCarried(obs, warningFact(t, ServiceSSMHostInventory, "us-east-1", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassAccessDenied, "loader-failed"))
		observeNonCarried(obs, warningFact(t, ServiceSSMHostInventory, "us-east-1", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassPermissionDenied, "loader-failed"))
		observeNonCarried(obs, warningFact(t, ServiceSSMHostInventory, "us-east-1", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassLoaderError, "loader-failed"))
		observeNonCarried(obs, warningFact(t, ServiceSSMHostInventory, "us-east-1", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassThrottled, "posture-truncated"))
		observeNonCarried(obs, warningFact(t, "guardduty", "us-east-1", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassThrottled, "loader-failed"))
		observeNonCarried(obs, facts.Envelope{FactKind: cloud.AWSWarningFactKind, Payload: map[string]any{"broken": true}})
		if obs.HasFailedSlices() || len(obs.FailedSlices()) != 0 {
			t.Fatalf("FailedSlices() = %+v, want none", obs.FailedSlices())
		}
		if got := obs.WarningCount(); got != 7 {
			t.Fatalf("WarningCount() = %d, want 7", got)
		}
	})
}
