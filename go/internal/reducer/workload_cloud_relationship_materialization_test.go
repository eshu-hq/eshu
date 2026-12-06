// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/workloadinstance"
)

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

func workloadCloudRelationshipIntent() reducercontract.Intent {
	return reducercontract.Intent{
		IntentID:     "intent-workload-cloud-1",
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
		Domain:       DomainWorkloadCloudRelationshipMaterialization,
		EntityKeys:   []string{"aws_resource_materialization:scope-1"},
		EnqueuedAt:   time.Now(),
		AvailableAt:  time.Now(),
	}
}

// stubAffectedGraph replays canned gate rows (or an error) for the
// value-flow refresh emit gate.
type stubAffectedGraph struct {
	rows []map[string]any
	err  error
}

func (s *stubAffectedGraph) Run(_ context.Context, _ string, _ map[string]any) ([]map[string]any, error) {
	return s.rows, s.err
}

func workloadCloudGateHandler(graph *stubAffectedGraph) (WorkloadCloudRelationshipMaterializationHandler, *recordingWorkloadCloudRelationshipWriter) {
	writer := &recordingWorkloadCloudRelationshipWriter{}
	return WorkloadCloudRelationshipMaterializationHandler{
		FactLoader: &stubFactLoader{envelopes: []facts.Envelope{
			awsResourceEnvelope(map[string]any{
				"account_id":    "111122223333",
				"region":        "us-east-1",
				"resource_type": "aws_iam_role",
				"resource_id":   "arn:aws:iam::111122223333:role/app",
				"environment":   "prod",
				"workload_id":   "workload:orders-api",
			}),
		}},
		EdgeWriter:           writer,
		ReadinessLookup:      readyLookup(true, true),
		PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return true, nil },
		AffectedGraph:        graph,
	}, writer
}

// TestWorkloadCloudRelationshipReportsAffectedRepos pins the #6785 emit gate:
// a productive run reports the affected-repo count for the refresh ACK.
func TestWorkloadCloudRelationshipReportsAffectedRepos(t *testing.T) {
	t.Parallel()

	handler, _ := workloadCloudGateHandler(&stubAffectedGraph{
		rows: []map[string]any{{"repo_id": "r1"}, {"repo_id": "r1"}, {"repo_id": "r2"}},
	})
	result, err := handler.Handle(context.Background(), workloadCloudRelationshipIntent())
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	if got := result.SubSignals["refresh_affected_repos"]; got != 2 {
		t.Errorf("refresh_affected_repos = %v, want 2 distinct repos", got)
	}
}

// TestWorkloadCloudRelationshipGateErrorFailsOpen pins fail-open: a gate read
// error must not suppress the refresh (a spurious solve beats silent staleness).
func TestWorkloadCloudRelationshipGateErrorFailsOpen(t *testing.T) {
	t.Parallel()

	handler, _ := workloadCloudGateHandler(&stubAffectedGraph{err: errors.New("graph down")})
	result, err := handler.Handle(context.Background(), workloadCloudRelationshipIntent())
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	if got := result.SubSignals["refresh_affected_repos"]; got != 1 {
		t.Errorf("refresh_affected_repos = %v, want 1 (fail open)", got)
	}
}

// TestWorkloadCloudRelationshipNoWritesReportsZeroAffected pins the free
// short-circuit: with no canonical writes the gate never runs.
func TestWorkloadCloudRelationshipNoWritesReportsZeroAffected(t *testing.T) {
	t.Parallel()

	graph := &stubAffectedGraph{rows: []map[string]any{{"repo_id": "r1"}}}
	handler, _ := workloadCloudGateHandler(graph)
	handler.FactLoader = &stubFactLoader{}
	result, err := handler.Handle(context.Background(), workloadCloudRelationshipIntent())
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	if result.CanonicalWrites != 0 {
		t.Fatalf("CanonicalWrites = %d, want 0", result.CanonicalWrites)
	}
	if got := result.SubSignals["refresh_affected_repos"]; got != 0 {
		t.Errorf("refresh_affected_repos = %v, want 0", got)
	}
}

func workloadCloudAWSResourceEnvelope(factID string, payload map[string]any) facts.Envelope {
	return facts.Envelope{
		FactID:        factID,
		StableFactKey: "stable-" + factID,
		FactKind:      cloud.AWSResourceFactKind,
		Payload:       payload,
		SourceRef: facts.Ref{
			SourceSystem:   "aws",
			SourceRecordID: "source-" + factID,
		},
		CollectorKind: "aws_cloud",
	}
}

func TestExtractWorkloadCloudRelationshipRowsPromotesExactWorkloadAnchor(t *testing.T) {
	t.Parallel()

	rows, tally, _, err := ExtractWorkloadCloudRelationshipRows([]facts.Envelope{
		workloadCloudAWSResourceEnvelope("fact-aws-1", map[string]any{
			"account_id":    "111122223333",
			"region":        "us-east-1",
			"resource_type": "aws_ssm_parameter",
			"resource_id":   "/config/orders-api/database-url",
			"environment":   "prod",
			"workload_id":   "workload:orders-api",
			"service_name":  "orders-api",
		}),
	})
	if err != nil {
		t.Fatalf("ExtractWorkloadCloudRelationshipRows() error = %v, want nil", err)
	}

	if got, want := len(rows), 1; got != want {
		t.Fatalf("len(rows) = %d, want %d", got, want)
	}
	if got, want := anyToString(rows[0]["workload_id"]), "workload:orders-api"; got != want {
		t.Fatalf("workload_id = %q, want %q", got, want)
	}
	if got, want := anyToString(rows[0]["relationship_type"]), "USES"; got != want {
		t.Fatalf("relationship_type = %q, want %q", got, want)
	}
	if got, want := anyToString(rows[0]["resolution_mode"]), "explicit_workload_anchor"; got != want {
		t.Fatalf("resolution_mode = %q, want %q", got, want)
	}
	if got, want := anyToString(rows[0]["environment"]), "prod"; got != want {
		t.Fatalf("environment = %q, want %q", got, want)
	}
	if got, want := anyToString(rows[0]["relationship_basis"]), "aws_resource_service_anchor"; got != want {
		t.Fatalf("relationship_basis = %q, want %q", got, want)
	}
	if got, want := anyToString(rows[0]["service_anchor_source"]), "payload.workload_id+service_name"; got != want {
		t.Fatalf("service_anchor_source = %q, want %q", got, want)
	}
	if got, want := anyToString(rows[0]["service_anchor_reason"]), "explicit_workload_and_service_anchor"; got != want {
		t.Fatalf("service_anchor_reason = %q, want %q", got, want)
	}
	if got := anyToString(rows[0]["source_fact_id"]); got == "" {
		t.Fatal("source_fact_id must be populated")
	}
	if got := anyToString(rows[0]["source_system"]); got == "" {
		t.Fatal("source_system must be populated")
	}
	if got := anyToString(rows[0]["cloud_resource_uid"]); got == "" {
		t.Fatal("cloud_resource_uid must be populated")
	}
	if got := tally.totalSkipped(); got != 0 {
		t.Fatalf("totalSkipped = %d, want 0", got)
	}
}

func TestExtractWorkloadCloudRelationshipRowsRejectsServiceOnlyAndAmbiguousAnchors(t *testing.T) {
	t.Parallel()

	rows, tally, _, err := ExtractWorkloadCloudRelationshipRows([]facts.Envelope{
		awsResourceEnvelope(map[string]any{
			"account_id":    "111122223333",
			"region":        "us-east-1",
			"resource_type": "aws_ssm_parameter",
			"resource_id":   "/config/orders-api/database-url",
			"service_name":  "orders-api",
		}),
		awsResourceEnvelope(map[string]any{
			"account_id":    "111122223333",
			"region":        "us-east-1",
			"resource_type": "aws_ssm_parameter",
			"resource_id":   "/config/shared",
			"workload_ids":  []any{"workload:orders-api", "workload:billing-api"},
		}),
		awsResourceEnvelope(map[string]any{
			"account_id":    "111122223333",
			"region":        "us-east-1",
			"resource_type": "aws_ssm_parameter",
			"resource_id":   "/config/no-env",
			"workload_id":   "workload:orders-api",
		}),
	})
	if err != nil {
		t.Fatalf("ExtractWorkloadCloudRelationshipRows() error = %v, want nil", err)
	}

	if len(rows) != 0 {
		t.Fatalf("rows = %#v, want no materialized edges for unsafe anchors", rows)
	}
	if got, want := tally.skipped[workloadCloudRelationshipSkipMissingWorkloadAnchor], 1; got != want {
		t.Fatalf("missing workload skips = %d, want %d", got, want)
	}
	if got, want := tally.skipped[workloadCloudRelationshipSkipAmbiguousAnchor], 1; got != want {
		t.Fatalf("ambiguous skips = %d, want %d", got, want)
	}
	if got, want := tally.skipped[workloadCloudRelationshipSkipMissingEnvironment], 1; got != want {
		t.Fatalf("missing environment skips = %d, want %d", got, want)
	}
}

func TestExtractWorkloadCloudRelationshipRowsKeepsEnvironmentSpecificEdges(t *testing.T) {
	t.Parallel()

	rows, tally, _, err := ExtractWorkloadCloudRelationshipRows([]facts.Envelope{
		awsResourceEnvelope(map[string]any{
			"account_id":    "111122223333",
			"region":        "us-east-1",
			"resource_type": "aws_ssm_parameter",
			"resource_id":   "/config/orders-api/database-url",
			"workload_id":   "workload:orders-api",
			"environment":   "prod",
		}),
		awsResourceEnvelope(map[string]any{
			"account_id":    "111122223333",
			"region":        "us-east-1",
			"resource_type": "aws_ssm_parameter",
			"resource_id":   "/config/orders-api/database-url",
			"workload_id":   "workload:orders-api",
			"environment":   "staging",
		}),
	})
	if err != nil {
		t.Fatalf("ExtractWorkloadCloudRelationshipRows() error = %v, want nil", err)
	}

	if got, want := len(rows), 2; got != want {
		t.Fatalf("len(rows) = %d, want %d", got, want)
	}
	if got := tally.totalSkipped(); got != 0 {
		t.Fatalf("totalSkipped = %d, want 0", got)
	}
	if got, want := anyToString(rows[0]["environment"]), "prod"; got != want {
		t.Fatalf("rows[0].environment = %q, want %q", got, want)
	}
	if got, want := anyToString(rows[1]["environment"]), "staging"; got != want {
		t.Fatalf("rows[1].environment = %q, want %q", got, want)
	}
}

// TestExtractWorkloadCloudRelationshipRowsMalformedEnvironmentQuarantines
// proves the #4631 typed-attribute-decode fix: a resource fact whose
// top-level "environment" tag is present but not a JSON string must
// dead-letter as a visible input_invalid quarantine, not silently fall
// through the missing_environment skip path as if the tag were absent —
// silently treating "environment: 7" as "no environment" would hide a real
// malformed-fact bug behind an ordinary skip tally.
func TestExtractWorkloadCloudRelationshipRowsMalformedEnvironmentQuarantines(t *testing.T) {
	t.Parallel()

	rows, tally, quarantined, err := ExtractWorkloadCloudRelationshipRows([]facts.Envelope{
		workloadCloudAWSResourceEnvelope("fact-bad-env", map[string]any{
			"account_id":    "111122223333",
			"region":        "us-east-1",
			"resource_type": "aws_ssm_parameter",
			"resource_id":   "/config/orders-api/database-url",
			"workload_id":   "workload:orders-api",
			"environment":   7,
		}),
	})
	if err != nil {
		t.Fatalf("ExtractWorkloadCloudRelationshipRows() error = %v, want nil", err)
	}
	if len(rows) != 0 {
		t.Fatalf("rows = %#v, want none for a quarantined fact", rows)
	}
	if got := tally.skipped[workloadCloudRelationshipSkipMissingEnvironment]; got != 0 {
		t.Fatalf("missing environment skips = %d, want 0 (malformed must quarantine, not skip)", got)
	}
	if len(quarantined) != 1 {
		t.Fatalf("len(quarantined) = %d, want 1 for a malformed environment value", len(quarantined))
	}
	if quarantined[0].Classification != "input_invalid" {
		t.Fatalf("quarantined[0].Classification = %q, want input_invalid", quarantined[0].Classification)
	}
}

func TestWorkloadCloudRelationshipMaterializationProjectsExactEdges(t *testing.T) {
	t.Parallel()

	writer := &recordingWorkloadCloudRelationshipWriter{}
	handler := WorkloadCloudRelationshipMaterializationHandler{
		FactLoader: &stubFactLoader{envelopes: []facts.Envelope{
			awsResourceEnvelope(map[string]any{
				"account_id":    "111122223333",
				"region":        "us-east-1",
				"resource_type": "aws_ssm_parameter",
				"resource_id":   "/config/orders-api/database-url",
				"environment":   "prod",
				"workload_id":   "workload:orders-api",
			}),
		}},
		EdgeWriter:           writer,
		ReadinessLookup:      readyLookup(true, true),
		PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return true, nil },
	}

	result, err := handler.Handle(context.Background(), workloadCloudRelationshipIntent())
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	if result.Status != ResultStatusSucceeded {
		t.Fatalf("status = %q, want succeeded", result.Status)
	}
	if result.CanonicalWrites != 1 {
		t.Fatalf("CanonicalWrites = %d, want 1", result.CanonicalWrites)
	}
	if writer.writeCalls != 1 {
		t.Fatalf("writeCalls = %d, want 1", writer.writeCalls)
	}
	if writer.writeEvidence != workloadCloudRelationshipEvidenceSource {
		t.Fatalf("write evidence = %q, want %q", writer.writeEvidence, workloadCloudRelationshipEvidenceSource)
	}
	if writer.retractCalls != 1 {
		t.Fatalf("retractCalls = %d, want 1", writer.retractCalls)
	}
}

func TestWorkloadCloudRelationshipMaterializationGatesOnReadiness(t *testing.T) {
	t.Parallel()

	writer := &recordingWorkloadCloudRelationshipWriter{}
	handler := WorkloadCloudRelationshipMaterializationHandler{
		FactLoader:      &stubFactLoader{},
		EdgeWriter:      writer,
		ReadinessLookup: readyLookup(false, false),
	}

	_, err := handler.Handle(context.Background(), workloadCloudRelationshipIntent())
	if err == nil {
		t.Fatal("expected retryable readiness error")
	}
	if !IsRetryable(err) {
		t.Fatalf("error must be retryable, got %v", err)
	}
	var classified interface{ FailureClass() string }
	if !errors.As(err, &classified) {
		t.Fatalf("error must expose failure class, got %T", err)
	}
	if got, want := classified.FailureClass(), "workload_cloud_relationship_nodes_not_ready"; got != want {
		t.Fatalf("FailureClass = %q, want %q", got, want)
	}
	if writer.writeCalls != 0 || writer.retractCalls != 0 {
		t.Fatalf("no graph writes allowed before readiness: write=%d retract=%d", writer.writeCalls, writer.retractCalls)
	}
}

type stubProvenanceWorkloadLookup struct {
	results map[string][]workloadinstance.ProvenanceCandidateWorkload
	err     error
	targets []workloadinstance.ProvenanceTarget
}

func (s *stubProvenanceWorkloadLookup) LookupProvenanceWorkloads(
	_ context.Context,
	targets []workloadinstance.ProvenanceTarget,
) (map[string][]workloadinstance.ProvenanceCandidateWorkload, error) {
	s.targets = append([]workloadinstance.ProvenanceTarget(nil), targets...)
	return s.results, s.err
}

type recordingProvenanceInstanceWriter struct {
	writeCalls      int
	writtenRows     []workloadinstance.ProvenanceInstanceRow
	writeScopeID    string
	writeEvidence   string
	retractCalls    int
	retractScopeIDs []string
	retractEvidence string
	events          *[]string
}

func (w *recordingProvenanceInstanceWriter) WriteWorkloadInstances(
	_ context.Context,
	rows []workloadinstance.ProvenanceInstanceRow,
	scopeID, _, evidenceSource string,
) error {
	w.writeCalls++
	w.writtenRows = append(w.writtenRows, rows...)
	w.writeScopeID = scopeID
	w.writeEvidence = evidenceSource
	if w.events != nil {
		*w.events = append(*w.events, "write_instances")
	}
	return nil
}

func (w *recordingProvenanceInstanceWriter) RetractWorkloadInstances(
	_ context.Context,
	scopeIDs, _ []string,
	_, evidenceSource string,
) error {
	w.retractCalls++
	w.retractScopeIDs = append(w.retractScopeIDs, scopeIDs...)
	w.retractEvidence = evidenceSource
	if w.events != nil {
		*w.events = append(*w.events, "retract_instances")
	}
	return nil
}

type orderedRelationshipWriter struct {
	*recordingWorkloadCloudRelationshipWriter
	events *[]string
}

func (w orderedRelationshipWriter) WriteWorkloadCloudRelationshipEdges(
	ctx context.Context,
	rows []map[string]any,
	scopeID, generationID, evidenceSource string,
) error {
	if w.events != nil {
		*w.events = append(*w.events, "write_edges")
	}
	return w.recordingWorkloadCloudRelationshipWriter.WriteWorkloadCloudRelationshipEdges(ctx, rows, scopeID, generationID, evidenceSource)
}

func (w orderedRelationshipWriter) RetractWorkloadCloudRelationshipEdges(
	ctx context.Context,
	scopeIDs []string,
	generationID, evidenceSource string,
) error {
	if w.events != nil {
		*w.events = append(*w.events, "retract_edges")
	}
	return w.recordingWorkloadCloudRelationshipWriter.RetractWorkloadCloudRelationshipEdges(ctx, scopeIDs, generationID, evidenceSource)
}

type emptyWorkloadExistenceLookup struct{}

func (emptyWorkloadExistenceLookup) ExistingAnchors(context.Context, []workloadinstance.Anchor) (map[workloadinstance.Anchor]struct{}, error) {
	return nil, nil
}

func TestWorkloadCloudProvenanceECSServiceWithSidecarMaterializesInstanceAndUses(t *testing.T) {
	t.Parallel()

	svcUID := ecsBindingCloudUID("api")
	var events []string
	baseEdgeWriter := &recordingWorkloadCloudRelationshipWriter{}
	edgeWriter := orderedRelationshipWriter{recordingWorkloadCloudRelationshipWriter: baseEdgeWriter, events: &events}
	instWriter := &recordingProvenanceInstanceWriter{events: &events}
	lookup := &stubProvenanceWorkloadLookup{
		results: map[string][]workloadinstance.ProvenanceCandidateWorkload{
			svcUID: {{
				WorkloadID:     "workload:repo-app:api",
				WorkloadName:   "api",
				WorkloadKind:   "service",
				Classification: "service",
				RepoID:         "repo-app",
				Source:         workloadinstance.ProvenanceSourceImageBuiltFrom,
			}},
		},
	}

	taskEnv := workloadCloudAWSResourceEnvelope("fact-task-sidecar", map[string]any{
		"account_id":    ecsBindingTestAccount,
		"region":        "us-east-1",
		"resource_type": "aws_ecs_task",
		"resource_id":   "arn:aws:ecs:us-east-1:" + ecsBindingTestAccount + ":task/prod/task-sidecar",
		"arn":           "arn:aws:ecs:us-east-1:" + ecsBindingTestAccount + ":task/prod/task-sidecar",
		"name":          "task-sidecar",
		"state":         "RUNNING",
		"attributes": map[string]any{
			"cluster_arn": ecsBindingClusterARN("prod"),
			"group":       "service:api",
			"containers": []any{
				map[string]any{
					"name":         "api",
					"image":        ecsBindingTestAccount + ".dkr.ecr.us-east-1.amazonaws.com/api:v1",
					"image_digest": "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
				},
				map[string]any{
					"name":         "envoy-sidecar",
					"image":        "public.ecr.aws/envoy/envoy:v1.30",
					"image_digest": "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
				},
			},
		},
	})

	handler := WorkloadCloudRelationshipMaterializationHandler{
		FactLoader: &stubFactLoader{envelopes: []facts.Envelope{
			ecsBindingServiceEnvelope("fact-svc-api", "api", "prod", map[string]any{
				"tags": map[string]string{"Environment": "prod"},
			}),
			taskEnv,
		}},
		EdgeWriter:                edgeWriter,
		ReadinessLookup:           readyLookup(true, true),
		WorkloadInstanceExistence: emptyWorkloadExistenceLookup{},
		PriorGenerationCheck:      func(context.Context, string, string) (bool, error) { return false, nil },
		ProvenanceWorkloads:       lookup,
		ProvenanceInstanceWriter:  instWriter,
	}

	result, err := handler.Handle(context.Background(), workloadCloudRelationshipIntent())
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if result.CanonicalWrites != 1 {
		t.Fatalf("CanonicalWrites = %d, want 1", result.CanonicalWrites)
	}
	if len(lookup.targets) != 1 || lookup.targets[0].CloudResourceUID != svcUID {
		t.Fatalf("provenance lookup targets = %+v, want [%s]", lookup.targets, svcUID)
	}
	if len(instWriter.writtenRows) != 1 {
		t.Fatalf("written instances = %+v, want 1", instWriter.writtenRows)
	}
	if instWriter.writtenRows[0].InstanceID != "workload-instance:repo-app:api:prod" {
		t.Fatalf("instance id = %q, want workload-instance:repo-app:api:prod", instWriter.writtenRows[0].InstanceID)
	}
	if instWriter.writeEvidence != workloadinstance.ProvenanceEvidenceSource {
		t.Fatalf("instance evidence = %q, want %q", instWriter.writeEvidence, workloadinstance.ProvenanceEvidenceSource)
	}
	if len(baseEdgeWriter.writtenRows) != 1 || anyToString(baseEdgeWriter.writtenRows[0]["cloud_resource_uid"]) != svcUID {
		t.Fatalf("written USES rows = %+v, want 1 targeting %s", baseEdgeWriter.writtenRows, svcUID)
	}
	// WorkloadInstance must be written BEFORE USES edges MATCH it.
	if !reflect.DeepEqual(events, []string{"write_instances", "write_edges"}) {
		t.Fatalf("write order = %v, want [write_instances write_edges]", events)
	}
}

func TestWorkloadCloudProvenanceLambdaFunctionMaterializesAndUses(t *testing.T) {
	t.Parallel()

	fnARN := "arn:aws:lambda:us-east-1:" + ecsBindingTestAccount + ":function:worker"
	fnUID := cloudjoin.CloudResourceUID(ecsBindingTestAccount, "us-east-1", "aws_lambda_function", fnARN)
	edgeWriter := &recordingWorkloadCloudRelationshipWriter{}
	instWriter := &recordingProvenanceInstanceWriter{}
	lookup := &stubProvenanceWorkloadLookup{
		results: map[string][]workloadinstance.ProvenanceCandidateWorkload{
			fnUID: {{
				WorkloadID:     "workload:repo-fn:worker",
				WorkloadName:   "worker",
				WorkloadKind:   "service",
				Classification: "service",
				RepoID:         "repo-fn",
				Source:         workloadinstance.ProvenanceSourceImageBuiltFrom,
			}},
		},
	}

	handler := WorkloadCloudRelationshipMaterializationHandler{
		FactLoader: &stubFactLoader{envelopes: []facts.Envelope{
			workloadCloudAWSResourceEnvelope("fact-fn-worker", map[string]any{
				"account_id":    ecsBindingTestAccount,
				"region":        "us-east-1",
				"resource_type": "aws_lambda_function",
				"resource_id":   fnARN,
				"arn":           fnARN,
				"tags":          map[string]string{"env": "staging"},
			}),
		}},
		EdgeWriter:                edgeWriter,
		ReadinessLookup:           readyLookup(true, true),
		WorkloadInstanceExistence: emptyWorkloadExistenceLookup{},
		PriorGenerationCheck:      func(context.Context, string, string) (bool, error) { return false, nil },
		ProvenanceWorkloads:       lookup,
		ProvenanceInstanceWriter:  instWriter,
	}

	result, err := handler.Handle(context.Background(), workloadCloudRelationshipIntent())
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if result.CanonicalWrites != 1 || len(instWriter.writtenRows) != 1 || instWriter.writtenRows[0].Environment != "staging" {
		t.Fatalf("unexpected lambda result: writes=%d instances=%+v", result.CanonicalWrites, instWriter.writtenRows)
	}
}

func TestWorkloadCloudProvenanceAppliedStateExistingInstanceSkipsDuplicateNodeWrite(t *testing.T) {
	t.Parallel()

	fnARN := "arn:aws:lambda:us-east-1:" + ecsBindingTestAccount + ":function:zipfn"
	fnUID := cloudjoin.CloudResourceUID(ecsBindingTestAccount, "us-east-1", "aws_lambda_function", fnARN)
	edgeWriter := &recordingWorkloadCloudRelationshipWriter{}
	instWriter := &recordingProvenanceInstanceWriter{}
	lookup := &stubProvenanceWorkloadLookup{
		results: map[string][]workloadinstance.ProvenanceCandidateWorkload{
			fnUID: {{
				WorkloadID:           "workload:repo-fn:zipfn",
				WorkloadName:         "zipfn",
				WorkloadKind:         "service",
				Classification:       "service",
				RepoID:               "repo-fn",
				ConfigEnvironment:    "prod",
				ExistingEnvironments: []string{"prod"},
				Source:               workloadinstance.ProvenanceSourceAppliedState,
			}},
		},
	}

	handler := WorkloadCloudRelationshipMaterializationHandler{
		FactLoader: &stubFactLoader{envelopes: []facts.Envelope{
			workloadCloudAWSResourceEnvelope("fact-fn-zip", map[string]any{
				"account_id":    ecsBindingTestAccount,
				"region":        "us-east-1",
				"resource_type": "aws_lambda_function",
				"resource_id":   fnARN,
				"arn":           fnARN,
			}),
		}},
		EdgeWriter:               edgeWriter,
		ReadinessLookup:          readyLookup(true, true),
		PriorGenerationCheck:     func(context.Context, string, string) (bool, error) { return true, nil },
		ProvenanceWorkloads:      lookup,
		ProvenanceInstanceWriter: instWriter,
	}

	result, err := handler.Handle(context.Background(), workloadCloudRelationshipIntent())
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if instWriter.writeCalls != 0 {
		t.Fatalf("writeCalls = %d, want 0 when WorkloadInstance(prod) already exists", instWriter.writeCalls)
	}
	if result.CanonicalWrites != 1 || len(edgeWriter.writtenRows) != 1 {
		t.Fatalf("writes=%d rows=%+v, want 1 USES edge", result.CanonicalWrites, edgeWriter.writtenRows)
	}
}

func TestWorkloadCloudProvenanceFailsClosedOnUncorroboratedECSAndAmbiguity(t *testing.T) {
	t.Parallel()

	uncorroboratedSvcUID := ecsBindingCloudUID("orphan")
	ambiguousFnARN := "arn:aws:lambda:us-east-1:" + ecsBindingTestAccount + ":function:ambig"
	ambiguousFnUID := cloudjoin.CloudResourceUID(ecsBindingTestAccount, "us-east-1", "aws_lambda_function", ambiguousFnARN)
	conflictFnARN := "arn:aws:lambda:us-east-1:" + ecsBindingTestAccount + ":function:conflict"
	conflictFnUID := cloudjoin.CloudResourceUID(ecsBindingTestAccount, "us-east-1", "aws_lambda_function", conflictFnARN)

	edgeWriter := &recordingWorkloadCloudRelationshipWriter{}
	instWriter := &recordingProvenanceInstanceWriter{}
	lookup := &stubProvenanceWorkloadLookup{
		results: map[string][]workloadinstance.ProvenanceCandidateWorkload{
			uncorroboratedSvcUID: {{
				WorkloadID:   "workload:repo-app:orphan",
				WorkloadName: "orphan",
				RepoID:       "repo-app",
				Source:       workloadinstance.ProvenanceSourceAppliedState,
			}},
			ambiguousFnUID: {
				{WorkloadID: "workload:repo-a:fn", WorkloadName: "fn", RepoID: "repo-a"},
				{WorkloadID: "workload:repo-b:fn", WorkloadName: "fn", RepoID: "repo-b"},
			},
			conflictFnUID: {{
				WorkloadID:        "workload:repo-c:fn",
				WorkloadName:      "fn",
				RepoID:            "repo-c",
				ConfigEnvironment: "staging",
			}},
		},
	}

	handler := WorkloadCloudRelationshipMaterializationHandler{
		FactLoader: &stubFactLoader{envelopes: []facts.Envelope{
			ecsBindingServiceEnvelope("fact-svc-orphan", "orphan", "prod", map[string]any{
				"tags": map[string]string{"Environment": "prod"},
			}),
			workloadCloudAWSResourceEnvelope("fact-fn-ambig", map[string]any{
				"account_id":    ecsBindingTestAccount,
				"region":        "us-east-1",
				"resource_type": "aws_lambda_function",
				"resource_id":   ambiguousFnARN,
				"arn":           ambiguousFnARN,
				"tags":          map[string]string{"Environment": "prod"},
			}),
			workloadCloudAWSResourceEnvelope("fact-fn-conflict", map[string]any{
				"account_id":    ecsBindingTestAccount,
				"region":        "us-east-1",
				"resource_type": "aws_lambda_function",
				"resource_id":   conflictFnARN,
				"arn":           conflictFnARN,
				"tags":          map[string]string{"Environment": "prod"},
			}),
		}},
		EdgeWriter:                edgeWriter,
		ReadinessLookup:           readyLookup(true, true),
		WorkloadInstanceExistence: emptyWorkloadExistenceLookup{},
		PriorGenerationCheck:      func(context.Context, string, string) (bool, error) { return false, nil },
		ProvenanceWorkloads:       lookup,
		ProvenanceInstanceWriter:  instWriter,
	}

	result, err := handler.Handle(context.Background(), workloadCloudRelationshipIntent())
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if result.CanonicalWrites != 0 || len(instWriter.writtenRows) != 0 || len(edgeWriter.writtenRows) != 0 {
		t.Fatalf("expected fail-closed 0 writes: canonical=%d instances=%+v edges=%+v",
			result.CanonicalWrites, instWriter.writtenRows, edgeWriter.writtenRows)
	}
	for _, target := range lookup.targets {
		if target.CloudResourceUID == uncorroboratedSvcUID {
			t.Fatalf("uncorroborated ECS service %s should not be admitted to provenance lookup", uncorroboratedSvcUID)
		}
	}
}

func TestWorkloadCloudProvenanceRetractsOnStaleOrDisappearedGeneration(t *testing.T) {
	t.Parallel()

	var events []string
	baseEdgeWriter := &recordingWorkloadCloudRelationshipWriter{}
	edgeWriter := orderedRelationshipWriter{recordingWorkloadCloudRelationshipWriter: baseEdgeWriter, events: &events}
	instWriter := &recordingProvenanceInstanceWriter{events: &events}

	handler := WorkloadCloudRelationshipMaterializationHandler{
		FactLoader:               &stubFactLoader{},
		EdgeWriter:               edgeWriter,
		ReadinessLookup:          readyLookup(true, true),
		PriorGenerationCheck:     func(context.Context, string, string) (bool, error) { return true, nil },
		ProvenanceWorkloads:      &stubProvenanceWorkloadLookup{},
		ProvenanceInstanceWriter: instWriter,
	}

	if _, err := handler.Handle(context.Background(), workloadCloudRelationshipIntent()); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if instWriter.retractCalls != 1 || instWriter.retractEvidence != workloadinstance.ProvenanceEvidenceSource {
		t.Fatalf("retractCalls=%d evidence=%q, want 1 and %q",
			instWriter.retractCalls, instWriter.retractEvidence, workloadinstance.ProvenanceEvidenceSource)
	}
	if !reflect.DeepEqual(events, []string{"retract_edges", "retract_instances"}) {
		t.Fatalf("retract order = %v, want [retract_edges retract_instances]", events)
	}
}

func TestWorkloadCloudProvenanceCrossSliceDeterminism(t *testing.T) {
	t.Parallel()

	fnA := "arn:aws:lambda:us-east-1:" + ecsBindingTestAccount + ":function:alpha"
	fnB := "arn:aws:lambda:us-east-1:" + ecsBindingTestAccount + ":function:beta"
	uidA := cloudjoin.CloudResourceUID(ecsBindingTestAccount, "us-east-1", "aws_lambda_function", fnA)
	uidB := cloudjoin.CloudResourceUID(ecsBindingTestAccount, "us-east-1", "aws_lambda_function", fnB)

	envA := workloadCloudAWSResourceEnvelope("fact-a", map[string]any{
		"account_id": ecsBindingTestAccount, "region": "us-east-1",
		"resource_type": "aws_lambda_function", "resource_id": fnA, "arn": fnA,
		"environment": "prod",
	})
	envB := workloadCloudAWSResourceEnvelope("fact-b", map[string]any{
		"account_id": ecsBindingTestAccount, "region": "us-east-1",
		"resource_type": "aws_lambda_function", "resource_id": fnB, "arn": fnB,
		"environment": "staging",
	})

	runOrder := func(envs []facts.Envelope) ([]workloadinstance.ProvenanceInstanceRow, []map[string]any) {
		edgeWriter := &recordingWorkloadCloudRelationshipWriter{}
		instWriter := &recordingProvenanceInstanceWriter{}
		lookup := &stubProvenanceWorkloadLookup{
			results: map[string][]workloadinstance.ProvenanceCandidateWorkload{
				uidA: {{WorkloadID: "workload:repo-a:alpha", WorkloadName: "alpha", RepoID: "repo-a", Source: workloadinstance.ProvenanceSourceImageBuiltFrom}},
				uidB: {{WorkloadID: "workload:repo-b:beta", WorkloadName: "beta", RepoID: "repo-b", Source: workloadinstance.ProvenanceSourceAppliedState}},
			},
		}
		handler := WorkloadCloudRelationshipMaterializationHandler{
			FactLoader:                &stubFactLoader{envelopes: envs},
			EdgeWriter:                edgeWriter,
			ReadinessLookup:           readyLookup(true, true),
			WorkloadInstanceExistence: emptyWorkloadExistenceLookup{},
			PriorGenerationCheck:      func(context.Context, string, string) (bool, error) { return true, nil },
			ProvenanceWorkloads:       lookup,
			ProvenanceInstanceWriter:  instWriter,
		}
		if _, err := handler.Handle(context.Background(), workloadCloudRelationshipIntent()); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		return instWriter.writtenRows, edgeWriter.writtenRows
	}

	inst1, edges1 := runOrder([]facts.Envelope{envA, envB})
	inst2, edges2 := runOrder([]facts.Envelope{envB, envA})
	if !reflect.DeepEqual(inst1, inst2) {
		t.Fatalf("instances differ across ordering:\n1: %+v\n2: %+v", inst1, inst2)
	}
	if !reflect.DeepEqual(edges1, edges2) {
		t.Fatalf("edges differ across ordering:\n1: %+v\n2: %+v", edges1, edges2)
	}
}
