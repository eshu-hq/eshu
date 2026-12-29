// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	clicomponent "github.com/eshu-hq/eshu/go/internal/cli/component"
	"github.com/eshu-hq/eshu/go/internal/workflow/component"
)

func TestComponentInspectPrintsManifestIdentity(t *testing.T) {
	t.Parallel()

	manifestPath := writeComponentCommandManifest(t)
	out := &bytes.Buffer{}
	cmd := &cobra.Command{}
	cmd.SetOut(out)

	if err := runComponentInspect(cmd, []string{manifestPath}); err != nil {
		t.Fatalf("runComponentInspect() error = %v, want nil", err)
	}
	output := out.String()
	for _, want := range []string{"dev.eshu.collector.aws", "AWS cloud scanner", "0.1.0"} {
		if !strings.Contains(output, want) {
			t.Fatalf("inspect output missing %q: %s", want, output)
		}
	}
}

func TestComponentInstallAndList(t *testing.T) {
	t.Parallel()

	manifestPath := writeComponentCommandManifest(t)
	home := t.TempDir()
	installOut := &bytes.Buffer{}
	installCmd := newComponentTestCommand(installOut)
	installCmd.Flags().String(componentHomeFlag, home, "")
	installCmd.Flags().String(componentTrustModeFlag, "allowlist", "")
	installCmd.Flags().StringSlice(componentAllowIDFlag, []string{"dev.eshu.collector.aws"}, "")
	installCmd.Flags().StringSlice(componentAllowPublisherFlag, []string{"eshu-hq"}, "")

	if err := runComponentInstall(installCmd, []string{manifestPath}); err != nil {
		t.Fatalf("runComponentInstall() error = %v, want nil", err)
	}
	if !strings.Contains(installOut.String(), "installed dev.eshu.collector.aws@0.1.0") {
		t.Fatalf("install output = %q, want installed line", installOut.String())
	}

	listOut := &bytes.Buffer{}
	listCmd := newComponentTestCommand(listOut)
	listCmd.Flags().String(componentHomeFlag, home, "")
	if err := runComponentList(listCmd, nil); err != nil {
		t.Fatalf("runComponentList() error = %v, want nil", err)
	}
	if !strings.Contains(listOut.String(), "dev.eshu.collector.aws") {
		t.Fatalf("list output = %q, want installed component", listOut.String())
	}
}

func TestComponentEnableRejectsMissingInstall(t *testing.T) {
	t.Parallel()

	out := &bytes.Buffer{}
	cmd := newComponentTestCommand(out)
	cmd.Flags().String(componentHomeFlag, t.TempDir(), "")
	cmd.Flags().String(clicomponent.InstanceFlag, "prod-aws", "")
	cmd.Flags().String(componentModeFlag, "scheduled", "")
	cmd.Flags().Bool(componentClaimsFlag, false, "")
	cmd.Flags().String(componentConfigFlag, "", "")

	err := runComponentEnable(cmd, []string{"dev.eshu.collector.aws"})
	if err == nil {
		t.Fatal("runComponentEnable() error = nil, want missing install error")
	}
	if !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("runComponentEnable() error = %v, want not installed error", err)
	}
}

func TestComponentVerifyStrictUsesCosignProvenanceFlags(t *testing.T) {
	manifestPath := writeComponentCommandManifest(t)
	cosignPath, logPath := writeComponentCommandFakeCosign(t)
	out := &bytes.Buffer{}
	cmd := newComponentTestCommand(out)
	cmd.Flags().String(componentTrustModeFlag, component.TrustModeStrict, "")
	cmd.Flags().StringSlice(componentAllowIDFlag, []string{"dev.eshu.collector.aws"}, "")
	cmd.Flags().StringSlice(componentAllowPublisherFlag, []string{"eshu-hq"}, "")
	cmd.Flags().String(componentCosignBinaryFlag, cosignPath, "")
	cmd.Flags().String(
		componentProvenanceIdentityFlag,
		"https://github.com/eshu-hq/eshu/.github/workflows/release.yml@refs/tags/v0.1.0",
		"",
	)
	cmd.Flags().String(componentProvenanceIssuerFlag, "https://token.actions.githubusercontent.com", "")

	if err := runComponentVerify(cmd, []string{manifestPath}); err != nil {
		t.Fatalf("runComponentVerify() error = %v, want nil", err)
	}
	if !strings.Contains(out.String(), "with strict policy") {
		t.Fatalf("verify output = %q, want strict policy", out.String())
	}
	logBytes, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("os.ReadFile() error = %v, want nil", err)
	}
	log := string(logBytes)
	for _, want := range []string{
		"verify ",
		"verify-attestation ",
		"--certificate-identity https://github.com/eshu-hq/eshu/.github/workflows/release.yml@refs/tags/v0.1.0",
		"--certificate-oidc-issuer https://token.actions.githubusercontent.com",
	} {
		if !strings.Contains(log, want) {
			t.Fatalf("cosign args missing %q:\n%s", want, log)
		}
	}
}

func writeComponentCommandManifest(t *testing.T) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "component.yaml")
	body := `apiVersion: eshu.dev/v1alpha1
kind: ComponentPackage
metadata:
  id: dev.eshu.collector.aws
  name: AWS cloud scanner
  publisher: eshu-hq
  version: 0.1.0
spec:
  compatibleCore: ">=0.0.5 <0.1.0"
  componentType: collector
  runtime:
    sdkProtocol: collector-sdk/v1alpha1
    adapter: oci
  collectorKinds:
    - aws
  artifacts:
    - platform: linux/amd64
      image: ghcr.io/eshu-hq/components/aws-collector@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
  emittedFacts:
    - kind: dev.eshu.aws.cloud_resource
      schemaVersions:
        - 1.0.0
      sourceConfidence:
        - reported
  consumerContracts:
    reducer:
      phases:
        - cloud_resource_uid:canonical_nodes_committed
  telemetry:
    metricsPrefix: eshu_dp_aws_
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("os.WriteFile() error = %v, want nil", err)
	}
	return path
}

func newComponentTestCommand(out *bytes.Buffer) *cobra.Command {
	cmd := &cobra.Command{}
	cmd.SetOut(out)
	return cmd
}

func writeComponentCommandFakeCosign(t *testing.T) (string, string) {
	t.Helper()

	dir := t.TempDir()
	logPath := filepath.Join(dir, "cosign-args.log")
	cosignPath := filepath.Join(dir, "cosign")
	body := `#!/bin/sh
printf '%s\n' "$*" >> "$COSIGN_ARGS_LOG"
printf '%s\n' '[]'
`
	if err := os.WriteFile(cosignPath, []byte(body), 0o700); err != nil {
		t.Fatalf("os.WriteFile() error = %v, want nil", err)
	}
	t.Setenv("COSIGN_ARGS_LOG", logPath)
	return cosignPath, logPath
}

func TestComponentExportInstancesFailsClosedOnUnsetStaticEnv(t *testing.T) {
	var out, errBuf bytes.Buffer
	cmd := newComponentExportInstancesCmd()
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"--static-instances-env", "ESHU_TEST_UNSET_EXPORT_INSTANCES_ENV"})
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), `static instances environment variable "ESHU_TEST_UNSET_EXPORT_INSTANCES_ENV" is not set`) {
		t.Fatalf("Execute(unset static env) error = %v, want unset env error", err)
	}

	t.Setenv("ESHU_TEST_SET_EXPORT_INSTANCES_ENV", `[{"instance_id":"git-1","collector_kind":"git","mode":"scheduled","enabled":true,"claims_enabled":true,"configuration":{"source":"test"}}]`)
	out.Reset()
	errBuf.Reset()
	cmdOK := newComponentExportInstancesCmd()
	cmdOK.SetOut(&out)
	cmdOK.SetErr(&errBuf)
	cmdOK.SetArgs([]string{"--component-home", t.TempDir(), "--static-instances-env", "ESHU_TEST_SET_EXPORT_INSTANCES_ENV"})
	if err := cmdOK.Execute(); err != nil {
		t.Fatalf("Execute(set static env) error = %v", err)
	}
	if !strings.Contains(out.String(), `"instance_id":"git-1"`) {
		t.Fatalf("stdout = %q, want exported git-1 instance", out.String())
	}
}
