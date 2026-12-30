// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package status

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/status/cloud"
	"github.com/eshu-hq/eshu/go/internal/status/collector"
	"github.com/eshu-hq/eshu/go/internal/status/generation"
	"github.com/eshu-hq/eshu/go/internal/status/queue"
	"github.com/eshu-hq/eshu/go/internal/status/semantic"
	"github.com/eshu-hq/eshu/go/internal/status/shared"
	"github.com/eshu-hq/eshu/go/internal/status/tfstate"
)

// fixtureBase anchors every deterministic timestamp used by maxRawSnapshot.
// Every fixture timestamp is fixtureBase plus a fixed, distinct offset so
// RenderJSON/RenderText output never depends on wall time or test order.
var fixtureBase = time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

// fixtureTime returns a deterministic timestamp offset by n minutes from
// fixtureBase. Distinct n values keep every populated *_at field distinct.
func fixtureTime(n int) time.Time {
	return fixtureBase.Add(time.Duration(n) * time.Minute)
}

// fixtureDuration returns a deterministic, distinct, non-zero duration.
func fixtureDuration(n int) time.Duration {
	return time.Duration(n) * time.Second
}

// maxRawSnapshot returns a RawSnapshot with every exported field populated
// with a distinctive, deterministic, non-zero value: every slice has at
// least two elements, every pointer is non-nil, and every nested struct is
// fully populated. It is the fixture behind the #6775 pre-nest wire-output
// lock (render_wire_golden_test.go, render_wire_text_golden_test.go,
// render_wire_keys_test.go) so a moved json tag or dropped section fails
// loudly instead of shifting a value silently.
func maxRawSnapshot() RawSnapshot {
	return RawSnapshot{
		AsOf: fixtureTime(0),
		// Both source markers (#7009) so the wire-key lock covers them.
		ActiveWorkSource: ActiveWorkSource{
			Source: ActiveWorkSourceModel, Reason: ActiveWorkReasonFresh,
			AsOf: fixtureTime(0).Add(-9 * time.Second), Age: 9 * time.Second,
		},
		TerraformStateSource: ActiveWorkSource{
			Source: ActiveWorkSourceLiveFallback, Reason: ActiveWorkReasonStale, AsOf: fixtureTime(0),
		},
		ScopeCounts: []shared.NamedCount{
			{Name: "active", Count: 11},
			{Name: "pending", Count: 4},
		},
		GenerationCounts: []shared.NamedCount{
			{Name: "active", Count: 9},
			{Name: "pending", Count: 3},
		},
		ScopeActivity: ScopeActivitySnapshot{
			Active:    11,
			Changed:   4,
			Unchanged: 7,
		},
		GenerationHistory: GenerationHistorySnapshot{
			Active:     9,
			Pending:    3,
			Completed:  15,
			Superseded: 2,
			Failed:     1,
			Other:      6,
		},
		GenerationTransitions: []generation.TransitionSnapshot{
			{
				ScopeID:                   "scope-fixture-a",
				GenerationID:              "generation-fixture-a1",
				Status:                    "completed",
				TriggerKind:               "scheduled",
				FreshnessHint:             "fresh",
				ObservedAt:                fixtureTime(10),
				ActivatedAt:               fixtureTime(11),
				SupersededAt:              fixtureTime(12),
				CurrentActiveGenerationID: "generation-fixture-a2",
			},
			{
				ScopeID:                   "scope-fixture-b",
				GenerationID:              "generation-fixture-b1",
				Status:                    "pending",
				TriggerKind:               "webhook",
				FreshnessHint:             "stale",
				ObservedAt:                fixtureTime(13),
				ActivatedAt:               fixtureTime(14),
				SupersededAt:              fixtureTime(15),
				CurrentActiveGenerationID: "generation-fixture-b2",
			},
		},
		StageCounts: []StageStatusCount{
			{Stage: "projector", Status: "pending", Count: 21},
			{Stage: "projector", Status: "claimed", Count: 22},
			{Stage: "projector", Status: "running", Count: 23},
			{Stage: "projector", Status: "retrying", Count: 24},
			{Stage: "projector", Status: "succeeded", Count: 25},
			{Stage: "projector", Status: "failed", Count: 26},
			{Stage: "projector", Status: "dead_letter", Count: 27},
			{Stage: "reducer", Status: "pending", Count: 31},
			{Stage: "reducer", Status: "claimed", Count: 32},
			{Stage: "reducer", Status: "running", Count: 33},
			{Stage: "reducer", Status: "retrying", Count: 34},
			{Stage: "reducer", Status: "succeeded", Count: 35},
			{Stage: "reducer", Status: "failed", Count: 36},
			{Stage: "reducer", Status: "dead_letter", Count: 37},
		},
		DomainBacklogs: []DomainBacklog{
			{Domain: "domain-fixture-a", Outstanding: 61, InFlight: 6, Retrying: 5, Failed: 4, DeadLetter: 3, OldestAge: fixtureDuration(601)},
			{Domain: "domain-fixture-b", Outstanding: 55, InFlight: 5, Retrying: 4, Failed: 3, DeadLetter: 2, OldestAge: fixtureDuration(551)},
			{Domain: "domain-fixture-c", Outstanding: 49, InFlight: 4, Retrying: 3, Failed: 2, DeadLetter: 1, OldestAge: fixtureDuration(491)},
			{Domain: "domain-fixture-d", Outstanding: 43, InFlight: 3, Retrying: 2, Failed: 1, DeadLetter: 1, OldestAge: fixtureDuration(431)},
			{Domain: "domain-fixture-e", Outstanding: 37, InFlight: 2, Retrying: 1, Failed: 1, DeadLetter: 1, OldestAge: fixtureDuration(371)},
			{Domain: "domain-fixture-f", Outstanding: 31, InFlight: 1, Retrying: 1, Failed: 1, DeadLetter: 1, OldestAge: fixtureDuration(311)},
		},
		ProducerActivity: ProducerActivitySnapshot{
			HasActiveOrPendingGeneration: true,
			LatestGenerationAge:          fixtureDuration(180),
		},
		QueueBlockages: []queue.Blockage{
			{Stage: "projector", Domain: "domain-fixture-a", ConflictDomain: "conflict-domain-a", ConflictKey: "conflict-key-a", Blocked: 8, OldestAge: fixtureDuration(801)},
			{Stage: "reducer", Domain: "domain-fixture-b", ConflictDomain: "conflict-domain-b", ConflictKey: "conflict-key-b", HolderDomain: "holder-domain-b", Blocked: 5, OldestAge: fixtureDuration(501)},
		},
		RetryPolicies: []RetryPolicySummary{
			{Stage: "projector", MaxAttempts: 4, RetryDelay: fixtureDuration(45)},
			{Stage: "reducer", MaxAttempts: 6, RetryDelay: fixtureDuration(90)},
		},
		Queue: QueueSnapshot{
			Total:                                 200,
			Outstanding:                           45,
			Pending:                               20,
			InFlight:                              15,
			Retrying:                              6,
			Succeeded:                             120,
			Failed:                                8,
			DeadLetter:                            5,
			ProvenanceEdgeIdentityUpgradeApplied:  true,
			ProvenanceEdgeIdentityUpgradeRequired: 3,
			OldestOutstandingAge:                  fixtureDuration(900),
			OverdueClaims:                         2,
		},
		LatestQueueFailure: &queue.FailureSnapshot{
			Stage:          "reducer",
			Domain:         "domain-fixture-a",
			Status:         "failed",
			WorkItemID:     "work-item-fixture-1",
			ScopeID:        "scope-fixture-a",
			GenerationID:   "generation-fixture-a1",
			FailureClass:   "transient_backend_error",
			FailureMessage: "fixture failure message",
			FailureDetails: "fixture failure details",
			UpdatedAt:      fixtureTime(20),
		},
		Coordinator:        fixtureCoordinatorSnapshot(),
		RegistryCollectors: fixtureRegistryCollectors(),
		AWSCloudScans: []cloud.AWSScanStatus{
			{
				CollectorInstanceID: "aws-collector-1",
				AccountID:           "111111111111",
				Region:              "us-east-1",
				ServiceKind:         "s3",
				Status:              "succeeded",
				CommitStatus:        "committed",
				FailureClass:        "",
				FailureMessage:      "",
				APICallCount:        400,
				ThrottleCount:       2,
				WarningCount:        1,
				ResourceCount:       88,
				RelationshipCount:   44,
				TagObservationCount: 12,
				BudgetExhausted:     false,
				CredentialFailed:    false,
				LastStartedAt:       fixtureTime(30),
				LastObservedAt:      fixtureTime(31),
				LastCompletedAt:     fixtureTime(32),
				LastSuccessfulAt:    fixtureTime(33),
				UpdatedAt:           fixtureTime(34),
			},
			{
				CollectorInstanceID: "aws-collector-2",
				AccountID:           "222222222222",
				Region:              "us-west-2",
				ServiceKind:         "ec2",
				Status:              "failed",
				CommitStatus:        "failed",
				FailureClass:        "credential_error",
				FailureMessage:      "fixture credential failure",
				APICallCount:        150,
				ThrottleCount:       5,
				WarningCount:        3,
				ResourceCount:       20,
				RelationshipCount:   10,
				TagObservationCount: 4,
				BudgetExhausted:     true,
				CredentialFailed:    true,
				LastStartedAt:       fixtureTime(40),
				LastObservedAt:      fixtureTime(41),
				LastCompletedAt:     fixtureTime(42),
				LastSuccessfulAt:    fixtureTime(43),
				UpdatedAt:           fixtureTime(44),
			},
		},
		AWSFreshness: cloud.AWSFreshnessSnapshot{
			StatusCounts: []shared.NamedCount{
				{Name: "queued", Count: 6},
				{Name: "claimed", Count: 3},
			},
			OldestQueuedAge: fixtureDuration(360),
			DeferredCount:   2,
		},
		InfraInventory: InfraInventorySnapshot{
			Reported:       true,
			State:          "fenced",
			MarkerPresent:  true,
			DirtyRepos:     17,
			OldestDirtyAge: fixtureDuration(720),
		},
		VulnerabilitySources: []collector.VulnerabilitySourceState{
			{
				CollectorInstanceID: "vuln-collector-1",
				ScopeID:             "scope-fixture-a",
				Source:              "osv",
				Ecosystem:           "go",
				WindowStart:         fixtureTime(50),
				WindowEnd:           fixtureTime(51),
				LastAttemptAt:       fixtureTime(52),
				LastSuccessAt:       fixtureTime(53),
				NextRetryAt:         fixtureTime(54),
				LastErrorClass:      "rate_limited",
				FreshnessState:      "fresh",
				TerminalStatus:      "succeeded",
				ResultCount:         14,
				WarningCount:        2,
				UpdatedAt:           fixtureTime(55),
			},
			{
				CollectorInstanceID: "vuln-collector-2",
				ScopeID:             "scope-fixture-b",
				Source:              "ghsa",
				Ecosystem:           "npm",
				WindowStart:         fixtureTime(56),
				WindowEnd:           fixtureTime(57),
				LastAttemptAt:       fixtureTime(58),
				LastSuccessAt:       fixtureTime(59),
				NextRetryAt:         fixtureTime(60),
				LastErrorClass:      "timeout",
				FreshnessState:      "stale",
				TerminalStatus:      "failed",
				ResultCount:         9,
				WarningCount:        1,
				UpdatedAt:           fixtureTime(61),
			},
		},
		SemanticExtraction: fixtureSemanticExtractionStatus(),
		AnswerNarration:    fixtureAnswerNarrationStatus(),
		CollectorGenerationDeadLetters: collector.GenerationDeadLetterSnapshot{
			DeadLetter:          4,
			ReplayRequested:     2,
			ReplayAttempts:      6,
			OldestDeadLetterAge: fixtureDuration(1200),
		},
		SupplyChainStuckPartials: []SupplyChainStuckPartialScope{
			{
				ScopeID:      "scope-fixture-stuck-a",
				Causes:       []string{"evidence_budget"},
				PartialSince: fixtureTime(-1500),
			},
			{
				ScopeID:      "scope-fixture-stuck-b",
				Causes:       []string{"active_expansion_rounds", "manifest_refused"},
				PartialSince: fixtureTime(-3000),
			},
		},
		CollectorFactEvidence: []collector.FactEvidence{
			{
				InstanceID:       "documentation-collector-1",
				CollectorKind:    "documentation",
				EvidenceSource:   "source_facts",
				SourceSystems:    []string{"confluence", "notion"},
				ObservationCount: 33,
				LastObservedAt:   fixtureTime(70),
				UpdatedAt:        fixtureTime(71),
			},
			{
				InstanceID:       "fixture-uncataloged-instance",
				CollectorKind:    "fixture_uncataloged_kind",
				EvidenceSource:   "reducer_facts",
				SourceSystems:    []string{"fixture-source-a", "fixture-source-b"},
				ObservationCount: 12,
				LastObservedAt:   fixtureTime(72),
				UpdatedAt:        fixtureTime(73),
			},
		},
		AWSCloudScansTruncated: true,
		AWSCloudScanLimit:      2,
		TerraformStateLastSerials: []tfstate.LocatorSerial{
			{
				SafeLocatorHash: "safe-locator-hash-a",
				BackendKind:     "s3",
				Lineage:         "lineage-fixture-a",
				Serial:          101,
				GenerationID:    "generation-fixture-a1",
				ObservedAt:      fixtureTime(80),
			},
			{
				SafeLocatorHash: "safe-locator-hash-b",
				BackendKind:     "gcs",
				Lineage:         "lineage-fixture-b",
				Serial:          202,
				GenerationID:    "generation-fixture-b1",
				ObservedAt:      fixtureTime(81),
			},
		},
		TerraformStateRecentWarnings: []tfstate.LocatorWarning{
			{
				SafeLocatorHash: "safe-locator-hash-a",
				BackendKind:     "s3",
				WarningKind:     "drift_detected",
				Reason:          "resource_replaced",
				Severity:        "high",
				Actionability:   "actionable",
				Source:          "warning_fact",
				SourceHandle:    "source-handle-a",
				GenerationID:    "generation-fixture-a1",
				ObservedAt:      fixtureTime(90),
			},
			{
				SafeLocatorHash: "safe-locator-hash-b",
				BackendKind:     "gcs",
				WarningKind:     "stale_lock",
				Reason:          "lock_expired",
				Severity:        "medium",
				Actionability:   "informational",
				Source:          "warning_fact",
				SourceHandle:    "source-handle-b",
				GenerationID:    "generation-fixture-b1",
				ObservedAt:      fixtureTime(91),
			},
		},
	}
}

// fixtureCoordinatorSnapshot returns a fully populated *CoordinatorSnapshot,
// including CollectorInstances, CollectorBackpressure, and RecentFailures,
// for maxRawSnapshot (render_wire_fixture_test.go).
func fixtureCoordinatorSnapshot() *CoordinatorSnapshot {
	return &CoordinatorSnapshot{
		CollectorInstances: []collector.InstanceSummary{
			{
				InstanceID:     "collector-git-1",
				CollectorKind:  "git",
				Mode:           "direct",
				Enabled:        true,
				Bootstrap:      true,
				ClaimsEnabled:  false,
				DisplayName:    "Git Fixture Instance",
				LastObservedAt: fixtureTime(100),
				UpdatedAt:      fixtureTime(101),
				DeactivatedAt:  fixtureTime(102),
			},
			{
				InstanceID:     "collector-terraform-1",
				CollectorKind:  "terraform_state",
				Mode:           "claim_driven",
				Enabled:        true,
				Bootstrap:      false,
				ClaimsEnabled:  true,
				DisplayName:    "Terraform State Fixture Instance",
				LastObservedAt: fixtureTime(103),
				UpdatedAt:      fixtureTime(104),
				DeactivatedAt:  fixtureTime(105),
			},
		},
		RunStatusCounts: []shared.NamedCount{
			{Name: "collection_active", Count: 5},
			{Name: "failed", Count: 2},
		},
		WorkItemStatusCounts: []shared.NamedCount{
			{Name: "pending", Count: 7},
			{Name: "failed_terminal", Count: 1},
		},
		CompletenessCounts: []shared.NamedCount{
			{Name: "pending", Count: 3},
			{Name: "blocked", Count: 1},
		},
		CollectorBackpressure: []collector.BackpressureSnapshot{
			{
				CollectorKind:       "git",
				CollectorInstanceID: "collector-git-1",
				SourceSystem:        "github",
				Pending:             9,
				Claimed:             4,
				Retrying:            2,
				DeadLetter:          1,
				TerminalFailed:      1,
				Expired:             1,
				ActiveClaims:        3,
				OverdueClaims:       1,
				OldestPendingAge:    fixtureDuration(910),
				OldestRetryAge:      fixtureDuration(920),
				OldestClaimAge:      fixtureDuration(930),
				NextRetryDelay:      fixtureDuration(940),
				FailureClassCounts: []shared.NamedCount{
					{Name: "transient_backend_error", Count: 3},
					{Name: "rate_limited", Count: 1},
				},
			},
			{
				CollectorKind:       "terraform_state",
				CollectorInstanceID: "collector-terraform-1",
				SourceSystem:        "s3",
				Pending:             6,
				Claimed:             2,
				Retrying:            1,
				DeadLetter:          1,
				TerminalFailed:      1,
				Expired:             0,
				ActiveClaims:        1,
				OverdueClaims:       0,
				OldestPendingAge:    fixtureDuration(950),
				OldestRetryAge:      fixtureDuration(960),
				OldestClaimAge:      fixtureDuration(970),
				NextRetryDelay:      fixtureDuration(980),
				FailureClassCounts: []shared.NamedCount{
					{Name: "credential_error", Count: 2},
					{Name: "timeout", Count: 1},
				},
			},
		},
		ActiveClaims:     4,
		OverdueClaims:    2,
		OldestPendingAge: fixtureDuration(990),
		RecentFailures: &CoordinatorRecentFailures{
			Window:              fixtureDuration(3600),
			FailedRuns:          3,
			BlockedCompleteness: 1,
			TerminalWorkItems:   2,
		},
	}
}

// fixtureRegistryCollectors returns []RegistryCollectorSnapshot with every
// exported field populated, including FailureClassCounts and
// MetadataTargetCounts, for maxRawSnapshot (render_wire_fixture_test.go).
func fixtureRegistryCollectors() []RegistryCollectorSnapshot {
	return []RegistryCollectorSnapshot{
		{
			CollectorKind:              "oci_registry",
			ConfiguredInstances:        3,
			ActiveScopes:               12,
			RecentCompletedGenerations: 8,
			LastCompletedAt:            fixtureTime(110),
			RetryableFailures:          2,
			TerminalFailures:           1,
			FailureClassCounts: []shared.NamedCount{
				{Name: "rate_limited", Count: 2},
				{Name: "timeout", Count: 1},
			},
			MetadataTargetCounts: []RegistryMetadataTargetCount{
				{Ecosystem: "oci", Planned: 20, Completed: 15, Skipped: 2, Stale: 1, Failed: 1, RateLimited: 1},
				{Ecosystem: "helm", Planned: 10, Completed: 8, Skipped: 1, Stale: 0, Failed: 1, RateLimited: 0},
			},
		},
		{
			CollectorKind:              "package_registry",
			ConfiguredInstances:        2,
			ActiveScopes:               6,
			RecentCompletedGenerations: 4,
			LastCompletedAt:            fixtureTime(111),
			RetryableFailures:          1,
			TerminalFailures:           0,
			FailureClassCounts: []shared.NamedCount{
				{Name: "not_found", Count: 4},
				{Name: "timeout", Count: 2},
			},
			MetadataTargetCounts: []RegistryMetadataTargetCount{
				{Ecosystem: "npm", Planned: 30, Completed: 25, Skipped: 3, Stale: 1, Failed: 1, RateLimited: 0},
				{Ecosystem: "go", Planned: 15, Completed: 12, Skipped: 1, Stale: 1, Failed: 1, RateLimited: 0},
			},
		},
	}
}

// fixtureSemanticExtractionStatus returns a fully populated
// semantic.ExtractionStatus, including ProviderProfiles, Queue, Budget, and
// Audit, for maxRawSnapshot (render_wire_fixture_test.go).
func fixtureSemanticExtractionStatus() semantic.ExtractionStatus {
	return semantic.ExtractionStatus{
		State:                            semantic.ExtractionAvailable,
		Reason:                           semantic.ExtractionReasonProviderConfigured,
		Detail:                           "fixture semantic extraction provider is configured and healthy",
		ProviderConfigured:               true,
		DocumentationObservationsEnabled: true,
		CodeHintsEnabled:                 true,
		DeterministicPathsAffected:       false,
		UpdatedAt:                        fixtureTime(120),
		ProviderProfiles: []semantic.ProviderProfileStatus{
			{
				ProfileID:              "profile-fixture-a",
				DisplayName:            "Fixture Provider A",
				ProviderKind:           "embedding",
				CredentialSourceKind:   "vault",
				CredentialConfigured:   true,
				ModelID:                "fixture-model-a",
				EmbeddingDimensions:    768,
				EndpointProfileID:      "endpoint-fixture-a",
				SourceClasses:          []string{"documentation", "code_hints"},
				SourcePolicyConfigured: true,
				State:                  semantic.ProviderProfileConfigured,
				Reason:                 "provider_profile_configured",
				Detail:                 "fixture profile a detail",
				UpdatedAt:              fixtureTime(121),
			},
			{
				ProfileID:              "profile-fixture-b",
				DisplayName:            "Fixture Provider B",
				ProviderKind:           "completion",
				CredentialSourceKind:   "environment",
				CredentialConfigured:   true,
				ModelID:                "fixture-model-b",
				EmbeddingDimensions:    1536,
				EndpointProfileID:      "endpoint-fixture-b",
				SourceClasses:          []string{"documentation"},
				SourcePolicyConfigured: true,
				State:                  semantic.ProviderProfileHealthy,
				Reason:                 "provider_profile_healthy",
				Detail:                 "fixture profile b detail",
				UpdatedAt:              fixtureTime(122),
			},
		},
		Queue: semantic.ExtractionQueueSnapshot{
			Total:               50,
			Pending:             10,
			Claimed:             8,
			Retrying:            4,
			Succeeded:           20,
			DeadLetter:          2,
			Skipped:             1,
			NoProvider:          1,
			PolicyDenied:        1,
			BudgetExhausted:     1,
			Unsafe:              1,
			ProviderUnavailable: 1,
			Unchanged:           3,
			Stale:               2,
			StatusCounts: []shared.NamedCount{
				{Name: "pending", Count: 10},
				{Name: "succeeded", Count: 20},
			},
			SourceClassCounts: []shared.NamedCount{
				{Name: "documentation", Count: 30},
				{Name: "code_hints", Count: 20},
			},
			FailureClassCounts: []shared.NamedCount{
				{Name: "provider_timeout", Count: 3},
				{Name: "rate_limited", Count: 1},
			},
			ProviderProfileCounts: []semantic.ExtractionProviderProfileQueueCount{
				{ProviderKind: "embedding", ProviderProfileID: "profile-fixture-a", ProviderProfileClass: "primary", Count: 30},
				{ProviderKind: "completion", ProviderProfileID: "profile-fixture-b", ProviderProfileClass: "secondary", Count: 20},
			},
			PolicyDecisionCounts: []semantic.ExtractionDecisionCount{
				{State: "allowed", Reason: "policy_allowed", Count: 40},
				{State: "denied", Reason: "policy_denied", Count: 10},
			},
			GuardDecisionCounts: []semantic.ExtractionDecisionCount{
				{State: "allowed", Reason: "guard_allowed", Count: 42},
				{State: "denied", Reason: "unsafe_output", Count: 8},
			},
			UpdatedAt: fixtureTime(123),
		},
		Budget: semantic.ExtractionBudgetSnapshot{
			EstimatedInputTokens:  100000,
			EstimatedOutputTokens: 20000,
			EstimatedCostMicros:   500000,
			ActualInputTokens:     95000,
			ActualOutputTokens:    18000,
			ActualCostMicros:      470000,
			RemainingTokens:       5000,
			RemainingCostMicros:   30000,
			Exhausted:             1,
			DecisionCounts: []semantic.ExtractionBudgetDecisionCount{
				{State: "allowed", Reason: "within_budget", BudgetUnit: "tokens", Count: 90},
				{State: "denied", Reason: "budget_exhausted", BudgetUnit: "cost_micros", Count: 10},
			},
		},
		Audit: semantic.ExtractionAuditSnapshot{
			ActorClassCounts: []shared.NamedCount{
				{Name: "collector", Count: 25},
				{Name: "operator", Count: 5},
			},
			ACLStateCounts: []shared.NamedCount{
				{Name: "allowed", Count: 27},
				{Name: "denied", Count: 3},
			},
			LastProcessedAt: fixtureTime(124),
		},
	}
}

// fixtureAnswerNarrationStatus returns a fully populated
// AnswerNarrationStatus for maxRawSnapshot (render_wire_fixture_test.go).
func fixtureAnswerNarrationStatus() AnswerNarrationStatus {
	return AnswerNarrationStatus{
		State:                          AnswerNarrationAvailable,
		Reason:                         AnswerNarrationReasonAvailable,
		Detail:                         "fixture answer narration is policy allowed",
		ProviderConfigured:             true,
		ProviderTrafficEnabled:         true,
		PolicyAllowed:                  true,
		BudgetAvailable:                true,
		PublishSafetyEnabled:           true,
		DeterministicFallbackAvailable: true,
		CanonicalTruthAffected:         false,
		RetentionPosture:               AnswerNarrationRetentionMetadataOnly,
		PolicyHash:                     "fixture-policy-hash-0123456789abcdef",
		UpdatedAt:                      fixtureTime(130),
	}
}

// updateGolden rewrites the committed golden fixtures under testdata/ from
// live RenderJSON/RenderText/key-path output. Run
// `go test ./internal/status -run TestRenderWire -update-golden` after an
// intentional change to the operator-facing status wire shape.
var updateGolden = flag.Bool("update-golden", false, "rewrite the status render-wire golden files from live output")

const renderJSONGoldenPath = "testdata/render_json_golden.json"

// TestRenderWireJSON_ByteForByteGolden locks RenderJSON's output against a
// committed golden fixture byte-for-byte. It is the pre-#6775-nest lock: the
// package is about to be split into family sub-packages, and a moved json
// tag or a dropped section must fail this test loudly rather than shift a
// value silently past a value-only comparison.
func TestRenderWireJSON_ByteForByteGolden(t *testing.T) {
	t.Parallel()

	report := BuildReport(maxRawSnapshot(), DefaultOptions())
	got, err := RenderJSON(report)
	if err != nil {
		t.Fatalf("RenderJSON() error = %v", err)
	}

	assertGoldenBytes(t, renderJSONGoldenPath, got)

	// Sanity: the golden itself must be valid JSON so a byte mismatch below
	// is never hidden behind an unmarshal failure.
	var decoded any
	if err := json.Unmarshal(got, &decoded); err != nil {
		t.Fatalf("RenderJSON() output does not parse as JSON: %v\n%s", err, got)
	}
}

// assertGoldenBytes compares got against the committed golden file at path,
// rewriting the golden under -update-golden instead of failing.
func assertGoldenBytes(t *testing.T, path string, got []byte) {
	t.Helper()

	if *updateGolden {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir golden dir %q: %v", filepath.Dir(path), err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatalf("write golden %q: %v", path, err)
		}
		return
	}

	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden %q: %v (re-run with -update-golden to create it)", path, err)
	}
	if bytes.Equal(want, got) {
		return
	}
	t.Fatalf(
		"output diverges from golden %q (byte mismatch — regenerate with -update-golden if intentional):\nwant (%d bytes):\n%s\ngot (%d bytes):\n%s",
		path, len(want), want, len(got), got,
	)
}

const renderTextGoldenPath = "testdata/render_text_golden.txt"

// TestRenderWireText_ByteForByteGolden locks RenderText's output against a
// committed golden fixture byte-for-byte, the text-surface twin of
// TestRenderWireJSON_ByteForByteGolden (render_wire_golden_test.go). Both
// pin RenderText/RenderJSON before the #6775 package nest so a rendering
// regression during the split is caught here instead of by an operator.
func TestRenderWireText_ByteForByteGolden(t *testing.T) {
	t.Parallel()

	report := BuildReport(maxRawSnapshot(), DefaultOptions())
	got := []byte(RenderText(report))

	assertGoldenBytes(t, renderTextGoldenPath, got)
}

const renderJSONKeyPathsGoldenPath = "testdata/render_json_key_paths_golden.txt"

// TestRenderWireJSON_KeyPathsGolden asserts the complete sorted set of dotted
// JSON key paths reachable from RenderJSON's output. Unlike the byte-for-byte
// golden (render_wire_golden_test.go), this survives a value change: it is
// the field-name lock alone, so a renamed, added, or dropped json tag fails
// this test even when nothing else in the payload changed value.
func TestRenderWireJSON_KeyPathsGolden(t *testing.T) {
	t.Parallel()

	report := BuildReport(maxRawSnapshot(), DefaultOptions())
	raw, err := RenderJSON(report)
	if err != nil {
		t.Fatalf("RenderJSON() error = %v", err)
	}

	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("RenderJSON() output does not parse as JSON: %v\n%s", err, raw)
	}

	paths := map[string]struct{}{}
	collectJSONKeyPaths(decoded, "", paths)

	sorted := make([]string, 0, len(paths))
	for path := range paths {
		sorted = append(sorted, path)
	}
	sort.Strings(sorted)

	got := []byte(strings.Join(sorted, "\n") + "\n")
	assertGoldenBytes(t, renderJSONKeyPathsGoldenPath, got)
}

// collectJSONKeyPaths walks a decoded JSON document and records the dotted
// path of every leaf value into out. Arrays are walked without an index
// component (an array of objects contributes the same dotted paths as one
// object, since the assertion locks field names, not element counts), so the
// same field seen with or without an optional value across elements still
// yields exactly one path.
func collectJSONKeyPaths(node any, prefix string, out map[string]struct{}) {
	switch v := node.(type) {
	case map[string]any:
		if len(v) == 0 {
			if prefix != "" {
				out[prefix] = struct{}{}
			}
			return
		}
		for key, child := range v {
			childPrefix := key
			if prefix != "" {
				childPrefix = prefix + "." + key
			}
			collectJSONKeyPaths(child, childPrefix, out)
		}
	case []any:
		if len(v) == 0 {
			if prefix != "" {
				out[prefix] = struct{}{}
			}
			return
		}
		for _, elem := range v {
			collectJSONKeyPaths(elem, prefix, out)
		}
	default:
		if prefix != "" {
			out[prefix] = struct{}{}
		}
	}
}

// TestRenderEmptySnapshotGolden locks the wire output for a snapshot with
// nothing in it. The populated goldens in render_wire_golden_test.go cannot
// catch a nil-versus-empty-slice regression, because every section they
// exercise has rows: a projector that starts returning nil where it used to
// return an empty slice flips a section from [] to null in the operator JSON,
// and only an empty snapshot shows it.
//
// It is also the case an operator actually hits first -- a freshly started
// stack with no facts yet -- so a section rendering null there is the shape a
// dashboard breaks on.
func TestRenderEmptySnapshotGolden(t *testing.T) {
	t.Parallel()

	report := BuildReport(RawSnapshot{}, DefaultOptions())

	encoded, err := RenderJSON(report)
	if err != nil {
		t.Fatalf("RenderJSON() error = %v", err)
	}
	assertGoldenBytes(t, filepath.Join("testdata", "render_empty_json_golden.json"), encoded)
	assertGoldenBytes(t, filepath.Join("testdata", "render_empty_text_golden.txt"),
		[]byte(RenderText(report)))
}

// TestCoordinatorSnapshotJSONOmitsRawTerminalFailureClass pins that the
// snapshot carries the persisted terminal failure class only in memory (#8803).
// The slice holds the class before BoundedFailureClass runs, so a marshaled
// snapshot must not expose it: the status surfaces bound it first.
func TestCoordinatorSnapshotJSONOmitsRawTerminalFailureClass(t *testing.T) {
	t.Parallel()

	const rawClass = "raw_unbounded_class_text"
	snapshot := CoordinatorSnapshot{
		CollectorTerminalFailures: []collector.TerminalFailure{{
			CollectorKind:    "security_alert",
			InstanceID:       "instance-a",
			FailureClass:     rawClass,
			FailureOperation: "list_org_alerts",
			ObservedAt:       time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC),
		}},
	}

	encoded, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatalf("json.Marshal(CoordinatorSnapshot) error = %v, want nil", err)
	}
	if strings.Contains(string(encoded), rawClass) {
		t.Fatalf("marshaled snapshot = %s, want no raw terminal failure class", encoded)
	}
	if strings.Contains(string(encoded), "collector_terminal_failures") {
		t.Fatalf("marshaled snapshot = %s, want no collector_terminal_failures key", encoded)
	}
}
