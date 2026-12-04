// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/coordinator/planner/aws/scheduled"
	"github.com/eshu-hq/eshu/go/internal/coordinator/schedule"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

func TestValidateScanIntervalAgainstReconcileInterval(t *testing.T) {
	t.Parallel()

	global := 30 * time.Second
	cases := []struct {
		name    string
		raw     string
		wantErr string
	}{
		{name: "unset passes", raw: `{}`},
		{name: "array document passes", raw: `[]`},
		{name: "equal to global passes", raw: `{"scan_interval": "30s"}`},
		{name: "above global passes", raw: `{"scan_interval": "12h"}`},
		{name: "zero rejected", raw: `{"scan_interval": "0s"}`, wantErr: "must be at least 1s"},
		{name: "negative rejected", raw: `{"scan_interval": "-5m"}`, wantErr: "must be at least 1s"},
		{name: "sub-second rejected", raw: `{"scan_interval": "500ms"}`, wantErr: "must be at least 1s"},
		{name: "below global rejected", raw: `{"scan_interval": "10s"}`, wantErr: "must not be shorter than the reconcile interval 30s"},
		// 45s over a 30s ticker puts consecutive ticks in consecutive buckets
		// every other cycle, so scans would recur 30s apart forever; only an
		// integer multiple keeps one plan per bucket exactly one interval apart
		// (Codex review on #6724).
		{name: "non-multiple of global rejected", raw: `{"scan_interval": "45s"}`, wantErr: "must be an integer multiple of the reconcile interval 30s"},
		{name: "multiple of global passes", raw: `{"scan_interval": "90s"}`},
		{name: "unparseable rejected", raw: `{"scan_interval": "soon"}`, wantErr: "scan_interval"},
		{name: "null value rejected", raw: `{"scan_interval": null}`, wantErr: "got null"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := validateScanInterval(tc.raw, global)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("validateScanInterval(%q) error = %v, want nil", tc.raw, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("validateScanInterval(%q) error = %v, want containing %q", tc.raw, err, tc.wantErr)
			}
		})
	}
}

func TestServiceScanIntervalSelectsInstanceOverrideElseGlobal(t *testing.T) {
	t.Parallel()

	service := Service{Config: Config{ReconcileInterval: 5 * time.Minute}}
	observedAt := time.Date(2026, time.May, 20, 22, 7, 13, 0, time.UTC)

	global := testServiceAWSScheduledInstance(observedAt)
	globalInterval, err := service.scanInterval(global)
	if err != nil {
		t.Fatalf("scanInterval(global) error = %v, want nil", err)
	}
	if globalInterval != 5*time.Minute {
		t.Fatalf("scanInterval(global) = %s, want 5m0s", globalInterval)
	}

	override := testServiceAWSScheduledInstance(observedAt)
	override.InstanceID = "collector-aws-slow"
	override.Configuration = testServiceAWSScheduledConfigurationWithScanInterval("1h")
	overrideInterval, err := service.scanInterval(override)
	if err != nil {
		t.Fatalf("scanInterval(override) error = %v, want nil", err)
	}
	if overrideInterval != time.Hour {
		t.Fatalf("scanInterval(override) = %s, want 1h0m0s", overrideInterval)
	}

	zeroConfig := Service{}
	defaulted, err := zeroConfig.scanInterval(global)
	if err != nil {
		t.Fatalf("scanInterval(zero config) error = %v, want nil", err)
	}
	if defaulted != schedule.DefaultReconcileInterval {
		t.Fatalf("scanInterval(zero config) = %s, want %s", defaulted, schedule.DefaultReconcileInterval)
	}

	bootstrap := testServiceAWSScheduledInstance(observedAt)
	bootstrap.Bootstrap = true
	bootstrap.Configuration = testServiceAWSScheduledConfigurationWithScanInterval("1h")
	bootstrapInterval, err := service.scanInterval(bootstrap)
	if err != nil {
		t.Fatalf("scanInterval(bootstrap) error = %v, want nil", err)
	}
	if bootstrapInterval != 5*time.Minute {
		t.Fatalf("scanInterval(bootstrap) = %s, want the global 5m0s: bootstrap instances ignore scan_interval", bootstrapInterval)
	}

	broken := testServiceAWSScheduledInstance(observedAt)
	broken.Configuration = `{"scan_interval": "later"}`
	if _, err := service.scanInterval(broken); err == nil {
		t.Fatalf("scanInterval(broken) error = nil, want decode error")
	}
}

func TestScheduledPlanKeyBucketsByInterval(t *testing.T) {
	t.Parallel()

	service := Service{}
	observedAt := time.Date(2026, time.May, 20, 22, 37, 13, 0, time.UTC)
	instance := workflow.CollectorInstance{Mode: workflow.CollectorModeContinuous}

	if got, want := service.scheduledPlanKey(instance, observedAt, 5*time.Minute), "continuous-20260520T223500Z"; got != want {
		t.Fatalf("5m plan key = %q, want %q", got, want)
	}
	if got, want := service.scheduledPlanKey(instance, observedAt, time.Hour), "continuous-20260520T220000Z"; got != want {
		t.Fatalf("1h plan key = %q, want %q", got, want)
	}
	if got, want := service.scheduledPlanKey(instance, observedAt, 12*time.Hour), "continuous-20260520T120000Z"; got != want {
		t.Fatalf("12h plan key = %q, want %q", got, want)
	}
	if got, want := service.scheduledPlanKey(workflow.CollectorInstance{}, observedAt, time.Hour), "schedule-20260520T220000Z"; got != want {
		t.Fatalf("blank-mode plan key = %q, want %q", got, want)
	}
	if got, want := service.scheduledPlanKey(workflow.CollectorInstance{Bootstrap: true}, observedAt, time.Hour), "bootstrap"; got != want {
		t.Fatalf("bootstrap plan key = %q, want %q", got, want)
	}
	if got, want := service.scheduledPlanKey(instance, observedAt, 0), service.scheduledPlanKey(instance, observedAt, schedule.DefaultReconcileInterval); got != want {
		t.Fatalf("zero-interval plan key = %q, want default-interval key %q", got, want)
	}
}

// Two AWS instances under one coordinator: one on the global 5m bucket, one
// widened to 1h through scan_interval. Ticks at +0, +5m and +10m cross two 5m
// boundaries but stay inside the widened instance's staggered 1h window, so
// the global instance re-plans on every tick once its prior work has drained
// while the widened instance keeps the same staggered plan key, and so the
// same run ID, and plans once. The fourth tick at +55m crosses into the next
// staggered 1h window and the widened instance must plan again: the contract
// is a slower cadence, not a frozen one (#6720, #12028).
func TestServiceRunReconcileHonorsPerInstanceScanInterval(t *testing.T) {
	t.Parallel()

	const (
		slowInstanceID    = "collector-aws-slow"
		reconcileInterval = 5 * time.Minute
	)
	phase := schedule.InstancePhaseOffset(slowInstanceID, time.Hour, reconcileInterval)
	windowStart := time.Date(2026, time.May, 20, 22, 0, 0, 0, time.UTC).Add(phase)
	first := windowStart.Add(reconcileInterval)
	current := first
	globalInstance := testServiceAWSScheduledInstance(first)
	slowInstance := testServiceAWSScheduledInstance(first)
	slowInstance.InstanceID = slowInstanceID
	slowInstance.Configuration = testServiceAWSScheduledConfigurationWithScanInterval("1h")
	store := &fakeStore{instances: []workflow.CollectorInstance{globalInstance, slowInstance}}
	service := Service{
		Config: Config{
			DeploymentMode:           deploymentModeActive,
			ClaimsEnabled:            true,
			ReconcileInterval:        reconcileInterval,
			ReapInterval:             time.Hour,
			ClaimLeaseTTL:            time.Minute,
			HeartbeatInterval:        20 * time.Second,
			ExpiredClaimLimit:        10,
			ExpiredClaimRequeueDelay: 5 * time.Second,
			CollectorInstances: []workflow.DesiredCollectorInstance{
				{
					InstanceID:    globalInstance.InstanceID,
					CollectorKind: scope.CollectorAWS,
					Mode:          workflow.CollectorModeContinuous,
					Enabled:       true,
					ClaimsEnabled: true,
					Configuration: globalInstance.Configuration,
				},
				{
					InstanceID:    slowInstance.InstanceID,
					CollectorKind: scope.CollectorAWS,
					Mode:          workflow.CollectorModeContinuous,
					Enabled:       true,
					ClaimsEnabled: true,
					Configuration: slowInstance.Configuration,
				},
			},
		},
		Store:               store,
		AWSScheduledPlanner: scheduled.WorkPlanner{},
		Clock:               func() time.Time { return current },
	}

	for tick, offset := range []time.Duration{0, 5 * time.Minute, 10 * time.Minute, 55 * time.Minute} {
		current = first.Add(offset)
		if err := service.runReconcile(context.Background()); err != nil {
			t.Fatalf("tick %d runReconcile() error = %v, want nil", tick, err)
		}
		// The fake store dedupes on open targets only, so drain the queue to
		// model the prior run finishing before the next tick.
		store.enqueuedItems = nil
	}

	runsByInstance := map[string][]string{}
	for _, run := range store.createdRuns {
		parts := strings.Split(run.RunID, ":")
		if len(parts) < 4 {
			t.Fatalf("unexpected run ID shape %q", run.RunID)
		}
		runsByInstance[parts[1]] = append(runsByInstance[parts[1]], parts[3])
	}
	if got, want := len(runsByInstance[globalInstance.InstanceID]), 4; got != want {
		t.Fatalf("global instance runs = %d (%v), want %d", got, runsByInstance[globalInstance.InstanceID], want)
	}
	slowKeys := runsByInstance[slowInstance.InstanceID]
	wantSlowKeys := []string{
		"continuous-" + windowStart.Format("20060102T150405Z"),
		"continuous-" + windowStart.Add(time.Hour).Format("20060102T150405Z"),
	}
	if len(slowKeys) != len(wantSlowKeys) {
		t.Fatalf("scan_interval instance runs = %d (%v), want %d %v", len(slowKeys), slowKeys, len(wantSlowKeys), wantSlowKeys)
	}
	for i := range wantSlowKeys {
		if slowKeys[i] != wantSlowKeys[i] {
			t.Fatalf("scan_interval instance plan key[%d] = %q, want %q", i, slowKeys[i], wantSlowKeys[i])
		}
	}
}

func TestServiceRunReconcileRejectsUnparseableScanInterval(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.May, 20, 22, 5, 0, 0, time.UTC)
	instance := testServiceAWSScheduledInstance(now)
	instance.Configuration = `{"scheduled_scan_enabled": true, "scan_interval": "soon", "target_scopes": []}`
	store := &fakeStore{instances: []workflow.CollectorInstance{instance}}
	service := Service{
		Config: Config{
			DeploymentMode:    deploymentModeActive,
			ClaimsEnabled:     true,
			ReconcileInterval: 5 * time.Minute,
			ReapInterval:      time.Hour,
			ClaimLeaseTTL:     time.Minute,
			HeartbeatInterval: 20 * time.Second,
			ExpiredClaimLimit: 10,
		},
		Store:               store,
		AWSScheduledPlanner: scheduled.WorkPlanner{},
		Clock:               func() time.Time { return now },
	}

	err := service.runReconcile(context.Background())
	if err == nil || !strings.Contains(err.Error(), "scan interval") {
		t.Fatalf("runReconcile() error = %v, want scan interval decode error", err)
	}
	if len(store.createdRuns) != 0 {
		t.Fatalf("created runs = %d, want 0", len(store.createdRuns))
	}
}

func testServiceAWSScheduledConfigurationWithScanInterval(scanInterval string) string {
	return `{
		"scheduled_scan_enabled": true,
		"scan_interval": "` + scanInterval + `",
		"target_scopes": [{
			"account_id": "123456789012",
			"allowed_regions": ["us-east-1"],
			"allowed_services": ["lambda"]
		}]
	}`
}

// The startup line means "this instance will be scheduled on its own cadence".
// A bootstrap, disabled, or claims-disabled instance never is, whatever its
// configuration says, so none of them may be logged as if it were (review
// findings on #6724).
func TestLogScanIntervalOverridesSkipsInstancesThatCannotUseIt(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	service := Service{
		Logger: slog.New(slog.NewTextHandler(&logs, nil)),
		Config: Config{
			ReconcileInterval: 30 * time.Second,
			CollectorInstances: []workflow.DesiredCollectorInstance{
				{InstanceID: "aws-slow", CollectorKind: scope.CollectorAWS, Mode: workflow.CollectorModeContinuous, Enabled: true, ClaimsEnabled: true, Configuration: `{"scan_interval": "12h"}`},
				{InstanceID: "git-bootstrap", CollectorKind: "git", Mode: workflow.CollectorModeContinuous, Enabled: true, ClaimsEnabled: true, Bootstrap: true, Configuration: `{"scan_interval": "12h"}`},
				{InstanceID: "git-plain", CollectorKind: "git", Mode: workflow.CollectorModeContinuous, Enabled: true, ClaimsEnabled: true, Configuration: `{"provider": "github"}`},
				{InstanceID: "aws-disabled", CollectorKind: scope.CollectorAWS, Mode: workflow.CollectorModeContinuous, Enabled: false, ClaimsEnabled: true, Configuration: `{"scan_interval": "12h"}`},
				{InstanceID: "aws-no-claims", CollectorKind: scope.CollectorAWS, Mode: workflow.CollectorModeContinuous, Enabled: true, ClaimsEnabled: false, Configuration: `{"scan_interval": "12h"}`},
			},
		},
	}

	service.logScanIntervalOverrides()

	out := logs.String()
	if got := strings.Count(out, "sets scan interval"); got != 1 {
		t.Fatalf("scan interval log lines = %d, want 1; log:\n%s", got, out)
	}
	if !strings.Contains(out, "collector_instance_id=aws-slow") {
		t.Fatalf("log did not name the overriding instance; log:\n%s", out)
	}
	wantPhase := "phase_offset=" + schedule.InstancePhaseOffset("aws-slow", 12*time.Hour, 30*time.Second).String()
	if !strings.Contains(out, wantPhase) {
		t.Fatalf("log did not include %q; log:\n%s", wantPhase, out)
	}
	for _, skipped := range []string{"git-bootstrap", "aws-disabled", "aws-no-claims"} {
		if strings.Contains(out, skipped) {
			t.Fatalf("%s cannot be scheduled on the override yet was logged as carrying its own cadence; log:\n%s", skipped, out)
		}
	}
}
