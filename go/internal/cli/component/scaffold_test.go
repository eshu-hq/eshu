// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package component

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/mod/modfile"
	"gopkg.in/yaml.v3"

	componentcore "github.com/eshu-hq/eshu/go/internal/workflow/component"
)

// collectorSDKModulePath is the SDK module every collector scaffold requires.
const collectorSDKModulePath = "github.com/eshu-hq/eshu-sdk/collector"

// referenceCollectorTemplateDir is the checked-in collector template whose
// go.mod and manifest.yaml carry the SDK pin and core floor the public docs
// (docs/public/extend/index.md, community-extension-authoring.md) tell new
// authors to use.
var referenceCollectorTemplateDir = filepath.Join("..", "..", "..", "..", "templates", "collector")

// TestCollectorScaffoldPinsMatchReferenceTemplate writes a real scaffold and
// asserts its collector SDK pin and spec.compatibleCore range equal the
// checked-in reference template, so `eshu component init collector` cannot
// hand a new author a pin older than the one the docs document.
func TestCollectorScaffoldPinsMatchReferenceTemplate(t *testing.T) {
	t.Parallel()

	spec, err := newCollectorSpec(
		"dev.example.collector.demo",
		"example",
		"dev.example.demo_observation",
		filepath.Join(t.TempDir(), "demo-component"),
	)
	if err != nil {
		t.Fatalf("newCollectorSpec() error = %v, want nil", err)
	}
	if err := writeComponentInitCollectorScaffold(spec); err != nil {
		t.Fatalf("writeComponentInitCollectorScaffold() error = %v, want nil", err)
	}

	wantMod := parseGoMod(t, filepath.Join(referenceCollectorTemplateDir, "go.mod"))
	gotMod := parseGoMod(t, filepath.Join(spec.OutputDir, "go.mod"))
	wantPin := requiredModuleVersion(t, wantMod, collectorSDKModulePath)
	gotPin := requiredModuleVersion(t, gotMod, collectorSDKModulePath)
	if gotPin != wantPin {
		t.Fatalf("scaffold go.mod pins %s %s, want %s (templates/collector/go.mod)", collectorSDKModulePath, gotPin, wantPin)
	}
	// The pinned SDK declares a minimum Go version; a lower scaffold directive
	// makes `go mod tidy` rewrite go.mod or, under GOTOOLCHAIN=local, fail.
	if gotGo, wantGo := goDirective(gotMod), goDirective(wantMod); gotGo == "" || gotGo != wantGo {
		t.Fatalf("scaffold go.mod go directive = %q, want %q (templates/collector/go.mod)", gotGo, wantGo)
	}

	wantCore := manifestCompatibleCore(t, filepath.Join(referenceCollectorTemplateDir, "manifest.yaml"))
	gotCore := manifestCompatibleCore(t, filepath.Join(spec.OutputDir, "manifest.yaml"))
	if gotCore != wantCore {
		t.Fatalf("scaffold spec.compatibleCore = %q, want %q (templates/collector/manifest.yaml)", gotCore, wantCore)
	}
}

// parseGoMod reads and parses a go.mod file, failing the test on error.
func parseGoMod(t *testing.T, path string) *modfile.File {
	t.Helper()

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	parsed, err := modfile.Parse(path, raw, nil)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	return parsed
}

// goDirective returns the go directive version of a parsed go.mod, or "" when
// the file declares none.
func goDirective(parsed *modfile.File) string {
	if parsed.Go == nil {
		return ""
	}
	return parsed.Go.Version
}

// requiredModuleVersion returns the version a parsed go.mod requires for
// modulePath, failing the test when the module is absent.
func requiredModuleVersion(t *testing.T, parsed *modfile.File, modulePath string) string {
	t.Helper()

	for _, req := range parsed.Require {
		if req.Mod.Path == modulePath {
			return req.Mod.Version
		}
	}
	t.Fatalf("go.mod does not require %s", modulePath)
	return ""
}

// manifestCompatibleCore returns spec.compatibleCore from a component
// manifest, failing the test when the field is empty.
func manifestCompatibleCore(t *testing.T, path string) string {
	t.Helper()

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var manifest struct {
		Spec struct {
			CompatibleCore string `yaml:"compatibleCore"`
		} `yaml:"spec"`
	}
	if err := yaml.Unmarshal(raw, &manifest); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	if manifest.Spec.CompatibleCore == "" {
		t.Fatalf("%s has no spec.compatibleCore", path)
	}
	return manifest.Spec.CompatibleCore
}

// TestNewCollectorSpecDerivesTemplateValues pins the derivation every
// scaffold template renders from. The expected values mirror the assertions
// the end-to-end `component init collector` test in go/cmd/eshu makes
// against the generated files, so a drift here fails before a scaffold is
// ever written.
func TestNewCollectorSpecDerivesTemplateValues(t *testing.T) {
	t.Parallel()

	spec, err := newCollectorSpec(
		"dev.example.collector.demo",
		"example",
		"dev.example.demo_observation",
		"/tmp/never-created/demo-component",
	)
	if err != nil {
		t.Fatalf("newCollectorSpec() error = %v, want nil", err)
	}
	for field, got := range map[string]struct {
		got  string
		want string
	}{
		"CollectorKind":   {spec.CollectorKind, "demo"},
		"PackageName":     {spec.PackageName, "democollector"},
		"ModulePath":      {spec.ModulePath, "example.com/dev-example-collector-demo"},
		"MetricsPrefix":   {spec.MetricsPrefix, "eshu_dp_dev_example_demo_observation_"},
		"ConsumerPhase":   {spec.ConsumerPhase, "dev_example_demo_observation:provenance_recorded"},
		"FactConstSuffix": {spec.FactConstSuffix, "DemoObservation"},
		"Name":            {spec.Name, "Demo Observation collector extension"},
	} {
		if got.got != got.want {
			t.Fatalf("%s = %q, want %q", field, got.got, got.want)
		}
	}
	if !strings.HasSuffix(spec.OutputDir, "demo-component") {
		t.Fatalf("OutputDir = %q, want absolute path ending in demo-component", spec.OutputDir)
	}
	if !strings.HasPrefix(spec.ImageRef, "ghcr.io/example/dev-example-collector-demo@sha256:") {
		t.Fatalf("ImageRef = %q, want placeholder-digest ghcr ref", spec.ImageRef)
	}
}

func TestNewCollectorSpecRejectsBadInputs(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		id        string
		publisher string
		factKind  string
		wantIn    string
	}{
		{name: "missing id", id: "", publisher: "example", factKind: "dev.example.demo", wantIn: "--id is required"},
		{name: "unsafe id", id: "Dev.Example/collector", publisher: "example", factKind: "dev.example.demo", wantIn: "must use lowercase"},
		{name: "missing publisher", id: "dev.example.collector.demo", publisher: "", factKind: "dev.example.demo", wantIn: "--publisher is required"},
		{name: "non-namespaced fact kind", id: "dev.example.collector.demo", publisher: "example", factKind: "demo_observation", wantIn: "must be namespaced"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, err := newCollectorSpec(tc.id, tc.publisher, tc.factKind, "")
			if err == nil {
				t.Fatalf("newCollectorSpec() error = nil, want %q", tc.wantIn)
			}
			if !strings.Contains(err.Error(), tc.wantIn) {
				t.Fatalf("error = %q, want it to contain %q", err, tc.wantIn)
			}
			if code := componentcore.ErrorCodeOf(err); code != componentcore.ErrorCodeInvalidInput {
				t.Fatalf("error code = %q, want %q", code, componentcore.ErrorCodeInvalidInput)
			}
		})
	}
}
