// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package component

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func TestRunIndexVerifyAcceptsValidRulePack(t *testing.T) {
	t.Parallel()

	out := &bytes.Buffer{}
	path := writeIndexFixture(t, validRulePackIndexYAML())
	if err := RunIndexVerify(out, false, path); err != nil {
		t.Fatalf("RunIndexVerify() error = %v, want nil", err)
	}
	if !strings.Contains(out.String(), "verified component index with 1 entries") {
		t.Fatalf("RunIndexVerify() output = %q, want verified summary", out.String())
	}
}

func TestRunIndexVerifyRejectsUnsignedRulePack(t *testing.T) {
	t.Parallel()

	assertIndexVerifyIssue(t, strings.Replace(validRulePackIndexYAML(), "sigstore:sha256:b1c2d3e4f5061728394a5b6c7d8e9f00112233445566778899aabbccddeeff00", "sigstore:pending", 1), "missing_provenance_signature")
}

func TestRunIndexVerifyRejectsUngrantedNamespaceRulePack(t *testing.T) {
	t.Parallel()

	assertIndexVerifyIssue(t, strings.Replace(validRulePackIndexYAML(), "dev.example.rulepack.s3-logs", "dev.other.rulepack.s3-logs", 1), "ungranted_namespace")
}

func TestRunIndexVerifyRejectsPublisherNamespaceSpoofRulePack(t *testing.T) {
	t.Parallel()

	body := strings.Replace(validRulePackIndexYAML(), "dev.example.rulepack.s3-logs", "evil.eshu-hq.x", 1)
	body = strings.Replace(body, "publisher: example", "publisher: eshu-hq", 1)
	assertIndexVerifyIssue(t, body, "ungranted_namespace")
}

func TestRunIndexVerifyRejectsRevokedInstallableRulePack(t *testing.T) {
	t.Parallel()

	body := strings.Replace(validRulePackIndexYAML(), "installable: true", "installable: true\n    revocation:\n      revoked: true\n      reason: publisher withdrew the pack", 1)
	assertIndexVerifyIssue(t, body, "revoked_installable")
}

func TestRunIndexVerifyAcceptsPublishedRevokedRulePack(t *testing.T) {
	t.Parallel()

	body := strings.Replace(validRulePackIndexYAML(), "installable: true", "installable: false\n    revocation:\n      revoked: true\n      reason: publisher withdrew the pack", 1)
	body = strings.Replace(body, "policyResult: installable", "policyResult: revoked", 1)

	out := &bytes.Buffer{}
	path := writeIndexFixture(t, body)
	if err := RunIndexVerify(out, false, path); err != nil {
		t.Fatalf("RunIndexVerify() error = %v, output = %q, want nil", err, out.String())
	}
	if !strings.Contains(out.String(), "verified component index with 1 entries") {
		t.Fatalf("RunIndexVerify() output = %q, want verified summary", out.String())
	}
}

func TestRunIndexVerifyRejectsReservedReducer(t *testing.T) {
	t.Parallel()

	assertIndexVerifyIssue(t, strings.Replace(validRulePackIndexYAML(), "componentType: rule-pack", "componentType: reducer", 1), "reserved_component_type")
}

func TestRunIndexVerifyDoesNotTreatMembershipAsTrustGrant(t *testing.T) {
	componentHome := t.TempDir()
	t.Setenv("ESHU_COMPONENT_HOME", componentHome)

	out := &bytes.Buffer{}
	path := writeIndexFixture(t, validRulePackIndexYAML())
	if err := RunIndexVerify(out, true, path); err != nil {
		t.Fatalf("RunIndexVerify() error = %v, want nil", err)
	}

	var payload map[string]any
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("json.Unmarshal(index verify output) error = %v", err)
	}
	topKeys := make([]string, 0, len(payload))
	for k := range payload {
		topKeys = append(topKeys, k)
	}
	sort.Strings(topKeys)
	wantTopKeys := []string{"command", "index_verification", "schema_version", "status"}
	if !reflect.DeepEqual(topKeys, wantTopKeys) {
		t.Fatalf("index verify JSON top-level keys = %v, want exact discovery-only set %v", topKeys, wantTopKeys)
	}
	if got := payload["status"]; got != "verified" {
		t.Fatalf("index verify status = %v, want %q", got, "verified")
	}
	reportMap, ok := payload["index_verification"].(map[string]any)
	if !ok {
		t.Fatalf("index_verification type = %T, want object", payload["index_verification"])
	}
	if valid, _ := reportMap["valid"].(bool); !valid {
		t.Fatalf("index_verification.valid = %v, want true", reportMap["valid"])
	}
	for k := range reportMap {
		if k != "valid" && k != "issues" {
			t.Fatalf("index_verification contains unexpected key %q (must remain discovery-only): %v", k, reportMap)
		}
	}

	entries, err := os.ReadDir(componentHome)
	if err != nil {
		t.Fatalf("os.ReadDir(ESHU_COMPONENT_HOME) error = %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("RunIndexVerify wrote %d entries into ESHU_COMPONENT_HOME, want 0 (discovery-only)", len(entries))
	}
}

func assertIndexVerifyIssue(t *testing.T, body, code string) {
	t.Helper()

	out := &bytes.Buffer{}
	path := writeIndexFixture(t, body)
	err := RunIndexVerify(out, false, path)
	if err == nil {
		t.Fatalf("RunIndexVerify() error = nil, want issue %q", code)
	}
	if !strings.Contains(out.String(), code) {
		t.Fatalf("RunIndexVerify() output = %q, want issue %q", out.String(), code)
	}
}

func writeIndexFixture(t *testing.T, body string) string {
	t.Helper()

	path := t.TempDir() + "/community-extension-index.yaml"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("os.WriteFile() error = %v, want nil", err)
	}
	return path
}

func validRulePackIndexYAML() string {
	return `apiVersion: eshu.dev/community-extension-index/v1alpha1
kind: CommunityExtensionIndex
entries:
  - componentId: dev.example.rulepack.s3-logs
    publisher: example
    version: 0.1.0
    lifecycleChannel: community-maintained
    installable: true
    manifestDigest: sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
    artifacts:
      - image: ghcr.io/example/rule-pack@sha256:b1c2d3e4f5061728394a5b6c7d8e9f00112233445566778899aabbccddeeff00
    compatibleCore: ">=0.0.5 <0.2.0"
    componentType: rule-pack
    consumedFacts:
      - kind: aws_resource
        schemaVersions:
          - 1.0.0
    emittedGraph:
      nodes:
        - S3Bucket
      edges:
        - LOGS_TO
    telemetry:
      metricsPrefix: eshu_dp_example_rulepack_
    source:
      repository: https://github.com/example/rule-pack
    review:
      pr: https://github.com/eshu-hq/eshu/pull/13752
    provenance:
      required: true
      mode: sigstore
      signature: sigstore:sha256:b1c2d3e4f5061728394a5b6c7d8e9f00112233445566778899aabbccddeeff00
    conformance:
      schemaVersion: correlation-dsl
      status: passed
      proofUri: https://github.com/example/rule-pack/actions/runs/1
    publication:
      status: published
    compatibilityBadge:
      manifestApiVersion: eshu.dev/v1alpha1
      manifestDigest: sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
      compatibleCore: ">=0.0.5 <0.2.0"
      artifactDigest: sha256:b1c2d3e4f5061728394a5b6c7d8e9f00112233445566778899aabbccddeeff00
      signatureStatus: signed
      provenanceStatus: verified
      runtimeProtocol: correlation-dsl
      adapter: bundle
      conformanceProofUri: https://github.com/example/rule-pack/actions/runs/1
      conformanceStatus: passed
      policyResult: installable
`
}
