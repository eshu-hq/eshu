// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"strings"
	"sync"
	"testing"
	"time"

	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"
	"github.com/eshu-hq/eshu/go/internal/correlation/drift/tfconfigstate"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/code"
	"github.com/eshu-hq/eshu/go/internal/reducer/cicdrun"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/taint"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/value"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/crossscope"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
	"github.com/eshu-hq/eshu/go/internal/reducer/kubernetescorrelation"
	"github.com/eshu-hq/eshu/go/internal/reducer/platformfam"
	"github.com/eshu-hq/eshu/go/internal/reducer/securityalert"
	"github.com/eshu-hq/eshu/go/internal/reducer/servicecatalog"
	"github.com/eshu-hq/eshu/go/internal/reducer/sharedintent"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
)

type recordingCloudResourceNodeWriter struct {
	calls          int
	rows           []map[string]any
	evidenceSource string
	err            error
}

func (w *recordingCloudResourceNodeWriter) WriteCloudResourceNodes(
	_ context.Context,
	rows []map[string]any,
	evidenceSource string,
) error {
	w.calls++
	w.rows = append(w.rows, rows...)
	w.evidenceSource = evidenceSource
	return w.err
}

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

type stubFactLoader struct {
	envelopes         []facts.Envelope
	calls             int
	mayHoldCandidates bool
}

func (f *stubFactLoader) ListFacts(_ context.Context, _, _ string) ([]facts.Envelope, error) {
	f.calls++
	return f.envelopes, nil
}

func (f *stubFactLoader) ScopeMayHoldWorkloadCandidates(_ context.Context, _, _ string) (bool, error) {
	return f.mayHoldCandidates, nil
}

type recordingCypherExecutor struct {
	calls []recordedCypherCall
}

type recordedCypherCall struct {
	cypher string
	params map[string]any
}

func (r *recordingCypherExecutor) Execute(_ context.Context, stmt contractwrite.Statement) error {
	r.calls = append(r.calls, recordedCypherCall{cypher: stmt.Cypher, params: stmt.Parameters})
	return nil
}

func (r *recordingCypherExecutor) ExecuteGroup(ctx context.Context, statements []contractwrite.Statement) error {
	for _, statement := range statements {
		if err := r.Execute(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}

type recordingGraphProjectionPhasePublisher struct {
	calls [][]gpphase.PhaseState
	err   error
}

func (r *recordingGraphProjectionPhasePublisher) PublishGraphProjectionPhases(_ context.Context, rows []gpphase.PhaseState) error {
	cloned := make([]gpphase.PhaseState, len(rows))
	copy(cloned, rows)
	r.calls = append(r.calls, cloned)
	return r.err
}

type usesWaitLedger struct {
	rows    map[string]crossscope.ReadinessWait
	upserts int
}

func (l *usesWaitLedger) GetReadinessWait(_ context.Context, scopeID string, domain reducercontract.Domain) (crossscope.ReadinessWait, bool, error) {
	row, ok := l.rows[scopeID+"|"+string(domain)]
	return row, ok, nil
}

func (l *usesWaitLedger) UpsertReadinessWait(_ context.Context, wait crossscope.ReadinessWait) error {
	l.upserts++
	key := wait.ScopeID + "|" + string(wait.Domain)
	if existing, ok := l.rows[key]; ok {
		if wait.AnchorEpoch < existing.AnchorEpoch {
			return nil
		}
		if wait.AnchorEpoch == existing.AnchorEpoch && existing.FirstDeferredAt.Before(wait.FirstDeferredAt) {
			wait.FirstDeferredAt = existing.FirstDeferredAt
		}
		wait.RowVersion = existing.RowVersion + 1
	} else {
		wait.RowVersion = 0
	}
	wait.ClearedAt = time.Time{}
	l.rows[key] = wait
	return nil
}

func (l *usesWaitLedger) ClearReadinessWait(_ context.Context, wait crossscope.ReadinessWait) error {
	key := wait.ScopeID + "|" + string(wait.Domain)
	existing, ok := l.rows[key]
	if !ok || existing.AnchorEpoch != wait.AnchorEpoch || existing.RowVersion != wait.RowVersion {
		return nil
	}
	l.rows[key] = crossscope.ReadinessWait{
		ScopeID: wait.ScopeID, Domain: wait.Domain, FirstDeferredAt: wait.ClearedAt,
		AnchorEpoch: existing.AnchorEpoch + 1, RowVersion: existing.RowVersion + 1,
		CommittedGenerationID:   wait.CommittedGenerationID,
		CommittedCycleStartedAt: wait.CommittedCycleStartedAt, ClearedAt: wait.ClearedAt, UpdatedAt: wait.ClearedAt,
	}
	return nil
}

type recordingKubernetesWorkloadNodeWriter struct {
	calls          int
	rows           []map[string]any
	evidenceSource string
	err            error
}

func (w *recordingKubernetesWorkloadNodeWriter) WriteKubernetesWorkloadNodes(
	_ context.Context,
	rows []map[string]any,
	evidenceSource string,
) error {
	w.calls++
	w.rows = append(w.rows, rows...)
	w.evidenceSource = evidenceSource
	return w.err
}

type recordingSemanticEntityRepairQueue struct {
	calls [][]gpphase.PhaseRepair
}

func (q *recordingSemanticEntityRepairQueue) Enqueue(_ context.Context, repairs []gpphase.PhaseRepair) error {
	cloned := make([]gpphase.PhaseRepair, len(repairs))
	copy(cloned, repairs)
	q.calls = append(q.calls, cloned)
	return nil
}

func (q *recordingSemanticEntityRepairQueue) ListDue(context.Context, time.Time, int) ([]gpphase.PhaseRepair, error) {
	return nil, nil
}

func (q *recordingSemanticEntityRepairQueue) Delete(context.Context, []gpphase.PhaseRepair) error {
	return nil
}

func (q *recordingSemanticEntityRepairQueue) MarkFailed(context.Context, gpphase.PhaseRepair, time.Time, string) error {
	return nil
}

func stableAPIEndpointID(repoID, workloadID, path string) string {
	digest := sha256.Sum256([]byte(repoID + "|" + workloadID + "|" + path))
	return "endpoint:" + hex.EncodeToString(digest[:12])
}

type stubWorkloadProjectionInputLoader struct {
	candidates             []workload.WorkloadCandidate
	deploymentEnvironments map[string][]string
	err                    error
	calls                  int
}

func (f *stubWorkloadProjectionInputLoader) LoadWorkloadProjectionInputs(
	_ context.Context,
	_ reducercontract.Intent,
) ([]workload.WorkloadCandidate, map[string][]string, error) {
	f.calls++
	if f.err != nil {
		return nil, nil, f.err
	}
	return f.candidates, f.deploymentEnvironments, nil
}

func (f *stubWorkloadProjectionInputLoader) LoadWorkloadProjectionScopeInputs(
	ctx context.Context,
	intent reducercontract.Intent,
) (workload.WorkloadProjectionInputs, error) {
	candidates, deploymentEnvironments, err := f.LoadWorkloadProjectionInputs(ctx, intent)
	return workload.WorkloadProjectionInputs{
		Candidates:             candidates,
		ScopeCandidates:        candidates,
		DeploymentEnvironments: deploymentEnvironments,
	}, err
}

const (
	repoEdgeRetractRepoID    = "repository:r_payments"
	repoEdgeRetractOtherRepo = "repository:r_ledger"
	retractDefinesShape      = "-[rel:DEFINES]->(w:Workload)"
	retractEndpointShape     = "-[rel:EXPOSES_ENDPOINT]->(e:Endpoint)"
)

func repoEdgeRetractRepositoryFact(repoID string, delta bool) facts.Envelope {
	payload := map[string]any{"graph_id": repoID, "name": repoID}
	if delta {
		payload["delta_generation"] = true
		payload["delta_relative_paths"] = []any{"cmd/main.go"}
	}
	return facts.Envelope{FactID: "fact-" + repoID, FactKind: "repository", Payload: payload, ObservedAt: time.Now().UTC()}
}

func repoEdgeRetractCandidate(repoID, name string) workload.WorkloadCandidate {
	return workload.WorkloadCandidate{
		RepoID: repoID, RepoName: name, WorkloadName: name,
		Classification: "service", Confidence: 0.95,
		APIEndpoints: []workload.APIEndpointSignal{{Path: "/v1/" + name, Methods: []string{"GET"}}},
	}
}

func repoEdgeRetractTestIntent() reducercontract.Intent {
	now := time.Now().UTC()
	return reducercontract.Intent{
		IntentID: "intent-wm-7285", ScopeID: "scope-payments", GenerationID: "gen-2",
		SourceSystem: "git", Domain: reducercontract.DomainWorkloadMaterialization, Cause: "facts projected",
		EntityKeys: []string{repoEdgeRetractRepoID}, RelatedScopeIDs: []string{"scope-payments"},
		EnqueuedAt: now, AvailableAt: now, Status: reducercontract.IntentStatusPending,
	}
}

func repoEdgeRetractRows(t *testing.T, params map[string]any) []map[string]any {
	t.Helper()
	rows, ok := params["rows"].([]map[string]any)
	if !ok {
		t.Fatalf("retract rows = %#v, want []map[string]any", params["rows"])
	}
	return rows
}

type recordingWorkloadCloudRelationshipWriter struct {
	writeCalls        int
	writtenRows       []map[string]any
	writeScopeID      string
	writeGenerationID string
	writeEvidence     string
	retractCalls      int
	retractScopeIDs   []string
	retractEvidence   string
}

func (w *recordingWorkloadCloudRelationshipWriter) WriteWorkloadCloudRelationshipEdges(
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
	return nil
}

func (w *recordingWorkloadCloudRelationshipWriter) RetractWorkloadCloudRelationshipEdges(
	_ context.Context,
	scopeIDs []string,
	_ string,
	evidenceSource string,
) error {
	w.retractCalls++
	w.retractScopeIDs = append(w.retractScopeIDs, scopeIDs...)
	w.retractEvidence = evidenceSource
	return nil
}

type recordingDocumentationEdgeWriter struct {
	retractDomain string
	retractRows   []sharedintent.Row
	writeDomain   string
	writeRows     []sharedintent.Row
}

func (r *recordingDocumentationEdgeWriter) RetractEdges(
	_ context.Context,
	domain string,
	rows []sharedintent.Row,
	_ string,
) error {
	r.retractDomain = domain
	r.retractRows = append(r.retractRows, rows...)
	return nil
}

func (r *recordingDocumentationEdgeWriter) WriteEdges(
	_ context.Context,
	domain string,
	rows []sharedintent.Row,
	_ string,
) (sharedintent.WriteReport, error) {
	r.writeDomain = domain
	r.writeRows = append(r.writeRows, rows...)
	return sharedintent.WriteReport{}, nil
}

type recordingPlatformGraphLocker struct {
	platformIDs []string
}

func (l *recordingPlatformGraphLocker) WithPlatformLocks(
	ctx context.Context,
	platformIDs []string,
	fn func(context.Context) error,
) error {
	l.platformIDs = append([]string(nil), platformIDs...)
	return fn(ctx)
}

type fixedCrossScopeReadiness struct {
	ready bool
	// readyByProducer overrides ready for the named producer domains, so a test
	// can express the shape the aggregate bool could not: one producer ready
	// while another is still inside its activation window.
	readyByProducer map[reducercontract.Domain]bool
	err             error
	calls           int
}

func (r *fixedCrossScopeReadiness) CrossScopeProducersReady(
	_ context.Context,
	consumer reducercontract.Domain,
	_ string,
	_ string,
) (crossscope.ProducerReadinessByDomain, error) {
	r.calls++
	if r.err != nil {
		return nil, r.err
	}
	// Built from the real catalog, so a canned answer always covers exactly the
	// producers the floor is about to ask about — the same contract the
	// production store owes.
	readiness := crossscope.ProducerReadinessByDomain{}
	for _, dependency := range crossscope.DependenciesForRegistration(consumer) {
		for _, producer := range dependency.ProducerDomains {
			ready := r.ready
			if override, named := r.readyByProducer[producer]; named {
				ready = override
			}
			readiness[producer] = ready
		}
	}
	return readiness, nil
}

type stubCICDRunCorrelationFactLoader struct {
	scopeFacts []facts.Envelope
	active     []facts.Envelope
	activeCall int
	// onActiveLoad runs inside the cross-scope load, so a test can simulate a
	// producer scope activating DURING that load -- the race the #5709 P1-3
	// pre-load readiness sample exists to lose safely.
	onActiveLoad func()
}

func (s *stubCICDRunCorrelationFactLoader) ListFacts(
	context.Context,
	string,
	string,
) ([]facts.Envelope, error) {
	return append([]facts.Envelope(nil), s.scopeFacts...), nil
}

func (s *stubCICDRunCorrelationFactLoader) ListFactsByKind(
	context.Context,
	string,
	string,
	[]string,
) ([]facts.Envelope, error) {
	return append([]facts.Envelope(nil), s.scopeFacts...), nil
}

func (s *stubCICDRunCorrelationFactLoader) ListActiveCICDRunCorrelationFacts(
	context.Context,
	[]string,
	[]string,
) ([]facts.Envelope, error) {
	s.activeCall++
	if s.onActiveLoad != nil {
		s.onActiveLoad()
	}
	return append([]facts.Envelope(nil), s.active...), nil
}

type recordingCICDRunCorrelationWriter struct {
	write cicdrun.CICDRunCorrelationWrite
	calls int
}

func (w *recordingCICDRunCorrelationWriter) WriteCICDRunCorrelations(
	_ context.Context,
	write cicdrun.CICDRunCorrelationWrite,
) (cicdrun.CICDRunCorrelationWriteResult, error) {
	w.calls++
	w.write = write
	canonicalWrites := 0
	for _, decision := range write.Decisions {
		canonicalWrites += decision.CanonicalWrites
	}
	return cicdrun.CICDRunCorrelationWriteResult{
		CanonicalWrites: canonicalWrites,
		FactsWritten:    len(write.Decisions),
	}, nil
}

type stubDriftEvidenceLoader struct{}

func (stubDriftEvidenceLoader) LoadDriftEvidence(
	_ context.Context,
	_ string,
	_ tfstatebackend.CommitAnchor,
) ([]tfconfigstate.AddressedRow, error) {
	return nil, nil
}

type replayRecordingFixpointProjector struct {
	result value.FixpointProjectionResult
	calls  int
}

func (f *replayRecordingFixpointProjector) ProjectValueFlowFixpointEvidence(
	_ context.Context,
	scopeID, generationID string,
) (value.FixpointProjectionResult, error) {
	f.calls++
	return f.result, nil
}

type recordingSecurityAlertReconciliationWriter struct {
	calls int
	write securityalert.SecurityAlertReconciliationWrite
}

func (w *recordingSecurityAlertReconciliationWriter) WriteSecurityAlertReconciliations(
	_ context.Context,
	write securityalert.SecurityAlertReconciliationWrite,
) (securityalert.SecurityAlertReconciliationWriteResult, error) {
	w.calls++
	w.write = write
	return securityalert.SecurityAlertReconciliationWriteResult{CanonicalWrites: len(write.Decisions)}, nil
}

type fakeEdgeWriter struct {
	mu        sync.Mutex
	writes    int
	retracts  int
	writeRows []sharedintent.Row
	// writeErr, when non-nil, is returned by WriteEdges instead of a
	// successful write -- used to simulate a graph-executor-seam failure
	// (e.g. the ifafaultinjection fail-graph-write-once-then-succeed fault)
	// for TestSharedProjectionRunnerLogsPartitionProcessingError.
	writeErr error
}

func (f *fakeEdgeWriter) WriteEdges(_ context.Context, _ string, rows []sharedintent.Row, _ string) (sharedintent.WriteReport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes++
	if f.writeErr != nil {
		return sharedintent.WriteReport{}, f.writeErr
	}
	f.writeRows = append(f.writeRows, rows...)
	return sharedintent.WriteReport{}, nil
}

func (f *fakeEdgeWriter) RetractEdges(_ context.Context, _ string, rows []sharedintent.Row, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.retracts++
	return nil
}

type recordingContainerImageProvenanceEdgeWriter struct {
	retractCalls []string
	writeRows    [][]map[string]any
	writeSources []string
	writeErr     error
	retractErr   error
}

func (w *recordingContainerImageProvenanceEdgeWriter) WriteBuiltFromEdges(
	_ context.Context, rows []map[string]any, _ string, _ string, evidenceSource string,
) error {
	w.writeRows = append(w.writeRows, rows)
	w.writeSources = append(w.writeSources, evidenceSource)
	return w.writeErr
}

func (w *recordingContainerImageProvenanceEdgeWriter) RetractBuiltFromEdges(
	_ context.Context, _ string, _ string, evidenceSource string,
) error {
	w.retractCalls = append(w.retractCalls, evidenceSource)
	return w.retractErr
}

type recordingKubernetesCorrelationWriter struct {
	write kubernetescorrelation.KubernetesCorrelationWrite
	calls int
}

func (w *recordingKubernetesCorrelationWriter) WriteKubernetesCorrelations(
	_ context.Context,
	write kubernetescorrelation.KubernetesCorrelationWrite,
) (kubernetescorrelation.KubernetesCorrelationWriteResult, error) {
	w.calls++
	w.write = write
	return kubernetescorrelation.KubernetesCorrelationWriteResult{FactsWritten: len(write.Decisions)}, nil
}

type recordingPlatformMaterializationWriter struct {
	requests []platformfam.PlatformMaterializationWrite
	result   platformfam.PlatformMaterializationWriteResult
	err      error
}

func (w *recordingPlatformMaterializationWriter) WritePlatformMaterialization(
	_ context.Context,
	request platformfam.PlatformMaterializationWrite,
) (platformfam.PlatformMaterializationWriteResult, error) {
	w.requests = append(w.requests, request)
	return w.result, w.err
}

type recordingCodeTaintEvidenceWriter struct {
	writeCalls      int
	writtenRows     []map[string]any
	writeScopeID    string
	writeEvidence   string
	retractCalls    int
	retractScopeIDs []string
	retractEvidence string
}

func (w *recordingCodeTaintEvidenceWriter) WriteCodeTaintEvidence(
	_ context.Context, rows []map[string]any, scopeID, _ string, evidenceSource string,
) error {
	w.writeCalls++
	w.writtenRows = append(w.writtenRows, rows...)
	w.writeScopeID = scopeID
	w.writeEvidence = evidenceSource
	return nil
}

func (w *recordingCodeTaintEvidenceWriter) RetractCodeTaintEvidence(
	_ context.Context, scopeIDs []string, _ string, evidenceSource string,
) error {
	w.retractCalls++
	w.retractScopeIDs = append(w.retractScopeIDs, scopeIDs...)
	w.retractEvidence = evidenceSource
	return nil
}

func (w *recordingCodeTaintEvidenceWriter) RetractCodeTaintEvidenceByUIDs(
	_ context.Context, _ []string, _ []string, _ string,
) error {
	return nil
}

func (w *recordingCodeTaintEvidenceWriter) RetractStaleCodeTaintEvidenceByUIDs(
	_ context.Context, _ []string, _, _, _ string,
) error {
	return nil
}

type stubCodeTaintEvidenceLoader struct {
	envelopes []facts.Envelope
}

func (l stubCodeTaintEvidenceLoader) LoadCodeTaintEvidence(context.Context, string, string) ([]facts.Envelope, error) {
	return l.envelopes, nil
}

type recordingCodeInterprocEvidenceWriter struct {
	writeCalls      int
	writtenRows     []map[string]any
	writeScopeID    string
	writeEvidence   string
	retractCalls    int
	retractScopeIDs []string
	retractEvidence string
	globalRetracts  int
	globalEvidence  string

	// anchored-delete methods
	retractByUIDsCalls    int
	retractByUIDsUids     []string
	retractByUIDsScopes   []string
	retractByUIDsEvidence string
	sourceByUIDsCalls     int
	sourceByUIDsUids      []string
	sourceByUIDsEvidence  string
	staleByUIDsCalls      int
	staleByUIDsUids       []string
	staleByUIDsScope      string
	staleByUIDsGeneration string
	staleByUIDsEvidence   string
}

func (w *recordingCodeInterprocEvidenceWriter) WriteCodeInterprocEvidence(
	_ context.Context, rows []map[string]any, scopeID, _ string, evidenceSource string,
) error {
	w.writeCalls++
	w.writtenRows = append(w.writtenRows, rows...)
	w.writeScopeID = scopeID
	w.writeEvidence = evidenceSource
	return nil
}

func (w *recordingCodeInterprocEvidenceWriter) RetractCodeInterprocEvidence(
	_ context.Context, scopeIDs []string, _ string, evidenceSource string,
) error {
	w.retractCalls++
	w.retractScopeIDs = append(w.retractScopeIDs, scopeIDs...)
	w.retractEvidence = evidenceSource
	return nil
}

func (w *recordingCodeInterprocEvidenceWriter) RetractCodeInterprocEvidenceSource(
	_ context.Context,
	evidenceSource string,
) error {
	w.globalRetracts++
	w.globalEvidence = evidenceSource
	return nil
}

func (w *recordingCodeInterprocEvidenceWriter) RetractCodeInterprocEvidenceByUIDs(
	_ context.Context, sourceUIDs []string, scopeIDs []string, evidenceSource string,
) error {
	w.retractByUIDsCalls++
	w.retractByUIDsUids = append(w.retractByUIDsUids, sourceUIDs...)
	w.retractByUIDsScopes = append(w.retractByUIDsScopes, scopeIDs...)
	w.retractByUIDsEvidence = evidenceSource
	return nil
}

func (w *recordingCodeInterprocEvidenceWriter) RetractCodeInterprocEvidenceSourceByUIDs(
	_ context.Context, sourceUIDs []string, evidenceSource string,
) error {
	w.sourceByUIDsCalls++
	w.sourceByUIDsUids = append(w.sourceByUIDsUids, sourceUIDs...)
	w.sourceByUIDsEvidence = evidenceSource
	return nil
}

func (w *recordingCodeInterprocEvidenceWriter) RetractStaleCodeInterprocEvidenceByUIDs(
	_ context.Context, sourceUIDs []string, scopeID, generationID, evidenceSource string,
) error {
	w.staleByUIDsCalls++
	w.staleByUIDsUids = append(w.staleByUIDsUids, sourceUIDs...)
	w.staleByUIDsScope = scopeID
	w.staleByUIDsGeneration = generationID
	w.staleByUIDsEvidence = evidenceSource
	return nil
}

type stubCodeInterprocEvidenceLoader struct {
	inputs []taint.InterprocEvidenceInput
}

func (l stubCodeInterprocEvidenceLoader) LoadCodeInterprocEvidence(context.Context, string, string) ([]taint.InterprocEvidenceInput, error) {
	return l.inputs, nil
}

func (l stubCodeInterprocEvidenceLoader) LoadCodeInterprocEvidenceFacts(context.Context, string, string) ([]facts.Envelope, error) {
	envelopes := make([]facts.Envelope, 0, len(l.inputs))
	for _, in := range l.inputs {
		envelopes = append(envelopes, codeInterprocEvidenceEnvelope(in))
	}
	return envelopes, nil
}

type stubServiceCatalogCorrelationFactLoader struct {
	scopeFacts      []facts.Envelope
	activeRepos     []facts.Envelope
	kindCalls       [][]string
	repositoryCalls int
}

func (s *stubServiceCatalogCorrelationFactLoader) ListFacts(
	context.Context,
	string,
	string,
) ([]facts.Envelope, error) {
	return append([]facts.Envelope(nil), s.scopeFacts...), nil
}

func (s *stubServiceCatalogCorrelationFactLoader) ListFactsByKind(
	_ context.Context,
	_ string,
	_ string,
	kinds []string,
) ([]facts.Envelope, error) {
	s.kindCalls = append(s.kindCalls, append([]string(nil), kinds...))
	return append([]facts.Envelope(nil), s.scopeFacts...), nil
}

func (s *stubServiceCatalogCorrelationFactLoader) ListActiveRepositoryFacts(
	context.Context,
) ([]facts.Envelope, error) {
	s.repositoryCalls++
	return append([]facts.Envelope(nil), s.activeRepos...), nil
}

type recordingServiceCatalogCorrelationWriter struct {
	write servicecatalog.ServiceCatalogCorrelationWrite
	calls int
}

func (w *recordingServiceCatalogCorrelationWriter) WriteServiceCatalogCorrelations(
	_ context.Context,
	write servicecatalog.ServiceCatalogCorrelationWrite,
) (servicecatalog.ServiceCatalogCorrelationWriteResult, error) {
	w.calls++
	w.write = write
	return servicecatalog.ServiceCatalogCorrelationWriteResult{
		FactsWritten: len(write.Decisions),
	}, nil
}

type fakeServiceScopedIncidentLoader struct {
	byService map[string][]servicecatalog.ServiceIncidentRecord
	calls     int
}

func (f *fakeServiceScopedIncidentLoader) GetIncidentEvidenceForServices(
	_ context.Context,
	serviceIDs []string,
) (map[string][]servicecatalog.ServiceIncidentRecord, error) {
	f.calls++
	out := map[string][]servicecatalog.ServiceIncidentRecord{}
	for _, serviceID := range serviceIDs {
		out[serviceID] = f.byService[serviceID]
	}
	return out, nil
}

func serviceTypedCatalogEntityFact(factID, entityRef, displayName string) facts.Envelope {
	envelope := serviceCatalogEntityFact(factID, entityRef, displayName)
	envelope.Payload["entity_type"] = "service"
	envelope.Payload["service_id"] = "svc-checkout"
	return envelope
}

func serviceCatalogOwnershipFact(factID, entityRef, ownerRef string) facts.Envelope {
	return facts.Envelope{
		FactID:           factID,
		FactKind:         facts.ServiceCatalogOwnershipFactKind,
		SchemaVersion:    facts.ServiceCatalogSchemaVersionV1,
		SourceConfidence: facts.SourceConfidenceReported,
		Payload: map[string]any{
			"provider":   "backstage",
			"entity_ref": entityRef,
			"owner_ref":  ownerRef,
		},
	}
}

func serviceCatalogRepositoryIDLinkFact(factID, entityRef, repositoryID string) facts.Envelope {
	return facts.Envelope{
		FactID:           factID,
		FactKind:         facts.ServiceCatalogRepositoryLinkFactKind,
		SchemaVersion:    facts.ServiceCatalogSchemaVersionV1,
		SourceConfidence: facts.SourceConfidenceReported,
		Payload: map[string]any{
			"provider":      "backstage",
			"entity_ref":    entityRef,
			"repository_id": repositoryID,
		},
	}
}

func repositoryFact(factID, name, remoteURL string, tombstone bool) facts.Envelope {
	return facts.Envelope{
		FactID:      factID,
		FactKind:    factload.FactKindRepository,
		IsTombstone: tombstone,
		Payload: map[string]any{
			"repo_id":    factID,
			"name":       name,
			"remote_url": remoteURL,
		},
	}
}

type fakeServiceMaterializationStore struct {
	generations map[string]*fakeServiceGeneration
	snapshots   map[string][]fakeSnapshotRow
	committed   bool
	rolledBack  bool
}

func newFakeServiceMaterializationStore() *fakeServiceMaterializationStore {
	return &fakeServiceMaterializationStore{
		generations: map[string]*fakeServiceGeneration{},
		snapshots:   map[string][]fakeSnapshotRow{},
	}
}

func (f *fakeServiceMaterializationStore) BeginServiceMaterializationTx(
	context.Context,
) (servicecatalog.ServiceMaterializationTx, error) {
	return &fakeServiceMaterializationTx{store: f}, nil
}

func serviceCatalogEntityFact(factID, entityRef, displayName string) facts.Envelope {
	return facts.Envelope{
		FactID:           factID,
		FactKind:         facts.ServiceCatalogEntityFactKind,
		SchemaVersion:    facts.ServiceCatalogSchemaVersionV1,
		SourceConfidence: facts.SourceConfidenceReported,
		Payload: map[string]any{
			"provider":     "backstage",
			"entity_ref":   entityRef,
			"entity_type":  "component",
			"display_name": displayName,
			"lifecycle":    "production",
			"tier":         "tier_1",
		},
	}
}

type fakeServiceGeneration struct {
	serviceID string
	status    string
}

type fakeSnapshotRow struct {
	evidenceKey string
	tombstone   bool
}

type fakeServiceMaterializationTx struct {
	store *fakeServiceMaterializationStore
}

func (t *fakeServiceMaterializationTx) ExecContext(
	_ context.Context,
	query string,
	args ...any,
) (sql.Result, error) {
	switch {
	case strings.Contains(query, "INSERT INTO service_materialization_generations"):
		generationID := args[0].(string)
		serviceID := args[1].(string)
		if _, exists := t.store.generations[generationID]; exists {
			return fakeServiceMaterializationResult{affected: 0}, nil
		}
		// New generations are inserted pending, then promoted by the activate
		// UPDATE, mirroring the single-active-per-service ordering the SQL enforces.
		t.store.generations[generationID] = &fakeServiceGeneration{
			serviceID: serviceID,
			status:    servicecatalog.ServiceMaterializationStatusPending,
		}
		return fakeServiceMaterializationResult{affected: 1}, nil
	case strings.Contains(query, "SET status = 'active'"):
		generationID := args[1].(string)
		if gen, ok := t.store.generations[generationID]; ok && gen.status == servicecatalog.ServiceMaterializationStatusPending {
			gen.status = servicecatalog.ServiceMaterializationStatusActive
			return fakeServiceMaterializationResult{affected: 1}, nil
		}
		return fakeServiceMaterializationResult{affected: 0}, nil
	case strings.Contains(query, "INSERT INTO service_evidence_snapshots"):
		generationID := args[0].(string)
		t.store.snapshots[generationID] = append(t.store.snapshots[generationID], fakeSnapshotRow{
			evidenceKey: args[3].(string),
			tombstone:   args[5].(bool),
		})
		return fakeServiceMaterializationResult{affected: 1}, nil
	default:
		return fakeServiceMaterializationResult{}, nil
	}
}

func (t *fakeServiceMaterializationTx) QueryRowContext(
	_ context.Context,
	_ string,
	args ...any,
) servicecatalog.ServiceMaterializationRow {
	serviceID := args[0].(string)
	newGeneration := args[1].(string)
	for id, gen := range t.store.generations {
		if gen.serviceID == serviceID && gen.status == servicecatalog.ServiceMaterializationStatusActive && id != newGeneration {
			gen.status = servicecatalog.ServiceMaterializationStatusSuperseded
			return fakeServiceMaterializationRow{value: id}
		}
	}
	return fakeServiceMaterializationRow{noRows: true}
}

func (t *fakeServiceMaterializationTx) Commit() error {
	t.store.committed = true
	return nil
}

func (t *fakeServiceMaterializationTx) Rollback() error {
	t.store.rolledBack = true
	return nil
}

func codeInterprocEvidenceEnvelope(in taint.InterprocEvidenceInput) facts.Envelope {
	payload := map[string]any{
		"source_function_uid":  in.SourceFunctionUID,
		"sink_function_uid":    in.SinkFunctionUID,
		"relative_path":        in.RelativePath,
		"source_function_name": in.SourceFunctionName,
		"sink_function_name":   in.SinkFunctionName,
		"language":             in.Language,
		"sink_kind":            in.SinkKind,
		"source_kind":          in.SourceKind,
		"confidence":           in.Confidence,
	}
	if in.Cloud {
		payload["cloud"] = true
	}
	return facts.Envelope{
		FactID:   "interproc:" + in.SourceFunctionUID + ":" + in.SinkFunctionUID,
		FactKind: code.InterprocEvidenceFactKind,
		Payload:  payload,
	}
}

type fakeServiceMaterializationResult struct {
	affected int64
}

func (r fakeServiceMaterializationResult) LastInsertId() (int64, error) { return 0, nil }

func (r fakeServiceMaterializationResult) RowsAffected() (int64, error) { return r.affected, nil }

type fakeServiceMaterializationRow struct {
	value  string
	noRows bool
}

func (r fakeServiceMaterializationRow) Scan(dest ...any) error {
	if r.noRows {
		return sql.ErrNoRows
	}
	*dest[0].(*sql.NullString) = sql.NullString{String: r.value, Valid: true}
	return nil
}
