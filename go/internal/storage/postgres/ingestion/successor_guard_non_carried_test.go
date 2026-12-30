// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/factschema"
	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/carry"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/testfixtures"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func guardAWSFixture() (scope.IngestionScope, scope.ScopeGeneration) {
	now := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	return scope.IngestionScope{
			ScopeID:       awsCarryScopeID,
			SourceSystem:  "aws",
			ScopeKind:     scope.KindAccount,
			CollectorKind: scope.CollectorAWS,
			PartitionKey:  "123456789012",
		}, scope.ScopeGeneration{
			GenerationID:  "gen-2",
			ScopeID:       awsCarryScopeID,
			ObservedAt:    now.Add(-time.Minute),
			IngestedAt:    now,
			Status:        scope.GenerationStatusPending,
			TriggerKind:   scope.TriggerKindSnapshot,
			FreshnessHint: "hint-gen-2",
		}
}

func guardAWSLoaderFailedWarning(t *testing.T, generation scope.ScopeGeneration, service, region, errorClass, effect string) facts.Envelope {
	t.Helper()
	svc, class := service, errorClass
	payload, err := factschema.EncodeAWSWarning(awsv1.Warning{
		AccountID:   "123456789012",
		Region:      region,
		ServiceKind: &svc,
		WarningKind: awsv1.WarningKindLoaderFailed,
		ErrorClass:  &class,
		Attributes: map[string]any{
			"operation":  "Load",
			"resource":   "region:" + region,
			"effect":     effect,
			"error_code": "ThrottlingException",
		},
	})
	if err != nil {
		t.Fatalf("encode aws_warning: %v", err)
	}
	return awsCarryEnvelope(generation.GenerationID, sdkcollector.Fact{
		Kind:             "aws_warning",
		SchemaVersion:    "1.0.0",
		StableKey:        "warn:" + service + ":" + region,
		SourceConfidence: sdkcollector.SourceConfidenceReported,
		ObservedAt:       generation.ObservedAt,
		SourceRef:        sdkcollector.SourceRef{SourceSystem: "aws", FactKey: "warn:" + service, RecordID: service + ":" + region},
		Payload:          payload,
	})
}

func findGuardStageLog(t *testing.T, buf *bytes.Buffer) map[string]any {
	t.Helper()
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("decode log line %q: %v", line, err)
		}
		if rec["stage"] == "successor_guard" {
			return rec
		}
	}
	t.Fatalf("no successor_guard log line in:\n%s", buf.String())
	return nil
}

// TestAWSSSMHeavyScopeThrottledDiscoveryStoresFreshOtherServices pins #12590:
// on a scope where SSM host rows hold more than half the prior generation's
// collector rows (8 SSM host rows + 2 other service rows = 10), one throttled
// ssm_host_inventory discovery generation holds 3 rows (1 warning + 2 fresh
// other service rows). The guard probes the prior's SSM rows for the failed
// region, compares the surviving 2 rows against the 2 comparable prior rows,
// stores the generation under non_carried_loader_failure, and logs the counts.
func TestAWSSSMHeavyScopeThrottledDiscoveryStoresFreshOtherServices(t *testing.T) {
	scopeValue, generation := guardAWSFixture()
	database := newGuardRoutingDB(t, 10, 10, 0)
	database.nonCarriedCounts = map[string][]any{"gen-full": {8, 0}}
	database.logs = &bytes.Buffer{}
	envelopes := []facts.Envelope{
		guardAWSLoaderFailedWarning(t, generation, "ssm_host_inventory", awsCarryRegion, awsv1.ErrorClassThrottled, "loader-failed"),
		awsCarryResource(generation.GenerationID, "s3", "bucket-1", generation.ObservedAt),
		awsCarryResource(generation.GenerationID, "s3", "bucket-2", generation.ObservedAt),
	}

	decisions, err := commitGuardScenario(t, database, generation, scopeValue, testfixtures.FactChannel(envelopes))
	if err != nil {
		t.Fatalf("CommitScopeGeneration() error = %v, want nil", err)
	}
	if got := database.countQueries(carry.CountNonCarriedPriorFactsQuery); got != 1 {
		t.Fatalf("non-carried probes = %d, want 1", got)
	}
	requireStored(t, database)
	requireDecisions(t, decisions, guardDecisionKey{
		telemetry.SuccessorGuardKindFull, telemetry.SuccessorGuardRuleNonCarriedLoaderFailure, telemetry.SuccessorGuardOutcomeStored,
	})
	rec := findGuardStageLog(t, database.logs)
	if rec["non_carried_failed_services"] != "ssm_host_inventory" {
		t.Fatalf("non_carried_failed_services = %v, want ssm_host_inventory", rec["non_carried_failed_services"])
	}
	if rec["prior_non_carried_excluded_fact_count"] != float64(8) || rec["adjusted_prior_fact_count"] != float64(2) ||
		rec["adjusted_successor_fact_count"] != float64(2) {
		t.Fatalf("unexpected adjusted counts in successor_guard log: %v", rec)
	}
}

// TestAWSSSMHeavyScopeWithoutLoaderWarningStillRefuses proves safety when no
// ssm_host_inventory loader failure warning was recorded: the non-carried
// probe never runs and the raw collector_ratio backstop refuses 2 over 10.
func TestAWSSSMHeavyScopeWithoutLoaderWarningStillRefuses(t *testing.T) {
	scopeValue, generation := guardAWSFixture()
	database := newGuardRoutingDB(t, 10, 10, 0)
	envelopes := []facts.Envelope{
		awsCarryResource(generation.GenerationID, "s3", "bucket-1", generation.ObservedAt),
		awsCarryResource(generation.GenerationID, "s3", "bucket-2", generation.ObservedAt),
	}

	decisions, err := commitGuardScenario(t, database, generation, scopeValue, testfixtures.FactChannel(envelopes))
	if err != nil {
		t.Fatalf("CommitScopeGeneration() error = %v, want nil", err)
	}
	if got := database.countQueries(carry.CountNonCarriedPriorFactsQuery); got != 0 {
		t.Fatalf("non-carried probes = %d, want 0 without warning", got)
	}
	requireRefused(t, database)
	requireDecisions(t, decisions, guardDecisionKey{
		telemetry.SuccessorGuardKindFull, telemetry.SuccessorGuardRuleCollectorRatio, telemetry.SuccessorGuardOutcomeRefused,
	})
}

// TestAWSSSMHeavyScopeNonTransientFailureStillRefuses proves access_denied and
// loader_error warnings do not relax the successor guard.
func TestAWSSSMHeavyScopeNonTransientFailureStillRefuses(t *testing.T) {
	for _, errorClass := range []string{awsv1.ErrorClassAccessDenied, awsv1.ErrorClassLoaderError} {
		t.Run(errorClass, func(t *testing.T) {
			scopeValue, generation := guardAWSFixture()
			database := newGuardRoutingDB(t, 10, 10, 0)
			envelopes := []facts.Envelope{
				guardAWSLoaderFailedWarning(t, generation, "ssm_host_inventory", awsCarryRegion, errorClass, "loader-failed"),
				awsCarryResource(generation.GenerationID, "s3", "bucket-1", generation.ObservedAt),
				awsCarryResource(generation.GenerationID, "s3", "bucket-2", generation.ObservedAt),
			}

			decisions, err := commitGuardScenario(t, database, generation, scopeValue, testfixtures.FactChannel(envelopes))
			if err != nil {
				t.Fatalf("CommitScopeGeneration() error = %v, want nil", err)
			}
			if got := database.countQueries(carry.CountNonCarriedPriorFactsQuery); got != 0 {
				t.Fatalf("non-carried probes = %d, want 0 for non-transient %s", got, errorClass)
			}
			requireRefused(t, database)
			requireDecisions(t, decisions, guardDecisionKey{
				telemetry.SuccessorGuardKindFull, telemetry.SuccessorGuardRuleCollectorRatio, telemetry.SuccessorGuardOutcomeRefused,
			})
		})
	}
}

// TestAWSSSMHeavyScopeThrottledDiscoveryWithVanishedOtherServicesRefuses proves
// that excluding SSM rows still enforces the half-prior backstop on surviving
// services and refuses a warning-only successor.
func TestAWSSSMHeavyScopeThrottledDiscoveryWithVanishedOtherServicesRefuses(t *testing.T) {
	t.Run("surviving services shrink under half", func(t *testing.T) {
		scopeValue, generation := guardAWSFixture()
		database := newGuardRoutingDB(t, 12, 12, 0)
		database.nonCarriedCounts = map[string][]any{"gen-full": {8, 0}}
		envelopes := []facts.Envelope{
			guardAWSLoaderFailedWarning(t, generation, "ssm_host_inventory", awsCarryRegion, awsv1.ErrorClassThrottled, "loader-failed"),
			awsCarryResource(generation.GenerationID, "s3", "bucket-1", generation.ObservedAt),
		}

		decisions, err := commitGuardScenario(t, database, generation, scopeValue, testfixtures.FactChannel(envelopes))
		if err != nil {
			t.Fatalf("CommitScopeGeneration() error = %v, want nil", err)
		}
		if got := database.countQueries(carry.CountNonCarriedPriorFactsQuery); got != 1 {
			t.Fatalf("non-carried probes = %d, want 1", got)
		}
		requireRefused(t, database)
		requireDecisions(t, decisions, guardDecisionKey{
			telemetry.SuccessorGuardKindFull, telemetry.SuccessorGuardRuleNonCarriedLoaderFailure, telemetry.SuccessorGuardOutcomeRefused,
		})
	})

	t.Run("warning-only successor refuses even on 100-percent ssm prior", func(t *testing.T) {
		scopeValue, generation := guardAWSFixture()
		database := newGuardRoutingDB(t, 8, 8, 0)
		database.nonCarriedCounts = map[string][]any{"gen-full": {8, 0}}
		envelopes := []facts.Envelope{
			guardAWSLoaderFailedWarning(t, generation, "ssm_host_inventory", awsCarryRegion, awsv1.ErrorClassThrottled, "loader-failed"),
		}

		decisions, err := commitGuardScenario(t, database, generation, scopeValue, testfixtures.FactChannel(envelopes))
		if err != nil {
			t.Fatalf("CommitScopeGeneration() error = %v, want nil", err)
		}
		requireRefused(t, database)
		requireDecisions(t, decisions, guardDecisionKey{
			telemetry.SuccessorGuardKindFull, telemetry.SuccessorGuardRuleNonCarriedLoaderFailure, telemetry.SuccessorGuardOutcomeRefused,
		})
	})
}

// TestAWSCarriedServiceThrottledExpiryStillRefusesWithoutNonCarriedProbe pins
// the L7 expiry limit: a carried service (guardduty) whose carry expired past
// the age bound must never trigger the non-carried exclusion.
func TestAWSCarriedServiceThrottledExpiryStillRefusesWithoutNonCarriedProbe(t *testing.T) {
	scopeValue, generation := guardAWSFixture()
	database := newGuardRoutingDB(t, 8, 8, 0)
	envelopes := []facts.Envelope{
		guardAWSLoaderFailedWarning(t, generation, "guardduty", awsCarryRegion, awsv1.ErrorClassThrottled, "loader-failed"),
		awsCarryResource(generation.GenerationID, "s3", "bucket-1", generation.ObservedAt),
	}

	decisions, err := commitGuardScenario(t, database, generation, scopeValue, testfixtures.FactChannel(envelopes))
	if err != nil {
		t.Fatalf("CommitScopeGeneration() error = %v, want nil", err)
	}
	if got := database.countQueries(carry.CountNonCarriedPriorFactsQuery); got != 0 {
		t.Fatalf("non-carried probes = %d, want 0 for carried service guardduty", got)
	}
	requireRefused(t, database)
	requireDecisions(t, decisions, guardDecisionKey{
		telemetry.SuccessorGuardKindFull, telemetry.SuccessorGuardRuleCollectorRatio, telemetry.SuccessorGuardOutcomeRefused,
	})
}

// TestAWSTrustedAdvisorHeavyScopeThrottledStoresFreshOtherServices proves the
// account-global non-carried service (trustedadvisor) follows the same path.
func TestAWSTrustedAdvisorHeavyScopeThrottledStoresFreshOtherServices(t *testing.T) {
	scopeValue, generation := guardAWSFixture()
	database := newGuardRoutingDB(t, 10, 10, 0)
	database.nonCarriedCounts = map[string][]any{"gen-full": {8, 0}}
	envelopes := []facts.Envelope{
		guardAWSLoaderFailedWarning(t, generation, "trustedadvisor", awsCarryRegion, awsv1.ErrorClassNetworkTimeout, "loader-failed"),
		awsCarryResource(generation.GenerationID, "s3", "bucket-1", generation.ObservedAt),
		awsCarryResource(generation.GenerationID, "s3", "bucket-2", generation.ObservedAt),
	}

	decisions, err := commitGuardScenario(t, database, generation, scopeValue, testfixtures.FactChannel(envelopes))
	if err != nil {
		t.Fatalf("CommitScopeGeneration() error = %v, want nil", err)
	}
	if got := database.countQueries(carry.CountNonCarriedPriorFactsQuery); got != 1 {
		t.Fatalf("non-carried probes = %d, want 1", got)
	}
	requireStored(t, database)
	requireDecisions(t, decisions, guardDecisionKey{
		telemetry.SuccessorGuardKindFull, telemetry.SuccessorGuardRuleNonCarriedLoaderFailure, telemetry.SuccessorGuardOutcomeStored,
	})
}

// TestAWSTrustedAdvisorSoleLoaderVsMultiRegionSuccessorGuard proves #12482:
// multi-region TA warnings keep the #12590 non-carried guard exemption, while
// sole-loader TA warnings (eligible for carry-forward) do not bypass the #7926
// successor guard when TA rows are absent (such as after carry expiry).
func TestAWSTrustedAdvisorSoleLoaderVsMultiRegionSuccessorGuard(t *testing.T) {
	t.Run("multi-region trustedadvisor stays non-carried and probes", func(t *testing.T) {
		scopeValue, generation := guardAWSFixture()
		database := newGuardRoutingDB(t, 10, 10, 0)
		database.nonCarriedCounts = map[string][]any{"gen-full": {8, 0}}
		envelopes := []facts.Envelope{
			awsCarryWarningWithClaimRegions(t, generation.GenerationID, "trustedadvisor", awsCarryRegion, awsv1.ErrorClassThrottled, []string{"us-east-1", "us-west-2"}, generation.ObservedAt),
			awsCarryResource(generation.GenerationID, "s3", "bucket-1", generation.ObservedAt),
			awsCarryResource(generation.GenerationID, "s3", "bucket-2", generation.ObservedAt),
		}
		decisions, err := commitGuardScenario(t, database, generation, scopeValue, testfixtures.FactChannel(envelopes))
		if err != nil {
			t.Fatalf("CommitScopeGeneration() error = %v, want nil", err)
		}
		if got := database.countQueries(carry.CountNonCarriedPriorFactsQuery); got != 1 {
			t.Fatalf("non-carried probes = %d, want 1", got)
		}
		requireStored(t, database)
		requireDecisions(t, decisions, guardDecisionKey{
			telemetry.SuccessorGuardKindFull, telemetry.SuccessorGuardRuleNonCarriedLoaderFailure, telemetry.SuccessorGuardOutcomeStored,
		})
	})

	t.Run("sole-loader trustedadvisor without carried rows refuses under collector_ratio", func(t *testing.T) {
		scopeValue, generation := guardAWSFixture()
		database := newGuardRoutingDB(t, 10, 10, 0)
		database.nonCarriedCounts = map[string][]any{"gen-full": {8, 0}}
		envelopes := []facts.Envelope{
			awsCarryWarningWithClaimRegions(t, generation.GenerationID, "trustedadvisor", awsCarryRegion, awsv1.ErrorClassThrottled, []string{"us-east-1"}, generation.ObservedAt),
			awsCarryResource(generation.GenerationID, "s3", "bucket-1", generation.ObservedAt),
			awsCarryResource(generation.GenerationID, "s3", "bucket-2", generation.ObservedAt),
		}
		decisions, err := commitGuardScenario(t, database, generation, scopeValue, testfixtures.FactChannel(envelopes))
		if err != nil {
			t.Fatalf("CommitScopeGeneration() error = %v, want nil", err)
		}
		if got := database.countQueries(carry.CountNonCarriedPriorFactsQuery); got != 0 {
			t.Fatalf("non-carried probes = %d, want 0 for sole-loader trustedadvisor", got)
		}
		requireRefused(t, database)
		requireDecisions(t, decisions, guardDecisionKey{
			telemetry.SuccessorGuardKindFull, telemetry.SuccessorGuardRuleCollectorRatio, telemetry.SuccessorGuardOutcomeRefused,
		})
	})
}

// TestAWSNonCarriedProbeErrorFailsClosed proves a probe failure aborts the
// commit instead of silently storing or refusing.
func TestAWSNonCarriedProbeErrorFailsClosed(t *testing.T) {
	scopeValue, generation := guardAWSFixture()
	database := newGuardRoutingDB(t, 10, 10, 0)
	database.nonCarriedProbeErr = errors.New("non-carried probe outage")
	envelopes := []facts.Envelope{
		guardAWSLoaderFailedWarning(t, generation, "ssm_host_inventory", awsCarryRegion, awsv1.ErrorClassThrottled, "loader-failed"),
		awsCarryResource(generation.GenerationID, "s3", "bucket-1", generation.ObservedAt),
		awsCarryResource(generation.GenerationID, "s3", "bucket-2", generation.ObservedAt),
	}

	decisions, err := commitGuardScenario(t, database, generation, scopeValue, testfixtures.FactChannel(envelopes))
	if err == nil || !strings.Contains(err.Error(), "non-carried probe outage") {
		t.Fatalf("CommitScopeGeneration() error = %v, want probe outage", err)
	}
	if database.tx.committed {
		t.Fatal("transaction committed despite failed non-carried probe")
	}
	if len(decisions) != 0 {
		t.Fatalf("guard decisions = %v, want none on probe failure", decisions)
	}
}

// TestAWSNonCarriedProbeChecksBothPendingCandidateAndActiveGeneration proves a
// pending SSM-heavy candidate cannot weaken the guard against a non-SSM active
// generation (#8750 F1 invariant).
func TestAWSNonCarriedProbeChecksBothPendingCandidateAndActiveGeneration(t *testing.T) {
	scopeValue, generation := guardAWSFixture()
	database := newGuardRoutingDB(t, 0, 0, 0)
	database.candidate = []any{"gen-pending", "hint-pending", "", "pending", false, true}
	database.activeID = "gen-active"
	database.targets = map[string][]any{"gen-pending": {false, ""}, "gen-active": {false, ""}}
	database.counts = map[string][]any{
		"gen-pending": {1000, 1000, 0},
		"gen-active":  {500, 500, 0},
	}
	database.nonCarriedCounts = map[string][]any{
		"gen-pending": {900, 0},
		"gen-active":  {0, 0},
	}
	envelopes := []facts.Envelope{
		guardAWSLoaderFailedWarning(t, generation, "ssm_host_inventory", awsCarryRegion, awsv1.ErrorClassThrottled, "loader-failed"),
	}
	for i := range 100 {
		envelopes = append(envelopes, awsCarryResource(generation.GenerationID, "s3", "bucket-"+string(rune('a'+i%26))+string(rune('0'+i/26)), generation.ObservedAt))
	}

	decisions, err := commitGuardScenario(t, database, generation, scopeValue, testfixtures.FactChannel(envelopes))
	if err != nil {
		t.Fatalf("CommitScopeGeneration() error = %v, want nil", err)
	}
	if got := database.countQueries(carry.CountNonCarriedPriorFactsQuery); got != 2 {
		t.Fatalf("non-carried probes = %d, want 2 (pending + active)", got)
	}
	requireRefused(t, database)
	requireDecisions(t, decisions, guardDecisionKey{
		telemetry.SuccessorGuardKindFull, telemetry.SuccessorGuardRuleNonCarriedLoaderFailure, telemetry.SuccessorGuardOutcomeRefused,
	})
}

// TestAWSNonCarriedGuardSkipsUnionedDeltaPrior proves that a unioned (delta)
// prior never runs the single-generation CountNonCarriedPriorFactsQuery probe,
// avoiding mis-sizing base+own counts against one generation's excluded rows.
func TestAWSNonCarriedGuardSkipsUnionedDeltaPrior(t *testing.T) {
	t.Run("commit path skips probe and refuses under collector_ratio", func(t *testing.T) {
		scopeValue, generation := guardAWSFixture()
		database := newGuardRoutingDB(t, 0, 0, 0)
		database.candidate = []any{"gen-delta", "hint-delta", "commit-delta", "active", false, false}
		database.targets = map[string][]any{
			"gen-delta": {true, "commit-base"},
			"gen-base":  {false, ""},
		}
		database.bases = map[string][]any{
			"commit-base": {"gen-base", "active"},
		}
		database.counts = map[string][]any{
			"gen-delta": {2, 2, 0},
			"gen-base":  {8, 8, 0},
		}
		database.nonCarriedCounts = map[string][]any{
			"gen-delta": {8, 0},
		}
		envelopes := []facts.Envelope{
			guardAWSLoaderFailedWarning(t, generation, "ssm_host_inventory", awsCarryRegion, awsv1.ErrorClassThrottled, "loader-failed"),
			awsCarryResource(generation.GenerationID, "s3", "bucket-1", generation.ObservedAt),
			awsCarryResource(generation.GenerationID, "s3", "bucket-2", generation.ObservedAt),
		}

		decisions, err := commitGuardScenario(t, database, generation, scopeValue, testfixtures.FactChannel(envelopes))
		if err != nil {
			t.Fatalf("CommitScopeGeneration() error = %v, want nil", err)
		}
		if got := database.countQueries(carry.CountNonCarriedPriorFactsQuery); got != 0 {
			t.Fatalf("non-carried probes = %d, want 0 for unioned delta prior", got)
		}
		requireRefused(t, database)
		requireDecisions(t, decisions, guardDecisionKey{
			telemetry.SuccessorGuardKindFull, telemetry.SuccessorGuardRuleCollectorRatio, telemetry.SuccessorGuardOutcomeRefused,
		})
	})

	t.Run("evaluateNonCarriedGuard fails closed without querying when either side is unioned", func(t *testing.T) {
		scopeValue, generation := guardAWSFixture()
		obs := newSuccessorObserverForScope(scopeValue, generation)
		obs.Observe(guardAWSLoaderFailedWarning(t, generation, "ssm_host_inventory", awsCarryRegion, awsv1.ErrorClassThrottled, "loader-failed"))
		store := NewIngestionStore(nil)

		for name, prior := range map[string]successorPrior{
			"unioned primary": {
				found:         true,
				sizingID:      "gen-delta",
				counts:        guardFactCounts{Collector: 10},
				candidateSide: guardPriorSide{id: "gen-delta", sized: true, counts: guardFactCounts{Collector: 10}, unioned: true},
			},
			"unioned secondary": {
				found:         true,
				sizingID:      "gen-pending",
				counts:        guardFactCounts{Collector: 10},
				candidateSide: guardPriorSide{id: "gen-pending", sized: true, counts: guardFactCounts{Collector: 10}},
				activeSide:    guardPriorSide{id: "gen-active-delta", sized: true, counts: guardFactCounts{Collector: 8}, unioned: true},
			},
		} {
			t.Run(name, func(t *testing.T) {
				outcome, err := store.evaluateNonCarriedGuard(context.Background(), nil, scopeValue.ScopeID, prior, 3, obs)
				if err != nil {
					t.Fatalf("evaluateNonCarriedGuard() error = %v, want nil fail-closed refusal", err)
				}
				if !outcome.Refuse {
					t.Fatalf("outcome = %+v, want Refuse=true when prior side is unioned", outcome)
				}
			})
		}
	})
}
