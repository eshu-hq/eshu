// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package entrypoints

import (
	"encoding/json"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func TestGenerateClaimedCollectorEntrypoint(t *testing.T) {
	manifest := Manifest{
		SchemaVersion:  1,
		CommandDir:     "go/cmd/collector-pagerduty",
		RuntimeName:    "collector-pagerduty",
		BinaryName:     "eshu-collector-pagerduty",
		CollectorLabel: "pagerduty collector",
		GoName:         "PagerDuty",
		Env: EnvSpec{
			CollectorInstances: "ESHU_COLLECTOR_INSTANCES_JSON",
			InstanceID:         "ESHU_PAGERDUTY_COLLECTOR_INSTANCE_ID",
			PollInterval:       "ESHU_PAGERDUTY_POLL_INTERVAL",
			ClaimLeaseTTL:      "ESHU_PAGERDUTY_CLAIM_LEASE_TTL",
			HeartbeatInterval:  "ESHU_PAGERDUTY_HEARTBEAT_INTERVAL",
			OwnerID:            "ESHU_PAGERDUTY_COLLECTOR_OWNER_ID",
			OwnerIDConstName:   "envOwnerID",
		},
		StoreName:            "collector_pagerduty",
		ClaimIDPrefix:        "pagerduty-claim",
		CollectorKindExpr:    "scope.CollectorPagerDuty",
		MaxAttemptsExpr:      "workflow.DefaultClaimMaxAttempts()",
		ScopeKind:            "incident",
		AuthMode:             "token_env",
		TargetListField:      "targets",
		TargetIdentityFields: []string{"account_id", "service_ids"},
		TargetAuthFields:     []string{"token_env"},
		Source: SourceSpec{
			ImportPath:        "github.com/eshu-hq/eshu/go/internal/collector/pagerduty",
			PackageName:       "pagerduty",
			ConfigType:        "pagerduty.SourceConfig",
			Constructor:       "pagerduty.NewClaimedSource",
			ConfigLoader:      "loadPagerDutySourceConfig",
			ConfigAttacher:    "attachPagerDutyRuntimeSignals",
			RuntimeConfigType: "pagerDutyRuntimeConfiguration",
		},
	}

	files, err := Generate(manifest)
	if err != nil {
		t.Fatalf("Generate() error = %v, want nil", err)
	}
	if got, want := generatedFileNames(files), []string{"config.go", "main.go", "service.go"}; !sameStrings(got, want) {
		t.Fatalf("generated file names = %#v, want %#v", got, want)
	}

	mainFile := generatedFile(t, files, "main.go")
	for _, want := range []string{
		`const runtimeName = "collector-pagerduty"`,
		`buildinfo.PrintVersionFlag(os.Args[1:], os.Stdout, "eshu-collector-pagerduty")`,
		`launchModeCassette    launchMode = "cassette"`,
		`opts, err := parseArgs(os.Args[1:])`,
		`if err := run(context.Background(), opts); err != nil {`,
		`runner, err = buildCassetteService(storeDB, opts.cassetteFile, tracer, instruments, logger)`,
		`app.NewHostedWithStatusServer(`,
		`StoreName:   "collector_pagerduty",`,
		`"github.com/eshu-hq/eshu/go/internal/contract/invariant"`,
		`statusstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"`,
		`statusstore.NewInstrumentedStatusStore(statusstore.SQLQueryer{DB: db}, instruments),`,
		`invariant.SetViolationReporter(telemetry.InvariantReporter(instruments))`,
		`// Managed collector entrypoint. Update go/internal/collector/entrypoints/collector_entrypoints.yaml, then rerun scripts/generate-collector-entrypoints.sh.`,
	} {
		if !strings.Contains(mainFile, want) {
			t.Fatalf("generated main.go missing %q:\n%s", want, mainFile)
		}
	}

	configFile := generatedFile(t, files, "config.go")
	assertImportedPackages(t, "config.go", configFile,
		manifest.Source.ImportPath,
		"github.com/eshu-hq/eshu/go/internal/scope",
	)
	for _, want := range []string{
		`envCollectorInstanceID = "ESHU_PAGERDUTY_COLLECTOR_INSTANCE_ID"`,
		`sourceConfig, err := loadPagerDutySourceConfig(instance, getenv)`,
		`if heartbeatInterval >= claimLeaseTTL {`,
		`return "collector-pagerduty"`,
		`func selectPagerDutyInstance(`,
		`SourceBackpressure workflow.SourceBackpressureConfig`,
		`sourceBackpressure, err := collector.LoadSourceBackpressureConfig(getenv)`,
		`SourceBackpressure: sourceBackpressure,`,
	} {
		if !strings.Contains(configFile, want) {
			t.Fatalf("generated config.go missing %q:\n%s", want, configFile)
		}
	}

	serviceFile := generatedFile(t, files, "service.go")
	assertImportedPackages(t, "service.go", serviceFile,
		manifest.Source.ImportPath,
		"github.com/eshu-hq/eshu/go/internal/scope",
		"github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion",
	)
	for _, want := range []string{
		`"github.com/eshu-hq/eshu/go/internal/replay/cassette"`,
		`func buildCassetteService(`,
		`src, err := cassette.NewSource(cassettePath)`,
		`committer := pgingestion.NewIngestionStore(database)`,
		`committer.ClaimPlane = &pgingestion.ClaimPlaneFence{Pinner: claimStore.Pinner, Tracer: tracer, Instruments: instruments}`,
		`PollInterval: 24 * time.Hour,`,
		`attachPagerDutyRuntimeSignals(&config.Source, tracer, instruments)`,
		`func attachPagerDutyRuntimeSignals(config *pagerduty.SourceConfig, tracer trace.Tracer, instruments *telemetry.Instruments) {`,
		`source, err := pagerduty.NewClaimedSource(config.Source)`,
		`CollectorKind:       scope.CollectorPagerDuty,`,
		`MaxAttempts:         workflow.DefaultClaimMaxAttempts(),`,
		`return "pagerduty-claim-" + hex.EncodeToString(raw[:])`,
		`SourceBackpressure:  sourceBackpressure,`,
		// The claim-grant leg's control store carries the process instruments so its
		// latch transitions reach eshu_dp_workflow_claim_pacing_* when source
		// backpressure is enabled (#10882). Like every pin in this list these are
		// substring checks on the rendered text; the generated source is not
		// compiled or run here.
		`workflowcontrol "github.com/eshu-hq/eshu/go/internal/storage/postgres/workflow/control"`,
		`controlStore := workflowcontrol.NewWorkflowControlStore(database)`,
		`controlStore.Instruments = instruments`,
		`Postgres:    controlStore,`,
		`claimStore.Store.(collector.SourceBackpressureChecker)`,
		`refusing startup rather than claiming unpaced`,
	} {
		if !strings.Contains(serviceFile, want) {
			t.Fatalf("generated service.go missing %q:\n%s", want, serviceFile)
		}
	}
	// Both runtime paths hand the shared ingestion committer the process
	// instruments, so the generation outcome counter (#10020) records for every
	// generated collector. A path that drops the field records nothing.
	if got, want := strings.Count(serviceFile, "committer.Instruments = instruments"), 2; got != want {
		t.Fatalf("generated service.go sets committer.Instruments %d times, want %d (cassette and claimed paths):\n%s", got, want, serviceFile)
	}
}

func TestGeneratedClaimedCollectorEntrypointCompiles(t *testing.T) {
	manifest := Manifest{
		SchemaVersion:  1,
		CommandDir:     "go/cmd/collector-compilecheck",
		RuntimeName:    "collector-compilecheck",
		BinaryName:     "eshu-collector-compilecheck",
		CollectorLabel: "compilecheck collector",
		GoName:         "CompileCheck",
		Env: EnvSpec{
			CollectorInstances: "ESHU_COLLECTOR_INSTANCES_JSON",
			InstanceID:         "ESHU_COMPILECHECK_COLLECTOR_INSTANCE_ID",
			PollInterval:       "ESHU_COMPILECHECK_POLL_INTERVAL",
			ClaimLeaseTTL:      "ESHU_COMPILECHECK_CLAIM_LEASE_TTL",
			HeartbeatInterval:  "ESHU_COMPILECHECK_HEARTBEAT_INTERVAL",
			OwnerID:            "ESHU_COMPILECHECK_COLLECTOR_OWNER_ID",
			OwnerIDConstName:   "envOwnerID",
		},
		StoreName:            "collector_compilecheck",
		ClaimIDPrefix:        "compilecheck-claim",
		CollectorKindExpr:    "scope.CollectorPagerDuty",
		MaxAttemptsExpr:      "workflow.DefaultClaimMaxAttempts()",
		ScopeKind:            "incident",
		AuthMode:             "token_env",
		TargetListField:      "targets",
		TargetIdentityFields: []string{"account_id"},
		TargetAuthFields:     []string{"token_env"},
		Source: SourceSpec{
			ImportPath:        "github.com/eshu-hq/eshu/go/internal/collector/entrypoints/compilecheckstub",
			PackageName:       "compilecheckstub",
			ConfigType:        "compilecheckstub.SourceConfig",
			Constructor:       "compilecheckstub.NewClaimedSource",
			ConfigLoader:      "compilecheckstub.LoadSourceConfig",
			ConfigAttacher:    "attachCompileCheckRuntimeSignals",
			RuntimeConfigType: "compileCheckRuntimeConfiguration",
		},
	}

	files, err := Generate(manifest)
	if err != nil {
		t.Fatalf("Generate() error = %v, want nil", err)
	}

	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	entrypointsDir := filepath.Dir(thisFile)
	goRoot := filepath.Dir(filepath.Dir(filepath.Dir(entrypointsDir)))

	tmpDir := t.TempDir()
	replace := make(map[string]string, len(files)+1)
	for _, f := range files {
		diskPath := filepath.Join(tmpDir, f.Name)
		if err := os.WriteFile(diskPath, f.Contents, 0o600); err != nil {
			t.Fatalf("write generated %s: %v", f.Name, err)
		}
		virtualPath := filepath.Join(entrypointsDir, "compilecheckmain", f.Name)
		replace[virtualPath] = diskPath
	}

	const stubSource = `package compilecheckstub

import (
	"context"

	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

type SourceConfig struct {
	Tracer      trace.Tracer
	Instruments *telemetry.Instruments
}

type stubSource struct{}

func (stubSource) NextClaimed(context.Context, workflow.WorkItem) (collector.CollectedGeneration, bool, error) {
	return collector.CollectedGeneration{}, false, nil
}

func LoadSourceConfig(workflow.DesiredCollectorInstance, func(string) string) (SourceConfig, error) {
	return SourceConfig{}, nil
}

func NewClaimedSource(SourceConfig) (collector.ClaimedSource, error) {
	return stubSource{}, nil
}
`
	stubDiskPath := filepath.Join(tmpDir, "stub.go")
	if err := os.WriteFile(stubDiskPath, []byte(stubSource), 0o600); err != nil {
		t.Fatalf("write stub source: %v", err)
	}
	replace[filepath.Join(entrypointsDir, "compilecheckstub", "stub.go")] = stubDiskPath

	overlayPayload, err := json.Marshal(struct {
		Replace map[string]string `json:"Replace"`
	}{Replace: replace})
	if err != nil {
		t.Fatalf("marshal overlay: %v", err)
	}
	overlayPath := filepath.Join(tmpDir, "overlay.json")
	if err := os.WriteFile(overlayPath, overlayPayload, 0o600); err != nil {
		t.Fatalf("write overlay: %v", err)
	}

	outBin := filepath.Join(tmpDir, "collector-compilecheck")
	cmd := exec.Command("go", "build", "-overlay", overlayPath, "-o", outBin, "./internal/collector/entrypoints/compilecheckmain")
	cmd.Dir = goRoot
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generated collector entrypoint failed to compile: %v\n%s", err, string(output))
	}
}

func TestGenerateRejectsIncompleteManifest(t *testing.T) {
	_, err := Generate(Manifest{SchemaVersion: 1, RuntimeName: "collector-empty"})
	if err == nil {
		t.Fatal("Generate() error = nil, want manifest validation error")
	}
	if got := err.Error(); !strings.Contains(got, "binary_name") || !strings.Contains(got, "source.import_path") {
		t.Fatalf("Generate() error = %q, want missing field names", got)
	}
}

func generatedFile(t *testing.T, files []GeneratedFile, name string) string {
	t.Helper()
	for _, file := range files {
		if file.Name == name {
			return string(file.Contents)
		}
	}
	t.Fatalf("generated file %s not found in %#v", name, generatedFileNames(files))
	return ""
}

func generatedFileNames(files []GeneratedFile) []string {
	names := make([]string, 0, len(files))
	for _, file := range files {
		names = append(names, file.Name)
	}
	return names
}

func assertImportedPackages(t *testing.T, name, src string, wantPaths ...string) {
	t.Helper()
	parsed, err := parser.ParseFile(token.NewFileSet(), name, src, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("parse imports of %s: %v\n%s", name, err, src)
	}
	imported := make(map[string]bool, len(parsed.Imports))
	for _, imp := range parsed.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			t.Fatalf("unquote import %s in %s: %v", imp.Path.Value, name, err)
		}
		imported[path] = true
	}
	for _, want := range wantPaths {
		if !imported[want] {
			t.Fatalf("generated %s missing import %q (imported: %v):\n%s", name, want, imported, src)
		}
	}
}

func sameStrings(got []string, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}
