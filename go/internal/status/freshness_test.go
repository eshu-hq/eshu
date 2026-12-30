// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package status_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/status"
	"github.com/eshu-hq/eshu/go/internal/status/cloud"
	"github.com/eshu-hq/eshu/go/internal/status/collector"
	"github.com/eshu-hq/eshu/go/internal/status/generation"
	"github.com/eshu-hq/eshu/go/internal/status/semantic"
	"github.com/eshu-hq/eshu/go/internal/status/shared"
)

func TestRenderStatusIncludesAWSFreshnessBacklog(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(status.RawSnapshot{
		AsOf: time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC),
		AWSFreshness: cloud.AWSFreshnessSnapshot{
			StatusCounts: []shared.NamedCount{
				{Name: "queued", Count: 2},
				{Name: "claimed", Count: 1},
				{Name: "handed_off", Count: 3},
				{Name: "failed", Count: 1},
			},
			OldestQueuedAge: 5 * time.Minute,
			DeferredCount:   1,
		},
	}, status.DefaultOptions())

	text := status.RenderText(report)
	for _, want := range []string{
		"AWS freshness:",
		"queued=2",
		"claimed=1",
		"handed_off=3",
		"failed=1",
		"oldest_queued=5m0s",
		"deferred=1",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("RenderText() missing %q:\n%s", want, text)
		}
	}

	encoded, err := status.RenderJSON(report)
	if err != nil {
		t.Fatalf("RenderJSON() error = %v, want nil", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(encoded, &payload); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	freshness, ok := payload["aws_freshness"].(map[string]any)
	if !ok {
		t.Fatalf("aws_freshness missing from JSON: %s", encoded)
	}
	if got := freshness["deferred_count"]; got != float64(1) {
		t.Fatalf("aws_freshness.deferred_count = %v, want 1", got)
	}
}

func TestCollectorRuntimeStatusesMarksDeniedAWSServicesAsPartial(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 7, 13, 30, 0, 0, time.UTC)
	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: now,
			Coordinator: &status.CoordinatorSnapshot{
				CollectorInstances: []collector.InstanceSummary{{
					InstanceID:     "collector-aws-claims",
					CollectorKind:  "aws",
					Mode:           "claim",
					Enabled:        true,
					ClaimsEnabled:  true,
					LastObservedAt: now.Add(-2 * time.Minute),
					UpdatedAt:      now.Add(-1 * time.Minute),
				}},
			},
			AWSCloudScans: []cloud.AWSScanStatus{{
				CollectorInstanceID: "collector-aws-claims",
				AccountID:           "123456789012",
				Region:              "us-east-1",
				ServiceKind:         "ecr",
				ScopeID:             "aws:123456789012:us-east-1:aws",
				GenerationID:        "gen-1",
				Status:              "succeeded",
				CommitStatus:        "committed",
				WarningCount:        3,
				DeniedServices:      []string{"ec2", "iam"},
				SkippedServices:     []string{"eks"},
				LastObservedAt:      now.Add(-2 * time.Minute),
				UpdatedAt:           now.Add(-1 * time.Minute),
			}},
		},
		status.DefaultOptions(),
	)

	rows := collector.RuntimeStatuses(report.CollectorEvidence())
	if len(rows) != 1 {
		t.Fatalf("runtime rows = %d, want 1", len(rows))
	}
	row := rows[0]
	if row.Health != "partial" {
		t.Fatalf("health = %q, want partial (must not hide denied services behind observed)", row.Health)
	}
	if row.WarningCount != 3 {
		t.Fatalf("WarningCount = %d, want 3", row.WarningCount)
	}
	if strings.Join(row.DeniedServices, ",") != "ec2,iam" {
		t.Fatalf("DeniedServices = %v, want [ec2 iam]", row.DeniedServices)
	}
	if strings.Join(row.SkippedServices, ",") != "eks" {
		t.Fatalf("SkippedServices = %v, want [eks]", row.SkippedServices)
	}
	if !strings.Contains(row.Detail, "denied_services=ec2,iam") {
		t.Fatalf("Detail = %q, want denied_services=ec2,iam", row.Detail)
	}
}

func TestCollectorRuntimeStatusesSumsWarningsAcrossServicesWithinSameScope(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 7, 13, 30, 0, 0, time.UTC)
	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: now,
			AWSCloudScans: []cloud.AWSScanStatus{
				{
					CollectorInstanceID: "collector-aws-claims",
					AccountID:           "123456789012",
					Region:              "us-east-1",
					ServiceKind:         "iam",
					ScopeID:             "aws:123456789012:us-east-1:aws",
					GenerationID:        "gen-1",
					Status:              "succeeded",
					CommitStatus:        "committed",
					WarningCount:        1,
					FactWarningCount:    1,
					DeniedServices:      []string{"iam"},
					LastObservedAt:      now.Add(-2 * time.Minute),
					UpdatedAt:           now.Add(-1 * time.Minute),
				},
				{
					CollectorInstanceID: "collector-aws-claims",
					AccountID:           "123456789012",
					Region:              "us-east-1",
					ServiceKind:         "ec2",
					ScopeID:             "aws:123456789012:us-east-1:aws",
					GenerationID:        "gen-1",
					Status:              "succeeded",
					CommitStatus:        "committed",
					WarningCount:        2,
					FactWarningCount:    2,
					DeniedServices:      []string{"ec2"},
					LastObservedAt:      now.Add(-2 * time.Minute),
					UpdatedAt:           now.Add(-1 * time.Minute),
				},
			},
		},
		status.DefaultOptions(),
	)

	rows := collector.RuntimeStatuses(report.CollectorEvidence())
	if len(rows) != 1 {
		t.Fatalf("runtime rows = %d, want 1", len(rows))
	}
	if rows[0].WarningCount != 3 {
		t.Fatalf("WarningCount = %d, want 3 across iam(1)+ec2(2) in same scope/generation", rows[0].WarningCount)
	}
}

func TestBuildReportIncludesGenerationTransitions(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC),
			GenerationTransitions: []generation.TransitionSnapshot{
				{
					ScopeID:                   "scope-1",
					GenerationID:              "generation-a",
					Status:                    "superseded",
					TriggerKind:               "snapshot",
					FreshnessHint:             "changed files",
					ObservedAt:                time.Date(2026, 4, 12, 15, 30, 0, 0, time.UTC),
					ActivatedAt:               time.Date(2026, 4, 12, 15, 31, 0, 0, time.UTC),
					SupersededAt:              time.Date(2026, 4, 12, 15, 40, 0, 0, time.UTC),
					CurrentActiveGenerationID: "generation-b",
				},
			},
		},
		status.DefaultOptions(),
	)

	if got, want := len(report.GenerationTransitions), 1; got != want {
		t.Fatalf("BuildReport().GenerationTransitions len = %d, want %d", got, want)
	}
	if got, want := report.GenerationTransitions[0].CurrentActiveGenerationID, "generation-b"; got != want {
		t.Fatalf("BuildReport().GenerationTransitions[0].CurrentActiveGenerationID = %q, want %q", got, want)
	}
}

func TestRenderTextIncludesGenerationTransitions(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC),
			GenerationTransitions: []generation.TransitionSnapshot{
				{
					ScopeID:                   "scope-1",
					GenerationID:              "generation-b",
					Status:                    "active",
					TriggerKind:               "snapshot",
					ObservedAt:                time.Date(2026, 4, 12, 15, 45, 0, 0, time.UTC),
					ActivatedAt:               time.Date(2026, 4, 12, 15, 46, 0, 0, time.UTC),
					FreshnessHint:             "fresh snapshot",
					CurrentActiveGenerationID: "generation-b",
				},
			},
		},
		status.DefaultOptions(),
	)

	rendered := status.RenderText(report)
	for _, want := range []string{
		"Generation transitions:",
		"scope=scope-1 generation=generation-b status=active",
		"current_active=generation-b",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("RenderText() missing %q in output:\n%s", want, rendered)
		}
	}
}

func TestRenderJSONIncludesGenerationTransitions(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC),
			GenerationTransitions: []generation.TransitionSnapshot{
				{
					ScopeID:                   "scope-1",
					GenerationID:              "generation-a",
					Status:                    "superseded",
					TriggerKind:               "snapshot",
					ObservedAt:                time.Date(2026, 4, 12, 15, 30, 0, 0, time.UTC),
					SupersededAt:              time.Date(2026, 4, 12, 15, 40, 0, 0, time.UTC),
					FreshnessHint:             "changed files",
					CurrentActiveGenerationID: "generation-b",
				},
			},
		},
		status.DefaultOptions(),
	)

	payload, err := status.RenderJSON(report)
	if err != nil {
		t.Fatalf("RenderJSON() error = %v, want nil", err)
	}
	for _, want := range []string{
		`"generation_transitions"`,
		`"scope_id": "scope-1"`,
		`"generation_id": "generation-a"`,
		`"current_active_generation_id"`,
	} {
		if !strings.Contains(string(payload), want) {
			t.Fatalf("RenderJSON() missing %q in payload:\n%s", want, payload)
		}
	}
}

func TestWithoutTerraformStateEvidenceSetsOnlyTheSkipFlag(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		in   status.SnapshotSelection
		want status.SnapshotSelection
	}{
		{"full", status.FullSnapshotSelection(), status.SnapshotSelection{IncludeCollectorFactEvidence: true, IncludeRegistryCollectors: true, SkipTerraformStateEvidence: true}},
		{"zero", status.SnapshotSelection{}, status.SnapshotSelection{SkipTerraformStateEvidence: true}},
	} {
		in := tc.in
		if got := in.WithoutTerraformStateEvidence(); got != tc.want {
			t.Fatalf("%s: WithoutTerraformStateEvidence() = %+v, want %+v", tc.name, got, tc.want)
		}
		if in != tc.in {
			t.Fatalf("%s: receiver mutated to %+v", tc.name, in)
		}
	}
}

func TestLoadReportWithSelectionPassesSelectionAndWrapsErrors(t *testing.T) {
	t.Parallel()

	asOf := time.Date(2026, 10, 6, 12, 0, 0, 0, time.FixedZone("EDT", -4*60*60))
	selection := status.FullSnapshotSelection().WithoutTerraformStateEvidence()
	reader := &fakeReader{snapshot: status.RawSnapshot{
		AsOf:  asOf.UTC(),
		Queue: status.QueueSnapshot{Total: 3, Succeeded: 3},
	}}
	report, err := status.LoadReportWithSelection(context.Background(), reader, asOf, status.DefaultOptions(), selection)
	if err != nil {
		t.Fatalf("LoadReportWithSelection() error = %v", err)
	}
	if reader.selection != selection || !reader.asOf.Equal(asOf) || reader.asOf.Location() != time.UTC {
		t.Fatalf("reader got selection %+v at %v, want %+v at UTC %v", reader.selection, reader.asOf, selection, asOf.UTC())
	}
	if report.Queue.Total != 3 {
		t.Fatalf("report queue total = %d, want 3", report.Queue.Total)
	}

	wantErr := errors.New("boom")
	if _, err := status.LoadReportWithSelection(context.Background(), &fakeReader{err: wantErr}, asOf, status.DefaultOptions(), selection); !errors.Is(err, wantErr) {
		t.Fatalf("LoadReportWithSelection() error = %v, want wrapped %v", err, wantErr)
	}
	if _, err := status.LoadReportWithSelection(context.Background(), nil, asOf, status.DefaultOptions(), selection); err == nil {
		t.Fatal("LoadReportWithSelection(nil reader) error = nil, want non-nil")
	}
}

// TestWithoutTerraformStateEvidenceKeepsSemanticOnlyInvalid pins the documented
// standard-mode-only contract: a semantic-only read issues no Terraform
// statement, so adding the skip flag yields a selection Validate rejects.
func TestWithoutTerraformStateEvidenceKeepsSemanticOnlyInvalid(t *testing.T) {
	t.Parallel()

	selection := status.SemanticOnlySnapshotSelection().WithoutTerraformStateEvidence()
	if err := selection.Validate(); err == nil {
		t.Fatalf("Validate(%+v) = nil, want semantic-only rejection", selection)
	}
	if err := status.FullSnapshotSelection().WithoutTerraformStateEvidence().Validate(); err != nil {
		t.Fatalf("standard selection without Terraform evidence: Validate() = %v, want nil", err)
	}
}

// TestWithStoredActiveWorkOnlySetsOnlyItsFlagAndKeepsSemanticOnlyInvalid pins
// the scrape-only selection: it changes no other section request, it never
// mutates its receiver, and a semantic-only selection rejects it.
func TestWithStoredActiveWorkOnlySetsOnlyItsFlagAndKeepsSemanticOnlyInvalid(t *testing.T) {
	t.Parallel()

	in := status.FullSnapshotSelection().WithoutTerraformStateEvidence()
	got := in.WithStoredActiveWorkOnly()
	want := status.SnapshotSelection{
		IncludeCollectorFactEvidence: true, IncludeRegistryCollectors: true,
		SkipTerraformStateEvidence: true, StoredActiveWorkOnly: true,
	}
	if got != want {
		t.Fatalf("WithStoredActiveWorkOnly() = %+v, want %+v", got, want)
	}
	if in.StoredActiveWorkOnly {
		t.Fatal("receiver mutated")
	}
	if err := got.Validate(); err != nil {
		t.Fatalf("standard selection: Validate() = %v, want nil", err)
	}
	if err := status.SemanticOnlySnapshotSelection().WithStoredActiveWorkOnly().Validate(); err == nil {
		t.Fatal("semantic-only selection with StoredActiveWorkOnly: Validate() = nil, want rejection")
	}
}

func TestSemanticExtractionDefaultsUnavailableWithoutAffectingHealth(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(status.RawSnapshot{
		AsOf: time.Date(2026, time.June, 8, 14, 0, 0, 0, time.UTC),
	}, status.DefaultOptions())

	if got, want := report.Health.State, "healthy"; got != want {
		t.Fatalf("Health.State = %q, want %q", got, want)
	}
	extraction := report.SemanticExtraction
	if got, want := extraction.State, semantic.ExtractionUnavailable; got != want {
		t.Fatalf("SemanticExtraction.State = %q, want %q", got, want)
	}
	if got, want := extraction.Reason, semantic.ExtractionReasonProviderNotConfigured; got != want {
		t.Fatalf("SemanticExtraction.Reason = %q, want %q", got, want)
	}
	if extraction.ProviderConfigured {
		t.Fatal("ProviderConfigured = true, want false for no-provider mode")
	}
	if extraction.DocumentationObservationsEnabled {
		t.Fatal("DocumentationObservationsEnabled = true, want false for no-provider mode")
	}
	if extraction.CodeHintsEnabled {
		t.Fatal("CodeHintsEnabled = true, want false for no-provider mode")
	}
	if extraction.DeterministicPathsAffected {
		t.Fatal("DeterministicPathsAffected = true, want false so no-provider mode cannot block indexing")
	}
}

func TestSemanticExtractionProviderConfiguredMatchesState(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                   string
		snapshot               semantic.ExtractionStatus
		wantProviderConfigured bool
	}{
		{
			name: "unavailable clears provider flag",
			snapshot: semantic.ExtractionStatus{
				State:              semantic.ExtractionUnavailable,
				ProviderConfigured: true,
			},
			wantProviderConfigured: false,
		},
		{
			name: "provider unhealthy implies configured provider",
			snapshot: semantic.ExtractionStatus{
				State: semantic.ExtractionProviderUnhealthy,
			},
			wantProviderConfigured: true,
		},
		{
			name: "policy disabled without provider stays unconfigured",
			snapshot: semantic.ExtractionStatus{
				State: semantic.ExtractionDisabledByPolicy,
			},
			wantProviderConfigured: false,
		},
		{
			name: "policy disabled with provider preserves configured flag",
			snapshot: semantic.ExtractionStatus{
				State:              semantic.ExtractionDisabledByPolicy,
				ProviderConfigured: true,
			},
			wantProviderConfigured: true,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			report := status.BuildReport(status.RawSnapshot{
				SemanticExtraction: tt.snapshot,
			}, status.DefaultOptions())
			if got := report.SemanticExtraction.ProviderConfigured; got != tt.wantProviderConfigured {
				t.Fatalf("ProviderConfigured = %t, want %t", got, tt.wantProviderConfigured)
			}
		})
	}
}

func TestSemanticExtractionProviderProfilesEnableScopedCapabilities(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(status.RawSnapshot{
		SemanticExtraction: semantic.ExtractionStatus{
			ProviderProfiles: []semantic.ProviderProfileStatus{
				{
					ProfileID:              "semantic-code-hints",
					DisplayName:            "Code hints",
					ProviderKind:           "deepseek",
					CredentialSourceKind:   "environment_variable",
					CredentialConfigured:   true,
					ModelID:                "deepseek-chat",
					EmbeddingDimensions:    3,
					EndpointProfileID:      "deepseek-public-api",
					SourceClasses:          []string{"code_hints"},
					SourcePolicyConfigured: true,
					State:                  semantic.ProviderProfileConfigured,
				},
				{
					ProfileID:              "semantic-docs-default",
					DisplayName:            "Documentation default",
					ProviderKind:           "deepseek",
					CredentialSourceKind:   "environment_variable",
					CredentialConfigured:   true,
					ModelID:                "deepseek-chat",
					EmbeddingDimensions:    3,
					EndpointProfileID:      "deepseek-public-api",
					SourceClasses:          []string{"documentation"},
					SourcePolicyConfigured: true,
					State:                  semantic.ProviderProfileConfigured,
				},
			},
		},
	}, status.DefaultOptions())

	extraction := report.SemanticExtraction
	if got, want := extraction.State, semantic.ExtractionAvailable; got != want {
		t.Fatalf("SemanticExtraction.State = %q, want %q", got, want)
	}
	if !extraction.ProviderConfigured {
		t.Fatal("ProviderConfigured = false, want true")
	}
	if !extraction.DocumentationObservationsEnabled {
		t.Fatal("DocumentationObservationsEnabled = false, want true")
	}
	if !extraction.CodeHintsEnabled {
		t.Fatal("CodeHintsEnabled = false, want true")
	}
	if len(extraction.ProviderProfiles) != 2 {
		t.Fatalf("len(ProviderProfiles) = %d, want 2", len(extraction.ProviderProfiles))
	}
	if got, want := extraction.ProviderProfiles[0].ProfileID, "semantic-code-hints"; got != want {
		t.Fatalf("ProviderProfiles[0].ProfileID = %q, want sorted %q", got, want)
	}
	if got, want := extraction.ProviderProfiles[1].ProfileID, "semantic-docs-default"; got != want {
		t.Fatalf("ProviderProfiles[1].ProfileID = %q, want sorted %q", got, want)
	}
}

func TestSemanticExtractionProviderProfilesRemainPolicyGated(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(status.RawSnapshot{
		SemanticExtraction: semantic.ExtractionStatus{
			ProviderProfiles: []semantic.ProviderProfileStatus{
				{
					ProfileID:              "semantic-docs-default",
					ProviderKind:           "deepseek",
					CredentialSourceKind:   "environment_variable",
					CredentialConfigured:   true,
					ModelID:                "deepseek-chat",
					SourceClasses:          []string{"documentation"},
					SourcePolicyConfigured: false,
					State:                  semantic.ProviderProfileConfigured,
				},
			},
		},
	}, status.DefaultOptions())

	extraction := report.SemanticExtraction
	if got, want := extraction.State, semantic.ExtractionDisabledByPolicy; got != want {
		t.Fatalf("SemanticExtraction.State = %q, want %q", got, want)
	}
	if !extraction.ProviderConfigured {
		t.Fatal("ProviderConfigured = false, want true because profile metadata is configured")
	}
	if extraction.DocumentationObservationsEnabled {
		t.Fatal("DocumentationObservationsEnabled = true, want false while source policy is absent")
	}
	if extraction.CodeHintsEnabled {
		t.Fatal("CodeHintsEnabled = true, want false while source policy is absent")
	}
	if got, want := extraction.Reason, semantic.ExtractionReasonPolicyDisabled; got != want {
		t.Fatalf("SemanticExtraction.Reason = %q, want %q", got, want)
	}
}

func TestSemanticExtractionUnhealthyProviderProfileRemainsConfigured(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(status.RawSnapshot{
		SemanticExtraction: semantic.ExtractionStatus{
			ProviderProfiles: []semantic.ProviderProfileStatus{
				{
					ProfileID:              "semantic-docs-default",
					ProviderKind:           "deepseek",
					CredentialSourceKind:   "environment_variable",
					CredentialConfigured:   true,
					ModelID:                "deepseek-chat",
					SourceClasses:          []string{"documentation"},
					SourcePolicyConfigured: true,
					State:                  semantic.ProviderProfileUnhealthy,
				},
			},
		},
	}, status.DefaultOptions())

	extraction := report.SemanticExtraction
	if got, want := extraction.State, semantic.ExtractionProviderUnhealthy; got != want {
		t.Fatalf("SemanticExtraction.State = %q, want %q", got, want)
	}
	if !extraction.ProviderConfigured {
		t.Fatal("ProviderConfigured = false, want true for unhealthy configured profile")
	}
	if extraction.DocumentationObservationsEnabled {
		t.Fatal("DocumentationObservationsEnabled = true, want false while provider is unhealthy")
	}
	if extraction.CodeHintsEnabled {
		t.Fatal("CodeHintsEnabled = true, want false while provider is unhealthy")
	}
}

func TestRenderStatusIncludesRedactedSemanticProviderProfiles(t *testing.T) {
	t.Parallel()

	const credentialHandle = "DEEPSEEK_API_KEY"
	report := status.BuildReport(status.RawSnapshot{
		SemanticExtraction: semantic.ExtractionStatus{
			ProviderProfiles: []semantic.ProviderProfileStatus{
				{
					ProfileID:              "semantic-docs-default",
					DisplayName:            "Documentation default",
					ProviderKind:           "deepseek",
					CredentialSourceKind:   "environment_variable",
					CredentialConfigured:   true,
					ModelID:                "deepseek-chat",
					EmbeddingDimensions:    3,
					EndpointProfileID:      "deepseek-public-api",
					SourceClasses:          []string{"documentation"},
					SourcePolicyConfigured: true,
					State:                  semantic.ProviderProfileConfigured,
				},
			},
		},
	}, status.DefaultOptions())

	text := status.RenderText(report)
	for _, want := range []string{
		"provider_profiles=1",
		"profile=semantic-docs-default",
		"provider=deepseek",
		"credential_source=environment_variable",
		"credential_configured=true",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("RenderText() missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, credentialHandle) {
		t.Fatalf("RenderText() leaked credential handle %q:\n%s", credentialHandle, text)
	}

	encoded, err := status.RenderJSON(report)
	if err != nil {
		t.Fatalf("RenderJSON() error = %v, want nil", err)
	}
	if strings.Contains(string(encoded), credentialHandle) {
		t.Fatalf("RenderJSON() leaked credential handle %q:\n%s", credentialHandle, encoded)
	}
	var payload map[string]any
	if err := json.Unmarshal(encoded, &payload); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	extraction, ok := payload["semantic_extraction"].(map[string]any)
	if !ok {
		t.Fatalf("semantic_extraction missing or wrong type: %s", encoded)
	}
	profiles, ok := extraction["provider_profiles"].([]any)
	if !ok {
		t.Fatalf("provider_profiles missing or wrong type: %#v", extraction["provider_profiles"])
	}
	if len(profiles) != 1 {
		t.Fatalf("len(provider_profiles) = %d, want 1", len(profiles))
	}
	profile := profiles[0].(map[string]any)
	if _, ok := profile["credential_handle"]; ok {
		t.Fatalf("provider profile exposed credential_handle: %#v", profile)
	}
	if got, want := profile["credential_source_kind"], "environment_variable"; got != want {
		t.Fatalf("credential_source_kind = %#v, want %#v", got, want)
	}
	if got, want := profile["embedding_dimensions"], float64(3); got != want {
		t.Fatalf("embedding_dimensions = %#v, want %#v", got, want)
	}
}

func TestRenderStatusIncludesSemanticExtractionNoProvider(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(status.RawSnapshot{
		AsOf: time.Date(2026, time.June, 8, 14, 0, 0, 0, time.UTC),
	}, status.DefaultOptions())

	text := status.RenderText(report)
	for _, want := range []string{
		"Semantic extraction:",
		"state=unavailable",
		"reason=provider_not_configured",
		"code_hints=disabled",
		"documentation_observations=disabled",
		"deterministic_paths=unaffected",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("RenderText() missing %q:\n%s", want, text)
		}
	}

	encoded, err := status.RenderJSON(report)
	if err != nil {
		t.Fatalf("RenderJSON() error = %v, want nil", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(encoded, &payload); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	extraction, ok := payload["semantic_extraction"].(map[string]any)
	if !ok {
		t.Fatalf("semantic_extraction missing or wrong type: %s", encoded)
	}
	if got, want := extraction["state"], "unavailable"; got != want {
		t.Fatalf("semantic_extraction.state = %#v, want %#v", got, want)
	}
	if got, want := extraction["code_hints_enabled"], false; got != want {
		t.Fatalf("semantic_extraction.code_hints_enabled = %#v, want %#v", got, want)
	}
	if got, want := extraction["deterministic_paths_affected"], false; got != want {
		t.Fatalf("semantic_extraction.deterministic_paths_affected = %#v, want %#v", got, want)
	}
}

func TestSemanticExtractionQueueBudgetAndAuditDoNotAffectDeterministicHealth(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(status.RawSnapshot{
		AsOf: time.Date(2026, time.June, 9, 6, 0, 0, 0, time.UTC),
		SemanticExtraction: semantic.ExtractionStatus{
			State:                      semantic.ExtractionAvailable,
			ProviderConfigured:         true,
			DeterministicPathsAffected: true,
			Queue: semantic.ExtractionQueueSnapshot{
				Total:           5,
				Pending:         2,
				Retrying:        1,
				DeadLetter:      1,
				BudgetExhausted: 1,
				SourceClassCounts: []shared.NamedCount{
					{Name: "documentation", Count: 4},
				},
				StatusCounts: []shared.NamedCount{
					{Name: "pending", Count: 2},
					{Name: "dead_letter", Count: 1},
				},
			},
			Budget: semantic.ExtractionBudgetSnapshot{
				EstimatedInputTokens: 500,
				ActualCostMicros:     250,
				Exhausted:            1,
			},
			Audit: semantic.ExtractionAuditSnapshot{
				ActorClassCounts: []shared.NamedCount{{Name: "hosted_worker", Count: 5}},
				ACLStateCounts:   []shared.NamedCount{{Name: "acl_allowed", Count: 5}},
			},
		},
	}, status.DefaultOptions())

	if got, want := report.Health.State, "healthy"; got != want {
		t.Fatalf("Health.State = %q, want %q", got, want)
	}
	extraction := report.SemanticExtraction
	if extraction.DeterministicPathsAffected {
		t.Fatal("DeterministicPathsAffected = true, want semantic queue/budget to stay advisory")
	}
	if got, want := extraction.Queue.BudgetExhausted, 1; got != want {
		t.Fatalf("Queue.BudgetExhausted = %d, want %d", got, want)
	}
	if got, want := extraction.Budget.EstimatedInputTokens, int64(500); got != want {
		t.Fatalf("Budget.EstimatedInputTokens = %d, want %d", got, want)
	}
}

func TestRenderStatusIncludesSemanticExtractionObservability(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(status.RawSnapshot{
		SemanticExtraction: semantic.ExtractionStatus{
			State:              semantic.ExtractionAvailable,
			ProviderConfigured: true,
			Queue: semantic.ExtractionQueueSnapshot{
				Total:           3,
				Pending:         1,
				Succeeded:       1,
				BudgetExhausted: 1,
				SourceClassCounts: []shared.NamedCount{
					{Name: "documentation", Count: 2},
				},
			},
			Budget: semantic.ExtractionBudgetSnapshot{
				EstimatedInputTokens: 220,
				EstimatedCostMicros:  330,
				ActualInputTokens:    90,
				ActualCostMicros:     120,
				Exhausted:            1,
			},
			Audit: semantic.ExtractionAuditSnapshot{
				ActorClassCounts: []shared.NamedCount{{Name: "hosted_worker", Count: 3}},
			},
		},
	}, status.DefaultOptions())

	text := status.RenderText(report)
	for _, want := range []string{
		"semantic_queue_total=3",
		"semantic_budget_exhausted=1",
		"semantic_estimated_input_tokens=220",
		"semantic_actual_cost_micros=120",
		"semantic_audit_actor_classes=hosted_worker=3",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("RenderText() missing %q:\n%s", want, text)
		}
	}

	encoded, err := status.RenderJSON(report)
	if err != nil {
		t.Fatalf("RenderJSON() error = %v, want nil", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(encoded, &payload); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	extraction := payload["semantic_extraction"].(map[string]any)
	queue := extraction["queue"].(map[string]any)
	if got, want := queue["budget_exhausted"], float64(1); got != want {
		t.Fatalf("queue.budget_exhausted = %#v, want %#v", got, want)
	}
	budget := extraction["budget"].(map[string]any)
	if got, want := budget["estimated_input_tokens"], float64(220); got != want {
		t.Fatalf("budget.estimated_input_tokens = %#v, want %#v", got, want)
	}
	audit := extraction["audit"].(map[string]any)
	if _, ok := audit["actor_class_counts"]; !ok {
		t.Fatalf("audit.actor_class_counts missing: %#v", audit)
	}
}

func TestSemanticExtractionObservabilitySurvivesMissingCapabilityState(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(status.RawSnapshot{
		SemanticExtraction: semantic.ExtractionStatus{
			Queue: semantic.ExtractionQueueSnapshot{
				Total:   2,
				Pending: 2,
			},
			Budget: semantic.ExtractionBudgetSnapshot{
				EstimatedInputTokens: 120,
			},
			Audit: semantic.ExtractionAuditSnapshot{
				ActorClassCounts: []shared.NamedCount{{Name: "hosted_worker", Count: 2}},
			},
		},
	}, status.DefaultOptions())

	if got, want := report.SemanticExtraction.State, semantic.ExtractionUnavailable; got != want {
		t.Fatalf("SemanticExtraction.State = %q, want %q", got, want)
	}
	if report.SemanticExtraction.DeterministicPathsAffected {
		t.Fatal("DeterministicPathsAffected = true, want false")
	}
	if got, want := report.SemanticExtraction.Queue.Pending, 2; got != want {
		t.Fatalf("Queue.Pending = %d, want %d", got, want)
	}
	if got, want := report.SemanticExtraction.Budget.EstimatedInputTokens, int64(120); got != want {
		t.Fatalf("Budget.EstimatedInputTokens = %d, want %d", got, want)
	}
	if got, want := len(report.SemanticExtraction.Audit.ActorClassCounts), 1; got != want {
		t.Fatalf("Audit.ActorClassCounts len = %d, want %d", got, want)
	}
}

func TestLoadSemanticExtractionStatusPreservesProjectionAndWrappers(t *testing.T) {
	t.Parallel()
	asOf := time.Date(2026, 10, 1, 10, 0, 0, 0, time.FixedZone("EDT", -4*60*60))
	base := &fakeReader{snapshot: status.RawSnapshot{
		SemanticExtraction: semantic.ExtractionStatus{
			Queue:  semantic.ExtractionQueueSnapshot{Total: 3, Pending: 2},
			Budget: semantic.ExtractionBudgetSnapshot{EstimatedInputTokens: 42},
			Audit:  semantic.ExtractionAuditSnapshot{ActorClassCounts: []shared.NamedCount{{Name: "worker", Count: 3}}},
		},
	}}
	profile := semantic.ProviderProfileStatus{ProfileID: "configured", State: semantic.ProviderProfileConfigured}
	wrapped := status.WithRetryPolicies(status.WithSemanticProviderProfiles(base, profile))
	got, err := status.LoadSemanticExtractionStatus(t.Context(), wrapped, asOf)
	if err != nil {
		t.Fatal(err)
	}
	if base.selection != status.SemanticOnlySnapshotSelection() || !base.asOf.Equal(asOf.UTC()) {
		t.Fatalf("selection=%+v asOf=%v; want semantic-only and UTC", base.selection, base.asOf)
	}
	wantRaw := base.snapshot
	wantRaw.SemanticExtraction.ProviderProfiles = []semantic.ProviderProfileStatus{profile}
	want := status.BuildReport(wantRaw, status.DefaultOptions()).SemanticExtraction
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("semantic status=%+v, want %+v", got, want)
	}
}

func TestLoadSemanticExtractionStatusFailsClosed(t *testing.T) {
	t.Parallel()
	if _, err := status.LoadSemanticExtractionStatus(t.Context(), nil, time.Now()); err == nil {
		t.Fatal("nil reader accepted")
	}
	want := errors.New("semantic read failed")
	got, err := status.LoadSemanticExtractionStatus(t.Context(), &fakeReader{err: want}, time.Now())
	if !errors.Is(err, want) || !reflect.DeepEqual(got, semantic.ExtractionStatus{}) {
		t.Fatalf("status=%+v err=%v, want zero and wrapped failure", got, err)
	}
}

func TestDefaultAnswerNarrationStatusKeepsDeterministicFallback(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(status.RawSnapshot{}, status.DefaultOptions())
	narration := report.AnswerNarration

	if got, want := narration.State, status.AnswerNarrationUnavailable; got != want {
		t.Fatalf("State = %q, want %q", got, want)
	}
	if got, want := narration.Reason, status.AnswerNarrationReasonDisabledByDefault; got != want {
		t.Fatalf("Reason = %q, want %q", got, want)
	}
	if narration.ProviderConfigured {
		t.Fatal("ProviderConfigured = true, want false")
	}
	if narration.PolicyAllowed {
		t.Fatal("PolicyAllowed = true, want false")
	}
	if !narration.DeterministicFallbackAvailable {
		t.Fatal("DeterministicFallbackAvailable = false, want true")
	}
	if narration.CanonicalTruthAffected {
		t.Fatal("CanonicalTruthAffected = true, want false")
	}
	if got, want := narration.RetentionPosture, status.AnswerNarrationRetentionMetadataOnly; got != want {
		t.Fatalf("RetentionPosture = %q, want %q", got, want)
	}
}

func TestAnswerNarrationSupportedReasonsIncludeGateOutcomes(t *testing.T) {
	t.Parallel()

	reasons := status.AnswerNarrationSupportedReasons()
	for _, want := range []string{
		status.AnswerNarrationReasonDisabledByDefault,
		status.AnswerNarrationReasonPolicyDenied,
		status.AnswerNarrationReasonBudgetExhausted,
		status.AnswerNarrationReasonUnsafeOutput,
		status.AnswerNarrationReasonTimeout,
		status.AnswerNarrationReasonProviderUnavailable,
	} {
		if !slices.Contains(reasons, want) {
			t.Fatalf("AnswerNarrationSupportedReasons() = %#v, want %q", reasons, want)
		}
	}
}

// TestRenderStatusExplainsAFencedInfraReadModel pins the admin status field
// for the infra read model (#6793): it names the read model state and, when
// fenced, the marked repository count and the oldest mark's age, so an
// operator can see why unscoped infra aggregate reads are on the graph.
func TestRenderStatusExplainsAFencedInfraReadModel(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(status.RawSnapshot{
		AsOf: time.Date(2026, 9, 19, 12, 0, 0, 0, time.UTC),
		InfraInventory: status.InfraInventorySnapshot{
			Reported:       true,
			State:          "fenced",
			MarkerPresent:  true,
			DirtyRepos:     4,
			OldestDirtyAge: 3 * time.Minute,
		},
	}, status.DefaultOptions())

	text := status.RenderText(report)
	for _, want := range []string{"Infra read model:", "state=fenced", "dirty_repos=4", "oldest_dirty=3m0s"} {
		if !strings.Contains(text, want) {
			t.Fatalf("RenderText() missing %q:\n%s", want, text)
		}
	}

	encoded, err := status.RenderJSON(report)
	if err != nil {
		t.Fatalf("RenderJSON() error = %v", err)
	}
	var payload struct {
		InfraInventory *struct {
			State                   string  `json:"state"`
			MarkerPresent           bool    `json:"marker_present"`
			DirtyRepos              int64   `json:"dirty_repos"`
			OldestDirtyAgeSeconds   float64 `json:"oldest_dirty_age_seconds"`
			ReadsServedFromGraphFor string  `json:"reads_served_from_graph_because"`
		} `json:"infra_inventory"`
	}
	if err := json.Unmarshal(encoded, &payload); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	got := payload.InfraInventory
	if got == nil {
		t.Fatalf("infra_inventory missing from JSON: %s", encoded)
	}
	if got.State != "fenced" || !got.MarkerPresent || got.DirtyRepos != 4 || got.OldestDirtyAgeSeconds != 180 {
		t.Fatalf("infra_inventory = %+v", *got)
	}
	if !strings.Contains(got.ReadsServedFromGraphFor, "fence") {
		t.Fatalf("reads_served_from_graph_because = %q, want the fence named", got.ReadsServedFromGraphFor)
	}

	ready := status.BuildReport(status.RawSnapshot{InfraInventory: status.InfraInventorySnapshot{
		Reported: true, State: "ready", MarkerPresent: true,
	}}, status.DefaultOptions())
	encoded, err = status.RenderJSON(ready)
	if err != nil {
		t.Fatalf("RenderJSON() error = %v", err)
	}
	payload.InfraInventory = nil
	if err := json.Unmarshal(encoded, &payload); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	if payload.InfraInventory == nil || payload.InfraInventory.State != "ready" ||
		payload.InfraInventory.ReadsServedFromGraphFor != "" {
		t.Fatalf("ready infra_inventory JSON = %s, want state ready and no graph reason", encoded)
	}
}

func TestRenderStatusIncludesVulnerabilitySources(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.May, 24, 19, 30, 0, 0, time.UTC)
	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: now,
			VulnerabilitySources: []collector.VulnerabilitySourceState{{
				CollectorInstanceID: "collector-vulnerability-intelligence",
				ScopeID:             "vuln-intel://nvd/modified",
				Source:              "nvd",
				FreshnessState:      "rate_limited",
				TerminalStatus:      "failed_retryable",
				LastAttemptAt:       now.Add(-2 * time.Minute),
				NextRetryAt:         now.Add(3 * time.Minute),
				LastErrorClass:      "rate_limited",
				UpdatedAt:           now,
			}},
		},
		status.DefaultOptions(),
	)

	payload, err := status.RenderJSON(report)
	if err != nil {
		t.Fatalf("RenderJSON() error = %v, want nil", err)
	}
	body := string(payload)
	for _, want := range []string{
		"\"vulnerability_sources\"",
		"\"source\": \"nvd\"",
		"\"freshness_state\": \"rate_limited\"",
		"\"terminal_status\": \"failed_retryable\"",
		"\"next_retry_at\": \"2026-05-24T19:33:00Z\"",
		"\"last_error_class\": \"rate_limited\"",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("RenderJSON() = %s, want %q", payload, want)
		}
	}

	text := status.RenderText(report)
	if !strings.Contains(text, "Vulnerability sources:") ||
		!strings.Contains(text, "nvd scope=vuln-intel://nvd/modified freshness=rate_limited terminal=failed_retryable") ||
		!strings.Contains(text, "next_retry_at=2026-05-24T19:33:00Z") {
		t.Fatalf("RenderText() = %s, want vulnerability source state", text)
	}
}
