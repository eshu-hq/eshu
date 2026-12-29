// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package component

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	componentcore "github.com/eshu-hq/eshu/go/internal/workflow/component"
	"github.com/eshu-hq/eshu/go/internal/workflow/component/activation"
)

func writeExportTestManifest(t *testing.T, dir, id, kind string) string {
	t.Helper()
	manifest := strings.Join([]string{
		"apiVersion: eshu.dev/v1alpha1",
		"kind: ComponentPackage",
		"metadata:",
		"  id: " + id,
		"  name: Test Collector",
		"  publisher: eshu-hq",
		"  version: 0.1.0",
		"spec:",
		"  compatibleCore: \">=0.0.5 <0.2.0\"",
		"  componentType: collector",
		"  collectorKinds:",
		"    - " + kind,
		"  runtime:",
		"    sdkProtocol: collector-sdk/v1alpha1",
		"    adapter: process",
		"  artifacts:",
		"    - platform: linux/amd64",
		"      image: ghcr.io/eshu-hq/components/test-collector@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		"  emittedFacts:",
		"    - kind: extension." + kind + ".sample",
		"      schemaVersions:",
		"        - 1.0.0",
		"      sourceConfidence:",
		"        - reported",
		"  consumerContracts:",
		"    reducer:",
		"      phases:",
		"        - extension_facts_committed",
		"  telemetry:",
		"    metricsPrefix: eshu_dp_test_",
		"",
	}, "\n")
	path := filepath.Join(dir, "manifest.yaml")
	if err := os.WriteFile(path, []byte(manifest), 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	return path
}

func TestRunExportInstancesMergesStaticAndActivations(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	policy := componentcore.Policy{
		Mode:              componentcore.TrustModeAllowlist,
		AllowedIDs:        []string{"dev.eshu.examples.aws-test", "dev.eshu.examples.jira-test"},
		AllowedPublishers: []string{"eshu-hq"},
		CoreVersion:       "dev",
	}

	// Install AWS component (carries component_config) + Jira component (omits component_config).
	awsManifest := writeExportTestManifest(t, t.TempDir(), "dev.eshu.examples.aws-test", "aws")
	jiraManifest := writeExportTestManifest(t, t.TempDir(), "dev.eshu.examples.jira-test", "jira")
	var out bytes.Buffer
	if err := RunInstall(&out, false, false, home, policy, awsManifest); err != nil {
		t.Fatalf("RunInstall(aws) error = %v", err)
	}
	if err := RunInstall(&out, false, false, home, policy, jiraManifest); err != nil {
		t.Fatalf("RunInstall(jira) error = %v", err)
	}

	cfgDir := t.TempDir()
	awsCfgPath := filepath.Join(cfgDir, "aws-cx-1.yaml")
	awsCfg := strings.Join([]string{
		"scan_interval: 12h",
		"host:",
		"  sourceSystem: aws",
		"  scope:",
		"    id: aws:123456789012:us-east-1",
		"    kind: aws_account_region",
		"config:",
		"  target_scopes:",
		"    - aws:123456789012:us-east-1",
		"",
	}, "\n")
	if err := os.WriteFile(awsCfgPath, []byte(awsCfg), 0o600); err != nil {
		t.Fatalf("write aws activation config: %v", err)
	}
	jiraCfgPath := filepath.Join(cfgDir, "jira-cx-1.yaml")
	jiraCfg := strings.Join([]string{
		"host:",
		"  sourceSystem: jira",
		"  scope:",
		"    id: jira:site-1",
		"    kind: jira_site",
		"config:",
		"  jql: project = OPS",
		"",
	}, "\n")
	if err := os.WriteFile(jiraCfgPath, []byte(jiraCfg), 0o600); err != nil {
		t.Fatalf("write jira activation config: %v", err)
	}

	if err := RunEnable(&out, false, false, home, "dev.eshu.examples.aws-test", componentcore.Activation{
		InstanceID:    "aws-cx-1",
		Mode:          "scheduled",
		ClaimsEnabled: true,
		ConfigPath:    awsCfgPath,
	}); err != nil {
		t.Fatalf("RunEnable(aws) error = %v", err)
	}
	if err := RunEnable(&out, false, false, home, "dev.eshu.examples.jira-test", componentcore.Activation{
		InstanceID:    "jira-cx-1",
		Mode:          "scheduled",
		ClaimsEnabled: true,
		ConfigPath:    jiraCfgPath,
	}); err != nil {
		t.Fatalf("RunEnable(jira) error = %v", err)
	}
	// Disabled-claims activation must not be exported.
	if err := RunEnable(&out, false, false, home, "dev.eshu.examples.jira-test", componentcore.Activation{
		InstanceID:    "jira-cx-dark",
		Mode:          "scheduled",
		ClaimsEnabled: false,
		ConfigPath:    jiraCfgPath,
	}); err != nil {
		t.Fatalf("RunEnable(jira-dark) error = %v", err)
	}

	outFile := filepath.Join(t.TempDir(), "nested", "instances.json")
	staticJSON := `[{"instance_id":"static-git-1","collector_kind":"git","mode":"continuous","enabled":true,"claims_enabled":true,"configuration":{"targets":[{"scope_id":"repo:1"}]}}]`
	var msg bytes.Buffer
	err := RunExportInstances(&msg, ExportInstancesOptions{
		Home:                home,
		Policy:              policy,
		StaticInstancesJSON: staticJSON,
		OutPath:             outFile,
		Platform:            "linux/amd64",
	})
	if err != nil {
		t.Fatalf("RunExportInstances() error = %v", err)
	}

	info, err := os.Stat(outFile)
	if err != nil {
		t.Fatalf("stat exported file: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o644 {
		t.Fatalf("exported file mode = %o, want 0644", got)
	}

	raw, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatalf("read exported file: %v", err)
	}
	var exported []exportedWorkflowInstance
	if err := json.Unmarshal(raw, &exported); err != nil {
		t.Fatalf("unmarshal exported instances: %v", err)
	}
	if len(exported) != 3 {
		t.Fatalf("exported count = %d, want 3 (aws-cx-1, jira-cx-1, static-git-1)", len(exported))
	}

	byID := map[string]exportedWorkflowInstance{}
	for _, item := range exported {
		byID[item.InstanceID] = item
	}

	awsInst := byID["aws-cx-1"]
	parsedAWS, ok, err := activation.ParseConfig(awsInst.Configuration)
	if err != nil || !ok {
		t.Fatalf("ParseConfig(aws-cx-1) = (%+v, %v, %v), want valid activation config", parsedAWS, ok, err)
	}
	wantHandle := componentcore.ActivationConfigHandle("dev.eshu.examples.aws-test", "0.1.0", componentcore.Activation{
		InstanceID: "aws-cx-1",
		ConfigPath: awsCfgPath,
	})
	if parsedAWS.ConfigHandle != wantHandle {
		t.Fatalf("aws ConfigHandle = %q, want %q", parsedAWS.ConfigHandle, wantHandle)
	}
	if len(parsedAWS.ComponentConfig) == 0 || !strings.Contains(string(parsedAWS.ComponentConfig), "target_scopes") {
		t.Fatalf("aws ComponentConfig = %q, want target_scopes carried for webhook/derived routing", string(parsedAWS.ComponentConfig))
	}
	if string(parsedAWS.ScanInterval) != `"12h"` {
		t.Fatalf("aws ScanInterval = %s, want \"12h\"", string(parsedAWS.ScanInterval))
	}

	jiraInst := byID["jira-cx-1"]
	parsedJira, ok, err := activation.ParseConfig(jiraInst.Configuration)
	if err != nil || !ok {
		t.Fatalf("ParseConfig(jira-cx-1) = (%+v, %v, %v), want valid activation config", parsedJira, ok, err)
	}
	if len(parsedJira.ComponentConfig) != 0 {
		t.Fatalf("jira ComponentConfig = %q, want empty for non-derived kind", string(parsedJira.ComponentConfig))
	}

	staticInst := byID["static-git-1"]
	if staticInst.Configuration != `{"targets":[{"scope_id":"repo:1"}]}` {
		t.Fatalf("static configuration = %q, want stringified JSON", staticInst.Configuration)
	}
}

func TestRunExportInstancesRejectsDuplicateID(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	policy := componentcore.Policy{
		Mode:              componentcore.TrustModeAllowlist,
		AllowedIDs:        []string{"dev.eshu.examples.jira-test"},
		AllowedPublishers: []string{"eshu-hq"},
		CoreVersion:       "dev",
	}
	manifest := writeExportTestManifest(t, t.TempDir(), "dev.eshu.examples.jira-test", "jira")
	var out bytes.Buffer
	if err := RunInstall(&out, false, false, home, policy, manifest); err != nil {
		t.Fatalf("RunInstall error = %v", err)
	}
	cfgPath := filepath.Join(t.TempDir(), "dup.yaml")
	if err := os.WriteFile(cfgPath, []byte("host:\n  sourceSystem: jira\n  scope:\n    id: jira:1\n    kind: jira_site\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if err := RunEnable(&out, false, false, home, "dev.eshu.examples.jira-test", componentcore.Activation{
		InstanceID:    "dup-1",
		Mode:          "scheduled",
		ClaimsEnabled: true,
		ConfigPath:    cfgPath,
	}); err != nil {
		t.Fatalf("RunEnable error = %v", err)
	}

	err := RunExportInstances(&out, ExportInstancesOptions{
		Home:                home,
		Policy:              policy,
		StaticInstancesJSON: `[{"instance_id":"dup-1","collector_kind":"jira","mode":"scheduled","enabled":true,"claims_enabled":true}]`,
	})
	if err == nil || !strings.Contains(err.Error(), `duplicate collector instance "dup-1"`) {
		t.Fatalf("RunExportInstances(duplicate) error = %v, want duplicate error", err)
	}
}

func TestRunExportInstancesFailsClosedOnUnverifiedClaimsEnabledComponent(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	installPolicy := componentcore.Policy{
		Mode:              componentcore.TrustModeAllowlist,
		AllowedIDs:        []string{"dev.eshu.examples.jira-unverified"},
		AllowedPublishers: []string{"eshu-hq"},
		CoreVersion:       "dev",
	}
	manifest := writeExportTestManifest(t, t.TempDir(), "dev.eshu.examples.jira-unverified", "jira")
	var out bytes.Buffer
	if err := RunInstall(&out, false, false, home, installPolicy, manifest); err != nil {
		t.Fatalf("RunInstall error = %v", err)
	}
	cfgPath := filepath.Join(t.TempDir(), "jira.yaml")
	if err := os.WriteFile(cfgPath, []byte("host:\n  sourceSystem: jira\n  scope:\n    id: jira:1\n    kind: jira_site\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if err := RunEnable(&out, false, false, home, "dev.eshu.examples.jira-unverified", componentcore.Activation{
		InstanceID:    "jira-1",
		Mode:          "scheduled",
		ClaimsEnabled: true,
		ConfigPath:    cfgPath,
	}); err != nil {
		t.Fatalf("RunEnable error = %v", err)
	}

	// Zero trust policy must fail closed instead of silently dropping the activation.
	if err := RunExportInstances(&out, ExportInstancesOptions{Home: home}); err == nil || !strings.Contains(err.Error(), "failed trust verification") {
		t.Fatalf("zero policy error = %v, want fail-closed trust verification error", err)
	}
	// Disabled policy with allow-id still set must also fail closed.
	disabledPolicy := componentcore.Policy{AllowedIDs: []string{"dev.eshu.examples.jira-unverified"}}
	if err := RunExportInstances(&out, ExportInstancesOptions{Home: home, Policy: disabledPolicy}); err == nil || !strings.Contains(err.Error(), "failed trust verification") {
		t.Fatalf("disabled policy error = %v, want fail-closed trust verification error", err)
	}
}

func TestRunExportInstancesSkipsStaleMissingConfigAndFailsOnMalformedConfig(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	policy := componentcore.Policy{
		Mode:              componentcore.TrustModeAllowlist,
		AllowedIDs:        []string{"dev.eshu.examples.jira-stale"},
		AllowedPublishers: []string{"eshu-hq"},
		CoreVersion:       "dev",
	}
	manifest := writeExportTestManifest(t, t.TempDir(), "dev.eshu.examples.jira-stale", "jira")
	var out bytes.Buffer
	if err := RunInstall(&out, false, false, home, policy, manifest); err != nil {
		t.Fatalf("RunInstall error = %v", err)
	}
	cfgDir := t.TempDir()
	validCfg := filepath.Join(cfgDir, "valid.yaml")
	staleCfg := filepath.Join(cfgDir, "stale.yaml")
	if err := os.WriteFile(validCfg, []byte("host:\n  sourceSystem: jira\n  scope:\n    id: jira:valid\n    kind: jira_site\n"), 0o600); err != nil {
		t.Fatalf("write valid config: %v", err)
	}
	if err := os.WriteFile(staleCfg, []byte("host:\n  sourceSystem: jira\n  scope:\n    id: jira:stale\n    kind: jira_site\n"), 0o600); err != nil {
		t.Fatalf("write stale config: %v", err)
	}
	for _, tc := range []struct {
		id   string
		path string
	}{
		{id: "jira-valid", path: validCfg},
		{id: "jira-stale", path: staleCfg},
	} {
		if err := RunEnable(&out, false, false, home, "dev.eshu.examples.jira-stale", componentcore.Activation{
			InstanceID:    tc.id,
			Mode:          "scheduled",
			ClaimsEnabled: true,
			ConfigPath:    tc.path,
		}); err != nil {
			t.Fatalf("RunEnable(%s) error = %v", tc.id, err)
		}
	}
	if err := os.Remove(staleCfg); err != nil {
		t.Fatalf("remove stale config: %v", err)
	}

	var stdout, stderr bytes.Buffer
	if err := RunExportInstances(&stdout, ExportInstancesOptions{
		Home:      home,
		Policy:    policy,
		ErrWriter: &stderr,
	}); err != nil {
		t.Fatalf("RunExportInstances(stale missing config) error = %v", err)
	}
	if !strings.Contains(stderr.String(), `skipping stale activation "jira-stale"`) {
		t.Fatalf("stderr = %q, want stale activation warning", stderr.String())
	}
	var exported []exportedWorkflowInstance
	if err := json.Unmarshal(stdout.Bytes(), &exported); err != nil {
		t.Fatalf("unmarshal stdout JSON: %v", err)
	}
	if len(exported) != 1 || exported[0].InstanceID != "jira-valid" {
		t.Fatalf("exported = %#v, want only jira-valid", exported)
	}

	// An existing but malformed config file must still fail closed.
	if err := os.WriteFile(staleCfg, []byte(":::not-yaml\n"), 0o600); err != nil {
		t.Fatalf("write malformed config: %v", err)
	}
	if err := RunExportInstances(&stdout, ExportInstancesOptions{Home: home, Policy: policy}); err == nil {
		t.Fatal("RunExportInstances(malformed existing config) succeeded, want error")
	}
}

func TestRunExportInstancesValidatesStaticModeAndConfiguration(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "invalid mode",
			raw:  `[{"instance_id":"git-1","collector_kind":"git","mode":"bogus","enabled":true}]`,
			want: `unsupported mode "bogus"`,
		},
		{
			name: "non-json string config",
			raw:  `[{"instance_id":"git-1","collector_kind":"git","mode":"scheduled","enabled":true,"configuration":"not-json"}]`,
			want: "configuration must be a JSON object",
		},
		{
			name: "array config",
			raw:  `[{"instance_id":"git-1","collector_kind":"git","mode":"scheduled","enabled":true,"configuration":[1,2]}]`,
			want: "configuration must be a JSON object",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			err := RunExportInstances(&out, ExportInstancesOptions{StaticInstancesJSON: tc.raw})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want substring %q", err, tc.want)
			}
		})
	}
}
