// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"slices"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/metric/noop"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/eshu-hq/eshu/go/internal/scope"
	clouddrift "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/drift"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/ownedpackage"
	statusstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"
	supplyadvisory "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/advisory"
	supplyimpact "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/impact"
	pgtfstate "github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	workflowcontrol "github.com/eshu-hq/eshu/go/internal/storage/postgres/workflow/control"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	derivedpkgreg "github.com/eshu-hq/eshu/go/internal/workflow/planner/packageregistry"
	derivedscanner "github.com/eshu-hq/eshu/go/internal/workflow/planner/scannerimage"
	derivedsecalert "github.com/eshu-hq/eshu/go/internal/workflow/planner/securityalert"
	derivedtfstate "github.com/eshu-hq/eshu/go/internal/workflow/planner/tfstate"
	derivedvuln "github.com/eshu-hq/eshu/go/internal/workflow/planner/vulnerability"
)

func TestParsePlannerFlags(t *testing.T) {
	t.Parallel()

	flags, err := parsePlannerFlags(nil)
	if err != nil || flags.EnableSecurityAlertOrg || flags.ScannerImageDiscoveryMode != "disabled" {
		t.Fatalf("parsePlannerFlags(nil) = (%+v, %v), want defaults", flags, err)
	}
	flags, err = parsePlannerFlags([]string{
		"--enable-security-alert-org",
		"--scanner-image-discovery-mode=local",
		"--scanner-image-discovery-revision=3",
		"--scanner-image-local-scopes=kubernetes://a,aws://b",
		"--scanner-image-role-policy-revision=9",
		"--scanner-image-database-identity=00000000-0000-0000-0000-000000000009",
	})
	if err != nil || !flags.EnableSecurityAlertOrg || flags.ScannerImageDiscoveryMode != "local" || flags.ScannerImageDiscoveryRevision != 3 || flags.ScannerImageRolePolicyRevision != 9 {
		t.Fatalf("parsePlannerFlags(all) = (%+v, %v)", flags, err)
	}
	if _, err := parsePlannerFlags([]string{"--unknown-flag"}); err == nil {
		t.Fatal("parsePlannerFlags(--unknown-flag) succeeded, want error")
	}
}

func TestLoadPlannerConfigWithScannerImageDiscoveryModes(t *testing.T) {
	t.Parallel()
	envMap := func(values map[string]string) func(string) string {
		return func(key string) string { return values[key] }
	}
	baseEnv := map[string]string{
		"ESHU_WORKFLOW_CLAIM_PLANE_URL": "http://127.0.0.1:8090",
	}

	// Local mode succeeds with scopes + role contract.
	cfg, err := loadPlannerConfigWithFlags(plannerFlags{
		ScannerImageDiscoveryMode:      "local",
		ScannerImageDiscoveryRevision:  2,
		ScannerImageLocalScopes:        "kubernetes://qa, aws://qa",
		ScannerImageRolePolicyRevision: 4,
		ScannerImageDatabaseIdentity:   "00000000-0000-0000-0000-000000000004",
	}, envMap(baseEnv))
	if err != nil {
		t.Fatalf("local scanner discovery config failed: %v", err)
	}
	if cfg.ScannerImageDiscovery.Mode != derivedscanner.ModeLocal ||
		!slices.Equal(cfg.ScannerImageDiscovery.LocalSourceScopeIDs, []string{"kubernetes://qa", "aws://qa"}) {
		t.Fatalf("unexpected local policy: %+v", cfg.ScannerImageDiscovery)
	}

	// Hosted mode parses ESHU_WORKFLOW_COORDINATOR_TENANT_BOUNDARY_JSON cleanly.
	hostedEnv := map[string]string{
		"ESHU_WORKFLOW_CLAIM_PLANE_URL":                  "http://127.0.0.1:8090",
		"ESHU_WORKFLOW_COORDINATOR_TENANT_BOUNDARY_JSON": `{"tenant_id":"t-1","workspace_id":"w-1","subject_class":"workload","policy_revision_hash":"h-1"}`,
	}
	cfg, err = loadPlannerConfigWithFlags(plannerFlags{
		ScannerImageDiscoveryMode:      "hosted",
		ScannerImageDiscoveryRevision:  1,
		ScannerImageRolePolicyRevision: 4,
		ScannerImageDatabaseIdentity:   "00000000-0000-0000-0000-000000000004",
	}, envMap(hostedEnv))
	if err != nil {
		t.Fatalf("hosted scanner discovery config failed: %v", err)
	}
	if cfg.ScannerImageDiscovery.Mode != derivedscanner.ModeHosted ||
		cfg.ScannerImageDiscovery.TenantID != "t-1" ||
		cfg.ScannerImageDiscovery.PolicyRevisionHash != "h-1" {
		t.Fatalf("unexpected hosted policy: %+v", cfg.ScannerImageDiscovery)
	}

	// Hosted mode with malformed boundary JSON fails without echoing raw secret.
	badHostedEnv := map[string]string{
		"ESHU_WORKFLOW_CLAIM_PLANE_URL":                  "http://127.0.0.1:8090",
		"ESHU_WORKFLOW_COORDINATOR_TENANT_BOUNDARY_JSON": `{"tenant_id":"secret-val"`,
	}
	_, err = loadPlannerConfigWithFlags(plannerFlags{
		ScannerImageDiscoveryMode:      "hosted",
		ScannerImageDiscoveryRevision:  1,
		ScannerImageRolePolicyRevision: 4,
		ScannerImageDatabaseIdentity:   "00000000-0000-0000-0000-000000000004",
	}, envMap(badHostedEnv))
	if err == nil || strings.Contains(err.Error(), "secret-val") {
		t.Fatalf("bad hosted JSON error = %v, want non-echoing error", err)
	}
}

func TestBuildPlannerRegistryPhase3FamiliesAndDefaultOffSecurityAlert(t *testing.T) {
	t.Parallel()

	meter := noop.NewMeterProvider().Meter("test")
	instruments, err := telemetry.NewInstruments(meter)
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	vulnMetrics, err := derivedvuln.NewMetrics(meter)
	if err != nil {
		t.Fatalf("NewMetrics() error = %v", err)
	}
	tracer := tracenoop.NewTracerProvider().Tracer("test")

	// Default: security_alert org planning and scanner_image discovery are OFF.
	regDefault, tickReconcilers, err := buildPlannerRegistry(nil, plannerConfig{}, nil, tracer, instruments, vulnMetrics, nil)
	if err != nil {
		t.Fatalf("buildPlannerRegistry(default) error = %v", err)
	}
	if len(tickReconcilers) != 1 {
		t.Fatalf("default tickReconcilers = %d, want 1", len(tickReconcilers))
	}
	wantDefault := []scope.CollectorKind{
		scope.CollectorPackageRegistry,
		scope.CollectorScannerWorker,
		scope.CollectorTerraformState,
		scope.CollectorVulnerabilityIntelligence,
	}
	if !slices.Equal(regDefault.Kinds(), wantDefault) {
		t.Fatalf("default Kinds() = %v, want %v", regDefault.Kinds(), wantDefault)
	}

	// Opt-in flag enables security_alert org planning.
	regOptIn, _, err := buildPlannerRegistry(nil, plannerConfig{EnableSecurityAlertOrg: true}, nil, tracer, instruments, vulnMetrics, nil)
	if err != nil {
		t.Fatalf("buildPlannerRegistry(opt-in) error = %v", err)
	}
	wantOptIn := []scope.CollectorKind{
		scope.CollectorPackageRegistry,
		scope.CollectorScannerWorker,
		scope.CollectorSecurityAlert,
		scope.CollectorTerraformState,
		scope.CollectorVulnerabilityIntelligence,
	}
	if !slices.Equal(regOptIn.Kinds(), wantOptIn) {
		t.Fatalf("opt-in Kinds() = %v, want %v", regOptIn.Kinds(), wantOptIn)
	}

	// Adapter builders wire non-nil core-only dependencies and tolerate nil planner.
	pkgReg := &derivedpkgreg.Planner{}
	buildPackageRegistryAdapters(nil, pkgReg)
	buildPackageRegistryAdapters(nil, nil)
	if _, ok := pkgReg.OwnedPackageTargetReader.(ownedpackage.Store); !ok {
		t.Fatalf("expected ownedpackage.Store OwnedPackageTargetReader, got %T", pkgReg.OwnedPackageTargetReader)
	}

	tfp := &derivedtfstate.Planner{}
	buildTerraformStateAdapters(nil, tfp, instruments, nil)
	buildTerraformStateAdapters(nil, nil, instruments, nil)
	if _, ok := tfp.GitReadiness.(pgtfstate.TerraformStateGitReadinessChecker); !ok {
		t.Fatalf("expected pgtfstate.TerraformStateGitReadinessChecker, got %T", tfp.GitReadiness)
	}
	if tfp.BackendFacts == nil {
		t.Fatal("expected non-nil tfstate BackendFacts")
	}

	sap := &derivedsecalert.Planner{}
	buildSecurityAlertAdapters(nil, sap, tracer, instruments, nil)
	buildSecurityAlertAdapters(nil, nil, tracer, instruments, nil)
	if sap.WorkPlanner.ShardScopes == nil {
		t.Fatal("expected non-nil securityalert ShardScopes")
	}

	sip := &derivedscanner.Planner{}
	buildScannerImageAdapters(nil, sip)
	buildScannerImageAdapters(nil, nil)
	if sip.Store == nil {
		t.Fatal("expected non-nil scannerimage Store")
	}
}

func TestBuildDomainAdaptersPreservesWorkflowCoordinatorCaller(t *testing.T) {
	t.Parallel()

	tfp := &derivedtfstate.Planner{}
	buildTerraformStateAdapters(nil, tfp, nil, nil)
	overlay, ok := tfp.BackendFacts.(clouddrift.TerraformDriftOverlay)
	if !ok {
		t.Fatalf("tfp.BackendFacts type = %T, want clouddrift.TerraformDriftOverlay", tfp.BackendFacts)
	}
	if overlay.DB == nil {
		t.Fatal("expected non-nil TerraformDriftOverlay.DB")
	}
	if overlay.Caller != pgtfstate.TerraformBackendCallerWorkflowCoordinator {
		t.Fatalf("overlay.Caller = %q, want %q", overlay.Caller, pgtfstate.TerraformBackendCallerWorkflowCoordinator)
	}
}

func TestBuildVulnerabilityAndTerraformAdaptersWireLeafStores(t *testing.T) {
	t.Parallel()

	vp := &derivedvuln.Planner{}
	buildVulnerabilityAdapters(nil, vp)
	if _, ok := vp.OwnedPackageTargetReader.(ownedpackage.Store); !ok {
		t.Fatalf("OwnedPackageTargetReader = %T, want ownedpackage.Store", vp.OwnedPackageTargetReader)
	}
	if _, ok := vp.OSPackageAdvisoryTargetReader.(supplyadvisory.Store); !ok {
		t.Fatalf("OSPackageAdvisoryTargetReader = %T, want supplyadvisory.Store", vp.OSPackageAdvisoryTargetReader)
	}
	if _, ok := vp.SBOMComponentAdvisoryTargetReader.(supplyadvisory.Store); !ok {
		t.Fatalf("SBOMComponentAdvisoryTargetReader = %T, want supplyadvisory.Store", vp.SBOMComponentAdvisoryTargetReader)
	}
	if _, ok := vp.FindingCVEIDReader.(supplyimpact.WinnersReader); !ok {
		t.Fatalf("FindingCVEIDReader = %T, want supplyimpact.WinnersReader", vp.FindingCVEIDReader)
	}
	if _, ok := vp.OSVDeltaOwnedNameResolver.(osvDeltaOwnedNameResolver); !ok {
		t.Fatalf("OSVDeltaOwnedNameResolver = %T, want osvDeltaOwnedNameResolver", vp.OSVDeltaOwnedNameResolver)
	}
	if _, ok := vp.SlotProgressAdvancer.(*workflowcontrol.WorkflowControlStore); !ok {
		t.Fatalf("SlotProgressAdvancer = %T, want *workflowcontrol.WorkflowControlStore", vp.SlotProgressAdvancer)
	}

	tfp := &derivedtfstate.Planner{}
	buildTerraformStateAdapters(nil, tfp, nil, nil)
	checker, ok := tfp.GitReadiness.(pgtfstate.TerraformStateGitReadinessChecker)
	if !ok {
		t.Fatalf("GitReadiness = %T, want pgtfstate.TerraformStateGitReadinessChecker", tfp.GitReadiness)
	}
	if _, ok := checker.DB.(statusstore.SQLQueryer); !ok {
		t.Fatalf("GitReadiness.DB = %T, want statusstore.SQLQueryer", checker.DB)
	}
}
