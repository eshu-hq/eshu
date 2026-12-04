// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	ociregistry "github.com/eshu-hq/eshu/go/internal/coordinator/oci/registry"
	"github.com/eshu-hq/eshu/go/internal/coordinator/reachability"
	"github.com/eshu-hq/eshu/go/internal/coordinator/schedule"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// TestGoModulesActivationStaggersPlanKeyAndBucketInLockstep proves that a
// Go-reachability activation whose derive_from_go_modules scan_interval is wider
// than the coordinator's ReconcileInterval applies the exact same non-zero
// phase to both the plan key (RunID) and the repository RotationBucket across
// both Bootstrap=false and Bootstrap=true instances (#12028).
func TestGoModulesActivationStaggersPlanKeyAndBucketInLockstep(t *testing.T) {
	t.Parallel()

	const (
		reconcileInterval = 5 * time.Minute
		scanInterval      = time.Hour
	)
	for _, bootstrap := range []bool{false, true} {
		t.Run(fmt.Sprintf("bootstrap=%v", bootstrap), func(t *testing.T) {
			t.Parallel()

			seed := time.Date(2026, time.November, 4, 12, 0, 0, 0, time.UTC)
			instance := goModulesInstance(seed, goModulesActivationConfiguration(testGoModulesBlock, "scanner_worker", "scanner_worker"))
			instance.Bootstrap = bootstrap
			phase := schedule.InstancePhaseOffset(instance.InstanceID, scanInterval, reconcileInterval)
			if phase == 0 {
				t.Fatalf("test premise: expected non-zero phase for %q at (%s, %s)", instance.InstanceID, scanInterval, reconcileInterval)
			}
			windowStart := seed.Add(phase)
			ticks := []time.Time{
				windowStart.Add(reconcileInterval),
				windowStart.Add(2 * reconcileInterval),
				windowStart.Add(scanInterval),
			}

			reader := &fakeGoModuleRepositoryReader{fleet: goFleet(2)}
			current := ticks[0]
			store := &fakeStore{}
			service := goModulesService(t, &current, store, reader, `{"mode":"broad"}`)
			service.Config.ReconcileInterval = reconcileInterval

			for i, tick := range ticks {
				current = tick
				if err := scheduleGoModules(t, service, tick, instance); err != nil {
					t.Fatalf("tick %d scheduleGoModules() error = %v", i, err)
				}
			}
			if got, want := len(reader.filters), len(ticks); got != want {
				t.Fatalf("reader filter calls = %d, want %d", got, want)
			}

			wantKey0 := "go-modules-" + schedule.DerivedTargetPlanKeyWithPhase(string(instance.Mode), ticks[0], scanInterval, phase, schedule.PlanningModeRotating)
			wantRunID0 := reachability.RunID(instance, wantKey0)
			wantBucket0 := schedule.DerivedTargetRotationBucketWithPhase(ticks[0], scanInterval, phase)
			wantKey2 := "go-modules-" + schedule.DerivedTargetPlanKeyWithPhase(string(instance.Mode), ticks[2], scanInterval, phase, schedule.PlanningModeRotating)
			wantRunID2 := reachability.RunID(instance, wantKey2)

			if reader.filters[0].RunID != wantRunID0 || reader.filters[1].RunID != wantRunID0 {
				t.Fatalf("in-window RunIDs = %q, %q; want both %q", reader.filters[0].RunID, reader.filters[1].RunID, wantRunID0)
			}
			if reader.filters[0].RotationBucket != wantBucket0 || reader.filters[1].RotationBucket != wantBucket0 {
				t.Fatalf("in-window buckets = %d, %d; want both %d", reader.filters[0].RotationBucket, reader.filters[1].RotationBucket, wantBucket0)
			}
			if reader.filters[2].RunID != wantRunID2 || reader.filters[2].RunID == wantRunID0 {
				t.Fatalf("next-window RunID = %q, want %q (!= %q)", reader.filters[2].RunID, wantRunID2, wantRunID0)
			}
			if reader.filters[2].RotationBucket != wantBucket0+1 {
				t.Fatalf("next-window bucket = %d, want %d", reader.filters[2].RotationBucket, wantBucket0+1)
			}
		})
	}
}

// TestServiceRunReconcileStaggersMultiAccountOCIRegistryWave proves that 36
// OCI/ECR collector instances sharing a 30m scan_interval under a 30s reconcile
// cadence roll over across staggered 30s slots rather than firing in one
// synchronized UTC wave (#12028).
func TestServiceRunReconcileStaggersMultiAccountOCIRegistryWave(t *testing.T) {
	t.Parallel()

	const (
		accountCount      = 36
		scanInterval      = 30 * time.Minute
		reconcileInterval = 30 * time.Second
		ticksPerWindow    = int(scanInterval / reconcileInterval) // 60
	)
	base := time.Date(2026, time.June, 1, 12, 0, 0, 0, time.UTC)
	instances := make([]workflow.CollectorInstance, 0, accountCount)
	desired := make([]workflow.DesiredCollectorInstance, 0, accountCount)
	for i := range accountCount {
		id := fmt.Sprintf("oci-ecr-prod-%012d", 100000000001+i)
		cfg := fmt.Sprintf(`{"scan_interval":"30m","targets":[{"provider":"ecr","registry":"%012d.dkr.ecr.us-east-1.amazonaws.com","repository":"apps/service-%d"}]}`, 100000000001+i, i)
		instances = append(instances, workflow.CollectorInstance{
			InstanceID:     id,
			CollectorKind:  scope.CollectorOCIRegistry,
			Mode:           workflow.CollectorModeContinuous,
			Enabled:        true,
			ClaimsEnabled:  true,
			Configuration:  cfg,
			LastObservedAt: base,
			CreatedAt:      base,
			UpdatedAt:      base,
		})
		desired = append(desired, workflow.DesiredCollectorInstance{
			InstanceID:    id,
			CollectorKind: scope.CollectorOCIRegistry,
			Mode:          workflow.CollectorModeContinuous,
			Enabled:       true,
			ClaimsEnabled: true,
			Configuration: cfg,
		})
	}

	store := &fakeStore{instances: instances}
	current := base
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
			CollectorInstances:       desired,
		},
		Store:              store,
		OCIRegistryPlanner: ociregistry.WorkPlanner{},
		Clock:              func() time.Time { return current },
	}

	// Track which reconcile tick each instance flips to a new run ID on,
	// starting after the initial tick 0 warm-up.
	lastKeyByInstance := make(map[string]string, accountCount)
	rolloversByTick := make(map[int]int)
	for tick := range ticksPerWindow {
		current = base.Add(time.Duration(tick) * reconcileInterval)
		beforeRuns := len(store.createdRuns)
		if err := service.runReconcile(context.Background()); err != nil {
			t.Fatalf("tick %d runReconcile() error = %v", tick, err)
		}
		for _, run := range store.createdRuns[beforeRuns:] {
			parts := strings.Split(run.RunID, ":")
			if len(parts) < 4 {
				t.Fatalf("unexpected run ID %q", run.RunID)
			}
			instID, planKey := parts[1], parts[3]
			if prev, seen := lastKeyByInstance[instID]; seen && prev != planKey {
				rolloversByTick[tick]++
				wantSlot := int(schedule.InstancePhaseOffset(instID, scanInterval, reconcileInterval) / reconcileInterval)
				if tick != wantSlot {
					t.Fatalf("instance %q rolled over on tick %d, want phase slot %d", instID, tick, wantSlot)
				}
			}
			lastKeyByInstance[instID] = planKey
		}
		// Drain open targets to model completed collection between ticks.
		store.enqueuedItems = nil
	}

	peakRolloversOnOneTick := 0
	for _, count := range rolloversByTick {
		if count > peakRolloversOnOneTick {
			peakRolloversOnOneTick = count
		}
	}
	if len(rolloversByTick) < 15 {
		t.Fatalf("distinct rollover ticks = %d, want at least 15 across %d accounts", len(rolloversByTick), accountCount)
	}
	if peakRolloversOnOneTick > 5 {
		t.Fatalf("peak rollovers on one 30s tick = %d, want <= 5 (synchronized UTC wave was %d)", peakRolloversOnOneTick, accountCount)
	}
}

// TestVulnerabilityActivationDerivedScopesStaggersPlanKeyAndReadsInLockstep
// proves that scheduleVulnerabilityActivationDerivedScopes passes the exact
// same non-zero per-instance phase to owned-package RotationBucket,
// installed-evidence (OS + SBOM) RotationOffset, and the derived plan key
// (RunID) when the activation's scan_interval is wider than ReconcileInterval
// (#12028).
func TestVulnerabilityActivationDerivedScopesStaggersPlanKeyAndReadsInLockstep(t *testing.T) {
	t.Parallel()

	const (
		reconcileInterval = 5 * time.Minute
		scanInterval      = time.Hour
	)
	seed := time.Date(2026, time.November, 4, 12, 0, 0, 0, time.UTC)
	rawCfg := `{
		"schema_version":"eshu.component.instance.v1",
		"component_id":"dev.eshu.collectors.vulnerability-intelligence",
		"component_version":"0.1.0",
		"publisher":"eshu-hq",
		"manifest_digest":"sha256:1234",
		"config_handle":"component-config:abcd",
		"scan_interval":"1h",
		"host":{"source_system":"vulnerability_intelligence","scope":{"id":"vuln-intel://cisa/kev","kind":"vulnerability_intelligence"}},
		"runtime":{"sdk_protocol":"collector-sdk/v1alpha1","adapter":"oci"},
		"component_config":{
			"derive_from_owned_packages":{"enabled":true,"sources":["osv"],"ecosystems":["npm"],"target_limit":125},
			"derive_from_installed_evidence":{"enabled":true,"sources":["osv"],"ecosystems":["alpine","npm"],"target_limit":10}
		}
	}`
	instance := testVulnerabilityActivationInstance(seed, rawCfg)
	phase := schedule.InstancePhaseOffset(instance.InstanceID, scanInterval, reconcileInterval)
	if phase == 0 {
		t.Fatalf("test premise: expected non-zero phase for %q at (%s, %s)", instance.InstanceID, scanInterval, reconcileInterval)
	}

	// Pick a timestamp strictly before the first phase boundary inside seed's
	// UTC hour so phased and unphased windows disagree on bucket, offset, and
	// plan key (killing any mutant that drops phase to 0 at any of the 3 sites).
	inWindow := seed.Add(phase - reconcileInterval)
	nextWindow := seed.Add(phase)
	if schedule.DerivedTargetRotationBucketWithPhase(inWindow, scanInterval, phase) ==
		schedule.DerivedTargetRotationBucket(inWindow, scanInterval) {
		t.Fatalf("test premise: phased and unphased buckets must differ at %s", inWindow)
	}

	ownedReader := &fakeOwnedPackageTargetReader{targets: []workflow.OwnedPackageDependencyTarget{{
		Ecosystem: "npm", PackageName: "vite", Version: "5.4.21", Lockfile: true, RepositoryID: "repo-eshu",
	}}}
	osReader := &fakeOSPackageAdvisoryTargetReader{targets: []workflow.OSPackageAdvisoryTarget{{
		Ecosystem: "alpine", DistroVersion: "3.18.4", PackageName: "openssl", InstalledVersion: "3.1.4-r5", PackageManager: "apk",
		VendorAdvisorySource: "alpine", RepositoryClass: "vendor", FactID: "os-package-openssl", ScopeID: "image://sha256:4444",
	}}}
	sbomReader := &fakeSBOMComponentAdvisoryTargetReader{targets: []workflow.SBOMComponentAdvisoryTarget{{
		Ecosystem: "npm", PackageName: "vite", Version: "5.4.21", PURL: "pkg:npm/vite@5.4.21",
		DocumentID: "sbom-doc-1", SubjectDigest: "sha256:4444", FactID: "sbom-component-vite",
	}}}

	store := &fakeStore{instances: []workflow.CollectorInstance{instance}}
	current := inWindow
	service := testVulnerabilityActivationService(t, current, instance, store, ownedReader, `{"mode":"broad"}`)
	service.Config.ReconcileInterval = reconcileInterval
	service.OSPackageAdvisoryTargetReader = osReader
	service.SBOMComponentAdvisoryTargetReader = sbomReader
	service.Clock = func() time.Time { return current }

	for i, tick := range []time.Time{inWindow, nextWindow} {
		current = tick
		if err := service.runReconcile(context.Background()); err != nil {
			t.Fatalf("tick %d runReconcile() error = %v", i, err)
		}
		store.enqueuedItems = nil
	}

	if got := len(ownedReader.requests); got != 2 {
		t.Fatalf("owned target reads = %d, want 2", got)
	}
	if got := len(osReader.requests); got != 2 {
		t.Fatalf("OS target reads = %d, want 2", got)
	}
	if got := len(sbomReader.requests); got != 2 {
		t.Fatalf("SBOM target reads = %d, want 2", got)
	}

	for i, tick := range []time.Time{inWindow, nextWindow} {
		wantBucket := schedule.DerivedTargetRotationBucketWithPhase(tick, scanInterval, phase)
		wantOffset := schedule.DerivedTargetRotationOffsetWithPhase(tick, scanInterval, phase, 10)
		wantPlanKey := derivedTargetPlanKey(instance, tick, scanInterval, phase, schedule.PlanningModeRotating)

		if got := ownedReader.requests[i].RotationBucket; got != wantBucket {
			t.Fatalf("tick %d owned RotationBucket = %d, want %d (phase=%s)", i, got, wantBucket, phase)
		}
		if got := osReader.requests[i].RotationOffset; got != wantOffset {
			t.Fatalf("tick %d OS RotationOffset = %d, want %d (phase=%s)", i, got, wantOffset, phase)
		}
		if got := sbomReader.requests[i].RotationOffset; got != wantOffset {
			t.Fatalf("tick %d SBOM RotationOffset = %d, want %d (phase=%s)", i, got, wantOffset, phase)
		}
		foundRun := false
		for _, run := range store.createdRuns {
			if strings.Contains(run.RunID, ":"+wantPlanKey) {
				foundRun = true
				break
			}
		}
		if !foundRun {
			t.Fatalf("tick %d: no created run contained phased plan key %q; runs=%+v", i, wantPlanKey, store.createdRuns)
		}
	}
}
