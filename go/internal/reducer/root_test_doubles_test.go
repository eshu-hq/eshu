// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema"
	submodulev1 "github.com/eshu-hq/eshu-sdk/factschema/submodule/v1"
	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"
	cloudruntime "github.com/eshu-hq/eshu/go/internal/correlation/drift/cloudruntime"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/facts/docs"
	"github.com/eshu-hq/eshu/go/internal/reducer/awscloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/crossrepo"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/sharedintent"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/relationships"
)

func strPtr(v string) *string { return &v }

func implementedDefaultDomainDefinitions(handlers DefaultHandlers) []DomainDefinition {
	reg, err := NewDefaultRegistry(handlers)
	if err != nil {
		panic(fmt.Sprintf("NewDefaultRegistry: %v", err))
	}
	return reg.Definitions()
}

func appendSupplyChainCorrelationAdditiveDomains(base []DomainDefinition, handlers DefaultHandlers) []DomainDefinition {
	reg, err := NewDefaultRegistry(handlers)
	if err != nil {
		panic(fmt.Sprintf("NewDefaultRegistry: %v", err))
	}
	out := append([]DomainDefinition(nil), base...)
	for _, def := range reg.Definitions() {
		switch def.Domain {
		case DomainSupplyChainImpact, DomainSecurityAlertReconciliation, DomainSBOMAttestationAttachment, DomainKubernetesCorrelation, DomainObservabilityCoverageCorrelation:
			out = append(out, def)
		}
	}
	return out
}

type deployableUnitCorrelationResolutionNotReadyError struct {
	scopeID      string
	generationID string
}

func (e deployableUnitCorrelationResolutionNotReadyError) Error() string {
	return fmt.Sprintf("deployable unit correlation resolution not ready for scope %s generation %s", e.scopeID, e.generationID)
}

func (e deployableUnitCorrelationResolutionNotReadyError) Retryable() bool { return true }

func (e deployableUnitCorrelationResolutionNotReadyError) FailureClass() string {
	return DeployableUnitCorrelationResolutionNotReadyFailureClass
}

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

func awsResourceEnvelope(payload map[string]any) facts.Envelope {
	return facts.Envelope{
		FactKind: cloud.AWSResourceFactKind,
		Payload:  payload,
	}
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

type fakeNeo4jExecutor struct {
	calls     []fakeExecutorCall
	groups    [][]contractwrite.Statement
	errOnCall int
	err       error
}

type fakeExecutorCall struct {
	Cypher     string
	Parameters map[string]any
}

func (f *fakeNeo4jExecutor) Execute(_ context.Context, stmt contractwrite.Statement) error {
	f.calls = append(f.calls, fakeExecutorCall{Cypher: stmt.Cypher, Parameters: stmt.Parameters})
	if f.errOnCall > 0 && len(f.calls) == f.errOnCall {
		return f.err
	}
	return nil
}

func (f *fakeNeo4jExecutor) ExecuteGroup(ctx context.Context, statements []contractwrite.Statement) error {
	f.groups = append(f.groups, append([]contractwrite.Statement(nil), statements...))
	for _, statement := range statements {
		if err := f.Execute(ctx, statement); err != nil {
			return err
		}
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

func kubernetesPodTemplateEnvelope(payload map[string]any) facts.Envelope {
	return facts.Envelope{
		FactKind: cloud.KubernetesPodTemplateFactKind,
		FactID:   "fact-" + payloadcore.AnyToString(payload["object_id"]),
		Payload:  payload,
	}
}

func samplePodTemplatePayload(objectID, name string) map[string]any {
	return map[string]any{
		"object_id":              objectID,
		"cluster_id":             "prod-eks",
		"namespace":              "payments",
		"name":                   name,
		"uid":                    "11111111-2222-3333-4444-555555555555",
		"group_version_resource": "apps/v1/deployments",
		"service_account":        "checkout-sa",
		"image_refs":             []any{"registry.example.com/checkout@sha256:abc"},
		"selector":               map[string]string{"app": "checkout"},
		"correlation_anchors":    []any{objectID, "registry.example.com/checkout@sha256:abc"},
	}
}

type stubWorkloadProjectionInputLoader struct {
	candidates             []WorkloadCandidate
	deploymentEnvironments map[string][]string
	err                    error
	calls                  int
}

func (f *stubWorkloadProjectionInputLoader) LoadWorkloadProjectionInputs(
	_ context.Context,
	_ reducercontract.Intent,
) ([]WorkloadCandidate, map[string][]string, error) {
	f.calls++
	if f.err != nil {
		return nil, nil, f.err
	}
	return f.candidates, f.deploymentEnvironments, nil
}

func (f *stubWorkloadProjectionInputLoader) LoadWorkloadProjectionScopeInputs(
	ctx context.Context,
	intent reducercontract.Intent,
) (WorkloadProjectionInputs, error) {
	candidates, deploymentEnvironments, err := f.LoadWorkloadProjectionInputs(ctx, intent)
	return WorkloadProjectionInputs{
		Candidates:             candidates,
		ScopeCandidates:        candidates,
		DeploymentEnvironments: deploymentEnvironments,
	}, err
}

type stubInfrastructurePlatformLookup struct {
	platforms map[string][]InfrastructurePlatformRow
	repoIDs   []string
	err       error
}

func (f *stubInfrastructurePlatformLookup) ListProvisionedPlatforms(
	_ context.Context,
	repoIDs []string,
) (map[string][]InfrastructurePlatformRow, error) {
	f.repoIDs = append([]string(nil), repoIDs...)
	if f.err != nil {
		return nil, f.err
	}
	result := make(map[string][]InfrastructurePlatformRow)
	for _, repoID := range repoIDs {
		result[repoID] = append([]InfrastructurePlatformRow(nil), f.platforms[repoID]...)
	}
	return result, nil
}

func containsRecordedCypher(calls []recordedCypherCall, fragment string) bool {
	for _, call := range calls {
		if strings.Contains(call.cypher, fragment) {
			return true
		}
	}
	return false
}

func recordedCallContainsParam(calls []recordedCypherCall, key, want string) bool {
	for _, call := range calls {
		rows, ok := call.params["rows"].([]map[string]any)
		if !ok {
			continue
		}
		for _, row := range rows {
			if fmt.Sprint(row[key]) == want {
				return true
			}
		}
	}
	return false
}

type stubDeployableUnitFactLoader struct {
	envelopes []facts.Envelope
	err       error
	calls     int
}

func (f *stubDeployableUnitFactLoader) ListFacts(
	_ context.Context,
	_,
	_ string,
) ([]facts.Envelope, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	return f.envelopes, nil
}

type stubDeployableUnitResolvedLoader struct {
	resolved []relationships.ResolvedRelationship
	err      error
	calls    int
}

func (f *stubDeployableUnitResolvedLoader) GetResolvedRelationships(
	_ context.Context,
	_ string,
) ([]relationships.ResolvedRelationship, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	return f.resolved, nil
}

func deployableUnitIntent(entityKeys ...string) reducercontract.Intent {
	return reducercontract.Intent{
		IntentID:        "intent-1",
		ScopeID:         "repository:test-scope",
		GenerationID:    "generation-1",
		SourceSystem:    "git",
		Domain:          reducercontract.DomainDeployableUnitCorrelation,
		Cause:           "facts committed",
		EntityKeys:      entityKeys,
		RelatedScopeIDs: []string{"repository:deploy-repo"},
	}
}

func deployableUnitCorrelationEnvelopes(
	repoID string,
	repoName string,
	filePayloads []map[string]any,
) []facts.Envelope {
	now := time.Now().UTC()
	envelopes := []facts.Envelope{
		{
			FactID:   "fact-repo-" + repoID,
			FactKind: "repository",
			Payload: map[string]any{
				"graph_id": repoID,
				"name":     repoName,
			},
			ObservedAt: now,
		},
	}

	for idx, payload := range filePayloads {
		envelopes = append(envelopes, facts.Envelope{
			FactID:     fmt.Sprintf("fact-file-%s-%d", repoID, idx),
			FactKind:   "file",
			Payload:    payload,
			ObservedAt: now,
		})
	}

	return envelopes
}

type recordingWorkloadIdentityWriter struct {
	requests []WorkloadIdentityWrite
	result   WorkloadIdentityWriteResult
	err      error
}

func (w *recordingWorkloadIdentityWriter) WriteWorkloadIdentity(
	_ context.Context,
	request WorkloadIdentityWrite,
) (WorkloadIdentityWriteResult, error) {
	w.requests = append(w.requests, request)
	return w.result, w.err
}

type fakeWorkloadIdentityExecer struct {
	execs []fakeWorkloadIdentityExecCall
}

type fakeWorkloadIdentityExecCall struct {
	query string
	args  []any
}

func (f *fakeWorkloadIdentityExecer) ExecContext(
	_ context.Context,
	query string,
	args ...any,
) (sql.Result, error) {
	f.execs = append(f.execs, fakeWorkloadIdentityExecCall{query: query, args: args})
	return fakeWorkloadIdentityResult{}, nil
}

func documentationDeltaFacts() []facts.Envelope {
	return []facts.Envelope{
		{
			FactKind: factload.FactKindRepository,
			Payload: map[string]any{
				"repo_id":                      "repo-123",
				"local_path":                   "/repo",
				"delta_generation":             true,
				"delta_relative_paths":         []string{"README.md", "../outside.md"},
				"delta_deleted_relative_paths": []string{},
			},
		},
		{
			FactKind: docs.DocumentFactKind,
			Payload: map[string]any{
				"document_id": "doc:git:repo-123:README.md",
				"source_metadata": map[string]any{
					"path":    "README.md",
					"repo_id": "repo-123",
				},
			},
		},
		{
			FactKind: docs.EntityMentionFactKind,
			Payload: map[string]any{
				"document_id":       "doc:git:repo-123:README.md",
				"section_id":        "sec-overview",
				"mention_kind":      "code_symbol",
				"resolution_status": docs.MentionResolutionExact,
				"candidate_refs": []any{
					map[string]any{"kind": "entity", "id": "uid:func"},
				},
			},
		},
	}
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

func rationaleDeltaEntityFacts() []facts.Envelope {
	return []facts.Envelope{
		{
			FactKind: factload.FactKindRepository,
			ScopeID:  "scope-code",
			Payload: map[string]any{
				"repo_id":                      "repo-123",
				"local_path":                   "/repo",
				"source_run_id":                "run-1",
				"delta_generation":             true,
				"delta_relative_paths":         []string{"src/handler.go", "../outside.go"},
				"delta_deleted_relative_paths": []string{},
			},
		},
		{
			FactKind: factload.FactKindContentEntity,
			ScopeID:  "scope-code",
			Payload: map[string]any{
				"repo_id":       "repo-123",
				"entity_id":     "content-entity:handler",
				"entity_type":   "Function",
				"entity_name":   "Handle",
				"relative_path": "src/handler.go",
				"entity_metadata": map[string]any{
					"rationale_comments": []any{
						map[string]any{"kind": "WHY", "text": "explain cached projector path"},
					},
				},
			},
		},
	}
}

type recordingRationaleIntentWriter struct {
	rows []sharedintent.Row
}

func (w *recordingRationaleIntentWriter) UpsertIntents(_ context.Context, rows []sharedintent.Row) error {
	w.rows = append(w.rows, rows...)
	return nil
}

func (w *recordingRationaleIntentWriter) refreshRows() []sharedintent.Row {
	var out []sharedintent.Row
	for _, row := range w.rows {
		if sharedintent.IsRepoRefreshRow(row) {
			out = append(out, row)
		}
	}
	return out
}

func (w *recordingRationaleIntentWriter) edgeRows() []sharedintent.Row {
	var out []sharedintent.Row
	for _, row := range w.rows {
		if !sharedintent.IsRepoRefreshRow(row) {
			out = append(out, row)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].IntentID < out[j].IntentID })
	return out
}

type recordingSubmodulePinEdgeWriter struct {
	retractDomain string
	retractRows   []sharedintent.Row
	writeDomain   string
	writeRows     []sharedintent.Row
}

func (r *recordingSubmodulePinEdgeWriter) RetractEdges(
	_ context.Context,
	domain string,
	rows []sharedintent.Row,
	_ string,
) error {
	r.retractDomain = domain
	r.retractRows = append(r.retractRows, rows...)
	return nil
}

func (r *recordingSubmodulePinEdgeWriter) WriteEdges(
	_ context.Context,
	domain string,
	rows []sharedintent.Row,
	_ string,
) (sharedintent.WriteReport, error) {
	r.writeDomain = domain
	r.writeRows = append(r.writeRows, rows...)
	return sharedintent.WriteReport{}, nil
}

func submodulePinEnvelope(parentRepoID, submodulePath string, resolvedRepoID, pinnedSHA *string) facts.Envelope {
	payload, err := factschema.EncodeSubmodulePin(submodulev1.Pin{
		ParentRepoID:   parentRepoID,
		SubmodulePath:  submodulePath,
		ResolvedRepoID: resolvedRepoID,
		PinnedSHA:      pinnedSHA,
	})
	if err != nil {
		panic(err)
	}
	return facts.Envelope{
		FactKind: factload.FactKindSubmodulePin,
		Payload:  payload,
	}
}

type fakeRepoDependencyIntentStore struct {
	mu                        sync.Mutex
	pendingByDomain           []sharedintent.Row
	pendingByAcceptanceUnit   map[string][]sharedintent.Row
	marked                    []string
	leaseGranted              bool
	leaseClaims               int
	leaseClaimHook            func(int)
	domainLimitRequests       []int
	acceptanceLimitRequests   []int
	acceptanceUnitRequests    []string
	acceptanceUnitResponder   func(acceptanceUnitID string, limit int) ([]sharedintent.Row, error)
	domainIntentListError     error
	acceptanceIntentListError error
}

func (f *fakeRepoDependencyIntentStore) ListPendingDomainIntents(_ context.Context, _ string, limit int) ([]sharedintent.Row, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.domainIntentListError != nil {
		return nil, f.domainIntentListError
	}
	f.domainLimitRequests = append(f.domainLimitRequests, limit)
	return truncatePendingRows(f.pendingByDomain, limit), nil
}

func (f *fakeRepoDependencyIntentStore) ListAcceptanceUnitDomainIntents(_ context.Context, acceptanceUnitID, _ string, limit int) ([]sharedintent.Row, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.acceptanceIntentListError != nil {
		return nil, f.acceptanceIntentListError
	}
	f.acceptanceLimitRequests = append(f.acceptanceLimitRequests, limit)
	f.acceptanceUnitRequests = append(f.acceptanceUnitRequests, acceptanceUnitID)
	if f.acceptanceUnitResponder != nil {
		return f.acceptanceUnitResponder(acceptanceUnitID, limit)
	}
	return truncateAcceptanceUnitRows(f.pendingByAcceptanceUnit[acceptanceUnitID], limit), nil
}

func (f *fakeRepoDependencyIntentStore) MarkIntentsCompleted(_ context.Context, intentIDs []string, _ time.Time) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.marked = append(f.marked, intentIDs...)
	completedAt := time.Now().UTC()
	markSet := make(map[string]struct{}, len(intentIDs))
	for _, intentID := range intentIDs {
		markSet[intentID] = struct{}{}
	}
	for i := range f.pendingByDomain {
		if _, ok := markSet[f.pendingByDomain[i].IntentID]; ok {
			f.pendingByDomain[i].CompletedAt = &completedAt
		}
	}
	for key := range f.pendingByAcceptanceUnit {
		for i := range f.pendingByAcceptanceUnit[key] {
			if _, ok := markSet[f.pendingByAcceptanceUnit[key][i].IntentID]; ok {
				f.pendingByAcceptanceUnit[key][i].CompletedAt = &completedAt
			}
		}
	}
	return int64(len(intentIDs)), nil
}

func (f *fakeRepoDependencyIntentStore) ClaimPartitionLease(_ context.Context, _ string, _, _ int, _ string, _ time.Duration) (bool, error) {
	f.mu.Lock()
	f.leaseClaims++
	claims := f.leaseClaims
	leaseGranted := f.leaseGranted
	hook := f.leaseClaimHook
	f.mu.Unlock()
	if hook != nil {
		hook(claims)
	}
	return leaseGranted, nil
}

func (f *fakeRepoDependencyIntentStore) ReleasePartitionLease(_ context.Context, _ string, _, _ int, _ string) error {
	return nil
}

func (f *fakeRepoDependencyIntentStore) WithAcceptanceUnit(
	ctx context.Context,
	_ RepoDependencyAcceptanceUnitGateKey,
	fn func(context.Context, RepoDependencyProjectionIntentReader) error,
) (bool, error) {
	if err := fn(ctx, f); err != nil {
		return true, err
	}
	return true, nil
}

func (f *fakeRepoDependencyIntentStore) claimCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.leaseClaims
}

func repoDependencyIntentRow(
	intentID string,
	scopeID string,
	acceptanceUnitID string,
	repositoryID string,
	sourceRunID string,
	generationID string,
	createdAt time.Time,
	payload map[string]any,
) sharedintent.Row {
	return sharedintent.Row{
		IntentID:         intentID,
		ProjectionDomain: reducercontract.DomainRepoDependency,
		PartitionKey:     intentID,
		ScopeID:          scopeID,
		AcceptanceUnitID: acceptanceUnitID,
		RepositoryID:     repositoryID,
		SourceRunID:      sourceRunID,
		GenerationID:     generationID,
		Payload:          payload,
		CreatedAt:        createdAt,
	}
}

func platformInfraTerraformEnvelopes() []facts.Envelope {
	return []facts.Envelope{
		{
			FactID:   "fact-repo-1",
			ScopeID:  "scope-infra-eks",
			FactKind: "repository",
			Payload: map[string]any{
				"repo_id":       "repo:infra-eks",
				"repo_name":     "infra-eks",
				"source_run_id": "run-1",
			},
		},
		{
			FactID:   "fact-file-1",
			ScopeID:  "scope-infra-eks",
			FactKind: "parsed_file_data",
			Payload: map[string]any{
				"repo_id": "repo:infra-eks",
				"terraform_resources": []any{
					map[string]any{
						"name":          "aws_eks_cluster.prod",
						"resource_type": "aws_eks_cluster",
						"resource_name": "prod",
					},
				},
				"terraform_modules": []any{
					map[string]any{
						"name":   "cluster",
						"source": "terraform-aws-modules/eks/aws",
					},
				},
			},
		},
	}
}

type stubAWSCloudRuntimeDriftEvidenceLoader struct{}

func (stubAWSCloudRuntimeDriftEvidenceLoader) LoadAWSCloudRuntimeDriftEvidence(
	context.Context,
	string,
	string,
) ([]cloudruntime.AddressedRow, error) {
	return nil, nil
}

type stubAWSCloudRuntimeDriftFindingWriter struct{}

func (stubAWSCloudRuntimeDriftFindingWriter) WriteAWSCloudRuntimeDriftFindings(
	context.Context,
	awscloud.AWSCloudRuntimeDriftWrite,
) (awscloud.AWSCloudRuntimeDriftWriteResult, error) {
	return awscloud.AWSCloudRuntimeDriftWriteResult{}, nil
}

type stubAWSCloudRuntimeDriftFencingTokenIssuer struct {
	tokens []int64
	calls  int
}

func (s *stubAWSCloudRuntimeDriftFencingTokenIssuer) NextAWSCloudRuntimeDriftFencingToken(
	context.Context,
) (int64, error) {
	if len(s.tokens) == 0 {
		return 0, nil
	}
	token := s.tokens[s.calls%len(s.tokens)]
	s.calls++
	return token, nil
}

type fixedSupplyChainImpactFencingTokenIssuer struct{ token int64 }

func (i fixedSupplyChainImpactFencingTokenIssuer) NextSupplyChainImpactFencingToken(context.Context) (int64, error) {
	return i.token, nil
}

type fakeWorkloadIdentityResult struct{}

func (fakeWorkloadIdentityResult) LastInsertId() (int64, error) { return 0, nil }

func (fakeWorkloadIdentityResult) RowsAffected() (int64, error) { return 1, nil }

func truncatePendingRows(rows []sharedintent.Row, limit int) []sharedintent.Row {
	filtered := make([]sharedintent.Row, 0, len(rows))
	for _, row := range rows {
		if row.CompletedAt != nil {
			continue
		}
		filtered = append(filtered, row)
	}
	sort.SliceStable(filtered, func(i, j int) bool {
		if !filtered[i].CreatedAt.Equal(filtered[j].CreatedAt) {
			return filtered[i].CreatedAt.Before(filtered[j].CreatedAt)
		}
		return filtered[i].IntentID < filtered[j].IntentID
	})
	if limit > 0 && len(filtered) > limit {
		filtered = filtered[:limit]
	}
	return filtered
}

func truncateAcceptanceUnitRows(rows []sharedintent.Row, limit int) []sharedintent.Row {
	return truncateRowsForLimit(rows, limit)
}

func readyRepoDependencyWorkloadPrefetch(
	_ context.Context,
	_ []gpphase.PhaseKey,
	_ gpphase.Phase,
) (gpphase.ReadinessLookup, error) {
	return func(gpphase.PhaseKey, gpphase.Phase) (bool, bool) {
		return true, true
	}, nil
}

func stubProducerLookup(state crossrepo.ProducerState, err error) crossrepo.ProducerLookup {
	return func(context.Context, string, string) (crossrepo.ProducerState, error) {
		return state, err
	}
}

type recordingDeployableUnitEdgeWriter struct {
	retractCalls []deployableUnitEdgeWriterCall
	writeCalls   []deployableUnitEdgeWriterCall
}

func (w *recordingDeployableUnitEdgeWriter) RetractEdges(
	_ context.Context,
	domain string,
	rows []sharedintent.Row,
	evidenceSource string,
) error {
	w.retractCalls = append(w.retractCalls, deployableUnitEdgeWriterCall{
		domain:         domain,
		rows:           rows,
		evidenceSource: evidenceSource,
	})
	return nil
}

func (w *recordingDeployableUnitEdgeWriter) WriteEdges(
	_ context.Context,
	domain string,
	rows []sharedintent.Row,
	evidenceSource string,
) (sharedintent.WriteReport, error) {
	w.writeCalls = append(w.writeCalls, deployableUnitEdgeWriterCall{
		domain:         domain,
		rows:           rows,
		evidenceSource: evidenceSource,
	})
	return sharedintent.WriteReport{}, nil
}

type stubSupplyChainImpactFactLoader struct{}

func (*stubSupplyChainImpactFactLoader) ListFacts(
	context.Context,
	string,
	string,
) ([]facts.Envelope, error) {
	return nil, nil
}

func (*stubSupplyChainImpactFactLoader) ListFactsByKind(
	context.Context,
	string,
	string,
	[]string,
) ([]facts.Envelope, error) {
	return nil, nil
}

type recordingSupplyChainImpactWriter struct{}

func (*recordingSupplyChainImpactWriter) WriteSupplyChainImpactFindings(
	context.Context,
	supplychaincore.SupplyChainImpactWrite,
) (supplychaincore.SupplyChainImpactWriteResult, error) {
	return supplychaincore.SupplyChainImpactWriteResult{}, nil
}

type registrationFanOut struct{ finds int }

func (p *registrationFanOut) FindHolderScopes(context.Context, string, []string) ([]string, error) {
	p.finds++
	return nil, nil
}

func (p *registrationFanOut) ReopenHolderDetailed(context.Context, string, supplychaincore.FanOutOrigin) (supplychaincore.FanOutReopen, error) {
	return supplychaincore.FanOutReopen{Outcome: supplychaincore.FanOutPendingNoop}, nil
}

func (p *registrationFanOut) FindQueuedHolderScopes(context.Context, []string, []string) ([]string, error) {
	return nil, nil
}

func (p *registrationFanOut) FindInFlightNonMarkerScopes(context.Context, string) ([]string, error) {
	return nil, nil
}

func (p *registrationFanOut) FindInFlightNonMarkerClaims(context.Context, string) ([]supplychaincore.InFlightClaim, error) {
	return nil, nil
}

func (p *registrationFanOut) SnapshotInFlightNonMarkerClaims(context.Context, string) ([]supplychaincore.InFlightClaim, error) {
	return nil, nil
}

func (p *registrationFanOut) FindPackageHolderCandidates(context.Context, string, supplychaincore.PackageHolderQuery) ([]supplychaincore.PackageHolderCandidate, error) {
	return nil, nil
}

func (p *registrationFanOut) FindRepositoryFindingHolders(context.Context, string, []string) ([]string, error) {
	return nil, nil
}

func (p *registrationFanOut) OwedRecorder(reducercontract.Intent) supplychaincore.FanOutOwedRecorder {
	return nil
}

func (p *registrationFanOut) UpdateFanOutState(context.Context, reducercontract.Intent, supplychaincore.FanOutState) error {
	return nil
}

func (p *registrationFanOut) ClearReplayFlagIfStampSeen(context.Context, reducercontract.Intent, map[string]any, bool) (bool, error) {
	return false, nil
}

func truncateRowsForLimit(rows []sharedintent.Row, limit int) []sharedintent.Row {
	filtered := append([]sharedintent.Row(nil), rows...)
	sort.SliceStable(filtered, func(i, j int) bool {
		if !filtered[i].CreatedAt.Equal(filtered[j].CreatedAt) {
			return filtered[i].CreatedAt.Before(filtered[j].CreatedAt)
		}
		return filtered[i].IntentID < filtered[j].IntentID
	})
	if limit > 0 && len(filtered) > limit {
		filtered = filtered[:limit]
	}
	return filtered
}

type deployableUnitEdgeWriterCall struct {
	domain         string
	rows           []sharedintent.Row
	evidenceSource string
}
