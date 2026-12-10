// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
	pgownership "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/ownership"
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
}

func (f fakeWorkflowLookup) ListActiveWorkflowImageEvidence(_ context.Context, _ []string) ([]pgownership.WorkflowImageRecord, bool, error) {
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
	retractCalls    int
	writeCalls      int
	writtenRows     []map[string]any
	retractDeleted  int
	endpointMissing int
	retractErr      error
	writeErr        error
}

func (w *fakeEdgeWriter) WriteDerivedOwnershipEdges(_ context.Context, rows []map[string]any, _, _, _ string) (int, int, error) {
	w.writeCalls++
	w.writtenRows = append(w.writtenRows, rows...)
	if w.writeErr != nil {
		return 0, 0, w.writeErr
	}
	admitted := len(rows) - w.endpointMissing
	if admitted < 0 {
		admitted = 0
	}
	return admitted, w.endpointMissing, nil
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
		ReadinessLookup: func(_ gpphase.PhaseKey, _ gpphase.Phase) (bool, bool) {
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

	writer := &fakeEdgeWriter{endpointMissing: 1}
	ociUID := "oci-registry://" + testECRHost + "/team/orders"
	handler := Handler{
		FactLoader: fakeFactLoader{
			envelopes: []facts.Envelope{ecrFactEnvelope("fact-ecr-1", "team/orders")},
		},
		EdgeWriter: writer,
		WorkflowLookup: fakeWorkflowLookup{
			records: []pgownership.WorkflowImageRecord{
				{
					FactID:        "wf-1",
					RepositoryID:  "repo:orders",
					ImageRef:      testECRHost + "/team/orders:v1",
					CommandKind:   "docker_push",
					EvidenceClass: "workflow_image_ref",
				},
			},
		},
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
	// Planned 2 edges (CloudResource + mirrored OciRegistryRepository), 1 missing endpoint -> 1 admitted.
	if len(writer.writtenRows) != 2 || res.CanonicalWrites != 1 {
		t.Fatalf("writtenRows=%d CanonicalWrites=%d, want 2 planned rows and 1 admitted write", len(writer.writtenRows), res.CanonicalWrites)
	}
	if !strings.Contains(res.EvidenceSummary, "1 endpoint_missing") {
		t.Fatalf("EvidenceSummary = %q, want endpoint_missing count", res.EvidenceSummary)
	}
}

type fakeGraphQueryRunner struct {
	responses map[string][]map[string]any
}

func (f fakeGraphQueryRunner) Run(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
	for needle, rows := range f.responses {
		if strings.Contains(cypher, needle) {
			return rows, nil
		}
	}
	return nil, nil
}

func TestNeo4jEvidenceReaderLoadsAllEvidenceLegs(t *testing.T) {
	t.Parallel()

	ociUID := "oci-registry://" + testECRHost + "/team/api"
	runner := fakeGraphQueryRunner{
		responses: map[string][]map[string]any{
			"MATCH (oci:OciRegistryRepository": {
				{"oci_repo_uid": ociUID},
			},
			"MATCH (img)-[:BUILT_FROM]->(r:Repository)": {
				{"oci_repo_uid": ociUID, "repo_id": "repo:api"},
			},
			"AWS_lambda_function_uses_image": {
				{"lambda_uid": "cr:lambda:fn", "repo_id": "repo:fn", "image_digest": "sha256:abc", "image_repository_id": ociUID},
			},
			"MATCH (app)-[:DEPLOYS_FROM]->(r:Repository)": {
				{"oci_repo_uid": ociUID, "app_uid": "app-1", "repo_id": "repo:gitops"},
			},
			"requested_repo_id AS repo_id": {
				{"repo_id": "repo:gitops", "app_uid": "app-1", "image_repository_id": ociUID, "built_from_repo_id": "repo:api"},
				{"repo_id": "repo:gitops", "app_uid": "app-2", "image_repository_id": "oci-registry://" + testECRHost + "/team/other", "built_from_repo_id": "repo:other"},
			},
		},
	}

	reader := Neo4jEvidenceReader{Graph: runner}
	snap, err := reader.LoadEvidence(context.Background(), GraphEvidenceRequest{
		OCIRepoUIDs:   []string{ociUID},
		LambdaUIDs:    []string{"cr:lambda:fn"},
		ResourceUIDs:  []string{"cr:lambda:fn"},
		IaCMatchNames: []string{"team/api"},
	})
	if err != nil {
		t.Fatalf("LoadEvidence() error = %v", err)
	}
	if _, ok := snap.ExistingOCIRepoUIDs[ociUID]; !ok {
		t.Fatal("ExistingOCIRepoUIDs missing expected ociUID")
	}
	if got := snap.OCIRepoBuiltFrom[ociUID]; len(got) != 1 || got[0] != "repo:api" {
		t.Fatalf("OCIRepoBuiltFrom = %v, want [repo:api]", got)
	}
	if !snap.GitOpsRepoProfiles["repo:gitops"].IsSharedControlRepo() {
		t.Fatalf("repo:gitops profile = %+v, want IsSharedControlRepo() = true", snap.GitOpsRepoProfiles["repo:gitops"])
	}
}
