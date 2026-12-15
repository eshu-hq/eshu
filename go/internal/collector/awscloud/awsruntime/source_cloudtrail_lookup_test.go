// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awsruntime

import (
	"context"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/awscloud"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

type noopServiceScanner struct{}

func (noopServiceScanner) Scan(_ context.Context, _ awscloud.Boundary) ([]facts.Envelope, error) {
	return nil, nil
}

type spyCloudTrailEnricher struct {
	calls int
	extra []facts.Envelope
}

func (s *spyCloudTrailEnricher) EnrichClaim(
	_ context.Context,
	_ Target,
	_ awscloud.Boundary,
	_ CredentialLease,
	_ []facts.Envelope,
) ([]facts.Envelope, error) {
	s.calls++
	return s.extra, nil
}

func TestClaimedSourceCloudTrailLookupDualOptIn(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	baseItem := workflow.WorkItem{
		ScopeID:             "aws:123456789012:us-east-1:guardduty",
		GenerationID:        "gen-1",
		SourceRunID:         "gen-1",
		CollectorKind:       scope.CollectorAWS,
		SourceSystem:        string(scope.CollectorAWS),
		CollectorInstanceID: "collector-1",
		CurrentFencingToken: 1,
		AcceptanceUnitID:    `{"account_id":"123456789012","region":"us-east-1","service_kind":"guardduty"}`,
		LeaseExpiresAt:      now.Add(5 * time.Minute),
	}

	cases := []struct {
		name         string
		globalOn     bool
		targetOn     bool
		wantEnriched int
	}{
		{"both_off", false, false, 0},
		{"global_only", true, false, 0},
		{"target_only", false, true, 0},
		{"both_on", true, true, 1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			enricher := &spyCloudTrailEnricher{
				extra: []facts.Envelope{{
					FactID:        "ct-summary-1",
					FactKind:      cloud.AWSCloudTrailActivitySummaryFactKind,
					StableFactKey: "ct-summary-1",
					SchemaVersion: "1.0.0",
				}},
			}
			src := ClaimedSource{
				Config: Config{
					CollectorInstanceID:     "collector-1",
					CloudTrailLookupEnabled: tc.globalOn,
					Targets: []TargetScope{{
						AccountID:        "123456789012",
						AllowedRegions:   []string{"us-east-1"},
						AllowedServices:  []string{"guardduty"},
						CloudTrailLookup: CloudTrailLookupConfig{Enabled: tc.targetOn},
						Credentials:      CredentialConfig{Mode: CredentialModeLocalWorkloadIdentity},
					}},
				},
				Credentials:        &stubCredentialProvider{lease: &stubCredentialLease{}},
				Scanners:           &stubScannerFactory{scanner: noopServiceScanner{}},
				Clock:              func() time.Time { return now },
				CloudTrailEnricher: enricher,
			}

			collected, found, err := src.NextClaimed(context.Background(), baseItem)
			if err != nil {
				t.Fatalf("NextClaimed() error = %v", err)
			}
			if !found {
				t.Fatal("NextClaimed() found = false, want true")
			}
			if enricher.calls != tc.wantEnriched {
				t.Fatalf("enricher calls = %d, want %d", enricher.calls, tc.wantEnriched)
			}
			var gotSummaries int
			for env := range collected.Facts {
				if env.FactKind == cloud.AWSCloudTrailActivitySummaryFactKind {
					gotSummaries++
				}
			}
			if gotSummaries != tc.wantEnriched {
				t.Fatalf("collected summary facts = %d, want %d", gotSummaries, tc.wantEnriched)
			}
		})
	}
}
