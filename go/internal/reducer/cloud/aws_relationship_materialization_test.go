// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/contract/evidence"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/crossscope"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
	"github.com/eshu-hq/eshu/go/internal/reducer/internetexposure"
	toxiccombo "github.com/eshu-hq/eshu/go/internal/reducer/toxic/combo"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	testlogging "github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

// recordingCloudResourceEdgeWriter captures edge writes and retracts so tests
// can assert the exact materialization request.
type recordingCloudResourceEdgeWriter struct {
	writeCalls        int
	writtenRows       []map[string]any
	writeScopeID      string
	writeGenerationID string
	writeEvidence     string
	retractCalls      int
	retractScopeIDs   []string
	retractEvidence   string
	writeErr          error
	retractErr        error

	// anchored-delete method
	retractByUIDsCalls    int
	retractByUIDsUids     []string
	retractByUIDsScopes   []string
	retractByUIDsEvidence string
	retractByUIDsErr      error
}

func (w *recordingCloudResourceEdgeWriter) WriteCloudResourceEdges(
	_ context.Context,
	rows []map[string]any,
	scopeID string,
	generationID string,
	evidenceSource string,
) error {
	w.writeCalls++
	w.writtenRows = append(w.writtenRows, rows...)
	w.writeScopeID = scopeID
	w.writeGenerationID = generationID
	w.writeEvidence = evidenceSource
	return w.writeErr
}

func (w *recordingCloudResourceEdgeWriter) RetractCloudResourceEdges(
	_ context.Context,
	scopeIDs []string,
	_ string,
	evidenceSource string,
) error {
	w.retractCalls++
	w.retractScopeIDs = append(w.retractScopeIDs, scopeIDs...)
	w.retractEvidence = evidenceSource
	return w.retractErr
}

func (w *recordingCloudResourceEdgeWriter) RetractCloudResourceEdgesByUIDs(
	_ context.Context,
	sourceUIDs []string,
	scopeIDs []string,
	evidenceSource string,
) error {
	w.retractByUIDsCalls++
	w.retractByUIDsUids = append(w.retractByUIDsUids, sourceUIDs...)
	w.retractByUIDsScopes = append(w.retractByUIDsScopes, scopeIDs...)
	w.retractByUIDsEvidence = evidenceSource
	return w.retractByUIDsErr
}

func readyLookup(ready, found bool) gpphase.ReadinessLookup {
	return func(_ gpphase.PhaseKey, _ gpphase.Phase) (bool, bool) {
		return ready, found
	}
}

func awsRelationshipIntent() reducercontract.Intent {
	return reducercontract.Intent{
		IntentID:     "intent-edges-1",
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
		Domain:       reducercontract.DomainAWSRelationshipMaterialization,
		EntityKeys:   []string{"aws_resource_materialization:scope-1"},
		EnqueuedAt:   time.Now(),
		AvailableAt:  time.Now(),
	}
}

func TestAWSRelationshipMaterializationRejectsMismatchedDomain(t *testing.T) {
	t.Parallel()

	handler := AWSRelationshipMaterializationHandler{
		FactLoader:      &stubFactLoader{},
		EdgeWriter:      &recordingCloudResourceEdgeWriter{},
		ReadinessLookup: readyLookup(true, true),
	}

	intent := awsRelationshipIntent()
	intent.Domain = reducercontract.DomainSQLRelationshipMaterialization
	if _, err := handler.Handle(context.Background(), intent); err == nil {
		t.Fatal("expected error for mismatched domain")
	}
}

func TestAWSRelationshipMaterializationRequiresFactLoader(t *testing.T) {
	t.Parallel()

	handler := AWSRelationshipMaterializationHandler{
		EdgeWriter:      &recordingCloudResourceEdgeWriter{},
		ReadinessLookup: readyLookup(true, true),
	}
	if _, err := handler.Handle(context.Background(), awsRelationshipIntent()); err == nil {
		t.Fatal("expected error when fact loader is nil")
	}
}

func TestAWSRelationshipMaterializationRequiresEdgeWriter(t *testing.T) {
	t.Parallel()

	handler := AWSRelationshipMaterializationHandler{
		FactLoader:      &stubFactLoader{},
		ReadinessLookup: readyLookup(true, true),
	}
	if _, err := handler.Handle(context.Background(), awsRelationshipIntent()); err == nil {
		t.Fatal("expected error when edge writer is nil")
	}
}

func TestAWSRelationshipMaterializationGatesOnCanonicalNodesPhase(t *testing.T) {
	t.Parallel()

	writer := &recordingCloudResourceEdgeWriter{}
	handler := AWSRelationshipMaterializationHandler{
		FactLoader:      &stubFactLoader{},
		EdgeWriter:      writer,
		ReadinessLookup: readyLookup(false, false), // PR-1 phase not yet committed
	}

	_, err := handler.Handle(context.Background(), awsRelationshipIntent())
	if err == nil {
		t.Fatal("expected a retryable error while canonical nodes phase is not ready")
	}
	if !reducercontract.IsRetryable(err) {
		t.Fatalf("error must be retryable so the intent re-enters the queue, got %v", err)
	}
	if writer.writeCalls != 0 || writer.retractCalls != 0 {
		t.Fatalf("no graph writes allowed before nodes commit: write=%d retract=%d", writer.writeCalls, writer.retractCalls)
	}
}

func TestAWSRelationshipMaterializationProjectsResolvedEdges(t *testing.T) {
	t.Parallel()

	source := resourceEnvelope("111122223333", "us-east-1", "aws_lambda_function",
		"arn:aws:lambda:us-east-1:111122223333:function:fn", "arn:aws:lambda:us-east-1:111122223333:function:fn")
	target := resourceEnvelope("111122223333", "us-east-1", "aws_kms_key",
		"arn:aws:kms:us-east-1:111122223333:key/abc", "arn:aws:kms:us-east-1:111122223333:key/abc")
	rel := awsRelationshipEnvelope(map[string]any{
		"account_id":         "111122223333",
		"region":             "us-east-1",
		"relationship_type":  "USES_KMS_KEY",
		"source_resource_id": "arn:aws:lambda:us-east-1:111122223333:function:fn",
		"source_arn":         "arn:aws:lambda:us-east-1:111122223333:function:fn",
		"target_resource_id": "arn:aws:kms:us-east-1:111122223333:key/abc",
		"target_arn":         "arn:aws:kms:us-east-1:111122223333:key/abc",
		"target_type":        "aws_kms_key",
	})

	writer := &recordingCloudResourceEdgeWriter{}
	handler := AWSRelationshipMaterializationHandler{
		FactLoader:           &stubFactLoader{envelopes: []facts.Envelope{source, target, rel}},
		EdgeWriter:           writer,
		ReadinessLookup:      readyLookup(true, true),
		PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return true, nil },
	}

	result, err := handler.Handle(context.Background(), awsRelationshipIntent())
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	if result.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("status = %q, want succeeded", result.Status)
	}
	if writer.writeCalls != 1 {
		t.Fatalf("writeCalls = %d, want 1", writer.writeCalls)
	}
	if len(writer.writtenRows) != 1 {
		t.Fatalf("written edge rows = %d, want 1", len(writer.writtenRows))
	}
	if writer.writeEvidence != awsRelationshipEvidenceSource {
		t.Fatalf("write evidence = %q, want %q", writer.writeEvidence, awsRelationshipEvidenceSource)
	}
	// The handler must pass the intent's scope/generation to the writer so the
	// persisted edge carries them; otherwise scope-scoped retract is a no-op.
	if writer.writeScopeID != "scope-1" {
		t.Fatalf("write scope id = %q, want scope-1", writer.writeScopeID)
	}
	if writer.writeGenerationID != "gen-1" {
		t.Fatalf("write generation id = %q, want gen-1", writer.writeGenerationID)
	}
	if result.CanonicalWrites != 1 {
		t.Fatalf("CanonicalWrites = %d, want 1", result.CanonicalWrites)
	}
}

func TestAWSRelationshipMaterializationUnresolvedTargetNotWritten(t *testing.T) {
	t.Parallel()

	source := resourceEnvelope("111122223333", "us-east-1", "aws_lambda_function",
		"arn:aws:lambda:us-east-1:111122223333:function:fn", "arn:aws:lambda:us-east-1:111122223333:function:fn")
	rel := awsRelationshipEnvelope(map[string]any{
		"account_id":         "111122223333",
		"region":             "us-east-1",
		"relationship_type":  "USES_KMS_KEY",
		"source_resource_id": "arn:aws:lambda:us-east-1:111122223333:function:fn",
		"source_arn":         "arn:aws:lambda:us-east-1:111122223333:function:fn",
		"target_resource_id": "arn:aws:kms:us-east-1:111122223333:key/not-scanned",
		"target_arn":         "arn:aws:kms:us-east-1:111122223333:key/not-scanned",
		"target_type":        "aws_kms_key",
	})

	writer := &recordingCloudResourceEdgeWriter{}
	handler := AWSRelationshipMaterializationHandler{
		FactLoader:           &stubFactLoader{envelopes: []facts.Envelope{source, rel}},
		EdgeWriter:           writer,
		ReadinessLookup:      readyLookup(true, true),
		PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return true, nil },
	}

	result, err := handler.Handle(context.Background(), awsRelationshipIntent())
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	if writer.writeCalls != 0 {
		t.Fatalf("writeCalls = %d, want 0 — unresolved target must not write", writer.writeCalls)
	}
	if result.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("status = %q, want succeeded (graceful degrade, not failure)", result.Status)
	}
}

func TestAWSRelationshipMaterializationRetractsPriorGenerationEdges(t *testing.T) {
	t.Parallel()

	source := resourceEnvelope("111122223333", "us-east-1", "aws_lambda_function",
		"arn:aws:lambda:us-east-1:111122223333:function:fn", "arn:aws:lambda:us-east-1:111122223333:function:fn")
	target := resourceEnvelope("111122223333", "us-east-1", "aws_kms_key",
		"arn:aws:kms:us-east-1:111122223333:key/abc", "arn:aws:kms:us-east-1:111122223333:key/abc")
	rel := awsRelationshipEnvelope(map[string]any{
		"account_id":         "111122223333",
		"region":             "us-east-1",
		"relationship_type":  "USES_KMS_KEY",
		"source_resource_id": "arn:aws:lambda:us-east-1:111122223333:function:fn",
		"source_arn":         "arn:aws:lambda:us-east-1:111122223333:function:fn",
		"target_resource_id": "arn:aws:kms:us-east-1:111122223333:key/abc",
		"target_arn":         "arn:aws:kms:us-east-1:111122223333:key/abc",
		"target_type":        "aws_kms_key",
	})

	writer := &recordingCloudResourceEdgeWriter{}
	handler := AWSRelationshipMaterializationHandler{
		FactLoader:           &stubFactLoader{envelopes: []facts.Envelope{source, target, rel}},
		EdgeWriter:           writer,
		ReadinessLookup:      readyLookup(true, true),
		PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return true, nil },
	}

	if _, err := handler.Handle(context.Background(), awsRelationshipIntent()); err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	if writer.retractCalls != 1 {
		t.Fatalf("retractCalls = %d, want 1 when a prior generation exists", writer.retractCalls)
	}
	if len(writer.retractScopeIDs) != 1 || writer.retractScopeIDs[0] != "scope-1" {
		t.Fatalf("retract scope ids = %v, want [scope-1]", writer.retractScopeIDs)
	}
}

func TestAWSRelationshipMaterializationSkipsFirstGenerationRetract(t *testing.T) {
	t.Parallel()

	source := resourceEnvelope("111122223333", "us-east-1", "aws_lambda_function",
		"arn:aws:lambda:us-east-1:111122223333:function:fn", "arn:aws:lambda:us-east-1:111122223333:function:fn")
	target := resourceEnvelope("111122223333", "us-east-1", "aws_kms_key",
		"arn:aws:kms:us-east-1:111122223333:key/abc", "arn:aws:kms:us-east-1:111122223333:key/abc")
	rel := awsRelationshipEnvelope(map[string]any{
		"account_id":         "111122223333",
		"region":             "us-east-1",
		"relationship_type":  "USES_KMS_KEY",
		"source_resource_id": "arn:aws:lambda:us-east-1:111122223333:function:fn",
		"source_arn":         "arn:aws:lambda:us-east-1:111122223333:function:fn",
		"target_resource_id": "arn:aws:kms:us-east-1:111122223333:key/abc",
		"target_arn":         "arn:aws:kms:us-east-1:111122223333:key/abc",
		"target_type":        "aws_kms_key",
	})

	writer := &recordingCloudResourceEdgeWriter{}
	handler := AWSRelationshipMaterializationHandler{
		FactLoader:           &stubFactLoader{envelopes: []facts.Envelope{source, target, rel}},
		EdgeWriter:           writer,
		ReadinessLookup:      readyLookup(true, true),
		PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return false, nil },
	}

	if _, err := handler.Handle(context.Background(), awsRelationshipIntent()); err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	if writer.retractCalls != 0 {
		t.Fatalf("retractCalls = %d, want 0 on the first generation", writer.retractCalls)
	}
	if writer.writeCalls != 1 {
		t.Fatalf("writeCalls = %d, want 1", writer.writeCalls)
	}
}

func TestAWSRelationshipMaterializationEmptyGenerationIsNoOp(t *testing.T) {
	t.Parallel()

	writer := &recordingCloudResourceEdgeWriter{}
	handler := AWSRelationshipMaterializationHandler{
		FactLoader:           &stubFactLoader{},
		EdgeWriter:           writer,
		ReadinessLookup:      readyLookup(true, true),
		PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return true, nil },
	}

	result, err := handler.Handle(context.Background(), awsRelationshipIntent())
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	if writer.writeCalls != 0 {
		t.Fatalf("writeCalls = %d, want 0 for empty generation", writer.writeCalls)
	}
	if result.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("status = %q, want succeeded", result.Status)
	}
}

func TestAWSRelationshipMaterializationPropagatesWriteError(t *testing.T) {
	t.Parallel()

	source := resourceEnvelope("111122223333", "us-east-1", "aws_lambda_function",
		"arn:aws:lambda:us-east-1:111122223333:function:fn", "arn:aws:lambda:us-east-1:111122223333:function:fn")
	target := resourceEnvelope("111122223333", "us-east-1", "aws_kms_key",
		"arn:aws:kms:us-east-1:111122223333:key/abc", "arn:aws:kms:us-east-1:111122223333:key/abc")
	rel := awsRelationshipEnvelope(map[string]any{
		"account_id":         "111122223333",
		"region":             "us-east-1",
		"relationship_type":  "USES_KMS_KEY",
		"source_resource_id": "arn:aws:lambda:us-east-1:111122223333:function:fn",
		"source_arn":         "arn:aws:lambda:us-east-1:111122223333:function:fn",
		"target_resource_id": "arn:aws:kms:us-east-1:111122223333:key/abc",
		"target_arn":         "arn:aws:kms:us-east-1:111122223333:key/abc",
		"target_type":        "aws_kms_key",
	})

	writer := &recordingCloudResourceEdgeWriter{writeErr: errors.New("boom")}
	handler := AWSRelationshipMaterializationHandler{
		FactLoader:           &stubFactLoader{envelopes: []facts.Envelope{source, target, rel}},
		EdgeWriter:           writer,
		ReadinessLookup:      readyLookup(true, true),
		PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return true, nil },
	}

	if _, err := handler.Handle(context.Background(), awsRelationshipIntent()); err == nil {
		t.Fatal("expected the write error to propagate")
	}
}

// TestAWSRelationshipMaterializationMetricCarriesRelationshipTypeAndJoinMode
// pins the eshu_dp_aws_relationship_edges_total contract: every data point is
// labeled by BOTH the real relationship_type and the join_mode. The prior bug
// omitted relationship_type on resolved edges and put a target_type value into
// the relationship_type label on unresolved ones, which this test rejects.
func TestAWSRelationshipMaterializationMetricCarriesRelationshipTypeAndJoinMode(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}

	source := resourceEnvelope("111122223333", "us-east-1", "aws_lambda_function",
		"arn:aws:lambda:us-east-1:111122223333:function:fn", "arn:aws:lambda:us-east-1:111122223333:function:fn")
	kms := resourceEnvelope("111122223333", "us-east-1", "aws_kms_key",
		"arn:aws:kms:us-east-1:111122223333:key/abc", "arn:aws:kms:us-east-1:111122223333:key/abc")
	resolved := awsRelationshipEnvelope(map[string]any{
		"account_id":         "111122223333",
		"region":             "us-east-1",
		"relationship_type":  "USES_KMS_KEY",
		"source_resource_id": "arn:aws:lambda:us-east-1:111122223333:function:fn",
		"source_arn":         "arn:aws:lambda:us-east-1:111122223333:function:fn",
		"target_resource_id": "arn:aws:kms:us-east-1:111122223333:key/abc",
		"target_arn":         "arn:aws:kms:us-east-1:111122223333:key/abc",
		"target_type":        "aws_kms_key",
	})
	// Resolvable source, target VPC not scanned in this generation -> unresolved.
	unresolved := awsRelationshipEnvelope(map[string]any{
		"account_id":         "111122223333",
		"region":             "us-east-1",
		"relationship_type":  "ATTACHED_TO_VPC",
		"source_resource_id": "arn:aws:lambda:us-east-1:111122223333:function:fn",
		"source_arn":         "arn:aws:lambda:us-east-1:111122223333:function:fn",
		"target_resource_id": "vpc-deadbeefdeadbeef",
		"target_type":        "aws_vpc",
	})

	handler := AWSRelationshipMaterializationHandler{
		FactLoader:           &stubFactLoader{envelopes: []facts.Envelope{source, kms, resolved, unresolved}},
		EdgeWriter:           &recordingCloudResourceEdgeWriter{},
		ReadinessLookup:      readyLookup(true, true),
		PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return true, nil },
		Instruments:          inst,
	}

	if _, err := handler.Handle(context.Background(), awsRelationshipIntent()); err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}

	const counter = "eshu_dp_aws_relationship_edges_total"
	// Resolved edge: real relationship_type + matched join mode.
	if !metricHasAttrs(rm, counter, map[string]string{
		telemetry.MetricDimensionRelationshipType: "USES_KMS_KEY",
		telemetry.MetricDimensionJoinMode:         "arn",
	}) {
		t.Fatal("resolved edge must emit (relationship_type=USES_KMS_KEY, join_mode=arn)")
	}
	// Unresolved relationship: real relationship_type + unresolved join mode.
	if !metricHasAttrs(rm, counter, map[string]string{
		telemetry.MetricDimensionRelationshipType: "ATTACHED_TO_VPC",
		telemetry.MetricDimensionJoinMode:         "unresolved",
	}) {
		t.Fatal("unresolved relationship must emit (relationship_type=ATTACHED_TO_VPC, join_mode=unresolved)")
	}
	// A target_type value must NEVER appear in the relationship_type label.
	for _, leaked := range []string{"aws_kms_key", "aws_vpc"} {
		if metricHasAttrs(rm, counter, map[string]string{telemetry.MetricDimensionRelationshipType: leaked}) {
			t.Fatalf("target_type %q leaked into the relationship_type label", leaked)
		}
	}
}

type stubAWSSiblingTargetLoader struct {
	snapshot cloudjoin.SiblingTargetSnapshot
	err      error
	requests []cloudjoin.SiblingTargetRequest
}

func (s *stubAWSSiblingTargetLoader) LoadSiblingTargets(_ context.Context, req cloudjoin.SiblingTargetRequest) (cloudjoin.SiblingTargetSnapshot, error) {
	s.requests = append(s.requests, req)
	if s.err != nil {
		return cloudjoin.SiblingTargetSnapshot{}, s.err
	}
	return s.snapshot, nil
}

type pollingAWSSiblingTargetLoader struct {
	*stubAWSSiblingTargetLoader
	scopeCalls int
}

func (p *pollingAWSSiblingTargetLoader) ListSiblingScopes(_ context.Context, _, _, _ string) ([]cloudjoin.SiblingTargetScope, error) {
	p.scopeCalls++
	if p.err != nil {
		return nil, p.err
	}
	return p.snapshot.Scopes, nil
}

func TestAWSRelationshipMaterializationHandlerCrossScopeTargets(t *testing.T) {
	t.Parallel()

	const (
		intentScope = "aws:111122223333:us-east-1:lambda"
		siblingKMS  = "aws:111122223333:us-east-1:kms"
		siblingEC2  = "aws:111122223333:us-east-1:ec2"
		fnARN       = "arn:aws:lambda:us-east-1:111122223333:function:orders"
		kmsARN      = "arn:aws:kms:us-east-1:111122223333:key/orders-key"
	)

	scopedRes := func(scopeID, resType, resID, arn string, anchors ...string) facts.Envelope {
		env := resourceEnvelope("111122223333", "us-east-1", resType, resID, arn, anchors...)
		env.ScopeID = scopeID
		return env
	}
	scopedRel := func(payload map[string]any) facts.Envelope {
		env := awsRelationshipEnvelope(payload)
		env.ScopeID = intentScope
		return env
	}

	source := scopedRes(intentScope, "aws_lambda_function", fnARN, fnARN)
	relKMS := scopedRel(map[string]any{
		"account_id":         "111122223333",
		"region":             "us-east-1",
		"relationship_type":  "USES_KMS_KEY",
		"source_resource_id": fnARN,
		"source_arn":         fnARN,
		"target_resource_id": kmsARN,
		"target_arn":         kmsARN,
		"target_type":        "aws_kms_key",
	})
	relSubnet := scopedRel(map[string]any{
		"account_id":         "111122223333",
		"region":             "us-east-1",
		"relationship_type":  "RUNS_IN_SUBNET",
		"source_resource_id": fnARN,
		"source_arn":         fnARN,
		"target_resource_id": "subnet-123",
		"target_type":        "aws_ec2_subnet",
	})
	relAnchor := scopedRel(map[string]any{
		"account_id":         "111122223333",
		"region":             "us-east-1",
		"relationship_type":  "USES_ANCHOR_TARGET",
		"source_resource_id": fnARN,
		"source_arn":         fnARN,
		"target_resource_id": "shared-cfg",
		"target_type":        "aws_kms_alias",
	})

	t.Run("resolves committed sibling scopes across ARN, resource_id, and anchor", func(t *testing.T) {
		t.Parallel()

		siblingTargetKMS := scopedRes(siblingKMS, "aws_kms_key", kmsARN, kmsARN, "shared-cfg")
		siblingTargetSubnet := scopedRes(siblingEC2, "aws_ec2_subnet", "subnet-123", "")
		loader := &stubAWSSiblingTargetLoader{
			snapshot: cloudjoin.SiblingTargetSnapshot{
				Scopes: []cloudjoin.SiblingTargetScope{
					{ScopeID: siblingKMS, ActiveGenerationID: "gen-kms-1", GenerationActive: true, NodesCommitted: true},
					{ScopeID: siblingEC2, ActiveGenerationID: "gen-ec2-1", GenerationActive: true, NodesCommitted: true},
				},
				Resources: map[string][]facts.Envelope{
					siblingKMS: {siblingTargetKMS},
					siblingEC2: {siblingTargetSubnet},
				},
			},
		}
		writer := &recordingCloudResourceEdgeWriter{}
		intent := reducercontract.Intent{
			IntentID:     "intent-aws-rel-cross-scope",
			Domain:       reducercontract.DomainAWSRelationshipMaterialization,
			ScopeID:      intentScope,
			GenerationID: "gen-lambda-1",
			EnqueuedAt:   time.Now().UTC(),
		}
		handler := AWSRelationshipMaterializationHandler{
			FactLoader:           &stubFactLoader{envelopes: []facts.Envelope{source, relKMS, relSubnet, relAnchor}},
			EdgeWriter:           writer,
			CrossScopeTargets:    loader,
			ReadinessLookup:      readyLookup(true, true),
			PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return true, nil },
		}

		res, err := handler.Handle(context.Background(), intent)
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if res.CanonicalWrites != 3 {
			t.Fatalf("CanonicalWrites = %d, want 3; writer rows=%#v", res.CanonicalWrites, writer.writtenRows)
		}
		if len(loader.requests) != 1 {
			t.Fatalf("loader requests = %d, want 1", len(loader.requests))
		}
		req := loader.requests[0]
		if req.AccountID != "111122223333" || req.Region != "us-east-1" || req.ExcludeScopeID != intentScope {
			t.Fatalf("unexpected request metadata: %+v", req)
		}
	})

	t.Run("defers bounded when pending or uncommitted sibling scope exists", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 9, 1, 10, 0, 0, 0, time.UTC)
		siblingTargetKMS := scopedRes(siblingKMS, "aws_kms_key", kmsARN, kmsARN)
		loader := &stubAWSSiblingTargetLoader{
			snapshot: cloudjoin.SiblingTargetSnapshot{
				Scopes: []cloudjoin.SiblingTargetScope{
					{ScopeID: siblingKMS, ActiveGenerationID: "gen-kms-1", GenerationActive: true, NodesCommitted: true},
					{ScopeID: siblingEC2, ActiveGenerationID: "gen-ec2-1", GenerationActive: true, NodesCommitted: false, GenerationPending: true},
				},
				Resources: map[string][]facts.Envelope{
					siblingKMS: {siblingTargetKMS},
				},
			},
		}
		writer := &recordingCloudResourceEdgeWriter{}
		ledger := &usesWaitLedger{rows: map[string]crossscope.ReadinessWait{}}
		intent := reducercontract.Intent{
			IntentID:       "intent-aws-rel-wait",
			Domain:         reducercontract.DomainAWSRelationshipMaterialization,
			ScopeID:        intentScope,
			GenerationID:   "gen-lambda-1",
			CycleStartedAt: now,
		}
		handler := AWSRelationshipMaterializationHandler{
			FactLoader:        &stubFactLoader{envelopes: []facts.Envelope{source, relKMS, relSubnet}},
			EdgeWriter:        writer,
			CrossScopeTargets: loader,
			ReadinessLookup:   readyLookup(true, true),
			ReadinessWaits:    ledger,
			ReadinessMaxWait:  10 * time.Minute,
			Now:               func() time.Time { return now },
		}

		_, err := handler.Handle(context.Background(), intent)
		var classified interface {
			Retryable() bool
			FailureClass() string
		}
		if err == nil || !errors.As(err, &classified) || !classified.Retryable() ||
			classified.FailureClass() != AWSRelationshipTargetNotReadyFailureClass {
			t.Fatalf("Handle() error = %v, want retryable %s defer", err, AWSRelationshipTargetNotReadyFailureClass)
		}
		// Partial commit MUST happen before returning the deferral.
		if len(writer.writtenRows) != 1 {
			t.Fatalf("expected 1 ready KMS edge committed before deferral, got %d", len(writer.writtenRows))
		}
	})

	t.Run("skips retract and rewrite on unchanged retry poll and abandoned wait", func(t *testing.T) {
		t.Parallel()

		clock := time.Date(2026, 9, 1, 10, 0, 0, 0, time.UTC)
		siblingTargetKMS := scopedRes(siblingKMS, "aws_kms_key", kmsARN, kmsARN)
		loader := &stubAWSSiblingTargetLoader{
			snapshot: cloudjoin.SiblingTargetSnapshot{
				Scopes: []cloudjoin.SiblingTargetScope{
					{ScopeID: siblingKMS, ActiveGenerationID: "gen-kms-1", GenerationActive: true, NodesCommitted: true},
					{ScopeID: siblingEC2, ActiveGenerationID: "gen-ec2-1", GenerationActive: true, NodesCommitted: false, GenerationPending: true},
				},
				Resources: map[string][]facts.Envelope{
					siblingKMS: {siblingTargetKMS},
				},
			},
		}
		ledger := &usesWaitLedger{rows: map[string]crossscope.ReadinessWait{}}
		intent := reducercontract.Intent{
			IntentID:       "intent-aws-rel-poll",
			Domain:         reducercontract.DomainAWSRelationshipMaterialization,
			ScopeID:        intentScope,
			GenerationID:   "gen-lambda-1",
			CycleStartedAt: clock,
		}
		firstWriter := &recordingCloudResourceEdgeWriter{}
		handler := AWSRelationshipMaterializationHandler{
			FactLoader:           &stubFactLoader{envelopes: []facts.Envelope{source, relKMS, relSubnet}},
			EdgeWriter:           firstWriter,
			CrossScopeTargets:    loader,
			ReadinessLookup:      readyLookup(true, true),
			PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return true, nil },
			ReadinessWaits:       ledger,
			ReadinessMaxWait:     10 * time.Minute,
			Now:                  func() time.Time { return clock },
		}

		// Initial evaluation commits ready KMS edge and defers.
		if _, err := handler.Handle(context.Background(), intent); err == nil {
			t.Fatal("initial Handle() error = nil, want retryable target not ready error")
		}
		if firstWriter.writeCalls != 1 || firstWriter.retractCalls != 1 {
			t.Fatalf("initial writes=%d retracts=%d, want 1/1", firstWriter.writeCalls, firstWriter.retractCalls)
		}

		// Unchanged retry poll within MaxWait must neither retract nor rewrite.
		clock = clock.Add(1 * time.Minute)
		pollWriter := &recordingCloudResourceEdgeWriter{}
		handler.EdgeWriter = pollWriter
		if _, err := handler.Handle(context.Background(), intent); err == nil {
			t.Fatal("unchanged poll Handle() error = nil, want retryable target not ready error")
		}
		if pollWriter.retractCalls != 0 || pollWriter.writeCalls != 0 {
			t.Fatalf("unchanged poll mutated graph: retractCalls=%d writeCalls=%d, want 0/0",
				pollWriter.retractCalls, pollWriter.writeCalls)
		}

		// Poll after MaxWait expires (abandoned) must commit wait settlement without retract/rewrite.
		clock = clock.Add(10 * time.Minute)
		abandonedWriter := &recordingCloudResourceEdgeWriter{}
		handler.EdgeWriter = abandonedWriter
		res, err := handler.Handle(context.Background(), intent)
		if err != nil {
			t.Fatalf("abandoned poll Handle() error = %v, want nil", err)
		}
		if abandonedWriter.retractCalls != 0 || abandonedWriter.writeCalls != 0 || res.CanonicalWrites != 0 {
			t.Fatalf("abandoned poll mutated graph: retractCalls=%d writeCalls=%d CanonicalWrites=%d, want 0/0/0",
				abandonedWriter.retractCalls, abandonedWriter.writeCalls, res.CanonicalWrites)
		}
	})

	t.Run("poll-eligible short-circuits fact load and edge writes via SiblingScopeLister", func(t *testing.T) {
		t.Parallel()

		clock := time.Date(2026, 9, 1, 10, 0, 0, 0, time.UTC)
		siblingTargetKMS := scopedRes(siblingKMS, "aws_kms_key", kmsARN, kmsARN)
		loader := &pollingAWSSiblingTargetLoader{
			stubAWSSiblingTargetLoader: &stubAWSSiblingTargetLoader{
				snapshot: cloudjoin.SiblingTargetSnapshot{
					Scopes: []cloudjoin.SiblingTargetScope{
						{ScopeID: siblingKMS, ActiveGenerationID: "gen-kms-1", GenerationActive: true, NodesCommitted: true},
						{ScopeID: siblingEC2, ActiveGenerationID: "gen-ec2-1", GenerationActive: true, NodesCommitted: false, GenerationPending: true},
					},
					Resources: map[string][]facts.Envelope{siblingKMS: {siblingTargetKMS}},
				},
			},
		}
		ledger := &usesWaitLedger{rows: map[string]crossscope.ReadinessWait{}}
		intent := reducercontract.Intent{
			IntentID:       "intent-aws-rel-fast-poll",
			Domain:         reducercontract.DomainAWSRelationshipMaterialization,
			ScopeID:        intentScope,
			GenerationID:   "gen-lambda-1",
			CycleStartedAt: clock,
		}
		factLoader := &stubFactLoader{envelopes: []facts.Envelope{source, relKMS, relSubnet}}
		firstWriter := &recordingCloudResourceEdgeWriter{}
		handler := AWSRelationshipMaterializationHandler{
			FactLoader:           factLoader,
			EdgeWriter:           firstWriter,
			CrossScopeTargets:    loader,
			ReadinessLookup:      readyLookup(true, true),
			PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return true, nil },
			ReadinessWaits:       ledger,
			ReadinessMaxWait:     10 * time.Minute,
			Now:                  func() time.Time { return clock },
		}

		if _, err := handler.Handle(context.Background(), intent); err == nil {
			t.Fatal("initial Handle() error = nil, want deferral")
		}
		initialLoads := factLoader.calls

		clock = clock.Add(1 * time.Minute)
		pollWriter := &recordingCloudResourceEdgeWriter{}
		handler.EdgeWriter = pollWriter
		if _, err := handler.Handle(context.Background(), intent); err == nil {
			t.Fatal("unchanged poll Handle() error = nil, want deferral")
		}
		if pollWriter.retractCalls != 0 || pollWriter.writeCalls != 0 {
			t.Fatalf("fast poll mutated graph: retractCalls=%d writeCalls=%d, want 0/0", pollWriter.retractCalls, pollWriter.writeCalls)
		}
		if factLoader.calls != initialLoads {
			t.Fatalf("fast poll reloaded facts: calls=%d, want %d", factLoader.calls, initialLoads)
		}
		if loader.scopeCalls != 1 {
			t.Fatalf("fast poll scopeCalls=%d, want 1", loader.scopeCalls)
		}
	})
}

type recordingIndirectExposureWriter struct {
	events                []string
	writeEdgeCalls        int
	writtenEdges          []map[string]any
	retractEdgeCalls      int
	retractScopeEdgeCalls int
	writeNodeCalls        int
	writtenNodes          []map[string]any
	retractNodeCalls      int
	retractScopeNodeCalls int
	lastEvidence          string
}

func (w *recordingIndirectExposureWriter) WriteIndirectExposureEdges(_ context.Context, rows []map[string]any, _, _, evidence string) error {
	w.events = append(w.events, "write_edges")
	w.writeEdgeCalls++
	w.writtenEdges = append(w.writtenEdges, rows...)
	w.lastEvidence = evidence
	return nil
}

func (w *recordingIndirectExposureWriter) RetractIndirectExposureEdges(_ context.Context, _ []string, _ string, evidence string) error {
	w.events = append(w.events, "retract_edges")
	w.retractEdgeCalls++
	w.lastEvidence = evidence
	return nil
}

func (w *recordingIndirectExposureWriter) RetractScopeIndirectExposureEdges(_ context.Context, _ []string, _ string, evidence string) error {
	w.events = append(w.events, "retract_scope_edges")
	w.retractScopeEdgeCalls++
	w.lastEvidence = evidence
	return nil
}

func (w *recordingIndirectExposureWriter) WriteIndirectExposureNodes(_ context.Context, rows []map[string]any, _, _, evidence string) error {
	w.events = append(w.events, "write_nodes")
	w.writeNodeCalls++
	w.writtenNodes = append(w.writtenNodes, rows...)
	w.lastEvidence = evidence
	return nil
}

func (w *recordingIndirectExposureWriter) RetractIndirectExposureNodes(_ context.Context, _ []string, _ string, evidence string) error {
	w.events = append(w.events, "retract_nodes")
	w.retractNodeCalls++
	w.lastEvidence = evidence
	return nil
}

func (w *recordingIndirectExposureWriter) RetractScopeIndirectExposureNodes(_ context.Context, _ []string, _ string, evidence string) error {
	w.events = append(w.events, "retract_scope_nodes")
	w.retractScopeNodeCalls++
	w.lastEvidence = evidence
	return nil
}

func TestAWSRelationshipMaterializationIndirectExposurePhase2AndEC2Readiness(t *testing.T) {
	t.Parallel()

	const (
		acct   = "111122223333"
		region = "us-east-1"
		albARN = "arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/pub-alb/1"
		lisARN = "arn:aws:elasticloadbalancing:us-east-1:111122223333:listener/app/pub-alb/1/l1"
		tgARN  = "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/tg/1"
	)

	alb := facts.Envelope{
		FactID: "f-alb", ScopeID: "scope-1", GenerationID: "gen-1", FactKind: "aws_resource", SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"account_id": acct, "region": region, "resource_type": "aws_elbv2_load_balancer",
			"resource_id": albARN, "arn": albARN,
			"attributes": map[string]any{"scheme": "internet-facing", "type": "application"},
		},
	}
	lis := facts.Envelope{
		FactID: "f-lis", ScopeID: "scope-1", GenerationID: "gen-1", FactKind: "aws_resource", SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"account_id": acct, "region": region, "resource_type": "aws_elbv2_listener",
			"resource_id": lisARN, "arn": lisARN,
			"attributes": map[string]any{"port": 443, "protocol": "HTTPS"},
		},
	}
	tg := facts.Envelope{
		FactID: "f-tg", ScopeID: "scope-1", GenerationID: "gen-1", FactKind: "aws_resource", SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"account_id": acct, "region": region, "resource_type": "aws_elbv2_target_group",
			"resource_id": tgARN, "arn": tgARN,
		},
	}
	ec2Posture := facts.Envelope{
		FactID: "f-ec2p", ScopeID: "scope-1", GenerationID: "gen-1", FactKind: "ec2_instance_posture", SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"account_id": acct, "region": region, "instance_id": "i-priv99",
			"arn": "arn:aws:ec2:us-east-1:111122223333:instance/i-priv99", "resource_type": "aws_ec2_instance",
			"public_ip_associated": false,
		},
	}
	rels := []facts.Envelope{
		awsRelationshipEnvelope(map[string]any{
			"account_id": acct, "region": region, "relationship_type": "elbv2_load_balancer_has_listener",
			"source_resource_id": albARN, "source_arn": albARN, "target_resource_id": lisARN, "target_arn": lisARN, "target_type": "aws_elbv2_listener",
		}),
		awsRelationshipEnvelope(map[string]any{
			"account_id": acct, "region": region, "relationship_type": "elbv2_listener_routes_to_target_group",
			"source_resource_id": lisARN, "source_arn": lisARN, "target_resource_id": tgARN, "target_arn": tgARN, "target_type": "aws_elbv2_target_group",
		}),
		awsRelationshipEnvelope(map[string]any{
			"account_id": acct, "region": region, "relationship_type": "elbv2_target_group_targets_instance",
			"source_resource_id": tgARN, "source_arn": tgARN, "target_resource_id": "i-priv99",
			"target_arn": "arn:aws:ec2:us-east-1:111122223333:instance/i-priv99", "target_type": "aws_ec2_instance",
		}),
	}
	allEnvs := append([]facts.Envelope{alb, lis, tg, ec2Posture}, rels...)

	t.Run("defers until ec2 instance nodes commit", func(t *testing.T) {
		t.Parallel()
		edgeWriter := &recordingCloudResourceEdgeWriter{}
		indirectWriter := &recordingIndirectExposureWriter{}
		lookup := func(key gpphase.PhaseKey, _ gpphase.Phase) (bool, bool) {
			if key.Keyspace == gpphase.KeyspaceCloudResourceUID && key.AcceptanceUnitID == "ec2_instance_node_materialization:scope-1" {
				return false, false
			}
			return true, true
		}
		handler := AWSRelationshipMaterializationHandler{
			FactLoader:             &stubFactLoader{envelopes: allEnvs},
			EdgeWriter:             edgeWriter,
			IndirectExposureWriter: indirectWriter,
			ReadinessLookup:        lookup,
		}
		_, err := handler.Handle(context.Background(), awsRelationshipIntent())
		if err == nil || !reducercontract.IsRetryable(err) {
			t.Fatalf("expected retryable error waiting for ec2 instance nodes, got %v", err)
		}
		if indirectWriter.writeEdgeCalls != 0 || indirectWriter.writeNodeCalls != 0 {
			t.Fatalf("indirect exposure wrote before ec2 instance nodes ready: %+v", indirectWriter)
		}
	})

	t.Run("writes phase 2 edges and nodes alongside untouched phase 1", func(t *testing.T) {
		t.Parallel()
		edgeWriter := &recordingCloudResourceEdgeWriter{}
		indirectWriter := &recordingIndirectExposureWriter{}
		handler := AWSRelationshipMaterializationHandler{
			FactLoader:             &stubFactLoader{envelopes: allEnvs},
			EdgeWriter:             edgeWriter,
			IndirectExposureWriter: indirectWriter,
			ReadinessLookup:        readyLookup(true, true),
			PriorGenerationCheck:   func(context.Context, string, string) (bool, error) { return true, nil },
		}
		res, err := handler.Handle(context.Background(), awsRelationshipIntent())
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if res.Status != reducercontract.ResultStatusSucceeded {
			t.Fatalf("status = %q, want succeeded", res.Status)
		}
		if edgeWriter.writeEvidence != awsRelationshipEvidenceSource {
			t.Fatalf("Phase 1 evidence = %q, want %q", edgeWriter.writeEvidence, awsRelationshipEvidenceSource)
		}
		if indirectWriter.retractEdgeCalls != 1 || indirectWriter.retractNodeCalls != 1 {
			t.Fatalf("expected Phase 2 prior-gen retract calls (1, 1), got (%d, %d)", indirectWriter.retractEdgeCalls, indirectWriter.retractNodeCalls)
		}
		if want := []string{"write_edges", "write_nodes", "retract_edges", "retract_nodes"}; !slices.Equal(indirectWriter.events, want) {
			t.Fatalf("Phase 2 indirect exposure call order = %v, want %v", indirectWriter.events, want)
		}
		if indirectWriter.writeEdgeCalls != 1 || len(indirectWriter.writtenEdges) != 1 ||
			indirectWriter.writeNodeCalls != 1 || len(indirectWriter.writtenNodes) != 1 {
			t.Fatalf("expected 1 indirect edge and 1 indirect node row, got edges=%+v nodes=%+v", indirectWriter.writtenEdges, indirectWriter.writtenNodes)
		}
		if indirectWriter.lastEvidence != internetexposure.IndirectExposureEvidenceSource {
			t.Fatalf("Phase 2 evidence = %q, want %q", indirectWriter.lastEvidence, internetexposure.IndirectExposureEvidenceSource)
		}
	})

	t.Run("prior-generation retract clears indirect exposure when new generation has zero paths", func(t *testing.T) {
		t.Parallel()
		edgeWriter := &recordingCloudResourceEdgeWriter{}
		indirectWriter := &recordingIndirectExposureWriter{}
		handler := AWSRelationshipMaterializationHandler{
			FactLoader:             &stubFactLoader{envelopes: nil},
			EdgeWriter:             edgeWriter,
			IndirectExposureWriter: indirectWriter,
			ReadinessLookup:        readyLookup(true, true),
			PriorGenerationCheck:   func(context.Context, string, string) (bool, error) { return true, nil },
		}
		if _, err := handler.Handle(context.Background(), awsRelationshipIntent()); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if indirectWriter.retractEdgeCalls != 1 || indirectWriter.retractNodeCalls != 1 {
			t.Fatalf("expected retract calls (1, 1) on empty gen-2, got (%d, %d)", indirectWriter.retractEdgeCalls, indirectWriter.retractNodeCalls)
		}
		if indirectWriter.writeEdgeCalls != 0 || indirectWriter.writeNodeCalls != 0 {
			t.Fatalf("expected 0 writes on empty gen-2, got (%d, %d)", indirectWriter.writeEdgeCalls, indirectWriter.writeNodeCalls)
		}
	})
}

type globalAndCloudflareStubLoader struct {
	*stubAWSSiblingTargetLoader
	globalEnvs  []facts.Envelope
	globalErr   error
	globalCalls int
	cfWAFEnvs   []facts.Envelope
	cfWAFErr    error
	cfWAFCalls  int
}

func (g *globalAndCloudflareStubLoader) LoadGlobalExposureTargets(_ context.Context, _, _ string) (cloudjoin.GlobalExposureTargetResult, error) {
	g.globalCalls++
	if g.globalErr != nil {
		return cloudjoin.GlobalExposureTargetResult{}, g.globalErr
	}
	return cloudjoin.GlobalExposureTargetResult{Envelopes: g.globalEnvs}, nil
}

func (g *globalAndCloudflareStubLoader) LoadCloudflareWAFRulesets(_ context.Context) (cloudjoin.CloudflareWAFRulesetResult, error) {
	g.cfWAFCalls++
	if g.cfWAFErr != nil {
		return cloudjoin.CloudflareWAFRulesetResult{}, g.cfWAFErr
	}
	return cloudjoin.CloudflareWAFRulesetResult{Envelopes: g.cfWAFEnvs}, nil
}

func TestAWSRelationshipMaterializationSplitSliceELBv2AndGhostTargetsDoNotDeadlock(t *testing.T) {
	t.Parallel()

	const (
		acct       = "111122223333"
		region     = "us-east-1"
		elbv2Scope = "aws:111122223333:us-east-1:elbv2"
		ec2Scope   = "aws:111122223333:us-east-1:ec2"
		albARN     = "arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/split-alb/1"
		lisARN     = "arn:aws:elasticloadbalancing:us-east-1:111122223333:listener/app/split-alb/1/l1"
		tgARN      = "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/split-tg/1"
	)

	scopedRes := func(scopeID, factID, resType, resID, arn string, attrs map[string]any) facts.Envelope {
		env := facts.Envelope{
			FactID: factID, ScopeID: scopeID, GenerationID: "gen-1", FactKind: "aws_resource", SchemaVersion: "1.0.0",
			Payload: map[string]any{
				"account_id": acct, "region": region, "resource_type": resType,
				"resource_id": resID, "arn": arn,
			},
		}
		if attrs != nil {
			env.Payload["attributes"] = attrs
		}
		return env
	}
	scopedRel := func(relType, srcID, srcARN, dstID, dstARN, dstType string) facts.Envelope {
		env := awsRelationshipEnvelope(map[string]any{
			"account_id": acct, "region": region, "relationship_type": relType,
			"source_resource_id": srcID, "source_arn": srcARN,
			"target_resource_id": dstID, "target_arn": dstARN, "target_type": dstType,
		})
		env.ScopeID = elbv2Scope
		return env
	}

	elbv2Envs := []facts.Envelope{
		scopedRes(elbv2Scope, "f-alb", "aws_elbv2_load_balancer", albARN, albARN, map[string]any{"scheme": "internet-facing", "type": "application"}),
		scopedRes(elbv2Scope, "f-lis", "aws_elbv2_listener", lisARN, lisARN, map[string]any{"port": 443, "protocol": "HTTPS"}),
		scopedRes(elbv2Scope, "f-tg", "aws_elbv2_target_group", tgARN, tgARN, nil),
		scopedRel("elbv2_load_balancer_has_listener", albARN, albARN, lisARN, lisARN, "aws_elbv2_listener"),
		scopedRel("elbv2_listener_routes_to_target_group", lisARN, lisARN, tgARN, tgARN, "aws_elbv2_target_group"),
		scopedRel("elbv2_target_group_targets_instance", tgARN, tgARN, "i-sib01", "arn:aws:ec2:us-east-1:111122223333:instance/i-sib01", "aws_ec2_instance"),
	}

	neverLocalEC2Ready := func(key gpphase.PhaseKey, _ gpphase.Phase) (bool, bool) {
		if key.Keyspace == gpphase.KeyspaceCloudResourceUID && key.AcceptanceUnitID == "ec2_instance_node_materialization:"+elbv2Scope {
			return false, false
		}
		return true, true
	}

	t.Run("split-slice elbv2 referencing sibling ec2 does not wait on local ec2_instance_node_materialization", func(t *testing.T) {
		t.Parallel()
		siblingEC2 := scopedRes(ec2Scope, "f-sib-ec2", "aws_ec2_instance", "i-sib01", "arn:aws:ec2:us-east-1:111122223333:instance/i-sib01", nil)
		edgeWriter := &recordingCloudResourceEdgeWriter{}
		indirectWriter := &recordingIndirectExposureWriter{}
		handler := AWSRelationshipMaterializationHandler{
			FactLoader: &stubFactLoader{envelopes: elbv2Envs},
			EdgeWriter: edgeWriter,
			CrossScopeTargets: &stubAWSSiblingTargetLoader{
				snapshot: cloudjoin.SiblingTargetSnapshot{
					Scopes: []cloudjoin.SiblingTargetScope{{
						ScopeID: ec2Scope, ActiveGenerationID: "gen-ec2-1", GenerationActive: true, NodesCommitted: true,
					}},
					Resources: map[string][]facts.Envelope{ec2Scope: {siblingEC2}},
				},
			},
			IndirectExposureWriter: indirectWriter,
			ReadinessLookup:        neverLocalEC2Ready,
		}
		intent := awsRelationshipIntent()
		intent.ScopeID = elbv2Scope
		intent.EntityKeys = []string{"aws_resource_materialization:" + elbv2Scope}
		res, err := handler.Handle(context.Background(), intent)
		if err != nil {
			t.Fatalf("split-slice :elbv2 must not deadlock waiting on local ec2_instance_node_materialization, got %v", err)
		}
		if res.Status != reducercontract.ResultStatusSucceeded {
			t.Fatalf("status = %q, want succeeded", res.Status)
		}
		if len(indirectWriter.writtenEdges) != 1 || len(indirectWriter.writtenNodes) != 1 {
			t.Fatalf("expected sibling EC2 indirect exposure edge+node, got edges=%+v nodes=%+v", indirectWriter.writtenEdges, indirectWriter.writtenNodes)
		}
	})

	t.Run("ghost or terminated target instance without live local EC2 inventory does not stall", func(t *testing.T) {
		t.Parallel()
		ghostTG := scopedRes(elbv2Scope, "f-tg-ghost", "aws_elbv2_target_group", tgARN, tgARN, nil)
		reapedEC2 := scopedRes(elbv2Scope, "f-ec2-dead", "aws_ec2_instance", "i-sib01", "arn:aws:ec2:us-east-1:111122223333:instance/i-sib01", nil)
		reapedEC2.IsTombstone = true
		ghostRel := scopedRel("elbv2_target_group_targets_instance", tgARN, tgARN, "i-sib01", "arn:aws:ec2:us-east-1:111122223333:instance/i-sib01", "aws_ec2_instance")
		edgeWriter := &recordingCloudResourceEdgeWriter{}
		indirectWriter := &recordingIndirectExposureWriter{}
		handler := AWSRelationshipMaterializationHandler{
			FactLoader:             &stubFactLoader{envelopes: []facts.Envelope{ghostTG, reapedEC2, ghostRel}},
			EdgeWriter:             edgeWriter,
			IndirectExposureWriter: indirectWriter,
			ReadinessLookup:        neverLocalEC2Ready,
		}
		intent := awsRelationshipIntent()
		intent.ScopeID = elbv2Scope
		intent.EntityKeys = []string{"aws_resource_materialization:" + elbv2Scope}
		if _, err := handler.Handle(context.Background(), intent); err != nil {
			t.Fatalf("terminated/ghost target instance must not stall waiting on ec2_instance_node_materialization, got %v", err)
		}
	})
}

func TestAWSRelationshipMaterializationGlobalCloudFrontAndCloudflareWAF(t *testing.T) {
	t.Parallel()

	const (
		acct       = "111122223333"
		region     = "us-east-1"
		elbv2Scope = "aws:111122223333:us-east-1:elbv2"
		ec2Scope   = "aws:111122223333:us-east-1:ec2"
		rdsScope   = "aws:111122223333:us-east-1:rds"
		globalCF   = "aws:111122223333:aws-global:cloudfront"
		albARN     = "arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/cf-alb/1"
		lisARN     = "arn:aws:elasticloadbalancing:us-east-1:111122223333:listener/app/cf-alb/1/l1"
		tgARN      = "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/cf-tg/1"
		asgARN     = "arn:aws:autoscaling:us-east-1:111122223333:autoScalingGroup:1:autoScalingGroupName/cf-asg"
		wafARN     = "arn:aws:wafv2:us-east-1:111122223333:regional/webacl/cf-alb-waf/w1"
		cfARN      = "arn:aws:cloudfront::111122223333:distribution/ECFGLOBAL1"
	)

	scopedRes := func(scopeID, factID, rgn, resType, resID, arn string, attrs map[string]any) facts.Envelope {
		env := facts.Envelope{
			FactID: factID, ScopeID: scopeID, GenerationID: "gen-1", FactKind: "aws_resource", SchemaVersion: "1.0.0",
			Payload: map[string]any{
				"account_id": acct, "region": rgn, "resource_type": resType,
				"resource_id": resID, "arn": arn,
			},
		}
		if attrs != nil {
			env.Payload["attributes"] = attrs
		}
		return env
	}
	scopedRel := func(relType, srcID, srcARN, dstID, dstARN, dstType string) facts.Envelope {
		env := awsRelationshipEnvelope(map[string]any{
			"account_id": acct, "region": region, "relationship_type": relType,
			"source_resource_id": srcID, "source_arn": srcARN,
			"target_resource_id": dstID, "target_arn": dstARN, "target_type": dstType,
		})
		env.ScopeID = elbv2Scope
		return env
	}

	localEnvs := []facts.Envelope{
		scopedRes(elbv2Scope, "f-alb", region, "aws_elbv2_load_balancer", albARN, albARN, map[string]any{
			"scheme": "internet-facing", "type": "application", "dns_name": "cf-alb-1.us-east-1.elb.amazonaws.com",
		}),
		scopedRes(elbv2Scope, "f-alb-waf", region, "aws_wafv2_web_acl", wafARN, wafARN, map[string]any{
			"scope": "REGIONAL", "has_l7_managed_rules": true,
		}),
		scopedRes(elbv2Scope, "f-lis", region, "aws_elbv2_listener", lisARN, lisARN, map[string]any{"port": 443, "protocol": "HTTPS"}),
		scopedRes(elbv2Scope, "f-tg", region, "aws_elbv2_target_group", tgARN, tgARN, nil),
		scopedRes(elbv2Scope, "f-asg", region, "aws_autoscaling_group", asgARN, asgARN, map[string]any{
			"instance_ids": []any{"i-asgfb1"},
		}),
		scopedRel("wafv2_web_acl_protects_resource", wafARN, wafARN, albARN, albARN, "aws_elbv2_load_balancer"),
		scopedRel("elbv2_load_balancer_has_listener", albARN, albARN, lisARN, lisARN, "aws_elbv2_listener"),
		scopedRel("elbv2_listener_routes_to_target_group", lisARN, lisARN, tgARN, tgARN, "aws_elbv2_target_group"),
		scopedRel("autoscaling_group_attached_to_target_group", asgARN, asgARN, tgARN, tgARN, "aws_elbv2_target_group"),
	}

	siblingEC2 := scopedRes(ec2Scope, "f-ec2", region, "aws_ec2_instance", "i-asgfb1", "arn:aws:ec2:us-east-1:111122223333:instance/i-asgfb1", nil)
	globalCFDist := scopedRes(globalCF, "f-cf", "aws-global", "aws_cloudfront_distribution", cfARN, cfARN, map[string]any{
		"enabled": true,
		"aliases": []any{"edge.example.com"},
		"origins": []any{map[string]any{
			"id":                  "alb-origin",
			"domain_name":         "cf-alb-1.us-east-1.elb.amazonaws.com",
			"custom_header_names": []any{"X-Origin-Secret"},
		}},
	})
	cfWAF := facts.Envelope{
		FactID: "f-cf-waf", ScopeID: "cloudflare:cf-acct-1", GenerationID: "cf-gen-1",
		FactKind: "cloudflare_waf_ruleset", SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"account_id":           "cf-acct-1",
			"ruleset_id":           "rs-1",
			"name":                 "CF Managed WAF",
			"kind":                 "zone",
			"phase":                "http_request_firewall_managed",
			"zone_name":            "edge.example.com",
			"enabled":              true,
			"managed_ruleset_refs": []any{"cf_managed"},
		},
	}

	edgeWriter := &recordingCloudResourceEdgeWriter{}
	indirectWriter := &recordingIndirectExposureWriter{}
	loader := &globalAndCloudflareStubLoader{
		stubAWSSiblingTargetLoader: &stubAWSSiblingTargetLoader{
			snapshot: cloudjoin.SiblingTargetSnapshot{
				Scopes: []cloudjoin.SiblingTargetScope{{
					ScopeID: ec2Scope, ActiveGenerationID: "gen-ec2-1", GenerationActive: true, NodesCommitted: true,
				}},
				Resources: map[string][]facts.Envelope{ec2Scope: {siblingEC2}},
			},
		},
		globalEnvs: []facts.Envelope{globalCFDist},
		cfWAFEnvs:  []facts.Envelope{cfWAF},
	}

	handler := AWSRelationshipMaterializationHandler{
		FactLoader:             &stubFactLoader{envelopes: localEnvs},
		EdgeWriter:             edgeWriter,
		CrossScopeTargets:      loader,
		GlobalExposureTargets:  loader,
		CloudflareWAF:          loader,
		IndirectExposureWriter: indirectWriter,
		ReadinessLookup:        readyLookup(true, true),
	}
	intent := awsRelationshipIntent()
	intent.ScopeID = elbv2Scope
	intent.EntityKeys = []string{"aws_resource_materialization:" + elbv2Scope}
	if _, err := handler.Handle(context.Background(), intent); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}

	cfUID := cloudjoin.CloudResourceUID(acct, "aws-global", "aws_cloudfront_distribution", cfARN)
	var cfEdge map[string]any
	for _, edge := range indirectWriter.writtenEdges {
		if edge["entry_point_uid"] == cfUID {
			cfEdge = edge
			break
		}
	}
	if cfEdge == nil {
		t.Fatalf("expected aws-global CloudFront EXPOSED_VIA edge across split scopes + ASG InstanceIDs fallback, got %+v", indirectWriter.writtenEdges)
	}
	if cfEdge["exposure_mode"] != internetexposure.ExposureModeCloudFrontOrigin ||
		cfEdge["waf_posture"] != internetexposure.WAFPostureProtectedL7 ||
		cfEdge["origin_bypass_risk"] != false {
		t.Fatalf("unexpected CloudFront + Cloudflare WAF edge posture: %+v", cfEdge)
	}

	// Failing global or Cloudflare WAF loaders must propagate typed errors rather than degrading silently.
	errGlobal := errors.New("global cloudfront store unavailable")
	errGlobalLoader := &globalAndCloudflareStubLoader{
		stubAWSSiblingTargetLoader: loader.stubAWSSiblingTargetLoader,
		globalErr:                  errGlobal,
	}
	handler.CrossScopeTargets = errGlobalLoader
	handler.GlobalExposureTargets = errGlobalLoader
	handler.CloudflareWAF = errGlobalLoader
	if _, err := handler.Handle(context.Background(), intent); !errors.Is(err, errGlobal) {
		t.Fatalf("expected wrapped global exposure error %v, got %v", errGlobal, err)
	}

	errCF := errors.New("cloudflare waf store unavailable")
	errCFLoader := &globalAndCloudflareStubLoader{
		stubAWSSiblingTargetLoader: loader.stubAWSSiblingTargetLoader,
		globalEnvs:                 []facts.Envelope{globalCFDist},
		cfWAFErr:                   errCF,
	}
	handler.CrossScopeTargets = errCFLoader
	handler.GlobalExposureTargets = errCFLoader
	handler.CloudflareWAF = errCFLoader
	if _, err := handler.Handle(context.Background(), intent); !errors.Is(err, errCF) {
		t.Fatalf("expected wrapped cloudflare WAF error %v, got %v", errCF, err)
	}
}

func TestAWSRelationshipMaterializationDefersSkipPhase2CrossScopePostgresLoads(t *testing.T) {
	t.Parallel()

	const (
		acct       = "111122223333"
		region     = "us-east-1"
		elbv2Scope = "aws:111122223333:us-east-1:elbv2"
		ec2Scope   = "aws:111122223333:us-east-1:ec2"
		rdsScope   = "aws:111122223333:us-east-1:rds"
		globalCF   = "aws:111122223333:aws-global:cloudfront"
		albARN     = "arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/defer-alb/1"
		lisARN     = "arn:aws:elasticloadbalancing:us-east-1:111122223333:listener/app/defer-alb/1/l1"
		tgARN      = "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/defer-tg/1"
		asgARN     = "arn:aws:autoscaling:us-east-1:111122223333:autoScalingGroup:1:autoScalingGroupName/defer-asg"
		cfARN      = "arn:aws:cloudfront::111122223333:distribution/ECFDEFER1"
	)

	scopedRes := func(scopeID, factID, rgn, resType, resID, arn string, attrs map[string]any) facts.Envelope {
		env := facts.Envelope{
			FactID: factID, ScopeID: scopeID, GenerationID: "gen-1", FactKind: "aws_resource", SchemaVersion: "1.0.0",
			Payload: map[string]any{
				"account_id": acct, "region": rgn, "resource_type": resType,
				"resource_id": resID, "arn": arn,
			},
		}
		if attrs != nil {
			env.Payload["attributes"] = attrs
		}
		return env
	}
	scopedRel := func(relType, srcID, srcARN, dstID, dstARN, dstType string) facts.Envelope {
		env := awsRelationshipEnvelope(map[string]any{
			"account_id": acct, "region": region, "relationship_type": relType,
			"source_resource_id": srcID, "source_arn": srcARN,
			"target_resource_id": dstID, "target_arn": dstARN, "target_type": dstType,
		})
		env.ScopeID = elbv2Scope
		return env
	}

	// Include a relationship whose target lives in an uncommitted pending ec2 sibling scope
	// alongside an ASG->EC2 indirect exposure chain and a malformed ec2_instance_posture fact.
	localEnvs := []facts.Envelope{
		scopedRes(elbv2Scope, "f-alb", region, "aws_elbv2_load_balancer", albARN, albARN, map[string]any{
			"scheme": "internet-facing", "type": "application", "dns_name": "defer-alb-1.us-east-1.elb.amazonaws.com",
		}),
		scopedRes(elbv2Scope, "f-lis", region, "aws_elbv2_listener", lisARN, lisARN, map[string]any{"port": 443, "protocol": "HTTPS"}),
		scopedRes(elbv2Scope, "f-tg", region, "aws_elbv2_target_group", tgARN, tgARN, nil),
		scopedRes(elbv2Scope, "f-asg", region, "aws_autoscaling_group", asgARN, asgARN, map[string]any{
			"instance_ids": []any{"i-defer-ready"},
		}),
		// Malformed ec2_instance_posture missing required account_id -> quarantined in Phase 2.
		{
			FactID: "f-bad-posture", ScopeID: elbv2Scope, GenerationID: "gen-1",
			FactKind: "ec2_instance_posture", SchemaVersion: "1.0.0",
			Payload: map[string]any{"region": region, "instance_id": "i-bad"},
		},
		scopedRel("elbv2_load_balancer_has_listener", albARN, albARN, lisARN, lisARN, "aws_elbv2_listener"),
		scopedRel("elbv2_listener_routes_to_target_group", lisARN, lisARN, tgARN, tgARN, "aws_elbv2_target_group"),
		scopedRel("autoscaling_group_attached_to_target_group", asgARN, asgARN, tgARN, tgARN, "aws_elbv2_target_group"),
		// Unresolved target waiting for uncommitted sibling ec2 scope -> drives Commit=true then Commit=false on retry.
		scopedRel("elbv2_target_group_targets_instance", tgARN, tgARN, "i-pending", "arn:aws:ec2:us-east-1:111122223333:instance/i-pending", "aws_ec2_instance"),
	}

	globalCFDist := scopedRes(globalCF, "f-cf", "aws-global", "aws_cloudfront_distribution", cfARN, cfARN, map[string]any{
		"enabled": true,
		"aliases": []any{"defer.example.com"},
		"origins": []any{map[string]any{
			"id":          "alb-origin",
			"domain_name": "defer-alb-1.us-east-1.elb.amazonaws.com",
		}},
	})
	cfWAF := facts.Envelope{
		FactID: "f-cf-waf", ScopeID: "cloudflare:cf-acct-1", GenerationID: "cf-gen-1",
		FactKind: "cloudflare_waf_ruleset", SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"account_id":           "cf-acct-1",
			"ruleset_id":           "rs-defer",
			"name":                 "CF Managed WAF",
			"kind":                 "zone",
			"phase":                "http_request_firewall_managed",
			"zone_name":            "defer.example.com",
			"enabled":              true,
			"managed_ruleset_refs": []any{"cf_managed"},
		},
	}

	siblingEC2 := scopedRes(ec2Scope, "f-ec2-ready", region, "aws_ec2_instance", "i-defer-ready", "arn:aws:ec2:us-east-1:111122223333:instance/i-defer-ready", nil)
	clock := time.Date(2026, 9, 1, 10, 0, 0, 0, time.UTC)
	loader := &globalAndCloudflareStubLoader{
		stubAWSSiblingTargetLoader: &stubAWSSiblingTargetLoader{
			snapshot: cloudjoin.SiblingTargetSnapshot{
				Scopes: []cloudjoin.SiblingTargetScope{
					{ScopeID: ec2Scope, ActiveGenerationID: "gen-ec2-1", GenerationActive: true, NodesCommitted: true},
					{ScopeID: rdsScope, ActiveGenerationID: "gen-rds-1", GenerationActive: true, NodesCommitted: false, GenerationPending: true},
				},
				Resources: map[string][]facts.Envelope{ec2Scope: {siblingEC2}},
			},
		},
		globalEnvs: []facts.Envelope{globalCFDist},
		cfWAFEnvs:  []facts.Envelope{cfWAF},
	}
	ledger := &usesWaitLedger{rows: map[string]crossscope.ReadinessWait{}}
	edgeWriter := &recordingCloudResourceEdgeWriter{}
	indirectWriter := &recordingIndirectExposureWriter{}

	handler := AWSRelationshipMaterializationHandler{
		FactLoader:             &stubFactLoader{envelopes: localEnvs},
		EdgeWriter:             edgeWriter,
		CrossScopeTargets:      loader,
		GlobalExposureTargets:  loader,
		CloudflareWAF:          loader,
		IndirectExposureWriter: indirectWriter,
		ReadinessLookup:        readyLookup(true, true),
		PriorGenerationCheck:   func(context.Context, string, string) (bool, error) { return true, nil },
		ReadinessWaits:         ledger,
		ReadinessMaxWait:       10 * time.Minute,
		Now:                    func() time.Time { return clock },
	}
	intent := awsRelationshipIntent()
	intent.ScopeID = elbv2Scope
	intent.EntityKeys = []string{"aws_resource_materialization:" + elbv2Scope}
	intent.CycleStartedAt = clock

	// 1. Initial evaluation commits (waitDecision.Commit == true) and defers: executes Phase 2 cross-scope loads once.
	if _, err := handler.Handle(context.Background(), intent); err == nil || !reducercontract.IsRetryable(err) {
		t.Fatalf("initial Handle() error = %v, want retryable target-not-ready deferral", err)
	}
	if loader.globalCalls != 1 || loader.cfWAFCalls != 1 {
		t.Fatalf("initial Commit=true cross-scope calls = (global=%d, cf=%d), want (1, 1)", loader.globalCalls, loader.cfWAFCalls)
	}
	if indirectWriter.writeEdgeCalls != 1 {
		t.Fatalf("initial Commit=true indirect edge write calls = %d, want 1", indirectWriter.writeEdgeCalls)
	}

	// 2. Unchanged retry poll (waitDecision.Commit == false, waitDecision.Defer == true):
	// MUST execute ZERO GlobalExposureTargets and ZERO CloudflareWAF queries.
	loader.globalCalls = 0
	loader.cfWAFCalls = 0
	clock = clock.Add(1 * time.Minute)
	if _, err := handler.Handle(context.Background(), intent); err == nil || !reducercontract.IsRetryable(err) {
		t.Fatalf("deferred poll Handle() error = %v, want retryable deferral", err)
	}
	if loader.globalCalls != 0 || loader.cfWAFCalls != 0 {
		t.Fatalf("deferred poll (Commit=false) executed cross-scope loads: global=%d cf=%d, want (0, 0)", loader.globalCalls, loader.cfWAFCalls)
	}
	if indirectWriter.writeEdgeCalls != 1 {
		t.Fatalf("deferred poll must not write Phase 2 edges, got calls=%d", indirectWriter.writeEdgeCalls)
	}

	// 3. Abandoned poll after MaxWait (waitDecision.Commit == false, waitDecision.Defer == false):
	// MUST ALSO execute ZERO GlobalExposureTargets and ZERO CloudflareWAF queries.
	clock = clock.Add(10 * time.Minute)
	res, err := handler.Handle(context.Background(), intent)
	if err != nil {
		t.Fatalf("abandoned poll Handle() error = %v, want nil", err)
	}
	if res.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("abandoned poll status = %q, want succeeded", res.Status)
	}
	if loader.globalCalls != 0 || loader.cfWAFCalls != 0 {
		t.Fatalf("abandoned poll (Commit=false) executed cross-scope loads: global=%d cf=%d, want (0, 0)", loader.globalCalls, loader.cfWAFCalls)
	}

	// 4. Subsequent committing intent (e.g. new generation) executes loads and accounts Phase 2 quarantined facts accurately.
	intent2 := intent
	intent2.GenerationID = "gen-2"
	intent2.CycleStartedAt = clock
	loader.globalCalls = 0
	loader.cfWAFCalls = 0
	loader.snapshot.Scopes = nil
	res2, err := handler.Handle(context.Background(), intent2)
	if err != nil {
		t.Fatalf("committing gen-2 Handle() error = %v", err)
	}
	if loader.globalCalls != 1 || loader.cfWAFCalls != 1 {
		t.Fatalf("committing gen-2 cross-scope calls = (global=%d, cf=%d), want (1, 1)", loader.globalCalls, loader.cfWAFCalls)
	}
	if res2.SubSignals["input_invalid_facts"] != 1 {
		t.Fatalf("committing gen-2 SubSignals[input_invalid_facts] = %v, want 1", res2.SubSignals["input_invalid_facts"])
	}
}

func TestAWSRelationshipMaterializationSameGenRecommitShrinkRetractsBeforeWrite(t *testing.T) {
	t.Parallel()

	const (
		acct   = "111122223333"
		region = "us-east-1"
		albARN = "arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/shrink-alb/1"
		lisARN = "arn:aws:elasticloadbalancing:us-east-1:111122223333:listener/app/shrink-alb/1/l1"
		tgARN  = "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/shrink-tg/1"
	)

	alb := facts.Envelope{
		FactID: "f-alb", ScopeID: "scope-1", GenerationID: "gen-1", FactKind: "aws_resource", SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"account_id": acct, "region": region, "resource_type": "aws_elbv2_load_balancer",
			"resource_id": albARN, "arn": albARN,
			"attributes": map[string]any{"scheme": "internet-facing", "type": "application"},
		},
	}
	lis := facts.Envelope{
		FactID: "f-lis", ScopeID: "scope-1", GenerationID: "gen-1", FactKind: "aws_resource", SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"account_id": acct, "region": region, "resource_type": "aws_elbv2_listener",
			"resource_id": lisARN, "arn": lisARN,
			"attributes": map[string]any{"port": 443, "protocol": "HTTPS"},
		},
	}
	tg := facts.Envelope{
		FactID: "f-tg", ScopeID: "scope-1", GenerationID: "gen-1", FactKind: "aws_resource", SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"account_id": acct, "region": region, "resource_type": "aws_elbv2_target_group",
			"resource_id": tgARN, "arn": tgARN,
		},
	}
	ec2Posture := facts.Envelope{
		FactID: "f-ec2p", ScopeID: "scope-1", GenerationID: "gen-1", FactKind: "ec2_instance_posture", SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"account_id": acct, "region": region, "instance_id": "i-shrink-1",
			"arn": "arn:aws:ec2:us-east-1:111122223333:instance/i-shrink-1", "resource_type": "aws_ec2_instance",
			"public_ip_associated": false,
		},
	}
	rels := []facts.Envelope{
		awsRelationshipEnvelope(map[string]any{
			"account_id": acct, "region": region, "relationship_type": "elbv2_load_balancer_has_listener",
			"source_resource_id": albARN, "source_arn": albARN, "target_resource_id": lisARN, "target_arn": lisARN, "target_type": "aws_elbv2_listener",
		}),
		awsRelationshipEnvelope(map[string]any{
			"account_id": acct, "region": region, "relationship_type": "elbv2_listener_routes_to_target_group",
			"source_resource_id": lisARN, "source_arn": lisARN, "target_resource_id": tgARN, "target_arn": tgARN, "target_type": "aws_elbv2_target_group",
		}),
		awsRelationshipEnvelope(map[string]any{
			"account_id": acct, "region": region, "relationship_type": "elbv2_target_group_targets_instance",
			"source_resource_id": tgARN, "source_arn": tgARN, "target_resource_id": "i-shrink-1",
			"target_arn": "arn:aws:ec2:us-east-1:111122223333:instance/i-shrink-1", "target_type": "aws_ec2_instance",
		}),
	}
	allEnvs := append([]facts.Envelope{alb, lis, tg, ec2Posture}, rels...)

	now := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	ledger := &usesWaitLedger{rows: map[string]crossscope.ReadinessWait{
		"scope-1|" + string(reducercontract.DomainAWSRelationshipMaterialization): {
			ScopeID:               "scope-1",
			Domain:                reducercontract.DomainAWSRelationshipMaterialization,
			FirstDeferredAt:       now,
			CommittedGenerationID: "gen-1",
		},
	}}
	indirectWriter := &recordingIndirectExposureWriter{}
	handler := AWSRelationshipMaterializationHandler{
		FactLoader:             &stubFactLoader{envelopes: allEnvs},
		EdgeWriter:             &recordingCloudResourceEdgeWriter{},
		IndirectExposureWriter: indirectWriter,
		ReadinessLookup:        readyLookup(true, true),
		PriorGenerationCheck:   func(context.Context, string, string) (bool, error) { return false, nil },
		ReadinessWaits:         ledger,
		Now:                    func() time.Time { return now.Add(time.Minute) },
	}
	intent := awsRelationshipIntent()
	intent.CycleStartedAt = now.Add(time.Minute)
	if _, err := handler.Handle(context.Background(), intent); err != nil {
		t.Fatalf("same-gen recommit Handle() error = %v", err)
	}
	want := []string{"retract_scope_edges", "retract_scope_nodes", "write_edges", "write_nodes"}
	if !slices.Equal(indirectWriter.events, want) {
		t.Fatalf("same-gen recommit Phase 2 call order = %v, want %v", indirectWriter.events, want)
	}

	// Same-generation completion_wake shrink (even with no wait row and no prior generation) must also retract scope-wide before writing.
	wakeWriter := &recordingIndirectExposureWriter{}
	wakeHandler := AWSRelationshipMaterializationHandler{
		FactLoader:             &stubFactLoader{envelopes: nil},
		EdgeWriter:             &recordingCloudResourceEdgeWriter{},
		IndirectExposureWriter: wakeWriter,
		ReadinessLookup:        readyLookup(true, true),
		PriorGenerationCheck:   func(context.Context, string, string) (bool, error) { return false, nil },
	}
	wakeIntent := awsRelationshipIntent()
	wakeIntent.RequeueReason = "completion_wake"
	if _, err := wakeHandler.Handle(context.Background(), wakeIntent); err != nil {
		t.Fatalf("completion_wake Handle() error = %v", err)
	}
	wantWake := []string{"retract_scope_edges", "retract_scope_nodes"}
	if !slices.Equal(wakeWriter.events, wantWake) {
		t.Fatalf("completion_wake empty shrink Phase 2 order = %v, want %v", wakeWriter.events, wantWake)
	}
}

func TestAWSRelationshipMaterializationRetryAndReopenRunSameGenRefresh(t *testing.T) {
	const (
		acct   = "111122223333"
		region = "us-east-1"
		albARN = "arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/retry-alb/1"
		lisARN = "arn:aws:elasticloadbalancing:us-east-1:111122223333:listener/app/retry-alb/1/l1"
		tgARN  = "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/retry-tg/1"
	)

	alb := facts.Envelope{
		FactID: "f-alb", ScopeID: "scope-1", GenerationID: "gen-1", FactKind: "aws_resource", SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"account_id": acct, "region": region, "resource_type": "aws_elbv2_load_balancer",
			"resource_id": albARN, "arn": albARN,
			"attributes": map[string]any{"scheme": "internet-facing", "type": "application"},
		},
	}
	lis := facts.Envelope{
		FactID: "f-lis", ScopeID: "scope-1", GenerationID: "gen-1", FactKind: "aws_resource", SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"account_id": acct, "region": region, "resource_type": "aws_elbv2_listener",
			"resource_id": lisARN, "arn": lisARN,
			"attributes": map[string]any{"port": 443, "protocol": "HTTPS"},
		},
	}
	tg := facts.Envelope{
		FactID: "f-tg", ScopeID: "scope-1", GenerationID: "gen-1", FactKind: "aws_resource", SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"account_id": acct, "region": region, "resource_type": "aws_elbv2_target_group",
			"resource_id": tgARN, "arn": tgARN,
		},
	}
	ec2Posture := facts.Envelope{
		FactID: "f-ec2p", ScopeID: "scope-1", GenerationID: "gen-1", FactKind: "ec2_instance_posture", SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"account_id": acct, "region": region, "instance_id": "i-retry-1",
			"arn": "arn:aws:ec2:us-east-1:111122223333:instance/i-retry-1", "resource_type": "aws_ec2_instance",
			"public_ip_associated": false,
		},
	}
	rels := []facts.Envelope{
		awsRelationshipEnvelope(map[string]any{
			"account_id": acct, "region": region, "relationship_type": "elbv2_load_balancer_has_listener",
			"source_resource_id": albARN, "source_arn": albARN, "target_resource_id": lisARN, "target_arn": lisARN, "target_type": "aws_elbv2_listener",
		}),
		awsRelationshipEnvelope(map[string]any{
			"account_id": acct, "region": region, "relationship_type": "elbv2_listener_routes_to_target_group",
			"source_resource_id": lisARN, "source_arn": lisARN, "target_resource_id": tgARN, "target_arn": tgARN, "target_type": "aws_elbv2_target_group",
		}),
		awsRelationshipEnvelope(map[string]any{
			"account_id": acct, "region": region, "relationship_type": "elbv2_target_group_targets_instance",
			"source_resource_id": tgARN, "source_arn": tgARN, "target_resource_id": "i-retry-1",
			"target_arn": "arn:aws:ec2:us-east-1:111122223333:instance/i-retry-1", "target_type": "aws_ec2_instance",
		}),
	}
	allEnvs := append([]facts.Envelope{alb, lis, tg, ec2Posture}, rels...)

	logBuf := testlogging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelInfo})
	})

	cases := []struct {
		name               string
		attempt            int
		requeueReason      string
		envs               []facts.Envelope
		wantPhase1Retract  int
		wantPhase2Events   []string
		wantSkipRetractLog string
		wantSameGenLog     string
	}{
		{
			name:               "first attempt first generation skips retract",
			attempt:            1,
			requeueReason:      "",
			envs:               allEnvs,
			wantPhase1Retract:  0,
			wantPhase2Events:   []string{"write_edges", "write_nodes"},
			wantSkipRetractLog: "skip_retract=true",
			wantSameGenLog:     "same_gen_refresh=false",
		},
		{
			name:               "attempt 2 without requeue reason runs scope-wide retract before write",
			attempt:            2,
			requeueReason:      "",
			envs:               allEnvs,
			wantPhase1Retract:  1,
			wantPhase2Events:   []string{"retract_scope_edges", "retract_scope_nodes", "write_edges", "write_nodes"},
			wantSkipRetractLog: "skip_retract=false",
			wantSameGenLog:     "same_gen_refresh=true",
		},
		{
			name:               "attempt 2 retry_backoff runs scope-wide retract before write",
			attempt:            2,
			requeueReason:      string(telemetry.RequeueReasonRetryBackoff),
			envs:               allEnvs,
			wantPhase1Retract:  1,
			wantPhase2Events:   []string{"retract_scope_edges", "retract_scope_nodes", "write_edges", "write_nodes"},
			wantSkipRetractLog: "skip_retract=false",
			wantSameGenLog:     "same_gen_refresh=true",
		},
		{
			name:               "first-gen cross_scope_replay runs scope-wide retract before write",
			attempt:            1,
			requeueReason:      string(telemetry.RequeueReasonCrossScopeReplay),
			envs:               allEnvs,
			wantPhase1Retract:  1,
			wantPhase2Events:   []string{"retract_scope_edges", "retract_scope_nodes", "write_edges", "write_nodes"},
			wantSkipRetractLog: "skip_retract=false",
			wantSameGenLog:     "same_gen_refresh=true",
		},
		{
			name:               "first-gen admin_reopen runs scope-wide retract before write even on empty shrink",
			attempt:            1,
			requeueReason:      string(telemetry.RequeueReasonAdminReopen),
			envs:               nil,
			wantPhase1Retract:  1,
			wantPhase2Events:   []string{"retract_scope_edges", "retract_scope_nodes"},
			wantSkipRetractLog: "skip_retract=false",
			wantSameGenLog:     "same_gen_refresh=true",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logBuf.Reset()
			edgeWriter := &recordingCloudResourceEdgeWriter{}
			indirectWriter := &recordingIndirectExposureWriter{}
			handler := AWSRelationshipMaterializationHandler{
				FactLoader:             &stubFactLoader{envelopes: tc.envs},
				EdgeWriter:             edgeWriter,
				IndirectExposureWriter: indirectWriter,
				ReadinessLookup:        readyLookup(true, true),
				PriorGenerationCheck:   func(context.Context, string, string) (bool, error) { return false, nil },
			}
			intent := awsRelationshipIntent()
			intent.AttemptCount = tc.attempt
			intent.RequeueReason = tc.requeueReason
			if _, err := handler.Handle(context.Background(), intent); err != nil {
				t.Fatalf("Handle() error = %v", err)
			}
			if edgeWriter.retractCalls != tc.wantPhase1Retract {
				t.Fatalf("Phase 1 retractCalls = %d, want %d", edgeWriter.retractCalls, tc.wantPhase1Retract)
			}
			if !slices.Equal(indirectWriter.events, tc.wantPhase2Events) {
				t.Fatalf("Phase 2 events = %v, want %v", indirectWriter.events, tc.wantPhase2Events)
			}
			logged := logBuf.String()
			if !strings.Contains(logged, tc.wantSkipRetractLog) || !strings.Contains(logged, tc.wantSameGenLog) {
				t.Fatalf("logs missing (%s, %s):\n%s", tc.wantSkipRetractLog, tc.wantSameGenLog, logged)
			}
		})
	}
}

type recordingHandlerToxicWriter struct {
	signals   []toxiccombo.HostRiskInput
	readUIDs  []string
	wroteRows []map[string]any
	retract   int
	readErr   error
}

func (w *recordingHandlerToxicWriter) ReadHostRiskSignals(_ context.Context, hostUIDs []string) ([]toxiccombo.HostRiskInput, error) {
	w.readUIDs = append(w.readUIDs, hostUIDs...)
	if w.readErr != nil {
		return nil, w.readErr
	}
	return w.signals, nil
}

func (w *recordingHandlerToxicWriter) WriteToxicCombinationFindings(_ context.Context, rows []map[string]any, _, _, _ string) error {
	w.wroteRows = append(w.wroteRows, rows...)
	return nil
}

func (w *recordingHandlerToxicWriter) RetractToxicCombinationFindings(_ context.Context, _ []string, _, _ string) error {
	w.retract++
	return nil
}

func (w *recordingHandlerToxicWriter) RetractScopeToxicCombinationFindings(_ context.Context, _ []string, _ string) error {
	w.retract++
	return nil
}

func TestAWSRelationshipMaterializationHandlerPhase3ToxicCombination(t *testing.T) {
	imdsFalse := false
	pubTrue := true
	ec2Env := facts.Envelope{
		FactID: "fact-ec2-1", FactKind: "aws_resource", ScopeID: "scope-1", GenerationID: "gen-2", SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"account_id":    "111122223333",
			"region":        "us-east-1",
			"resource_type": "aws_ec2_instance",
			"resource_id":   "i-toxic",
		},
	}
	hostUID := cloudjoin.CloudResourceUID("111122223333", "us-east-1", "aws_ec2_instance", "i-toxic")

	t.Run("runs Phase 3 after Phase 2 and emits findings", func(t *testing.T) {
		edgeWriter := &recordingCloudResourceEdgeWriter{}
		toxicWriter := &recordingHandlerToxicWriter{
			signals: []toxiccombo.HostRiskInput{
				{
					UID:                hostUID,
					ResourceID:         "i-toxic",
					AccountID:          "111122223333",
					Region:             "us-east-1",
					IMDSv2Required:     &imdsFalse,
					PublicIPAssociated: &pubTrue,
					BroadIAMGrants:     []toxiccombo.BroadIAMGrant{{RoleUID: "role-admin", WildcardTier: "full_admin"}},
				},
			},
		}
		h := AWSRelationshipMaterializationHandler{
			FactLoader:             &stubFactLoader{envelopes: []facts.Envelope{ec2Env}},
			EdgeWriter:             edgeWriter,
			ToxicCombinationWriter: toxicWriter,
			ReadinessLookup:        readyLookup(true, true),
			PriorGenerationCheck:   func(context.Context, string, string) (bool, error) { return true, nil },
		}
		if _, err := h.Handle(context.Background(), awsRelationshipIntent()); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if !slices.Equal(toxicWriter.readUIDs, []string{hostUID}) {
			t.Fatalf("readUIDs = %v, want [%s]", toxicWriter.readUIDs, hostUID)
		}
		if len(toxicWriter.wroteRows) != 1 || toxicWriter.retract != 1 {
			t.Fatalf("wroteRows=%d retract=%d, want 1/1", len(toxicWriter.wroteRows), toxicWriter.retract)
		}
	})

	t.Run("wraps ToxicCombinationWriter error with %%w", func(t *testing.T) {
		boom := errors.New("boom-phase3")
		h := AWSRelationshipMaterializationHandler{
			FactLoader:             &stubFactLoader{envelopes: []facts.Envelope{ec2Env}},
			EdgeWriter:             &recordingCloudResourceEdgeWriter{},
			ToxicCombinationWriter: &recordingHandlerToxicWriter{readErr: boom},
			ReadinessLookup:        readyLookup(true, true),
			PriorGenerationCheck:   func(context.Context, string, string) (bool, error) { return true, nil },
		}
		_, err := h.Handle(context.Background(), awsRelationshipIntent())
		if !errors.Is(err, boom) {
			t.Fatalf("error = %v, want wrapped %v", err, boom)
		}
	})

	t.Run("elbv2 slice does not evaluate or steal sibling ec2 slice host findings", func(t *testing.T) {
		const (
			acct       = "111122223333"
			region     = "us-east-1"
			elbv2Scope = "aws:111122223333:us-east-1:elbv2"
			ec2Scope   = "aws:111122223333:us-east-1:ec2"
			albARN     = "arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/elb-only/1"
			lisARN     = "arn:aws:elasticloadbalancing:us-east-1:111122223333:listener/app/elb-only/1/l1"
			tgARN      = "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/elb-only/1"
			ec2ARN     = "arn:aws:ec2:us-east-1:111122223333:instance/i-ec2-owned"
		)
		res := func(scopeID, factID, resType, resID, arn string, attrs map[string]any) facts.Envelope {
			p := map[string]any{
				"account_id": acct, "region": region, "resource_type": resType,
				"resource_id": resID, "arn": arn,
			}
			if attrs != nil {
				p["attributes"] = attrs
			}
			return facts.Envelope{
				FactID: factID, ScopeID: scopeID, GenerationID: "gen-1", FactKind: "aws_resource", SchemaVersion: "1.0.0", Payload: p,
			}
		}
		rel := func(relType, srcID, srcARN, dstID, dstARN, dstType string) facts.Envelope {
			env := awsRelationshipEnvelope(map[string]any{
				"account_id": acct, "region": region, "relationship_type": relType,
				"source_resource_id": srcID, "source_arn": srcARN,
				"target_resource_id": dstID, "target_arn": dstARN, "target_type": dstType,
			})
			env.ScopeID = elbv2Scope
			return env
		}
		ec2SiblingUID := cloudjoin.CloudResourceUID(acct, region, "aws_ec2_instance", ec2ARN)
		localEnvs := []facts.Envelope{
			res(elbv2Scope, "f-alb", "aws_elbv2_load_balancer", albARN, albARN, map[string]any{"scheme": "internet-facing", "type": "application"}),
			res(elbv2Scope, "f-lis", "aws_elbv2_listener", lisARN, lisARN, map[string]any{"port": 80, "protocol": "HTTP"}),
			res(elbv2Scope, "f-tg", "aws_elbv2_target_group", tgARN, tgARN, nil),
			rel("elbv2_load_balancer_has_listener", albARN, albARN, lisARN, lisARN, "aws_elbv2_listener"),
			rel("elbv2_listener_routes_to_target_group", lisARN, lisARN, tgARN, tgARN, "aws_elbv2_target_group"),
			rel("elbv2_target_group_targets_instance", tgARN, tgARN, "i-ec2-owned", ec2ARN, "aws_ec2_instance"),
		}
		siblingEC2 := res(ec2Scope, "f-ec2-sibling", "aws_ec2_instance", "i-ec2-owned", ec2ARN, nil)
		siblingLoader := &stubAWSSiblingTargetLoader{
			snapshot: cloudjoin.SiblingTargetSnapshot{
				Scopes: []cloudjoin.SiblingTargetScope{{
					ScopeID: ec2Scope, ActiveGenerationID: "gen-ec2-1", GenerationActive: true, NodesCommitted: true,
				}},
				Resources: map[string][]facts.Envelope{ec2Scope: {siblingEC2}},
			},
		}
		toxicWriter := &recordingHandlerToxicWriter{
			signals: []toxiccombo.HostRiskInput{
				{
					UID:                ec2SiblingUID,
					ResourceID:         "i-ec2-owned",
					AccountID:          acct,
					Region:             region,
					IMDSv2Required:     &imdsFalse,
					PublicIPAssociated: &pubTrue,
					BroadIAMGrants:     []toxiccombo.BroadIAMGrant{{RoleUID: "role-admin", WildcardTier: "full_admin"}},
				},
			},
		}
		indirectWriter := &recordingIndirectExposureWriter{}
		h := AWSRelationshipMaterializationHandler{
			FactLoader:             &stubFactLoader{envelopes: localEnvs},
			EdgeWriter:             &recordingCloudResourceEdgeWriter{},
			CrossScopeTargets:      siblingLoader,
			IndirectExposureWriter: indirectWriter,
			ToxicCombinationWriter: toxicWriter,
			ReadinessLookup:        readyLookup(true, true),
			PriorGenerationCheck:   func(context.Context, string, string) (bool, error) { return true, nil },
		}
		intent := awsRelationshipIntent()
		intent.ScopeID = elbv2Scope
		intent.EntityKeys = []string{"aws_resource_materialization:" + elbv2Scope}
		if _, err := h.Handle(context.Background(), intent); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if len(indirectWriter.writtenNodes) == 0 {
			t.Fatalf("expected indirect exposure fixture to target sibling ec2 host")
		}
		if len(toxicWriter.readUIDs) != 0 {
			t.Fatalf("elbv2 slice illegally evaluated foreign ec2 host UIDs %v", toxicWriter.readUIDs)
		}
		if len(toxicWriter.wroteRows) != 0 {
			t.Fatalf("elbv2 slice illegally wrote findings for foreign ec2 host: %+v", toxicWriter.wroteRows)
		}
		gotOwned := collectAWSRelationshipEC2HostUIDs(elbv2Scope, []facts.Envelope{siblingEC2}, []facts.Envelope{siblingEC2})
		if len(gotOwned) != 0 {
			t.Fatalf("collectAWSRelationshipEC2HostUIDs(%q) leaked foreign scope hosts: %v", elbv2Scope, gotOwned)
		}
	})
}

// TestRelationshipEvidenceSourcesAliasContract pins the Layer 0 inversion:
// each cloud handler's evidence-source var aliases the contract accessor, so
// the sole-creator census holds exactly one literal definition per stamp. A
// handler-local literal with the same value would pass this while the census
// still fails it red.
func TestRelationshipEvidenceSourcesAliasContract(t *testing.T) {
	t.Parallel()

	if awsRelationshipEvidenceSource != evidence.AWSRelationshipEvidenceSource() {
		t.Fatalf("aws var = %q, want contract %q", awsRelationshipEvidenceSource, evidence.AWSRelationshipEvidenceSource())
	}
	if AWSRelationshipEvidenceSource() != evidence.AWSRelationshipEvidenceSource() {
		t.Fatalf("AWS accessor = %q, want contract %q", AWSRelationshipEvidenceSource(), evidence.AWSRelationshipEvidenceSource())
	}
	if gcpRelationshipEvidenceSource != evidence.GCPRelationshipEvidenceSource() {
		t.Fatalf("gcp var = %q, want contract %q", gcpRelationshipEvidenceSource, evidence.GCPRelationshipEvidenceSource())
	}
	if GCPRelationshipEvidenceSource() != evidence.GCPRelationshipEvidenceSource() {
		t.Fatalf("GCP accessor = %q, want contract %q", GCPRelationshipEvidenceSource(), evidence.GCPRelationshipEvidenceSource())
	}
	if azureRelationshipEvidenceSource != evidence.AzureRelationshipEvidenceSource() {
		t.Fatalf("azure var = %q, want contract %q", azureRelationshipEvidenceSource, evidence.AzureRelationshipEvidenceSource())
	}
	if AzureRelationshipEvidenceSource() != evidence.AzureRelationshipEvidenceSource() {
		t.Fatalf("Azure accessor = %q, want contract %q", AzureRelationshipEvidenceSource(), evidence.AzureRelationshipEvidenceSource())
	}
}
