// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runtime

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

func TestBuildProjectionQueuesCloudInventoryAdmissionForCloudflareAccessAppAndLogpushJob(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		factID   string
		factKind string
		version  string
		payload  map[string]any
	}{
		{
			name:     "access_app_only",
			factID:   "cf-access-only-1",
			factKind: cloud.CloudflareAccessAppFactKind,
			version:  cloud.CloudflareAccessAppSchemaVersion,
			payload: map[string]any{
				"account_id": "cf-acct-1",
				"app_id":     "app-1",
				"name":       "Portal",
				"app_type":   "self_hosted",
			},
		},
		{
			name:     "logpush_job_only",
			factID:   "cf-logpush-only-1",
			factKind: cloud.CloudflareLogpushJobFactKind,
			version:  cloud.CloudflareLogpushJobSchemaVersion,
			payload: map[string]any{
				"account_id":         "cf-acct-1",
				"job_id":             "job-1",
				"dataset":            "http_requests",
				"enabled":            true,
				"destination_scheme": "s3",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			scopeValue := scope.IngestionScope{
				ScopeID:       "cloudflare:cf-acct-1:global",
				ScopeKind:     "cloud_account",
				SourceSystem:  "cloudflare",
				CollectorKind: scope.CollectorCloudflare,
			}
			generation := scope.ScopeGeneration{
				ScopeID:      scopeValue.ScopeID,
				GenerationID: "cf-gen-1",
				ObservedAt:   time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC),
				IngestedAt:   time.Date(2026, 12, 7, 12, 0, 1, 0, time.UTC),
				Status:       scope.GenerationStatusPending,
			}
			envelopes := []facts.Envelope{
				{
					FactID:        tc.factID,
					ScopeID:       scopeValue.ScopeID,
					GenerationID:  generation.GenerationID,
					FactKind:      tc.factKind,
					SchemaVersion: tc.version,
					CollectorKind: string(scope.CollectorCloudflare),
					ObservedAt:    generation.ObservedAt,
					SourceRef:     facts.Ref{SourceSystem: "cloudflare"},
					Payload:       tc.payload,
				},
			}

			projection, err := buildProjection(scopeValue, generation, envelopes)
			if err != nil {
				t.Fatalf("buildProjection() error = %v", err)
			}

			materializationIntent := intentForDomain(t, projection.reducerIntents, reducer.DomainCloudflareResourceMaterialization)
			if materializationIntent.FactID != tc.factID {
				t.Fatalf("cloudflare materialization FactID = %q, want %q", materializationIntent.FactID, tc.factID)
			}

			admissionIntent := intentForDomain(t, projection.reducerIntents, reducer.DomainCloudInventoryAdmission)
			if admissionIntent.FactID != tc.factID {
				t.Fatalf("cloud inventory admission FactID = %q, want %q", admissionIntent.FactID, tc.factID)
			}
			if admissionIntent.EntityKey != "cloud_inventory_admission:"+scopeValue.ScopeID {
				t.Fatalf("cloud inventory admission EntityKey = %q, want %q", admissionIntent.EntityKey, "cloud_inventory_admission:"+scopeValue.ScopeID)
			}
		})
	}
}
