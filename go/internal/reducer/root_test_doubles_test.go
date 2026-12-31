// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema"
	submodulev1 "github.com/eshu-hq/eshu-sdk/factschema/submodule/v1"
	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"
	cloudruntime "github.com/eshu-hq/eshu/go/internal/correlation/drift/cloudruntime"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/facts/docs"
	awscloud "github.com/eshu-hq/eshu/go/internal/reducer/aws/cloud"
	reducercloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	payloadcore "github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
	"github.com/eshu-hq/eshu/go/internal/reducer/registry"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload"
	"github.com/eshu-hq/eshu/go/internal/relationships"
)

func strPtr(v string) *string { return &v }

func implementedDefaultDomainDefinitions(handlers registry.DefaultHandlers) []registry.DomainDefinition {
	reg, err := registry.NewDefaultRegistry(handlers)
	if err != nil {
		panic(fmt.Sprintf("NewDefaultRegistry: %v", err))
	}
	return reg.Definitions()
}

func appendSupplyChainCorrelationAdditiveDomains(base []registry.DomainDefinition, handlers registry.DefaultHandlers) []registry.DomainDefinition {
	reg, err := registry.NewDefaultRegistry(handlers)
	if err != nil {
		panic(fmt.Sprintf("NewDefaultRegistry: %v", err))
	}
	out := append([]registry.DomainDefinition(nil), base...)
	for _, def := range reg.Definitions() {
		switch def.Domain {
		case DomainSupplyChainImpact, DomainSecurityAlertReconciliation, DomainSBOMAttestationAttachment, DomainKubernetesCorrelation, DomainObservabilityCoverageCorrelation:
			out = append(out, def)
		}
	}
	return out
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

func readyLookup(ready, found bool) readiness.ReadinessLookup {
	return func(_ readiness.PhaseKey, _ readiness.Phase) (bool, bool) {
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

func (w *recordingKubernetesWorkloadNodeWriter) RetractStaleKubernetesWorkloadNodes(
	_ context.Context,
	_, _, _, _, _ string,
) error {
	return nil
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

type stubInfrastructurePlatformLookup struct {
	platforms map[string][]reducercloud.InfrastructurePlatformRow
	repoIDs   []string
	err       error
}

func (f *stubInfrastructurePlatformLookup) ListProvisionedPlatforms(
	_ context.Context,
	repoIDs []string,
) (map[string][]reducercloud.InfrastructurePlatformRow, error) {
	f.repoIDs = append([]string(nil), repoIDs...)
	if f.err != nil {
		return nil, f.err
	}
	result := make(map[string][]reducercloud.InfrastructurePlatformRow)
	for _, repoID := range repoIDs {
		result[repoID] = append([]reducercloud.InfrastructurePlatformRow(nil), f.platforms[repoID]...)
	}
	return result, nil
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
	requests []workload.WorkloadIdentityWrite
	result   workload.WorkloadIdentityWriteResult
	err      error
}

func (w *recordingWorkloadIdentityWriter) WriteWorkloadIdentity(
	_ context.Context,
	request workload.WorkloadIdentityWrite,
) (workload.WorkloadIdentityWriteResult, error) {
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
			FactKind: load.FactKindRepository,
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
	retractRows   []model.Row
	writeDomain   string
	writeRows     []model.Row
}

func (r *recordingDocumentationEdgeWriter) RetractEdges(
	_ context.Context,
	domain string,
	rows []model.Row,
	_ string,
) error {
	r.retractDomain = domain
	r.retractRows = append(r.retractRows, rows...)
	return nil
}

func (r *recordingDocumentationEdgeWriter) WriteEdges(
	_ context.Context,
	domain string,
	rows []model.Row,
	_ string,
) (model.WriteReport, error) {
	r.writeDomain = domain
	r.writeRows = append(r.writeRows, rows...)
	return model.WriteReport{}, nil
}

func rationaleDeltaEntityFacts() []facts.Envelope {
	return []facts.Envelope{
		{
			FactKind: load.FactKindRepository,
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
			FactKind: load.FactKindContentEntity,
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
	rows []model.Row
}

func (w *recordingRationaleIntentWriter) UpsertIntents(_ context.Context, rows []model.Row) error {
	w.rows = append(w.rows, rows...)
	return nil
}

type recordingSubmodulePinEdgeWriter struct {
	retractDomain string
	retractRows   []model.Row
	writeDomain   string
	writeRows     []model.Row
}

func (r *recordingSubmodulePinEdgeWriter) RetractEdges(
	_ context.Context,
	domain string,
	rows []model.Row,
	_ string,
) error {
	r.retractDomain = domain
	r.retractRows = append(r.retractRows, rows...)
	return nil
}

func (r *recordingSubmodulePinEdgeWriter) WriteEdges(
	_ context.Context,
	domain string,
	rows []model.Row,
	_ string,
) (model.WriteReport, error) {
	r.writeDomain = domain
	r.writeRows = append(r.writeRows, rows...)
	return model.WriteReport{}, nil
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
		FactKind: load.FactKindSubmodulePin,
		Payload:  payload,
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

type recordingDeployableUnitEdgeWriter struct {
	retractCalls []deployableUnitEdgeWriterCall
	writeCalls   []deployableUnitEdgeWriterCall
}

func (w *recordingDeployableUnitEdgeWriter) RetractEdges(
	_ context.Context,
	domain string,
	rows []model.Row,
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
	rows []model.Row,
	evidenceSource string,
) (model.WriteReport, error) {
	w.writeCalls = append(w.writeCalls, deployableUnitEdgeWriterCall{
		domain:         domain,
		rows:           rows,
		evidenceSource: evidenceSource,
	})
	return model.WriteReport{}, nil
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

type deployableUnitEdgeWriterCall struct {
	domain         string
	rows           []model.Row
	evidenceSource string
}
