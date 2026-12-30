// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	pgownership "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/ownership"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type fakeFactLoader struct {
	envelopes []facts.Envelope
	err       error
}

func (f fakeFactLoader) ListFacts(_ context.Context, _, _ string) ([]facts.Envelope, error) {
	return f.envelopes, f.err
}

type fakeWorkflowLookup struct {
	records   []pgownership.WorkflowImageRecord
	truncated bool
	err       error
	lastHosts []string
	lastKeys  []string
}

func (f *fakeWorkflowLookup) ListActiveWorkflowImageEvidence(
	_ context.Context,
	hosts []string,
	ecrRepoKeys []string,
) ([]pgownership.WorkflowImageRecord, bool, error) {
	f.lastHosts = append([]string(nil), hosts...)
	f.lastKeys = append([]string(nil), ecrRepoKeys...)
	return f.records, f.truncated, f.err
}

type fakeEvidenceReader struct {
	snapshot GraphEvidenceSnapshot
	err      error
}

func (f fakeEvidenceReader) LoadEvidence(_ context.Context, _ GraphEvidenceRequest) (GraphEvidenceSnapshot, error) {
	return f.snapshot, f.err
}

type fakeEdgeWriter struct {
	retractCalls   int
	writeCalls     int
	writtenRows    []map[string]any
	retractDeleted int
	isMissing      func(row map[string]any) bool
	retractErr     error
	writeErr       error
}

func (w *fakeEdgeWriter) WriteDerivedOwnershipEdges(
	_ context.Context,
	rows []map[string]any,
	_, _, _ string,
) (DerivedOwnershipWriteResult, error) {
	w.writeCalls++
	w.writtenRows = append(w.writtenRows, rows...)
	if w.writeErr != nil {
		return DerivedOwnershipWriteResult{}, w.writeErr
	}
	res := DerivedOwnershipWriteResult{
		AdmittedByKey: make(map[EdgeMetricKey]int),
		MissingByKey:  make(map[EdgeMetricKey]int),
	}
	for _, row := range rows {
		key := EdgeMetricKey{
			ResourceType: strField(row, "resource_type"),
			MatchBasis:   strField(row, "match_basis"),
		}
		if w.isMissing != nil && w.isMissing(row) {
			res.EndpointMissing++
			res.MissingByKey[key]++
			continue
		}
		res.Admitted++
		res.AdmittedByKey[key]++
	}
	return res, nil
}

func (w *fakeEdgeWriter) RetractDerivedOwnershipEdges(_ context.Context, _ []string, _, _ string) (int, error) {
	w.retractCalls++
	if w.retractErr != nil {
		return 0, w.retractErr
	}
	return w.retractDeleted, nil
}

func validTestIntent() reducercontract.Intent {
	now := time.Now().UTC()
	return reducercontract.Intent{
		IntentID:        "intent-1",
		ScopeID:         "scope-aws-1",
		GenerationID:    "gen-1",
		SourceSystem:    "aws_cloud",
		Domain:          reducercontract.DomainCloudResourceOwnershipCorrelation,
		Cause:           "aws cloud resource facts observed",
		EntityKeys:      []string{"aws_resource_materialization:scope-aws-1"},
		RelatedScopeIDs: []string{"scope-aws-1"},
		EnqueuedAt:      now,
		AvailableAt:     now,
		Status:          reducercontract.IntentStatusRunning,
	}
}

func ecrFactEnvelope(factID, name string) facts.Envelope {
	arn := "arn:aws:ecr:" + testRegion + ":" + testAccount + ":repository/" + name
	uri := testECRHost + "/" + name
	return facts.Envelope{
		FactID:       factID,
		ScopeID:      "scope-aws-1",
		GenerationID: "gen-1",
		FactKind:     cloud.AWSResourceFactKind,
		Payload: map[string]any{
			"account_id":    testAccount,
			"region":        testRegion,
			"resource_type": ResourceTypeECRRepository,
			"resource_id":   arn,
			"arn":           arn,
			"name":          name,
			"attributes": map[string]any{
				"repository_uri": uri,
			},
		},
	}
}

func lambdaFactEnvelope(factID, resourceType, name, imageURI, resolvedURI string) facts.Envelope {
	arn := "arn:aws:lambda:" + testRegion + ":" + testAccount + ":function:" + name
	attrs := map[string]any{}
	if imageURI != "" {
		attrs["image_uri"] = imageURI
	}
	if resolvedURI != "" {
		attrs["resolved_image_uri"] = resolvedURI
	}
	return facts.Envelope{
		FactID:       factID,
		ScopeID:      "scope-aws-1",
		GenerationID: "gen-1",
		FactKind:     cloud.AWSResourceFactKind,
		Payload: map[string]any{
			"account_id":    testAccount,
			"region":        testRegion,
			"resource_type": resourceType,
			"resource_id":   arn,
			"arn":           arn,
			"name":          name,
			"attributes":    attrs,
		},
	}
}

func TestDomainDefinitionValidates(t *testing.T) {
	t.Parallel()
	if err := DomainDefinition().Validate(); err != nil {
		t.Fatalf("DomainDefinition().Validate() = %v, want nil", err)
	}
}

func TestHandlerDefersWhenCloudResourceNodesNotReady(t *testing.T) {
	t.Parallel()

	writer := &fakeEdgeWriter{}
	handler := Handler{
		FactLoader: fakeFactLoader{},
		EdgeWriter: writer,
		ReadinessLookup: func(_ readiness.PhaseKey, _ readiness.Phase) (bool, bool) {
			return false, false
		},
	}

	_, err := handler.Handle(context.Background(), validTestIntent())
	if err == nil {
		t.Fatal("Handle() = nil error when nodes not ready, want retryable readiness error")
	}
	var retryErr interface {
		Retryable() bool
		FailureClass() string
	}
	if !errors.As(err, &retryErr) || !retryErr.Retryable() || retryErr.FailureClass() != CloudResourceOwnershipNodesNotReadyFailureClass {
		t.Fatalf("error = %v, want retryable %q", err, CloudResourceOwnershipNodesNotReadyFailureClass)
	}
	if writer.retractCalls != 0 || writer.writeCalls != 0 {
		t.Fatalf("must not write or retract while unready; retract=%d write=%d", writer.retractCalls, writer.writeCalls)
	}
}

func TestHandlerRetractsUnconditionallyWhenZeroTargetsRemain(t *testing.T) {
	t.Parallel()

	writer := &fakeEdgeWriter{retractDeleted: 4}
	handler := Handler{
		FactLoader: fakeFactLoader{envelopes: nil},
		EdgeWriter: writer,
	}

	res, err := handler.Handle(context.Background(), validTestIntent())
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if writer.retractCalls != 1 {
		t.Fatalf("retractCalls = %d, want 1 (unconditional retract on 0 targets)", writer.retractCalls)
	}
	if writer.writeCalls != 0 {
		t.Fatalf("writeCalls = %d, want 0", writer.writeCalls)
	}
	if res.CanonicalWrites != 0 || !strings.Contains(res.EvidenceSummary, "4 retracted") {
		t.Fatalf("unexpected result = %+v", res)
	}
}

func TestHandlerCorrelatesAndAccountsEndpointMissing(t *testing.T) {
	t.Parallel()

	ociUID := "oci-registry://" + testECRHost + "/team/orders"
	writer := &fakeEdgeWriter{
		isMissing: func(row map[string]any) bool {
			return row["source_label"] == SourceLabelOCIRegistryRepository
		},
	}
	wfLookup := &fakeWorkflowLookup{
		records: []pgownership.WorkflowImageRecord{
			{
				FactID:        "wf-1",
				RepositoryID:  "repo:orders",
				ImageRef:      testECRHost + "/team/orders:v1",
				CommandKind:   "docker_push",
				EvidenceClass: "workflow_image_ref",
			},
		},
	}
	handler := Handler{
		FactLoader: fakeFactLoader{
			envelopes: []facts.Envelope{ecrFactEnvelope("fact-ecr-1", "team/orders")},
		},
		EdgeWriter:     writer,
		WorkflowLookup: wfLookup,
		EvidenceReader: fakeEvidenceReader{
			snapshot: GraphEvidenceSnapshot{
				ExistingOCIRepoUIDs: map[string]struct{}{ociUID: {}},
			},
		},
	}

	res, err := handler.Handle(context.Background(), validTestIntent())
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if writer.retractCalls != 1 || writer.writeCalls != 1 {
		t.Fatalf("calls = (retract=%d, write=%d), want (1, 1)", writer.retractCalls, writer.writeCalls)
	}
	if len(wfLookup.lastKeys) != 1 || wfLookup.lastKeys[0] != testECRHost+"/team/orders" {
		t.Fatalf("WorkflowLookup ecrRepoKeys = %v, want [%s/team/orders]", wfLookup.lastKeys, testECRHost)
	}
	// Planned 2 edges (CloudResource + mirrored OciRegistryRepository), 1 missing endpoint -> 1 admitted.
	if len(writer.writtenRows) != 2 || res.CanonicalWrites != 1 {
		t.Fatalf("writtenRows=%d CanonicalWrites=%d, want 2 planned rows and 1 admitted write", len(writer.writtenRows), res.CanonicalWrites)
	}
	if !strings.Contains(res.EvidenceSummary, "1 endpoint_missing") {
		t.Fatalf("EvidenceSummary = %q, want endpoint_missing count", res.EvidenceSummary)
	}
}

func TestHandlerWorkflowTruncatedEmitsZeroWorkflowBackedEdges(t *testing.T) {
	t.Parallel()

	writer := &fakeEdgeWriter{}
	wfLookup := &fakeWorkflowLookup{
		truncated: true,
		records: []pgownership.WorkflowImageRecord{
			{
				FactID:        "wf-1",
				RepositoryID:  "repo:orders",
				ImageRef:      testECRHost + "/team/orders:v1",
				CommandKind:   "docker_push",
				EvidenceClass: "workflow_image_ref",
			},
		},
	}
	handler := Handler{
		FactLoader: fakeFactLoader{
			envelopes: []facts.Envelope{
				ecrFactEnvelope("fact-ecr-1", "team/orders"),
				lambdaFactEnvelope("fact-lambda-1", ResourceTypeLambdaFunction, "orders-fn", testECRHost+"/team/orders:v1", ""),
			},
		},
		EdgeWriter:     writer,
		WorkflowLookup: wfLookup,
		EvidenceReader: fakeEvidenceReader{snapshot: GraphEvidenceSnapshot{}},
	}

	res, err := handler.Handle(context.Background(), validTestIntent())
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if writer.writeCalls != 0 || len(writer.writtenRows) != 0 || res.CanonicalWrites != 0 {
		t.Fatalf("workflowTruncated emitted edges: writeCalls=%d rows=%d canonicalWrites=%d, want 0", writer.writeCalls, len(writer.writtenRows), res.CanonicalWrites)
	}
	if !strings.Contains(res.EvidenceSummary, "2 rejected_negative") {
		t.Fatalf("EvidenceSummary = %q, want 2 rejected_negative", res.EvidenceSummary)
	}
}

func TestHandlerMetricsExactPerResourceTypeAndMatchBasis(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}

	ecrEnv := ecrFactEnvelope("fact-ecr-1", "team/orders")
	lambdaEnv := lambdaFactEnvelope("fact-lambda-1", ResourceTypeLambdaFunction, "billing-fn", testECRHost+"/team/billing:v1", "")
	targets, _, err := ExtractTargetResources([]facts.Envelope{ecrEnv, lambdaEnv})
	if err != nil {
		t.Fatalf("ExtractTargetResources() error = %v", err)
	}
	var lambdaUID string
	for _, tgt := range targets {
		if tgt.ResourceType == ResourceTypeLambdaFunction {
			lambdaUID = tgt.UID
		}
	}

	// Decision 1 (ECR, workflow_ecr_build_push_target) misses its endpoint.
	// Decision 2 (Lambda, lambda_image_exact_built_from) succeeds.
	writer := &fakeEdgeWriter{
		isMissing: func(row map[string]any) bool {
			return row["resource_type"] == ResourceTypeECRRepository
		},
	}
	handler := Handler{
		FactLoader: fakeFactLoader{envelopes: []facts.Envelope{ecrEnv, lambdaEnv}},
		EdgeWriter: writer,
		WorkflowLookup: &fakeWorkflowLookup{
			records: []pgownership.WorkflowImageRecord{
				{
					FactID:        "wf-1",
					RepositoryID:  "repo:missing-ecr-owner",
					ImageRef:      testECRHost + "/team/orders:v1",
					CommandKind:   "docker_push",
					EvidenceClass: "workflow_image_ref",
				},
			},
		},
		EvidenceReader: fakeEvidenceReader{
			snapshot: GraphEvidenceSnapshot{
				LambdaBuiltFrom: map[string][]LambdaImageBuiltFrom{
					lambdaUID: {{
						LambdaUID:         lambdaUID,
						RepositoryID:      "repo:billing",
						ImageDigest:       "sha256:abcd",
						ImageRepositoryID: "oci-registry://" + testECRHost + "/team/billing",
					}},
				},
			},
		},
		Instruments: inst,
	}

	if _, err := handler.Handle(context.Background(), validTestIntent()); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}

	type metricTuple struct {
		resourceType string
		outcome      string
		mode         string
	}
	gotCounts := make(map[metricTuple]int64)
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_cloud_resource_ownership_links_total" {
				continue
			}
			sum := m.Data.(metricdata.Sum[int64])
			for _, dp := range sum.DataPoints {
				var tuple metricTuple
				for _, kv := range dp.Attributes.ToSlice() {
					switch string(kv.Key) {
					case "resource_type":
						tuple.resourceType = kv.Value.AsString()
					case "outcome":
						tuple.outcome = kv.Value.AsString()
					case "resolution_mode":
						tuple.mode = kv.Value.AsString()
					}
				}
				gotCounts[tuple] += dp.Value
			}
		}
	}

	wantPresent := map[metricTuple]int64{
		{ResourceTypeECRRepository, string(OutcomeEvaluated), "none"}:                                             1,
		{ResourceTypeLambdaFunction, string(OutcomeEvaluated), "none"}:                                            1,
		{ResourceTypeECRRepository, string(OutcomeEndpointMissing), string(MatchBasisWorkflowECRBuildPushTarget)}: 1,
		{ResourceTypeLambdaFunction, string(OutcomeAdmitted), string(MatchBasisLambdaImageExactBuiltFrom)}:        1,
	}
	for k, want := range wantPresent {
		if got := gotCounts[k]; got != want {
			t.Errorf("metric %+v = %d, want %d (all=%+v)", k, got, want, gotCounts)
		}
	}
	// Greedy attribution bug would falsely credit ECR as admitted or attribute missing to "all".
	for _, forbidden := range []metricTuple{
		{ResourceTypeECRRepository, string(OutcomeAdmitted), string(MatchBasisWorkflowECRBuildPushTarget)},
		{"all", string(OutcomeEndpointMissing), "none"},
	} {
		if got := gotCounts[forbidden]; got != 0 {
			t.Errorf("forbidden metric %+v = %d, want 0 (all=%+v)", forbidden, got, gotCounts)
		}
	}
}
