// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"
	"time"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/collector/conformance"
	"github.com/eshu-hq/eshu-sdk/factschema/fixturepack"
)

// namespacedKind is this template's namespaced fact kind validated against a
// pinned core payload shape. A real collector swaps the example payload for
// the payload its own Collect() produces.
const namespacedKind = "dev.eshu.template.collector.aws_resource"

// TestPinnedFixturePackPassesConformance proves the template pins the
// fixture-pack version (the factschema module version) and validates payload
// shape against the exact schemas the target reducer release decodes: the
// pack's valid payload passes and its invalid payload fails closed.
func TestPinnedFixturePackPassesConformance(t *testing.T) {
	t.Parallel()

	schema, ok := fixturepack.SchemaFor("aws_resource")
	if !ok {
		t.Fatal("pinned fixture pack ships no schema for aws_resource")
	}
	if err := conformance.CompileSchema(schema); err != nil {
		t.Fatalf("CompileSchema(aws_resource) error = %v", err)
	}
	schemas := map[string]json.RawMessage{namespacedKind: schema}

	validPayload, ok := fixturepack.ValidPayload("aws_resource")
	if !ok {
		t.Fatal("pinned fixture pack ships no valid payload for aws_resource")
	}
	if report := conformance.Run(pinnedRequest(t, validPayload, schemas)); !report.OK() {
		t.Fatalf("pinned valid payload: findings = %#v, want passed", report.Findings)
	}

	invalidPayload, ok := fixturepack.InvalidPayload("aws_resource")
	if !ok {
		t.Fatal("pinned fixture pack ships no invalid payload for aws_resource")
	}
	report := conformance.Run(pinnedRequest(t, invalidPayload, schemas))
	if report.OK() {
		t.Fatal("pinned invalid payload: report OK = true, want failed closed")
	}
	if !hasFinding(report, conformance.FindingPayloadSchemaInvalid) {
		t.Fatalf("pinned invalid payload: findings = %#v, want payload_schema_invalid", report.Findings)
	}

	// Declaring payloadSchemaRef without supplying the schema bytes must fail
	// closed so a collector cannot claim payload-shape proof without validation.
	missingSchemaReq := pinnedRequest(t, validPayload, nil)
	missingSchemaReq.Manifest.Spec.EmittedFacts[len(missingSchemaReq.Manifest.Spec.EmittedFacts)-1].PayloadSchemaRef = "aws_resource"
	missingSchemaReport := conformance.Run(missingSchemaReq)
	if missingSchemaReport.OK() {
		t.Fatal("missing schema for payloadSchemaRef: report OK = true, want failed closed")
	}
	if !hasFinding(missingSchemaReport, conformance.FindingPayloadSchemaInvalid) {
		t.Fatalf("missing schema for payloadSchemaRef: findings = %#v, want payload_schema_invalid", missingSchemaReport.Findings)
	}
}

// TestCollectOutputPassesConformanceWithPayloadSchemas proves the collector's
// own Collect() output satisfies both the manifest contract and explicit
// payload schemas, while mutating a required field or field type fails closed.
func TestCollectOutputPassesConformanceWithPayloadSchemas(t *testing.T) {
	t.Parallel()

	manifest := loadManifest(t)
	schemas := templatePayloadSchemas(t)
	result := mustCollect(t, "complete.json", testClaim(), testObservedAt(), "")

	report := conformance.Run(conformance.Request{
		Manifest:       manifest,
		Fixtures:       []sdk.Result{result},
		Mode:           conformance.ModeFixture,
		PayloadSchemas: schemas,
	})
	if !report.OK() {
		t.Fatalf("Collect() output with payload schemas: findings = %#v, want passed", report.Findings)
	}

	// Fail-closed negative case: dropping a required field from Collect()'s
	// emitted record payload must fail schema validation.
	missingRequired := mustCollect(t, "complete.json", testClaim(), testObservedAt(), "")
	delete(missingRequired.Facts[0].Payload, "id")
	missingReport := conformance.Run(conformance.Request{
		Manifest:       manifest,
		Fixtures:       []sdk.Result{missingRequired},
		Mode:           conformance.ModeFixture,
		PayloadSchemas: schemas,
	})
	if missingReport.OK() {
		t.Fatal("Collect() output missing required id: report OK = true, want failed closed")
	}
	if !hasFinding(missingReport, conformance.FindingPayloadSchemaInvalid) {
		t.Fatalf("Collect() output missing required id: findings = %#v, want payload_schema_invalid", missingReport.Findings)
	}

	// Fail-closed negative case: wrong field type in Collect()'s emitted
	// snapshot payload must fail schema validation.
	wrongType := mustCollect(t, "complete.json", testClaim(), testObservedAt(), "")
	wrongType.Facts[len(wrongType.Facts)-1].Payload["record_count"] = "two"
	wrongTypeReport := conformance.Run(conformance.Request{
		Manifest:       manifest,
		Fixtures:       []sdk.Result{wrongType},
		Mode:           conformance.ModeFixture,
		PayloadSchemas: schemas,
	})
	if wrongTypeReport.OK() {
		t.Fatal("Collect() output wrong record_count type: report OK = true, want failed closed")
	}
	if !hasFinding(wrongTypeReport, conformance.FindingPayloadSchemaInvalid) {
		t.Fatalf("Collect() output wrong record_count type: findings = %#v, want payload_schema_invalid", wrongTypeReport.Findings)
	}
}

// TestProducerFixtureDigestReproducible proves producer-emitted fixtures yield
// a deterministic SHA-256 digest that is invariant to source record ordering
// and fails closed on any payload, state, or format tamper. Core and
// downstream consumers can verify producer fixtures by digest without copying
// unpinned static JSON into core.
func TestProducerFixtureDigestReproducible(t *testing.T) {
	t.Parallel()

	manifest := loadManifest(t)
	schemas := templatePayloadSchemas(t)

	first := mustCollect(t, "complete.json", testClaim(), testObservedAt(), "")
	second := mustCollect(t, "complete.json", testClaim(), testObservedAt(), "")

	if report := conformance.Run(conformance.Request{
		Manifest:       manifest,
		Fixtures:       []sdk.Result{first},
		Mode:           conformance.ModeFixture,
		PayloadSchemas: schemas,
	}); !report.OK() {
		t.Fatalf("conformance.Run(first) findings = %#v, want passed", report.Findings)
	}

	firstBytes, err := CanonicalFixtureBytes(first)
	if err != nil {
		t.Fatalf("CanonicalFixtureBytes(first) error = %v", err)
	}
	secondBytes, err := CanonicalFixtureBytes(second)
	if err != nil {
		t.Fatalf("CanonicalFixtureBytes(second) error = %v", err)
	}
	if !bytes.Equal(firstBytes, secondBytes) {
		t.Fatal("CanonicalFixtureBytes diverged across identical Collect() runs")
	}

	digest, err := ComputeProducerFixtureDigest(first)
	if err != nil {
		t.Fatalf("ComputeProducerFixtureDigest(first) error = %v", err)
	}
	if digest.Algorithm != "sha256" {
		t.Fatalf("Algorithm = %q, want sha256", digest.Algorithm)
	}
	if digest.ComponentID != ComponentID {
		t.Fatalf("ComponentID = %q, want %q", digest.ComponentID, ComponentID)
	}
	if digest.ProtocolVersion != sdk.ProtocolVersionV1Alpha1 {
		t.Fatalf("ProtocolVersion = %q, want %q", digest.ProtocolVersion, sdk.ProtocolVersionV1Alpha1)
	}
	if digest.FactCount != 3 {
		t.Fatalf("FactCount = %d, want 3", digest.FactCount)
	}
	wantKinds := []string{FactKindRecord, FactKindSnapshot}
	if !slices.Equal(digest.FactKinds, wantKinds) {
		t.Fatalf("FactKinds = %v, want %v", digest.FactKinds, wantKinds)
	}
	if err := VerifyProducerFixtureDigest(second, digest.Digest); err != nil {
		t.Fatalf("VerifyProducerFixtureDigest(second) error = %v, want nil", err)
	}

	// Reversing input record order must yield the exact same producer fixture
	// digest so canonical verification never flakes on nondeterministic input
	// ordering.
	reorderedReport := mustLoadReport(t, "complete.json")
	slices.Reverse(reorderedReport.Records)
	reordered, err := Collect(testClaim(), reorderedReport, CollectOptions{
		ObservedAt: testObservedAt(),
		SourceURI:  "https://example.invalid/source/template",
	})
	if err != nil {
		t.Fatalf("Collect(reordered) error = %v", err)
	}
	if err := VerifyProducerFixtureDigest(reordered, digest.Digest); err != nil {
		t.Fatalf("VerifyProducerFixtureDigest(reordered) error = %v, want order-invariant match", err)
	}

	// Partial results with redactions and multiple statuses must also hash
	// deterministically regardless of slice ordering.
	redactedReport := mustLoadReport(t, "partial.json")
	redactedReport.Records[0].Secret = "do-not-emit"
	partial, err := CollectPartial(testClaim(), redactedReport, CollectOptions{
		ObservedAt: testObservedAt(),
		SourceURI:  "https://example.invalid/source/template",
	}, "source-degraded")
	if err != nil {
		t.Fatalf("CollectPartial() error = %v", err)
	}
	partialDigest, err := ComputeProducerFixtureDigest(partial)
	if err != nil {
		t.Fatalf("ComputeProducerFixtureDigest(partial) error = %v", err)
	}
	reversedPartial := partial
	reversedPartial.Statuses = slices.Clone(partial.Statuses)
	slices.Reverse(reversedPartial.Statuses)
	if err := VerifyProducerFixtureDigest(reversedPartial, partialDigest.Digest); err != nil {
		t.Fatalf("VerifyProducerFixtureDigest(reversed partial statuses) error = %v, want match", err)
	}

	// Fail-closed negative cases: tampering with payload content, result state,
	// or supplying a malformed expected digest must fail verification.
	tamperedPayload := mustCollect(t, "complete.json", testClaim(), testObservedAt(), "")
	tamperedPayload.Facts[0].Payload["name"] = "tampered"
	if err := VerifyProducerFixtureDigest(tamperedPayload, digest.Digest); err == nil {
		t.Fatal("VerifyProducerFixtureDigest(tampered payload) error = nil, want mismatch")
	}

	tamperedState := mustCollect(t, "complete.json", testClaim(), testObservedAt(), "")
	tamperedState.State = sdk.ResultPartial
	if err := VerifyProducerFixtureDigest(tamperedState, digest.Digest); err == nil {
		t.Fatal("VerifyProducerFixtureDigest(tampered state) error = nil, want mismatch")
	}

	for _, badDigest := range []string{"", "md5:deadbeef", "sha256:short", "sha256:" + string(bytes.Repeat([]byte("A"), 64))} {
		if err := VerifyProducerFixtureDigest(first, badDigest); err == nil {
			t.Fatalf("VerifyProducerFixtureDigest(%q) error = nil, want format rejection", badDigest)
		}
	}
}

func templatePayloadSchemas(t *testing.T) map[string]json.RawMessage {
	t.Helper()
	schemas := map[string]json.RawMessage{
		FactKindRecord: json.RawMessage(`{
			"type": "object",
			"required": ["id", "name"],
			"properties": {
				"id": {"type": "string"},
				"name": {"type": "string"},
				"detail": {"type": "string"}
			}
		}`),
		FactKindSnapshot: json.RawMessage(`{
			"type": "object",
			"required": ["source", "record_count"],
			"properties": {
				"source": {"type": "string"},
				"record_count": {"type": "integer"}
			}
		}`),
	}
	for kind, raw := range schemas {
		if err := conformance.CompileSchema(raw); err != nil {
			t.Fatalf("CompileSchema(%s) error = %v", kind, err)
		}
	}
	return schemas
}

func pinnedRequest(t *testing.T, payload map[string]any, schemas map[string]json.RawMessage) conformance.Request {
	t.Helper()
	observedAt := time.Date(2026, time.September, 1, 0, 0, 0, 0, time.UTC)
	manifest := loadManifest(t)
	manifest.Spec.EmittedFacts = append(manifest.Spec.EmittedFacts, conformance.FactFamily{
		Kind:             namespacedKind,
		SchemaVersions:   []string{"1.0.0"},
		SourceConfidence: []string{"observed"},
	})
	result := sdk.Result{
		ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
		State:           sdk.ResultComplete,
		Claim:           testClaim(),
		Generation:      sdk.Generation{ID: "generation-1", ObservedAt: observedAt},
		Facts: []sdk.Fact{{
			Kind:             namespacedKind,
			SchemaVersion:    "1.0.0",
			StableKey:        "template:aws-resource:1",
			SourceConfidence: sdk.SourceConfidenceObserved,
			ObservedAt:       observedAt,
			SourceRef: sdk.SourceRef{
				SourceSystem: SourceSystem,
				ScopeID:      "component:template-primary",
				GenerationID: "generation-1",
				FactKey:      "template:aws-resource:1",
				URI:          "https://example.invalid/source/template#aws-1",
				RecordID:     "aws-1",
			},
			Payload: payload,
		}},
	}
	return conformance.Request{Manifest: manifest, Fixtures: []sdk.Result{result}, Mode: conformance.ModeFixture, PayloadSchemas: schemas}
}
