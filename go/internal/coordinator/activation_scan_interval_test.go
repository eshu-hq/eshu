// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/coordinator/component/activation"
	"github.com/eshu-hq/eshu/go/internal/coordinator/schedule"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// awsActivationFileYAML renders an AWS component activation file: the host
// claim, an optional top-level scan_interval line, and a config block whose
// target_scopes entry carries the given account, regions, and services.
func awsActivationFileYAML(hostScopeID, scanIntervalLine, account string, regions, services []string) string {
	return fmt.Sprintf(`host:
  sourceSystem: aws
  scope:
    id: %s
    kind: aws
%s
config:
  target_scopes:
    - account_id: "%s"
      allowed_regions: [%s]
      allowed_services: [%s]
      assume_role:
        mode: central_assume_role
`, hostScopeID, scanIntervalLine, account, strings.Join(regions, ", "), strings.Join(services, ", "))
}

// TestComponentActivationRuntimeConfigCarriesAWSScanIntervalAndTargetScopes is
// the #12470 D3 and D1 readback RED: an AWS activation's top-level
// scan_interval lands at the top level of the instance configuration (where
// schedule.ParseScanInterval and the status reader read it, never inside
// component_config), and its config block reaches component_config so the
// freshness router can read target_scopes.
func TestComponentActivationRuntimeConfigCarriesAWSScanIntervalAndTargetScopes(t *testing.T) {
	t.Parallel()

	path := writeActivationFile(t, awsActivationFileYAML(
		"aws:123456789012:us-east-1:security", `scan_interval: "24h"`,
		"123456789012", []string{"us-east-1"}, []string{"guardduty", "securityhub"},
	))
	entry := testActivationReadbackEntry(path)
	raw, err := componentActivationRuntimeConfig(entry, testActivationManifest(string(scope.CollectorAWS)), entry.Activations[0], scope.CollectorAWS)
	if err != nil {
		t.Fatalf("componentActivationRuntimeConfig() error = %v, want nil", err)
	}
	interval, set, err := schedule.ParseScanInterval(raw)
	if err != nil || !set || interval != 24*time.Hour {
		t.Fatalf("ParseScanInterval() = %s, %v, %v; want 24h set", interval, set, err)
	}
	config, ok, err := activation.ParseConfig(raw)
	if err != nil || !ok {
		t.Fatalf("activation.ParseConfig() = %v, %v; want a valid activation", ok, err)
	}
	if parsed, set, err := schedule.ParseScanIntervalValue(config.ScanInterval); err != nil || !set || parsed != 24*time.Hour {
		t.Fatalf("activation ScanInterval = %s (%v, %v), want 24h", config.ScanInterval, set, err)
	}
	var block struct {
		TargetScopes []map[string]any `json:"target_scopes"`
	}
	if err := json.Unmarshal(config.ComponentConfig, &block); err != nil || len(block.TargetScopes) != 1 {
		t.Fatalf("component_config = %s (%v), want the target_scopes block", config.ComponentConfig, err)
	}
	if strings.Contains(string(config.ComponentConfig), "scan_interval") {
		t.Fatalf("component_config = %s, want no scan_interval inside the block", config.ComponentConfig)
	}
}

// TestLoadConfigAWSActivationScanIntervalSchedulesStaggeredDailyBucket is the
// #12470 D3 scheduling RED: a 24h scan_interval on a collector-aws-cloud
// activation is the instance's scheduled bucket, the per-instance phase stays
// deterministic, and two reconcile ticks inside one bucket plan the same key.
func TestLoadConfigAWSActivationScanIntervalSchedulesStaggeredDailyBucket(t *testing.T) {
	t.Parallel()

	cfg, err := loadConfigWithActivation(t, string(scope.CollectorAWS), awsActivationFileYAML(
		"aws:123456789012:us-east-1:core", `scan_interval: 24h`,
		"123456789012", []string{"us-east-1"}, []string{"lambda"},
	))
	if err != nil {
		t.Fatalf("LoadConfig() error = %v, want nil", err)
	}
	instance := desiredAWSActivationInstance(t, cfg)
	service := Service{Config: cfg}
	interval, err := service.scanInterval(instance)
	if err != nil || interval != 24*time.Hour {
		t.Fatalf("scanInterval() = %s, %v; want 24h", interval, err)
	}
	phase := schedule.InstancePhaseOffset(instance.InstanceID, interval, cfg.ReconcileInterval)
	if got := service.instanceSchedulePhase(instance, interval); got != phase {
		t.Fatalf("instanceSchedulePhase() = %s, want %s", got, phase)
	}
	start := time.Date(2026, time.December, 10, 0, 0, 0, 0, time.UTC).Add(phase)
	first := service.scheduledPlanKey(instance, start.Add(time.Minute), interval)
	again := service.scheduledPlanKey(instance, start.Add(23*time.Hour), interval)
	next := service.scheduledPlanKey(instance, start.Add(24*time.Hour+time.Minute), interval)
	if first != again {
		t.Fatalf("plan keys inside one 24h bucket = %q and %q, want equal", first, again)
	}
	if first == next {
		t.Fatalf("plan key %q did not roll over after 24h", first)
	}
	if want := "scheduled-" + start.Format("20060102T150405Z"); first != want {
		t.Fatalf("plan key = %q, want %q (bucket start shifted by the instance phase)", first, want)
	}
}

// TestLoadConfigRefusesInvalidAWSActivationScanInterval is the #12470 D3
// fail-closed RED: an unparsable, too-short, or misaligned scan_interval on an
// activation fails startup the way it does on any other collector instance.
func TestLoadConfigRefusesInvalidAWSActivationScanInterval(t *testing.T) {
	t.Parallel()

	for _, value := range []string{`"bogus"`, `"10s"`, `"45s"`, `24`} {
		t.Run(value, func(t *testing.T) {
			t.Parallel()
			_, err := loadConfigWithActivation(t, string(scope.CollectorAWS), awsActivationFileYAML(
				"aws:123456789012:us-east-1:core", "scan_interval: "+value,
				"123456789012", []string{"us-east-1"}, []string{"lambda"},
			))
			if err == nil || !strings.Contains(err.Error(), schedule.ScanIntervalConfigKey) {
				t.Fatalf("LoadConfig() error = %v, want a scan_interval refusal", err)
			}
		})
	}
}

func desiredAWSActivationInstance(t *testing.T, cfg Config) workflow.CollectorInstance {
	t.Helper()
	for _, desired := range cfg.CollectorInstances {
		if desired.CollectorKind == scope.CollectorAWS {
			return workflow.CollectorInstance{
				InstanceID:    desired.InstanceID,
				CollectorKind: desired.CollectorKind,
				Mode:          desired.Mode,
				Enabled:       desired.Enabled,
				ClaimsEnabled: desired.ClaimsEnabled,
				Configuration: desired.Configuration,
			}
		}
	}
	t.Fatalf("LoadConfig() planned no aws activation instance: %+v", cfg.CollectorInstances)
	return workflow.CollectorInstance{}
}
