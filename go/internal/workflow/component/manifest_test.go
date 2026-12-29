// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package component

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadManifestAcceptsValidComponentPackage(t *testing.T) {
	t.Parallel()

	path := writeManifest(t, validManifestYAML())

	manifest, err := LoadManifest(path)
	if err != nil {
		t.Fatalf("LoadManifest() error = %v, want nil", err)
	}
	if got, want := manifest.Metadata.ID, "dev.eshu.collector.aws"; got != want {
		t.Fatalf("Metadata.ID = %q, want %q", got, want)
	}
	if got, want := manifest.Spec.ComponentType, ComponentTypeCollector; got != want {
		t.Fatalf("Spec.ComponentType = %q, want %q", got, want)
	}
	if got, want := manifest.Spec.Runtime.SDKProtocol, CollectorSDKProtocolV1Alpha1; got != want {
		t.Fatalf("Spec.Runtime.SDKProtocol = %q, want %q", got, want)
	}
	if got, want := manifest.Spec.Runtime.Adapter, RuntimeAdapterOCI; got != want {
		t.Fatalf("Spec.Runtime.Adapter = %q, want %q", got, want)
	}
	if got, want := manifest.Spec.EmittedFacts[0].SourceConfidence, []string{"reported"}; len(got) != len(want) || got[0] != want[0] {
		t.Fatalf("Spec.EmittedFacts[0].SourceConfidence = %v, want %v", got, want)
	}
}

func TestManifestValidateRejectsMissingRequiredIdentity(t *testing.T) {
	t.Parallel()

	manifest := validManifest()
	manifest.Metadata.ID = ""

	err := manifest.Validate()
	if err == nil {
		t.Fatal("Validate() error = nil, want missing ID error")
	}
	if !strings.Contains(err.Error(), "metadata.id is required") {
		t.Fatalf("Validate() error = %v, want metadata.id error", err)
	}
}

func TestManifestValidateRejectsVersionPathTraversal(t *testing.T) {
	t.Parallel()

	manifest := validManifest()
	manifest.Metadata.Version = "../../evil"

	err := manifest.Validate()
	if err == nil {
		t.Fatal("Validate() error = nil, want version validation error")
	}
	if !strings.Contains(err.Error(), "metadata.version") {
		t.Fatalf("Validate() error = %v, want metadata.version error", err)
	}
}

func TestManifestValidateRejectsInvalidSemverVersion(t *testing.T) {
	t.Parallel()

	manifest := validManifest()
	manifest.Metadata.Version = "not-semver"

	err := manifest.Validate()
	if err == nil {
		t.Fatal("Validate() error = nil, want semver validation error")
	}
	if !strings.Contains(err.Error(), "metadata.version") {
		t.Fatalf("Validate() error = %v, want metadata.version error", err)
	}
}

func TestManifestValidateRejectsMalformedArtifactDigest(t *testing.T) {
	t.Parallel()

	manifest := validManifest()
	manifest.Spec.Artifacts[0].Image = "ghcr.io/eshu-hq/components/aws-collector@sha256:abc123"

	err := manifest.Validate()
	if err == nil {
		t.Fatal("Validate() error = nil, want malformed digest error")
	}
	if !strings.Contains(err.Error(), "sha256") {
		t.Fatalf("Validate() error = %v, want sha256 error", err)
	}
}

func TestManifestValidateRejectsInvalidCollectorKind(t *testing.T) {
	t.Parallel()

	manifest := validManifest()
	manifest.Spec.CollectorKinds = []string{"AWS!"}

	err := manifest.Validate()
	if err == nil {
		t.Fatal("Validate() error = nil, want invalid collector kind error")
	}
	if !strings.Contains(err.Error(), "collector kind") {
		t.Fatalf("Validate() error = %v, want collector kind error", err)
	}
}

func TestManifestValidateRequiresCollectorSDKProtocol(t *testing.T) {
	t.Parallel()

	manifest := validManifest()
	manifest.Spec.Runtime.SDKProtocol = ""

	err := manifest.Validate()
	if err == nil {
		t.Fatal("Validate() error = nil, want missing SDK protocol error")
	}
	if !strings.Contains(err.Error(), "spec.runtime.sdkProtocol") {
		t.Fatalf("Validate() error = %v, want SDK protocol error", err)
	}
}

func TestManifestValidateRejectsUnsupportedCollectorSDKProtocol(t *testing.T) {
	t.Parallel()

	manifest := validManifest()
	manifest.Spec.Runtime.SDKProtocol = "collector-sdk/v2"

	err := manifest.Validate()
	if err == nil {
		t.Fatal("Validate() error = nil, want unsupported SDK protocol error")
	}
	if !strings.Contains(err.Error(), "collector-sdk/v2") {
		t.Fatalf("Validate() error = %v, want unsupported SDK protocol value", err)
	}
}

// TestManifestValidateAdmitsExplicitCollectorSDKAlpha2 proves an explicitly
// configured collector-sdk/v1alpha2 runtime passes manifest validation,
// including a padded protocol variant that must normalize rather than bypass
// the allowlist. The v1alpha1 default is unchanged, and unknown protocols
// stay rejected with the raw configured value in the error.
func TestManifestValidateAdmitsExplicitCollectorSDKAlpha2(t *testing.T) {
	t.Parallel()

	for _, protocol := range []string{
		CollectorSDKProtocolV1Alpha2,
		" " + CollectorSDKProtocolV1Alpha2 + " ",
	} {
		manifest := validManifest()
		manifest.Spec.Runtime.SDKProtocol = protocol

		if err := manifest.Validate(); err != nil {
			t.Fatalf("Validate() error = %v, want nil for protocol %q", err, protocol)
		}
	}

	manifest := validManifest()
	manifest.Spec.Runtime.SDKProtocol = CollectorSDKProtocolV1Alpha1
	if err := manifest.Validate(); err != nil {
		t.Fatalf("Validate() error = %v, want nil for unchanged v1alpha1 default", err)
	}

	for _, protocol := range []string{"collector-sdk/v9", " collector-sdk/v9 ", ""} {
		manifest := validManifest()
		manifest.Spec.Runtime.SDKProtocol = protocol

		err := manifest.Validate()
		if err == nil {
			t.Fatalf("Validate() error = nil, want rejection for protocol %q", protocol)
		}
		if !strings.Contains(err.Error(), "spec.runtime.sdkProtocol") {
			t.Fatalf("Validate() error = %v, want SDK protocol error for %q", err, protocol)
		}
		if protocol != "" && !strings.Contains(err.Error(), protocol) {
			t.Fatalf("Validate() error = %v, want raw protocol value %q", err, protocol)
		}
	}
}

func TestManifestValidateAdmitsExplicitCollectorSDKAlpha4(t *testing.T) {
	t.Parallel()

	for _, protocol := range []string{
		CollectorSDKProtocolV1Alpha4,
		" " + CollectorSDKProtocolV1Alpha4 + " ",
	} {
		manifest := validManifest()
		manifest.Spec.Runtime.SDKProtocol = protocol

		if err := manifest.Validate(); err != nil {
			t.Fatalf("Validate() error = %v, want nil for protocol %q", err, protocol)
		}
	}

	for _, protocol := range []string{"collector-sdk/v1alpha5", "collector-sdk/v2", " collector-sdk/v1alpha5 "} {
		manifest := validManifest()
		manifest.Spec.Runtime.SDKProtocol = protocol

		err := manifest.Validate()
		if err == nil {
			t.Fatalf("Validate() error = nil, want rejection for protocol %q", protocol)
		}
		if !strings.Contains(err.Error(), "spec.runtime.sdkProtocol") {
			t.Fatalf("Validate() error = %v, want SDK protocol error for %q", err, protocol)
		}
		if !strings.Contains(err.Error(), protocol) {
			t.Fatalf("Validate() error = %v, want raw protocol value %q", err, protocol)
		}
	}
}

func TestManifestValidateRejectsUnsupportedRuntimeAdapter(t *testing.T) {
	t.Parallel()

	manifest := validManifest()
	manifest.Spec.Runtime.Adapter = "in_process"

	err := manifest.Validate()
	if err == nil {
		t.Fatal("Validate() error = nil, want unsupported runtime adapter error")
	}
	if !strings.Contains(err.Error(), "spec.runtime.adapter") {
		t.Fatalf("Validate() error = %v, want runtime adapter error", err)
	}
}

func TestManifestValidateRequiresDigestPinnedArtifacts(t *testing.T) {
	t.Parallel()

	manifest := validManifest()
	manifest.Spec.Artifacts[0].Image = "ghcr.io/eshu-hq/components/aws-collector:latest"

	err := manifest.Validate()
	if err == nil {
		t.Fatal("Validate() error = nil, want digest-pinned artifact error")
	}
	if !strings.Contains(err.Error(), "digest pinned") {
		t.Fatalf("Validate() error = %v, want digest-pinned error", err)
	}
}

func TestManifestValidateRequiresFactSourceConfidence(t *testing.T) {
	t.Parallel()

	manifest := validManifest()
	manifest.Spec.EmittedFacts[0].SourceConfidence = nil

	err := manifest.Validate()
	if err == nil {
		t.Fatal("Validate() error = nil, want missing source confidence error")
	}
	if !strings.Contains(err.Error(), "sourceConfidence") {
		t.Fatalf("Validate() error = %v, want sourceConfidence error", err)
	}
}

func TestManifestValidateRejectsUnsupportedFactSourceConfidence(t *testing.T) {
	t.Parallel()

	manifest := validManifest()
	manifest.Spec.EmittedFacts[0].SourceConfidence = []string{"guessed"}

	err := manifest.Validate()
	if err == nil {
		t.Fatal("Validate() error = nil, want unsupported source confidence error")
	}
	if !strings.Contains(err.Error(), "source_confidence") {
		t.Fatalf("Validate() error = %v, want source_confidence validation error", err)
	}
}

func TestManifestValidateRejectsNonCanonicalFactSourceConfidence(t *testing.T) {
	t.Parallel()

	manifest := validManifest()
	manifest.Spec.EmittedFacts[0].SourceConfidence = []string{" reported "}

	err := manifest.Validate()
	if err == nil {
		t.Fatal("Validate() error = nil, want non-canonical source confidence error")
	}
	if !strings.Contains(err.Error(), "non-canonical") {
		t.Fatalf("Validate() error = %v, want non-canonical sourceConfidence error", err)
	}
}

func TestManifestValidateRejectsUnknownFactSourceConfidence(t *testing.T) {
	t.Parallel()

	manifest := validManifest()
	manifest.Spec.EmittedFacts[0].SourceConfidence = []string{"unknown"}

	err := manifest.Validate()
	if err == nil {
		t.Fatal("Validate() error = nil, want unknown source confidence error")
	}
	if !strings.Contains(err.Error(), "unknown") {
		t.Fatalf("Validate() error = %v, want unknown source confidence error", err)
	}
}

func TestManifestValidateAcceptsPayloadSchemaRef(t *testing.T) {
	t.Parallel()

	manifest := validManifest()
	manifest.Spec.EmittedFacts[0].PayloadSchemaRef = "aws_resource"

	if err := manifest.Validate(); err != nil {
		t.Fatalf("Validate() error = %v, want nil for known payloadSchemaRef", err)
	}
}

func TestManifestValidateRejectsUnknownPayloadSchemaRef(t *testing.T) {
	t.Parallel()

	manifest := validManifest()
	manifest.Spec.EmittedFacts[0].PayloadSchemaRef = "dev.example.no_schema"

	err := manifest.Validate()
	if err == nil {
		t.Fatal("Validate() error = nil, want unknown payloadSchemaRef error")
	}
	if !strings.Contains(err.Error(), "payloadSchemaRef") {
		t.Fatalf("Validate() error = %v, want payloadSchemaRef error", err)
	}
}

func writeManifest(t *testing.T, body string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "component.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("os.WriteFile() error = %v, want nil", err)
	}
	return path
}

func validManifest() Manifest {
	return Manifest{
		APIVersion: "eshu.dev/v1alpha1",
		Kind:       "ComponentPackage",
		Metadata: Metadata{
			ID:        "dev.eshu.collector.aws",
			Name:      "AWS cloud scanner",
			Publisher: "eshu-hq",
			Version:   "0.1.0",
		},
		Spec: Spec{
			CompatibleCore: ">=0.0.5 <0.1.0",
			ComponentType:  ComponentTypeCollector,
			CollectorKinds: []string{"aws"},
			Runtime: RuntimeContract{
				SDKProtocol: CollectorSDKProtocolV1Alpha1,
				Adapter:     RuntimeAdapterOCI,
			},
			Artifacts: []Artifact{
				{
					Platform: "linux/amd64",
					Image:    "ghcr.io/eshu-hq/components/aws-collector@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
				},
			},
			EmittedFacts: []FactFamily{
				{
					Kind:             "dev.eshu.aws.cloud_resource",
					SchemaVersions:   []string{"1.0.0"},
					SourceConfidence: []string{"reported"},
				},
			},
			ConsumerContracts: ConsumerContracts{
				Reducer: ReducerContract{
					Phases: []string{"cloud_resource_uid:canonical_nodes_committed"},
				},
			},
			Telemetry: Telemetry{
				MetricsPrefix: "eshu_dp_aws_",
			},
		},
	}
}

func validManifestYAML() string {
	return `apiVersion: eshu.dev/v1alpha1
kind: ComponentPackage
metadata:
  id: dev.eshu.collector.aws
  name: AWS cloud scanner
  publisher: eshu-hq
  version: 0.1.0
spec:
  compatibleCore: ">=0.0.5 <0.1.0"
  componentType: collector
  collectorKinds:
    - aws
  runtime:
    sdkProtocol: collector-sdk/v1alpha1
    adapter: oci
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
}
