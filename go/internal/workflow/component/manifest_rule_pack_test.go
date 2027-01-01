// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package component

import (
	"errors"
	"strings"
	"testing"
)

func TestLoadManifestAcceptsValidRulePack(t *testing.T) {
	t.Parallel()

	path := writeManifest(t, validRulePackYAML())
	manifest, err := LoadManifest(path)
	if err != nil {
		t.Fatalf("LoadManifest() error = %v, want nil", err)
	}
	if got, want := manifest.Spec.ComponentType, ComponentTypeRulePack; got != want {
		t.Fatalf("Spec.ComponentType = %q, want %q", got, want)
	}
	if got, want := len(manifest.Spec.ConsumedFacts), 1; got != want {
		t.Fatalf("ConsumedFacts = %d, want %d", got, want)
	}
	if got, want := len(manifest.Spec.EmittedGraph.Edges), 1; got != want {
		t.Fatalf("EmittedGraph.Edges = %d, want %d", got, want)
	}
}

func TestManifestValidateRejectsReservedReducer(t *testing.T) {
	t.Parallel()

	manifest := validManifest()
	manifest.Spec.ComponentType = ComponentTypeReducer

	err := manifest.Validate()
	if err == nil {
		t.Fatal("Validate() error = nil, want reserved reducer rejection")
	}
	if got, want := ErrorCodeOf(err), ErrorCodeReservedComponentType; got != want {
		t.Fatalf("ErrorCodeOf(error) = %q, want %q (%v)", got, want, err)
	}
	if !strings.Contains(err.Error(), "ADR-007 Decision Gate 3") {
		t.Fatalf("Validate() error = %v, want ADR-007 Decision Gate 3 note", err)
	}
	if !errors.Is(err, ErrReducerComponentReserved) {
		t.Fatalf("Validate() error = %v, want ErrReducerComponentReserved", err)
	}
}

func TestManifestValidateRejectsRulePackWithoutDigestPin(t *testing.T) {
	t.Parallel()

	manifest := validRulePack()
	manifest.Spec.Artifacts[0].Image = "ghcr.io/example/rule-pack:latest"

	err := manifest.Validate()
	if err == nil {
		t.Fatal("Validate() error = nil, want digest pin rejection")
	}
	if !strings.Contains(err.Error(), "digest pinned") {
		t.Fatalf("Validate() error = %v, want digest pin error", err)
	}
}

func TestManifestValidateRejectsRulePackWithoutCorrelationDSLProof(t *testing.T) {
	t.Parallel()

	manifest := validRulePack()
	manifest.Spec.Conformance.ProofURI = ""

	err := manifest.Validate()
	if err == nil {
		t.Fatal("Validate() error = nil, want missing correlation-dsl proof")
	}
	if !strings.Contains(err.Error(), "correlation-dsl") {
		t.Fatalf("Validate() error = %v, want correlation-dsl proof error", err)
	}
}

func TestManifestValidateRejectsRulePackWithoutConsumedFactsOrEmittedGraph(t *testing.T) {
	t.Parallel()

	manifest := validRulePack()
	manifest.Spec.ConsumedFacts = nil
	if err := manifest.Validate(); err == nil {
		t.Fatal("Validate() error = nil, want missing consumedFacts")
	}

	manifest = validRulePack()
	manifest.Spec.EmittedGraph = EmittedGraph{}
	if err := manifest.Validate(); err == nil {
		t.Fatal("Validate() error = nil, want missing emittedGraph")
	}
}

func TestManifestValidateRejectsRulePackOutsidePublisherNamespace(t *testing.T) {
	t.Parallel()

	manifest := validRulePack()
	manifest.Metadata.ID = "dev.other.rulepack.s3-logs"

	err := manifest.Validate()
	if err == nil {
		t.Fatal("Validate() error = nil, want publisher namespace rejection")
	}
	if !strings.Contains(err.Error(), "publisher namespace") {
		t.Fatalf("Validate() error = %v, want publisher namespace error", err)
	}
}

func validRulePack() Manifest {
	return Manifest{
		APIVersion: "eshu.dev/v1alpha1",
		Kind:       "ComponentPackage",
		Metadata: Metadata{
			ID:        "dev.example.rulepack.s3-logs",
			Name:      "S3 logs correlation pack",
			Publisher: "example",
			Version:   "0.1.0",
		},
		Spec: Spec{
			CompatibleCore: ">=0.0.5 <0.2.0",
			ComponentType:  ComponentTypeRulePack,
			Artifacts: []Artifact{{
				Platform: "bundle",
				Image:    "ghcr.io/example/rule-pack@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			}},
			ConsumedFacts: []ConsumedFact{{
				Kind:           "aws_resource",
				SchemaVersions: []string{"1.0.0"},
			}},
			EmittedGraph: EmittedGraph{
				Nodes: []string{"S3Bucket"},
				Edges: []string{"LOGS_TO"},
			},
			Conformance: ConformanceProof{
				SchemaVersion: CorrelationDSLConformanceSchema,
				Status:        "passed",
				ProofURI:      "https://github.com/example/rule-pack/actions/runs/1",
			},
			Telemetry: Telemetry{MetricsPrefix: "eshu_dp_example_rulepack_"},
		},
	}
}

func validRulePackYAML() string {
	return `apiVersion: eshu.dev/v1alpha1
kind: ComponentPackage
metadata:
  id: dev.example.rulepack.s3-logs
  name: S3 logs correlation pack
  publisher: example
  version: 0.1.0
spec:
  compatibleCore: ">=0.0.5 <0.2.0"
  componentType: rule-pack
  artifacts:
    - platform: bundle
      image: ghcr.io/example/rule-pack@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb
  consumedFacts:
    - kind: aws_resource
      schemaVersions:
        - 1.0.0
  emittedGraph:
    nodes:
      - S3Bucket
    edges:
      - LOGS_TO
  conformance:
    schemaVersion: correlation-dsl
    status: passed
    proofUri: https://github.com/example/rule-pack/actions/runs/1
  telemetry:
    metricsPrefix: eshu_dp_example_rulepack_
`
}
