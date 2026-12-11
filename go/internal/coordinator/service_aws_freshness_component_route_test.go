// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	awsfreshness "github.com/eshu-hq/eshu/go/internal/coordinator/aws/freshness"
	"github.com/eshu-hq/eshu/go/internal/coordinator/component/activation"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// withHostSourceSystem rewrites an activation row's host.sourceSystem the way
// a non-AWS host claim would carry it.
func withHostSourceSystem(t *testing.T, instance workflow.CollectorInstance, sourceSystem string) workflow.CollectorInstance {
	t.Helper()
	var cfg activation.Config
	if err := json.Unmarshal([]byte(instance.Configuration), &cfg); err != nil {
		t.Fatalf("unmarshal activation config: %v", err)
	}
	cfg.Host.SourceSystem = sourceSystem
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal activation config: %v", err)
	}
	instance.Configuration = string(raw)
	return instance
}

// TestAWSFreshnessComponentRouteRejectsIneligibleActivation proves each
// candidate predicate the router applies before target_scopes matching: an
// activation that is disabled, has claims disabled, carries a host scope for
// another account, or names a non-AWS host source system is never a
// candidate, even though its target_scopes would authorize the trigger. The
// trigger keeps the unauthorized_target failure class.
func TestAWSFreshnessComponentRouteRejectsIneligibleActivation(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 9, 40, 0, 0, time.UTC)
	scopes := awsComponentTargetScopes("123456789012", []string{"us-east-1"}, []string{"guardduty"})
	eligible := func(t *testing.T) workflow.CollectorInstance {
		return awsComponentActivationInstance(t, "aws-security", "aws:123456789012:us-east-1:security", scopes, now)
	}
	cases := map[string]func(t *testing.T) workflow.CollectorInstance{
		"activation disabled": func(t *testing.T) workflow.CollectorInstance {
			instance := eligible(t)
			instance.Enabled = false
			return instance
		},
		"claims disabled": func(t *testing.T) workflow.CollectorInstance {
			instance := eligible(t)
			instance.ClaimsEnabled = false
			return instance
		},
		"host scope for another account": func(t *testing.T) workflow.CollectorInstance {
			return awsComponentActivationInstance(t, "aws-security", "aws:210987654321:us-east-1:security", scopes, now)
		},
		"host source system not aws": func(t *testing.T) workflow.CollectorInstance {
			return withHostSourceSystem(t, eligible(t), "gcp")
		},
		// Startup validation lets a host scope id without the aws: shape
		// through, so the router's own pattern check is what keeps it out
		// (and keeps the account split from indexing past a bare id).
		"host scope id without a colon": func(t *testing.T) workflow.CollectorInstance {
			return awsComponentActivationInstance(t, "aws-security", "123456789012", scopes, now)
		},
		"host scope id with another prefix": func(t *testing.T) workflow.CollectorInstance {
			return awsComponentActivationInstance(t, "aws-security", "gcp:123456789012:us-east-1", scopes, now)
		},
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, tc := range []struct {
				instance workflow.CollectorInstance
				routed   bool
			}{
				// The positive twin proves the trigger routes when the one
				// predicate under test is satisfied.
				{instance: eligible(t), routed: true},
				{instance: build(t), routed: false},
			} {
				store := &fakeRunLookupStore{fakeStore: &fakeStore{}}
				triggers := &fakeAWSFreshnessTriggerStore{claimed: []awsfreshness.StoredTrigger{
					awsComponentTrigger(t, "gd-1", "123456789012", "us-east-1", "guardduty", now),
				}}
				service := awsComponentFreshnessService(store, triggers, &recordingAWSFreshnessCounter{}, now)
				if err := service.scheduleAWSFreshnessWork(context.Background(), now, []workflow.CollectorInstance{tc.instance}); err != nil {
					t.Fatalf("scheduleAWSFreshnessWork() error = %v, want nil", err)
				}
				if tc.routed {
					if len(store.createdRuns) != 1 || len(triggers.handedOffIDs) != 1 {
						t.Fatalf("eligible twin: runs = %d, handed off = %v; want one routed run", len(store.createdRuns), triggers.handedOffIDs)
					}
					continue
				}
				if len(store.createdRuns) != 0 {
					t.Fatalf("created runs = %d, want 0 for an ineligible activation", len(store.createdRuns))
				}
				if len(triggers.failedIDs) != 1 || triggers.failureClass != "unauthorized_target" {
					t.Fatalf("failed = %v class %q, want one unauthorized_target", triggers.failedIDs, triggers.failureClass)
				}
			}
		})
	}
}
