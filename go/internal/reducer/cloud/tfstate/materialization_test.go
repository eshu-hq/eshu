// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type stubFactLoader struct {
	envelopes []facts.Envelope
	err       error
}

func (s *stubFactLoader) ListFacts(
	_ context.Context,
	_, _ string,
) ([]facts.Envelope, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.envelopes, nil
}

type stubARNMatchLookup struct {
	matches []ActiveStateARNMatch
	calls   [][]string
	err     error
}

func (s *stubARNMatchLookup) LoadActiveTerraformStateMatchesByARN(
	_ context.Context,
	_, _ string,
	arns []string,
) ([]ActiveStateARNMatch, error) {
	s.calls = append(s.calls, append([]string(nil), arns...))
	if s.err != nil {
		return nil, s.err
	}
	return s.matches, nil
}

type recordingEdgeWriter struct {
	writes   []writeCall
	retracts []retractCall
	writeErr error
}

type writeCall struct {
	rows           []map[string]any
	scopeID        string
	generationID   string
	evidenceSource string
}

type retractCall struct {
	scopeIDs       []string
	generationID   string
	evidenceSource string
}

func (w *recordingEdgeWriter) WriteAppliedAsEdges(
	_ context.Context,
	rows []map[string]any,
	scopeID string,
	generationID string,
	evidenceSource string,
) error {
	if w.writeErr != nil {
		return w.writeErr
	}
	w.writes = append(w.writes, writeCall{
		rows:           rows,
		scopeID:        scopeID,
		generationID:   generationID,
		evidenceSource: evidenceSource,
	})
	return nil
}

func (w *recordingEdgeWriter) RetractAppliedAsEdges(
	_ context.Context,
	scopeIDs []string,
	generationID string,
	evidenceSource string,
) error {
	w.retracts = append(w.retracts, retractCall{
		scopeIDs:       append([]string(nil), scopeIDs...),
		generationID:   generationID,
		evidenceSource: evidenceSource,
	})
	return nil
}

func newTestInstruments(t *testing.T) (*telemetry.Instruments, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	return inst, reader
}

func counterSumForOutcome(t *testing.T, reader *sdkmetric.ManualReader, outcome string) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect metrics: %v", err)
	}
	var sum int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_tfstate_cloud_edges_total" {
				continue
			}
			data, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range data.DataPoints {
				val, present := dp.Attributes.Value(attribute.Key(telemetry.MetricDimensionOutcome))
				if present && val.AsString() == outcome {
					sum += dp.Value
				}
			}
		}
	}
	return sum
}

func awsResourceFact(factID, accountID, region, resourceType, resourceID, arn string) facts.Envelope {
	return facts.Envelope{
		FactID:           factID,
		FactKind:         cloud.AWSResourceFactKind,
		SchemaVersion:    cloud.AWSResourceSchemaVersion,
		CollectorKind:    "aws_cloud",
		SourceConfidence: "reported",
		ObservedAt:       time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
		Payload: map[string]any{
			"account_id":    accountID,
			"region":        region,
			"resource_type": resourceType,
			"resource_id":   resourceID,
			"arn":           arn,
		},
	}
}

func ec2PostureFact(factID, accountID, region, instanceID, arn string) facts.Envelope {
	return facts.Envelope{
		FactID:           factID,
		FactKind:         cloud.EC2InstancePostureFactKind,
		SchemaVersion:    cloud.EC2InstancePostureSchemaVersionV1,
		CollectorKind:    "aws_cloud",
		SourceConfidence: "reported",
		ObservedAt:       time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
		Payload: map[string]any{
			"account_id":  accountID,
			"region":      region,
			"instance_id": instanceID,
			"arn":         arn,
		},
	}
}

func expectedStateUID(scopeID, lineage, address string) string {
	return facts.StableID("TerraformStateCanonicalNode", map[string]any{
		"kind":    "resource",
		"scope":   scopeID,
		"lineage": lineage,
		"key":     address,
	})
}

func readyLookupFor(intent reducercontract.Intent) readiness.ReadinessLookup {
	awsKey, _ := readiness.KeyFromScope(intent.ScopeID, intent.GenerationID, intent.EntityKeys, readiness.KeyspaceCloudResourceUID)
	ec2Key, _ := readiness.KeyFromScope(intent.ScopeID, intent.GenerationID, []string{"ec2_instance_node_materialization:" + intent.ScopeID}, readiness.KeyspaceCloudResourceUID)
	return func(k readiness.PhaseKey, phase readiness.Phase) (bool, bool) {
		if phase != readiness.PhaseCanonicalNodesCommitted {
			return false, false
		}
		if k == awsKey || k == ec2Key {
			return true, true
		}
		return false, false
	}
}

func TestTerraformStateCloudMaterializationPositiveNegativeAmbiguousAndSkipped(t *testing.T) {
	t.Parallel()

	const (
		awsScope = "aws:111111111111:us-east-1:all"
		genID    = "gen-aws-1"
		s3ARN    = "arn:aws:s3:::app-bucket"
		ec2ARN   = "arn:aws:ec2:us-east-1:111111111111:instance/i-abc123"
		unmgARN  = "arn:aws:sqs:us-east-1:111111111111:unmanaged"
		ambigARN = "arn:aws:iam::111111111111:role/shared"
	)

	inst, reader := newTestInstruments(t)
	loader := &stubFactLoader{
		envelopes: []facts.Envelope{
			awsResourceFact("f-s3", "111111111111", "us-east-1", "aws_s3_bucket", "app-bucket", s3ARN),
			ec2PostureFact("f-ec2", "111111111111", "us-east-1", "i-abc123", ec2ARN),
			awsResourceFact("f-unmg", "111111111111", "us-east-1", "aws_sqs_queue", "unmanaged", unmgARN),
			awsResourceFact("f-ambig", "111111111111", "us-east-1", "aws_iam_role", "shared", ambigARN),
			awsResourceFact("f-noarn", "111111111111", "us-east-1", "aws_ssm_parameter", "param-no-arn", ""),
		},
	}
	arnLookup := &stubARNMatchLookup{
		matches: []ActiveStateARNMatch{
			{ARN: s3ARN, StateScopeID: "state_snapshot:s3:b1", StateGenerationID: "sg-1", Address: "aws_s3_bucket.app", ResourceType: "aws_s3_bucket", Lineage: "lin-1"},
			{ARN: ec2ARN, StateScopeID: "state_snapshot:s3:b1", StateGenerationID: "sg-1", Address: "aws_instance.web", ResourceType: "aws_instance", Lineage: "lin-1"},
			// Ambiguous: two distinct active state scopes claim ambigARN -> zero APPLIED_AS edges.
			{ARN: ambigARN, StateScopeID: "state_snapshot:s3:b1", StateGenerationID: "sg-1", Address: "aws_iam_role.shared", ResourceType: "aws_iam_role", Lineage: "lin-1"},
			{ARN: ambigARN, StateScopeID: "state_snapshot:s3:b2", StateGenerationID: "sg-2", Address: "aws_iam_role.shared", ResourceType: "aws_iam_role", Lineage: "lin-2"},
		},
	}
	writer := &recordingEdgeWriter{}
	intent := reducercontract.Intent{
		IntentID:     "intent-1",
		ScopeID:      awsScope,
		GenerationID: genID,
		Domain:       reducercontract.DomainTerraformStateCloudMaterialization,
		EntityKeys:   []string{"aws_resource_materialization:" + awsScope},
	}
	handler := Handler{
		FactLoader:      loader,
		StateARNLookup:  arnLookup,
		EdgeWriter:      writer,
		ReadinessLookup: readyLookupFor(intent),
		Instruments:     inst,
	}

	res, err := handler.Handle(context.Background(), intent)
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if res.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("Status = %q, want succeeded", res.Status)
	}
	if res.CanonicalWrites != 2 {
		t.Fatalf("CanonicalWrites = %d, want 2 (s3 + ec2 only)", res.CanonicalWrites)
	}
	if len(writer.retracts) != 1 {
		t.Fatalf("retracts = %d, want 1", len(writer.retracts))
	}
	if len(writer.writes) != 1 || len(writer.writes[0].rows) != 2 {
		t.Fatalf("writes = %#v, want 1 batch of 2 edges", writer.writes)
	}

	gotPairs := map[string]string{}
	for _, row := range writer.writes[0].rows {
		src, _ := row["source_uid"].(string)
		dst, _ := row["target_uid"].(string)
		gotPairs[dst] = src
		if row["relationship_type"] != "APPLIED_AS" || row["resolution_mode"] != "arn_exact" {
			t.Fatalf("unexpected row contract metadata: %#v", row)
		}
		if len(row) != 5 {
			t.Fatalf("expected 5 canonical APPLIED_AS row keys (no unused metadata keys), got %d: %#v", len(row), row)
		}
	}
	wantS3UID := payload.CloudResourceUID("111111111111", "us-east-1", "aws_s3_bucket", "app-bucket")
	wantEC2UID := payload.CloudResourceUID("111111111111", "us-east-1", "aws_ec2_instance", "i-abc123")
	if gotPairs[wantS3UID] != expectedStateUID("state_snapshot:s3:b1", "lin-1", "aws_s3_bucket.app") {
		t.Fatalf("s3 source_uid = %q, want %q", gotPairs[wantS3UID], expectedStateUID("state_snapshot:s3:b1", "lin-1", "aws_s3_bucket.app"))
	}
	if gotPairs[wantEC2UID] != expectedStateUID("state_snapshot:s3:b1", "lin-1", "aws_instance.web") {
		t.Fatalf("ec2 source_uid = %q, want %q", gotPairs[wantEC2UID], expectedStateUID("state_snapshot:s3:b1", "lin-1", "aws_instance.web"))
	}

	if got := counterSumForOutcome(t, reader, OutcomeMaterialized); got != 2 {
		t.Fatalf("materialized metric = %d, want 2", got)
	}
	if got := counterSumForOutcome(t, reader, OutcomeUnmanaged); got != 1 {
		t.Fatalf("unmanaged metric = %d, want 1", got)
	}
	if got := counterSumForOutcome(t, reader, OutcomeAmbiguous); got != 1 {
		t.Fatalf("ambiguous metric = %d, want 1", got)
	}
	if got := counterSumForOutcome(t, reader, OutcomeSkipped); got != 1 {
		t.Fatalf("skipped metric = %d, want 1", got)
	}
}

func TestTerraformStateCloudMaterializationReadinessMissIsRetryableNonCounting(t *testing.T) {
	t.Parallel()

	writer := &recordingEdgeWriter{}
	arnLookup := &stubARNMatchLookup{}
	intent := reducercontract.Intent{
		IntentID:     "intent-not-ready",
		ScopeID:      "aws:111111111111:us-east-1:s3",
		GenerationID: "gen-1",
		Domain:       reducercontract.DomainTerraformStateCloudMaterialization,
		EntityKeys:   []string{"aws_resource_materialization:aws:111111111111:us-east-1:s3"},
	}
	handler := Handler{
		FactLoader:      &stubFactLoader{},
		StateARNLookup:  arnLookup,
		EdgeWriter:      writer,
		ReadinessLookup: func(readiness.PhaseKey, readiness.Phase) (bool, bool) { return false, false },
	}

	_, err := handler.Handle(context.Background(), intent)
	if err == nil {
		t.Fatal("expected error when source nodes are not ready")
	}
	var retryable interface {
		Retryable() bool
		FailureClass() string
	}
	if !errors.As(err, &retryable) || !retryable.Retryable() {
		t.Fatalf("error %v is not retryable", err)
	}
	if got := retryable.FailureClass(); got != TerraformStateCloudNodesNotReadyFailureClass {
		t.Fatalf("FailureClass() = %q, want %q", got, TerraformStateCloudNodesNotReadyFailureClass)
	}
	if len(arnLookup.calls) != 0 || len(writer.writes) != 0 || len(writer.retracts) != 0 {
		t.Fatal("expected zero lookups or graph writes when readiness gate blocks")
	}

	// Verify EC2 posture facts also defer if aws_resource_materialization is ready
	// while ec2_instance_node_materialization has not committed yet.
	awsOnlyKey, _ := readiness.KeyFromScope(intent.ScopeID, intent.GenerationID, intent.EntityKeys, readiness.KeyspaceCloudResourceUID)
	ec2DeferredHandler := Handler{
		FactLoader: &stubFactLoader{
			envelopes: []facts.Envelope{
				ec2PostureFact("f-ec2-wait", "111111111111", "us-east-1", "i-wait", "arn:aws:ec2:us-east-1:111111111111:instance/i-wait"),
			},
		},
		StateARNLookup: arnLookup,
		EdgeWriter:     writer,
		ReadinessLookup: func(k readiness.PhaseKey, phase readiness.Phase) (bool, bool) {
			if phase == readiness.PhaseCanonicalNodesCommitted && k == awsOnlyKey {
				return true, true
			}
			return false, false
		},
	}
	_, ec2Err := ec2DeferredHandler.Handle(context.Background(), intent)
	if !errors.As(ec2Err, &retryable) || !retryable.Retryable() || retryable.FailureClass() != TerraformStateCloudNodesNotReadyFailureClass {
		t.Fatalf("expected non-counting EC2 readiness deferral, got err=%v", ec2Err)
	}
	if len(arnLookup.calls) != 0 || len(writer.writes) != 0 || len(writer.retracts) != 0 {
		t.Fatal("expected zero lookups or graph writes when EC2 posture readiness gate blocks")
	}
}

func TestTerraformStateCloudMaterializationRetryAndRetractionDeterminism(t *testing.T) {
	t.Parallel()

	const (
		awsScope = "aws:111111111111:us-east-1:s3"
		s3ARN    = "arn:aws:s3:::app-bucket"
	)

	loader := &stubFactLoader{
		envelopes: []facts.Envelope{
			awsResourceFact("f-s3", "111111111111", "us-east-1", "aws_s3_bucket", "app-bucket", s3ARN),
		},
	}
	arnLookup := &stubARNMatchLookup{
		matches: []ActiveStateARNMatch{
			{ARN: s3ARN, StateScopeID: "state_snapshot:s3:b1", StateGenerationID: "sg-1", Address: "aws_s3_bucket.app", ResourceType: "aws_s3_bucket", Lineage: "lin-1"},
		},
	}
	writer := &recordingEdgeWriter{}
	intent := reducercontract.Intent{
		IntentID:     "intent-replay",
		ScopeID:      awsScope,
		GenerationID: "gen-2",
		Domain:       reducercontract.DomainTerraformStateCloudMaterialization,
		EntityKeys:   []string{"aws_resource_materialization:" + awsScope},
	}
	handler := Handler{
		FactLoader:           loader,
		StateARNLookup:       arnLookup,
		EdgeWriter:           writer,
		PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return true, nil },
	}

	if _, err := handler.Handle(context.Background(), intent); err != nil {
		t.Fatalf("first Handle(): %v", err)
	}
	if _, err := handler.Handle(context.Background(), intent); err != nil {
		t.Fatalf("replay Handle(): %v", err)
	}
	if len(writer.writes) != 2 || !reflect.DeepEqual(writer.writes[0].rows, writer.writes[1].rows) {
		t.Fatalf("replay edge rows differ: first=%#v second=%#v", writer.writes[0].rows, writer.writes[1].rows)
	}
	if len(writer.retracts) != 2 {
		t.Fatalf("retract count = %d, want 2", len(writer.retracts))
	}

	// Next generation: state resource deleted (0 matches) -> must still retract prior edges and write zero new ones.
	arnLookup.matches = nil
	intent.GenerationID = "gen-3"
	res, err := handler.Handle(context.Background(), intent)
	if err != nil {
		t.Fatalf("gen-3 Handle(): %v", err)
	}
	if res.CanonicalWrites != 0 {
		t.Fatalf("gen-3 CanonicalWrites = %d, want 0", res.CanonicalWrites)
	}
	if len(writer.retracts) != 3 {
		t.Fatalf("gen-3 retract count = %d, want 3 (must retract to zero on deleted state match)", len(writer.retracts))
	}
	if len(writer.writes) != 2 {
		t.Fatalf("gen-3 should perform zero edge writes, got %d", len(writer.writes))
	}
}

type stubStateNodeExistenceLookup struct {
	existing map[string]struct{}
	calls    [][]string
	err      error
}

func (s *stubStateNodeExistenceLookup) ExistingTerraformStateResourceUIDs(
	_ context.Context,
	uids []string,
) (map[string]struct{}, error) {
	s.calls = append(s.calls, append([]string(nil), uids...))
	if s.err != nil {
		return nil, s.err
	}
	return s.existing, nil
}

// TestTerraformStateCloudMaterializationSkipsAbsentStateNodes is the
// fail-before/pass-after regression proof for PR #12267 P1: when Postgres
// returns an active terraform_state_resource match whose :TerraformStateResource
// node is absent in Neo4j, WriteAppliedAsEdges's two-MATCH-MERGE silently
// writes 0 edges. The handler must query StateNodeExistence before writing,
// reclassify missing source UIDs as skipped (source_not_materialized), exclude
// them from WriteAppliedAsEdges and CanonicalWrites, and increment outcome=skipped
// instead of outcome=materialized.
func TestTerraformStateCloudMaterializationSkipsAbsentStateNodes(t *testing.T) {
	t.Parallel()

	const (
		awsScope   = "aws:111111111111:us-east-1:all"
		genID      = "gen-aws-missing-state"
		presentARN = "arn:aws:s3:::present-bucket"
		absentARN  = "arn:aws:s3:::absent-bucket"
	)
	presentSourceUID := expectedStateUID("state_snapshot:s3:b1", "lin-1", "aws_s3_bucket.present")
	absentSourceUID := expectedStateUID("state_snapshot:s3:b2", "lin-2", "aws_s3_bucket.absent")

	t.Run("all_sources_absent", func(t *testing.T) {
		t.Parallel()

		inst, reader := newTestInstruments(t)
		writer := &recordingEdgeWriter{}
		existence := &stubStateNodeExistenceLookup{existing: map[string]struct{}{}}
		intent := reducercontract.Intent{
			IntentID:     "intent-all-absent",
			ScopeID:      awsScope,
			GenerationID: genID,
			Domain:       reducercontract.DomainTerraformStateCloudMaterialization,
			EntityKeys:   []string{"aws_resource_materialization:" + awsScope},
		}
		handler := Handler{
			FactLoader: &stubFactLoader{
				envelopes: []facts.Envelope{
					awsResourceFact("f-absent", "111111111111", "us-east-1", "aws_s3_bucket", "absent-bucket", absentARN),
				},
			},
			StateARNLookup: &stubARNMatchLookup{
				matches: []ActiveStateARNMatch{
					{ARN: absentARN, StateScopeID: "state_snapshot:s3:b2", StateGenerationID: "sg-2", Address: "aws_s3_bucket.absent", ResourceType: "aws_s3_bucket", Lineage: "lin-2"},
				},
			},
			StateNodeExistence:   existence,
			EdgeWriter:           writer,
			ReadinessLookup:      readyLookupFor(intent),
			PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return true, nil },
			Instruments:          inst,
		}

		res, err := handler.Handle(context.Background(), intent)
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if res.CanonicalWrites != 0 {
			t.Fatalf("CanonicalWrites = %d, want 0 when source node is absent", res.CanonicalWrites)
		}
		if len(writer.writes) != 0 {
			t.Fatalf("WriteAppliedAsEdges calls = %d, want 0 when all source nodes are absent", len(writer.writes))
		}
		if len(existence.calls) != 1 || !reflect.DeepEqual(existence.calls[0], []string{absentSourceUID}) {
			t.Fatalf("StateNodeExistence calls = %#v, want [[%q]]", existence.calls, absentSourceUID)
		}
		if got := counterSumForOutcome(t, reader, OutcomeMaterialized); got != 0 {
			t.Fatalf("materialized metric = %d, want 0", got)
		}
		if got := counterSumForOutcome(t, reader, OutcomeSkipped); got != 1 {
			t.Fatalf("skipped metric = %d, want 1", got)
		}
		if !strings.Contains(res.EvidenceSummary, "1 source_not_materialized") {
			t.Fatalf("EvidenceSummary = %q, want mention of 1 source_not_materialized", res.EvidenceSummary)
		}
	})

	t.Run("mixed_present_and_absent_sources", func(t *testing.T) {
		t.Parallel()

		inst, reader := newTestInstruments(t)
		writer := &recordingEdgeWriter{}
		existence := &stubStateNodeExistenceLookup{
			existing: map[string]struct{}{presentSourceUID: {}},
		}
		intent := reducercontract.Intent{
			IntentID:     "intent-mixed",
			ScopeID:      awsScope,
			GenerationID: genID,
			Domain:       reducercontract.DomainTerraformStateCloudMaterialization,
			EntityKeys:   []string{"aws_resource_materialization:" + awsScope},
		}
		handler := Handler{
			FactLoader: &stubFactLoader{
				envelopes: []facts.Envelope{
					awsResourceFact("f-present", "111111111111", "us-east-1", "aws_s3_bucket", "present-bucket", presentARN),
					awsResourceFact("f-absent", "111111111111", "us-east-1", "aws_s3_bucket", "absent-bucket", absentARN),
				},
			},
			StateARNLookup: &stubARNMatchLookup{
				matches: []ActiveStateARNMatch{
					{ARN: presentARN, StateScopeID: "state_snapshot:s3:b1", StateGenerationID: "sg-1", Address: "aws_s3_bucket.present", ResourceType: "aws_s3_bucket", Lineage: "lin-1"},
					{ARN: absentARN, StateScopeID: "state_snapshot:s3:b2", StateGenerationID: "sg-2", Address: "aws_s3_bucket.absent", ResourceType: "aws_s3_bucket", Lineage: "lin-2"},
				},
			},
			StateNodeExistence:   existence,
			EdgeWriter:           writer,
			ReadinessLookup:      readyLookupFor(intent),
			PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return true, nil },
			Instruments:          inst,
		}

		res, err := handler.Handle(context.Background(), intent)
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if res.CanonicalWrites != 1 {
			t.Fatalf("CanonicalWrites = %d, want 1", res.CanonicalWrites)
		}
		if len(writer.writes) != 1 || len(writer.writes[0].rows) != 1 || writer.writes[0].rows[0]["source_uid"] != presentSourceUID {
			t.Fatalf("writes = %#v, want 1 row for present source %q", writer.writes, presentSourceUID)
		}
		if got := counterSumForOutcome(t, reader, OutcomeMaterialized); got != 1 {
			t.Fatalf("materialized metric = %d, want 1", got)
		}
		if got := counterSumForOutcome(t, reader, OutcomeSkipped); got != 1 {
			t.Fatalf("skipped metric = %d, want 1", got)
		}
		if !strings.Contains(res.EvidenceSummary, "1 source_not_materialized") {
			t.Fatalf("EvidenceSummary = %q, want mention of 1 source_not_materialized", res.EvidenceSummary)
		}
	})

	t.Run("existence_lookup_error_propagates_before_retract_or_write", func(t *testing.T) {
		t.Parallel()

		writer := &recordingEdgeWriter{}
		sentinel := errors.New("neo4j lookup timeout")
		existence := &stubStateNodeExistenceLookup{err: sentinel}
		intent := reducercontract.Intent{
			IntentID:     "intent-err",
			ScopeID:      awsScope,
			GenerationID: genID,
			Domain:       reducercontract.DomainTerraformStateCloudMaterialization,
			EntityKeys:   []string{"aws_resource_materialization:" + awsScope},
		}
		handler := Handler{
			FactLoader: &stubFactLoader{
				envelopes: []facts.Envelope{
					awsResourceFact("f-present", "111111111111", "us-east-1", "aws_s3_bucket", "present-bucket", presentARN),
				},
			},
			StateARNLookup: &stubARNMatchLookup{
				matches: []ActiveStateARNMatch{
					{ARN: presentARN, StateScopeID: "state_snapshot:s3:b1", StateGenerationID: "sg-1", Address: "aws_s3_bucket.present", ResourceType: "aws_s3_bucket", Lineage: "lin-1"},
				},
			},
			StateNodeExistence:   existence,
			EdgeWriter:           writer,
			ReadinessLookup:      readyLookupFor(intent),
			PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return true, nil },
		}

		_, err := handler.Handle(context.Background(), intent)
		if !errors.Is(err, sentinel) {
			t.Fatalf("Handle() error = %v, want wrapped %v", err, sentinel)
		}
		if len(writer.retracts) != 0 || len(writer.writes) != 0 {
			t.Fatalf("expected zero retracts or writes on existence error, got retracts=%d writes=%d", len(writer.retracts), len(writer.writes))
		}
	})
}
