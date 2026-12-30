// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coverage

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
)

// recordingObservabilityCoverageEdgeWriter captures COVERS edge writes and
// retracts so tests can assert the exact materialization request.
type recordingObservabilityCoverageEdgeWriter struct {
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

func (w *recordingObservabilityCoverageEdgeWriter) WriteObservabilityCoverageEdges(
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

func (w *recordingObservabilityCoverageEdgeWriter) RetractObservabilityCoverageEdges(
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

func (w *recordingObservabilityCoverageEdgeWriter) RetractObservabilityCoverageEdgesByUIDs(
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

func observabilityCoverageMaterializationIntent() reducercontract.Intent {
	return reducercontract.Intent{
		IntentID:     "intent-covers-1",
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
		Domain:       reducercontract.DomainObservabilityCoverageMaterialization,
		EntityKeys:   []string{"aws_resource_materialization:scope-1"},
		EnqueuedAt:   time.Now(),
		AvailableAt:  time.Now(),
	}
}

func TestObservabilityCoverageMaterializationRejectsMismatchedDomain(t *testing.T) {
	t.Parallel()

	handler := ObservabilityCoverageMaterializationHandler{
		FactLoader:      &stubFactLoader{},
		EdgeWriter:      &recordingObservabilityCoverageEdgeWriter{},
		ReadinessLookup: readyLookup(true, true),
	}

	intent := observabilityCoverageMaterializationIntent()
	intent.Domain = reducercontract.DomainObservabilityCoverageCorrelation
	if _, err := handler.Handle(context.Background(), intent); err == nil {
		t.Fatal("expected error for mismatched domain")
	}
}

func TestObservabilityCoverageMaterializationRequiresFactLoader(t *testing.T) {
	t.Parallel()

	handler := ObservabilityCoverageMaterializationHandler{
		EdgeWriter:      &recordingObservabilityCoverageEdgeWriter{},
		ReadinessLookup: readyLookup(true, true),
	}
	if _, err := handler.Handle(context.Background(), observabilityCoverageMaterializationIntent()); err == nil {
		t.Fatal("expected error when fact loader is nil")
	}
}

func TestObservabilityCoverageMaterializationRequiresEdgeWriter(t *testing.T) {
	t.Parallel()

	handler := ObservabilityCoverageMaterializationHandler{
		FactLoader:      &stubFactLoader{},
		ReadinessLookup: readyLookup(true, true),
	}
	if _, err := handler.Handle(context.Background(), observabilityCoverageMaterializationIntent()); err == nil {
		t.Fatal("expected error when edge writer is nil")
	}
}

func TestObservabilityCoverageMaterializationGatesOnCanonicalNodesPhase(t *testing.T) {
	t.Parallel()

	writer := &recordingObservabilityCoverageEdgeWriter{}
	handler := ObservabilityCoverageMaterializationHandler{
		FactLoader:      &stubFactLoader{envelopes: ec2AlarmCoverageFixture()},
		EdgeWriter:      writer,
		ReadinessLookup: readyLookup(false, false), // PR-1 nodes phase not yet committed
	}

	_, err := handler.Handle(context.Background(), observabilityCoverageMaterializationIntent())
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

func TestObservabilityCoverageMaterializationDefersWhileEC2NodePhasePending(t *testing.T) {
	t.Parallel()

	// The AWS CloudResource phase is committed but the EC2 instance-node
	// phase is not: the alarm edge resolves against the EC2 node, so the
	// handler must defer retryably with zero writes instead of emitting the
	// other four edges around the missing one. This is the live leaf's first
	// fault-shard shape (4/5 edges, alarm missing) turned into a unit pin:
	// the durable claim gate opens on the AWS phase alone, so this second
	// in-handler lookup is the only thing holding the partial write. The
	// posture fact is what enqueues the EC2 node domain, as in the live
	// cassette; without it the phase never publishes and the hold must not
	// apply (#9055, TestObservabilityCoverageMaterializationProceedsWithoutPostureFacts).
	lookup := func(key readiness.PhaseKey, _ readiness.Phase) (bool, bool) {
		if strings.Contains(string(key.AcceptanceUnitID), "ec2_instance_node_materialization:") {
			return false, false // EC2 node phase not yet published
		}
		return true, true // AWS CloudResource phase committed
	}
	writer := &recordingObservabilityCoverageEdgeWriter{}
	handler := ObservabilityCoverageMaterializationHandler{
		FactLoader:      &stubFactLoader{envelopes: append(ec2AlarmCoverageFixture(), ec2InstancePostureFact("fact-posture", "i-0123456789abcdef0"))},
		EdgeWriter:      writer,
		ReadinessLookup: lookup,
	}

	_, err := handler.Handle(context.Background(), observabilityCoverageMaterializationIntent())
	if err == nil {
		t.Fatal("expected a retryable error while the EC2 node phase is pending")
	}
	if !reducercontract.IsRetryable(err) {
		t.Fatalf("error must be retryable so the intent re-enters the queue, got %v", err)
	}
	if writer.writeCalls != 0 || writer.retractCalls != 0 {
		t.Fatalf("no graph writes allowed before the EC2 node commits: write=%d retract=%d", writer.writeCalls, writer.retractCalls)
	}
}

func TestObservabilityCoverageMaterializationProjectsExactCoverageEdge(t *testing.T) {
	t.Parallel()

	writer := &recordingObservabilityCoverageEdgeWriter{}
	handler := ObservabilityCoverageMaterializationHandler{
		FactLoader:           &stubFactLoader{envelopes: ec2AlarmCoverageFixture()},
		EdgeWriter:           writer,
		ReadinessLookup:      readyLookup(true, true),
		PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return true, nil },
	}

	result, err := handler.Handle(context.Background(), observabilityCoverageMaterializationIntent())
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
		t.Fatalf("written COVERS rows = %d, want 1", len(writer.writtenRows))
	}
	if writer.writeEvidence != observabilityCoverageEvidenceSource {
		t.Fatalf("write evidence = %q, want %q", writer.writeEvidence, observabilityCoverageEvidenceSource)
	}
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

func TestObservabilityCoverageMaterializationGapNotWritten(t *testing.T) {
	t.Parallel()

	// An RDS instance with no alarm relationship is a gap. The covered EC2 peer
	// materializes its edge; the gap target must not, and the handler must
	// succeed (graceful degrade, not failure).
	rds := awsResourceFact("fact-rds", "aws_db_instance", "db-prod",
		"arn:aws:rds:us-east-1:111122223333:db:db-prod", "db-prod", false)
	envelopes := append(ec2AlarmCoverageFixture(), rds)

	writer := &recordingObservabilityCoverageEdgeWriter{}
	handler := ObservabilityCoverageMaterializationHandler{
		FactLoader:           &stubFactLoader{envelopes: envelopes},
		EdgeWriter:           writer,
		ReadinessLookup:      readyLookup(true, true),
		PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return true, nil },
	}

	result, err := handler.Handle(context.Background(), observabilityCoverageMaterializationIntent())
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	if result.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("status = %q, want succeeded", result.Status)
	}
	if len(writer.writtenRows) != 1 {
		t.Fatalf("written COVERS rows = %d, want 1 (only the covered EC2, never the gap)", len(writer.writtenRows))
	}
	rdsUID := payload.CloudResourceUID(testCoverageAccount, testCoverageRegion, "aws_db_instance", "db-prod")
	for _, row := range writer.writtenRows {
		if payload.AnyToString(row["target_uid"]) == rdsUID {
			t.Fatalf("gap target %q must not be materialized as a COVERS edge", rdsUID)
		}
	}
}

func TestObservabilityCoverageMaterializationEmptyGenerationNoWrite(t *testing.T) {
	t.Parallel()

	writer := &recordingObservabilityCoverageEdgeWriter{}
	handler := ObservabilityCoverageMaterializationHandler{
		FactLoader:           &stubFactLoader{envelopes: []facts.Envelope{}},
		EdgeWriter:           writer,
		ReadinessLookup:      readyLookup(true, true),
		PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return false, nil },
	}

	result, err := handler.Handle(context.Background(), observabilityCoverageMaterializationIntent())
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	if result.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("status = %q, want succeeded", result.Status)
	}
	if writer.writeCalls != 0 {
		t.Fatalf("writeCalls = %d, want 0 for empty generation", writer.writeCalls)
	}
	// First generation with no prior: no retract either (the PriorGenerationCheck
	// skip), so an empty first generation is a pure no-op.
	if writer.retractCalls != 0 {
		t.Fatalf("retractCalls = %d, want 0 on first empty generation", writer.retractCalls)
	}
}

func TestObservabilityCoverageMaterializationRetractsPriorGenerationEdges(t *testing.T) {
	t.Parallel()

	writer := &recordingObservabilityCoverageEdgeWriter{}
	handler := ObservabilityCoverageMaterializationHandler{
		FactLoader:           &stubFactLoader{envelopes: ec2AlarmCoverageFixture()},
		EdgeWriter:           writer,
		ReadinessLookup:      readyLookup(true, true),
		PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return true, nil },
	}

	if _, err := handler.Handle(context.Background(), observabilityCoverageMaterializationIntent()); err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	if writer.retractCalls != 1 {
		t.Fatalf("retractCalls = %d, want 1 when a prior generation exists", writer.retractCalls)
	}
	if writer.retractEvidence != observabilityCoverageEvidenceSource {
		t.Fatalf("retract evidence = %q, want %q", writer.retractEvidence, observabilityCoverageEvidenceSource)
	}
}

func TestObservabilityCoverageMaterializationSkipsRetractOnFirstGeneration(t *testing.T) {
	t.Parallel()

	writer := &recordingObservabilityCoverageEdgeWriter{}
	handler := ObservabilityCoverageMaterializationHandler{
		FactLoader:           &stubFactLoader{envelopes: ec2AlarmCoverageFixture()},
		EdgeWriter:           writer,
		ReadinessLookup:      readyLookup(true, true),
		PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return false, nil },
	}

	if _, err := handler.Handle(context.Background(), observabilityCoverageMaterializationIntent()); err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	if writer.retractCalls != 0 {
		t.Fatalf("retractCalls = %d, want 0 on the first generation (no prior edges to remove)", writer.retractCalls)
	}
	if writer.writeCalls != 1 {
		t.Fatalf("writeCalls = %d, want 1 (the exact coverage edge still materializes)", writer.writeCalls)
	}
}

func TestObservabilityCoverageMaterializationBypassesCanonicalNodesGateForObservabilityOnlyScopes(t *testing.T) {
	t.Parallel()

	nonObsAWS := []facts.Envelope{
		{FactID: "f-dash", FactKind: facts.ObservabilityObservedDashboardFactKind, Payload: map[string]any{}},
		awsResourceFact("f-s3", "aws_s3_bucket", "b-1", "arn:aws:s3:::b-1", "b-1", false),
	}

	for _, tc := range []struct {
		name       string
		entityKeys []string
		cause      string
		envelopes  []facts.Envelope
		wantReady  bool
	}{
		{
			name:       "new_observability_only_intent_bypasses_cloud_resource_gate",
			entityKeys: []string{"observability_topology:scope-1"},
			cause:      "observability source facts observed",
			wantReady:  true,
		},
		{
			name:       "non_aws_entity_key_without_legacy_cause_bypasses_cloud_resource_gate",
			entityKeys: []string{"observability_topology:scope-1"},
			cause:      "",
			wantReady:  true,
		},
		{
			name:       "empty_entity_keys_fail_closed_to_gated",
			entityKeys: nil,
			cause:      "",
			wantReady:  false,
		},
		{
			name:       "legacy_observability_only_intent_with_no_aws_observability_facts_bypasses_gate",
			entityKeys: []string{"aws_resource_materialization:scope-1"},
			cause:      "observability source facts observed",
			envelopes:  nonObsAWS,
			wantReady:  true,
		},
		{
			name:       "legacy_hybrid_intent_with_aws_observability_fact_enforces_cloud_resource_gate",
			entityKeys: []string{"aws_resource_materialization:scope-1"},
			cause:      "observability source facts observed",
			envelopes:  ec2AlarmCoverageFixture(),
			wantReady:  false,
		},
		{
			name:       "aws_observability_intent_still_gates_on_cloud_resource_nodes",
			entityKeys: []string{"aws_resource_materialization:scope-1"},
			cause:      "aws observability resource facts observed",
			wantReady:  false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			writer := &recordingObservabilityCoverageEdgeWriter{}
			handler := ObservabilityCoverageMaterializationHandler{
				FactLoader:           &stubFactLoader{envelopes: tc.envelopes},
				EdgeWriter:           writer,
				ReadinessLookup:      readyLookup(false, false),
				PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return false, nil },
			}
			intent := observabilityCoverageMaterializationIntent()
			intent.EntityKeys = tc.entityKeys
			intent.Cause = tc.cause
			res, err := handler.Handle(context.Background(), intent)
			if tc.wantReady {
				if err != nil {
					t.Fatalf("Handle() error = %v, want nil (observability-only must bypass cloud resource gate)", err)
				}
				if res.Status != reducercontract.ResultStatusSucceeded {
					t.Fatalf("status = %q, want succeeded", res.Status)
				}
				return
			}
			if err == nil {
				t.Fatal("Handle() error = nil, want readiness deferral for AWS observability scope")
			}
			if !reducercontract.IsRetryable(err) {
				t.Fatalf("error must be retryable, got %v", err)
			}
		})
	}

	// FactLoader error during legacy hybrid probe surfaces cleanly instead of bypassing.
	boom := errors.New("fact store unavailable")
	errHandler := ObservabilityCoverageMaterializationHandler{
		FactLoader:      &stubFactLoader{err: boom},
		EdgeWriter:      &recordingObservabilityCoverageEdgeWriter{},
		ReadinessLookup: readyLookup(false, false),
	}
	legacyIntent := observabilityCoverageMaterializationIntent()
	legacyIntent.Cause = observabilitySourceFactsReason
	if _, err := errHandler.Handle(context.Background(), legacyIntent); !errors.Is(err, boom) {
		t.Fatalf("Handle(probe error) = %v, want wrapped %v", err, boom)
	}

	// Quarantined aws_resource payload on a legacy hybrid scope fails closed to gated.
	quarantinedHandler := ObservabilityCoverageMaterializationHandler{
		FactLoader: &stubFactLoader{envelopes: []facts.Envelope{{
			FactID: "f-bad-aws", ScopeID: "scope-1", GenerationID: "gen-1", FactKind: "aws_resource",
			Payload: map[string]any{"resource_type": "aws_cloudwatch_metric_alarm"},
		}}},
		EdgeWriter:      &recordingObservabilityCoverageEdgeWriter{},
		ReadinessLookup: readyLookup(false, false),
	}
	if _, err := quarantinedHandler.Handle(context.Background(), legacyIntent); err == nil || !reducercontract.IsRetryable(err) {
		t.Fatalf("Handle(quarantined aws_resource) = %v, want retryable readiness deferral", err)
	}

	// Fatal aws_resource decode failure (unsupported schema major) surfaces directly instead of bypassing.
	fatalHandler := ObservabilityCoverageMaterializationHandler{
		FactLoader: &stubFactLoader{envelopes: []facts.Envelope{{
			FactID: "f-fatal-aws", ScopeID: "scope-1", GenerationID: "gen-1", FactKind: "aws_resource",
			SchemaVersion: "99.0.0",
			Payload:       map[string]any{"resource_type": "aws_cloudwatch_metric_alarm"},
		}}},
		EdgeWriter:      &recordingObservabilityCoverageEdgeWriter{},
		ReadinessLookup: readyLookup(false, false),
	}
	if got, err := fatalHandler.scopeCarriesAWSObservabilityResource(context.Background(), legacyIntent); got || !errors.Is(err, factschema.ErrUnsupportedSchemaMajor) {
		t.Fatalf("scopeCarriesAWSObservabilityResource(fatal) = (%v, %v), want (false, ErrUnsupportedSchemaMajor)", got, err)
	}
}
