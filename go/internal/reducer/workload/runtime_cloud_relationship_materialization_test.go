// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workload

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"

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
		Domain:       reducercontract.DomainWorkloadCloudRelationshipMaterialization,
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
	if result.Status != reducercontract.ResultStatusSucceeded {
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
	if !reducercontract.IsRetryable(err) {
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

type simAppliedWorkload struct {
	workloadID string
	configEnv  string
}

type simWorkloadDef struct {
	id             string
	name           string
	kind           string
	classification string
	repoID         string
}

type simMaterializedInstance struct {
	id                 string
	workloadID         string
	environment        string
	evidenceSource     string
	scopeID            string
	generationID       string
	provenanceScopeIDs []string
	otherRuntimeEdges  int
}

type simUsesEdgeKey struct {
	instanceID string
	cloudUID   string
}

type simUsesEdge struct {
	instanceID     string
	cloudUID       string
	scopeID        string
	generationID   string
	evidenceSource string
	resolutionMode string
	environment    string
}

// simWorkloadCloudProvenanceGraph models Neo4j node/edge state for end-to-end
// handler tests, implementing workloadinstance.GraphQueryRunner,
// workloadinstance.CypherExecutor, and WorkloadCloudRelationshipEdgeWriter.
type simWorkloadCloudProvenanceGraph struct {
	mu                    sync.Mutex
	workloads             map[string]simWorkloadDef
	cloudResources        map[string]struct{}
	runsImageBuiltFrom    map[string][]string
	lambdaImageBuiltFrom  map[string][]string
	appliedStateWorkloads map[string][]simAppliedWorkload
	instances             map[string]*simMaterializedInstance
	instanceOf            map[string]string
	usesEdges             map[simUsesEdgeKey]simUsesEdge
}

func newSimWorkloadCloudProvenanceGraph() *simWorkloadCloudProvenanceGraph {
	return &simWorkloadCloudProvenanceGraph{
		workloads:             make(map[string]simWorkloadDef),
		cloudResources:        make(map[string]struct{}),
		runsImageBuiltFrom:    make(map[string][]string),
		lambdaImageBuiltFrom:  make(map[string][]string),
		appliedStateWorkloads: make(map[string][]simAppliedWorkload),
		instances:             make(map[string]*simMaterializedInstance),
		instanceOf:            make(map[string]string),
		usesEdges:             make(map[simUsesEdgeKey]simUsesEdge),
	}
}

func (g *simWorkloadCloudProvenanceGraph) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	switch {
	case strings.Contains(cypher, "-[:RUNS_IMAGE]->"):
		return g.runImageProvenanceQuery(params, g.runsImageBuiltFrom), nil
	case strings.Contains(cypher, "-[:AWS_lambda_function_uses_image]->"):
		return g.runImageProvenanceQuery(params, g.lambdaImageBuiltFrom), nil
	case strings.Contains(cypher, "MATCHES_STATE"):
		targets, _ := params["targets"].([]map[string]any)
		var rows []map[string]any
		for _, target := range targets {
			cloudUID, _ := target["cloud_uid"].(string)
			for _, aw := range g.appliedStateWorkloads[cloudUID] {
				w, ok := g.workloads[aw.workloadID]
				if !ok {
					continue
				}
				rows = append(rows, map[string]any{
					"target_cloud_uid":       cloudUID,
					"res_workload_id":        w.id,
					"res_workload_name":      w.name,
					"res_workload_kind":      w.kind,
					"res_classification":     w.classification,
					"res_repo_id":            w.repoID,
					"res_config_environment": aw.configEnv,
				})
			}
		}
		return rows, nil
	case strings.Contains(cypher, "UNWIND $workload_ids AS wid"):
		wids, _ := params["workload_ids"].([]string)
		var rows []map[string]any
		for _, wid := range wids {
			for instID, targetWID := range g.instanceOf {
				if targetWID != wid {
					continue
				}
				inst, ok := g.instances[instID]
				if !ok {
					continue
				}
				rows = append(rows, map[string]any{
					"res_workload_id":     wid,
					"res_environment":     inst.environment,
					"res_evidence_source": inst.evidenceSource,
				})
			}
		}
		return rows, nil
	case strings.Contains(cypher, "UNWIND $anchors AS anchor"):
		anchors, _ := params["anchors"].([]any)
		var rows []map[string]any
		for _, raw := range anchors {
			anchor, _ := raw.(map[string]any)
			wid, _ := anchor["workload_id"].(string)
			env, _ := anchor["environment"].(string)
			for instID, targetWID := range g.instanceOf {
				if targetWID != wid {
					continue
				}
				if inst, ok := g.instances[instID]; ok && inst.environment == env {
					rows = append(rows, map[string]any{
						"ready_workload_id": wid,
						"ready_environment": env,
					})
					break
				}
			}
		}
		return rows, nil
	case strings.Contains(cypher, "MATCH (i:WorkloadInstance {evidence_source: $instance_evidence_source})") &&
		strings.Contains(cypher, "MATCH (i)-[r:USES]->(:CloudResource)"):
		scopeIDs, _ := params["scope_ids"].([]string)
		usesSrc, _ := params["uses_evidence_source"].(string)
		instSrc, _ := params["instance_evidence_source"].(string)
		seen := make(map[string]struct{})
		var rows []map[string]any
		for _, edge := range g.usesEdges {
			if !slices.Contains(scopeIDs, edge.scopeID) || edge.evidenceSource != usesSrc {
				continue
			}
			inst, ok := g.instances[edge.instanceID]
			if !ok || inst.evidenceSource != instSrc {
				continue
			}
			if _, dup := seen[inst.id]; dup {
				continue
			}
			seen[inst.id] = struct{}{}
			rows = append(rows, map[string]any{"res_instance_id": inst.id})
		}
		return rows, nil
	default:
		return nil, nil
	}
}

func (g *simWorkloadCloudProvenanceGraph) runImageProvenanceQuery(
	params map[string]any,
	byImageAnchor map[string][]string,
) []map[string]any {
	targets, _ := params["targets"].([]map[string]any)
	var rows []map[string]any
	for _, target := range targets {
		cloudUID, _ := target["cloud_uid"].(string)
		imageUID, _ := target["image_uid"].(string)
		for _, wid := range byImageAnchor[imageUID] {
			w, ok := g.workloads[wid]
			if !ok {
				continue
			}
			rows = append(rows, map[string]any{
				"target_cloud_uid":   cloudUID,
				"res_workload_id":    w.id,
				"res_workload_name":  w.name,
				"res_workload_kind":  w.kind,
				"res_classification": w.classification,
				"res_repo_id":        w.repoID,
			})
		}
	}
	return rows
}

func (g *simWorkloadCloudProvenanceGraph) Execute(_ context.Context, stmt contractwrite.Statement) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	switch {
	case strings.Contains(stmt.Cypher, "MERGE (i:WorkloadInstance {id: row.instance_id})"):
		rows, _ := stmt.Parameters["rows"].([]map[string]any)
		for _, row := range rows {
			id, _ := row["instance_id"].(string)
			scopeID, _ := row["scope_id"].(string)
			evSrc, _ := row["evidence_source"].(string)
			inst, exists := g.instances[id]
			if !exists {
				g.instances[id] = &simMaterializedInstance{
					id:                 id,
					workloadID:         anyToString(row["workload_id"]),
					environment:        anyToString(row["environment"]),
					evidenceSource:     evSrc,
					scopeID:            scopeID,
					generationID:       anyToString(row["generation_id"]),
					provenanceScopeIDs: []string{scopeID},
				}
				continue
			}
			if inst.evidenceSource == evSrc {
				if len(inst.provenanceScopeIDs) == 0 && inst.scopeID != "" {
					inst.provenanceScopeIDs = []string{inst.scopeID}
				}
				if !slices.Contains(inst.provenanceScopeIDs, scopeID) {
					inst.provenanceScopeIDs = append(inst.provenanceScopeIDs, scopeID)
				}
			}
		}
	case strings.Contains(stmt.Cypher, "MERGE (i)-[rel:INSTANCE_OF]->(w)"):
		rows, _ := stmt.Parameters["rows"].([]map[string]any)
		for _, row := range rows {
			id := anyToString(row["instance_id"])
			wid := anyToString(row["workload_id"])
			evSrc := anyToString(row["evidence_source"])
			inst, ok := g.instances[id]
			if !ok || inst.evidenceSource != evSrc {
				continue
			}
			if _, wok := g.workloads[wid]; !wok {
				continue
			}
			g.instanceOf[id] = wid
		}
	case strings.Contains(stmt.Cypher, "DETACH DELETE i"):
		scopeIDs, _ := stmt.Parameters["scope_ids"].([]string)
		instanceIDs, _ := stmt.Parameters["instance_ids"].([]string)
		evSrc, _ := stmt.Parameters["evidence_source"].(string)
		for _, id := range instanceIDs {
			inst, ok := g.instances[id]
			if !ok || inst.evidenceSource != evSrc {
				continue
			}
			if len(inst.provenanceScopeIDs) == 0 && inst.scopeID != "" {
				inst.provenanceScopeIDs = []string{inst.scopeID}
			}
			kept := make([]string, 0, len(inst.provenanceScopeIDs))
			for _, s := range inst.provenanceScopeIDs {
				if !slices.Contains(scopeIDs, s) {
					kept = append(kept, s)
				}
			}
			inst.provenanceScopeIDs = kept
			if len(inst.provenanceScopeIDs) == 0 && g.countUsesForInstanceLocked(id) == 0 && inst.otherRuntimeEdges == 0 {
				delete(g.instances, id)
				delete(g.instanceOf, id)
				for key := range g.usesEdges {
					if key.instanceID == id {
						delete(g.usesEdges, key)
					}
				}
			}
		}
	}
	return nil
}

func (g *simWorkloadCloudProvenanceGraph) countUsesForInstanceLocked(instanceID string) int {
	count := 0
	for key := range g.usesEdges {
		if key.instanceID == instanceID {
			count++
		}
	}
	return count
}

func (g *simWorkloadCloudProvenanceGraph) WriteWorkloadCloudRelationshipEdges(
	_ context.Context,
	rows []map[string]any,
	scopeID string,
	generationID string,
	evidenceSource string,
) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	for _, row := range rows {
		cloudUID := anyToString(row["cloud_resource_uid"])
		if _, ok := g.cloudResources[cloudUID]; !ok {
			continue
		}
		wid := anyToString(row["workload_id"])
		env := anyToString(row["environment"])
		for instID, targetWID := range g.instanceOf {
			if targetWID != wid {
				continue
			}
			inst, ok := g.instances[instID]
			if !ok || inst.environment != env {
				continue
			}
			g.usesEdges[simUsesEdgeKey{instanceID: instID, cloudUID: cloudUID}] = simUsesEdge{
				instanceID:     instID,
				cloudUID:       cloudUID,
				scopeID:        scopeID,
				generationID:   generationID,
				evidenceSource: evidenceSource,
				resolutionMode: anyToString(row["resolution_mode"]),
				environment:    env,
			}
		}
	}
	return nil
}

func (g *simWorkloadCloudProvenanceGraph) RetractWorkloadCloudRelationshipEdges(
	_ context.Context,
	scopeIDs []string,
	_ string,
	evidenceSource string,
) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	for key, edge := range g.usesEdges {
		if slices.Contains(scopeIDs, edge.scopeID) && edge.evidenceSource == evidenceSource {
			delete(g.usesEdges, key)
		}
	}
	return nil
}

func (g *simWorkloadCloudProvenanceGraph) snapshotCounts(instanceID string) (hasInstance bool, inst *simMaterializedInstance, hasInstanceOf bool, usesByScope map[string]int) {
	g.mu.Lock()
	defer g.mu.Unlock()

	raw, ok := g.instances[instanceID]
	if ok {
		copied := *raw
		copied.provenanceScopeIDs = append([]string(nil), raw.provenanceScopeIDs...)
		inst = &copied
	}
	_, hasInstanceOf = g.instanceOf[instanceID]
	usesByScope = make(map[string]int)
	for _, edge := range g.usesEdges {
		if edge.instanceID == instanceID {
			usesByScope[edge.scopeID]++
		}
	}
	return ok, inst, hasInstanceOf, usesByScope
}

type scopeGenerationFactLoader struct {
	byScopeGen map[string][]facts.Envelope
}

func (l *scopeGenerationFactLoader) ListFacts(
	_ context.Context,
	scopeID, generationID string,
) ([]facts.Envelope, error) {
	return append([]facts.Envelope(nil), l.byScopeGen[scopeID+"\x00"+generationID]...), nil
}

func TestWorkloadCloudProvenanceEndToEndGen2MultiScopeGCAndWorkloadsOwnership(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	sim := newSimWorkloadCloudProvenanceGraph()

	const (
		scopeA = "aws:111122223333:us-east-1:ecs"
		scopeB = "aws:111122223333:us-east-1:lambda"
		scopeC = "aws:111122223333:us-east-1:lambda-owned"
		scopeD = "aws:111122223333:us-east-1:ecs-binding"
		scopeE = "aws:111122223333:us-east-1:finalization-owned"
	)

	apiWorkload := simWorkloadDef{
		id: "workload:repo-app:api", name: "api", kind: "service", classification: "service", repoID: "repo-app",
	}
	jobWorkload := simWorkloadDef{
		id: "workload:repo-worker:job", name: "job", kind: "service", classification: "service", repoID: "repo-worker",
	}
	checkoutWorkload := simWorkloadDef{
		id: "workload:repo-ecs:checkout", name: "checkout", kind: "service", classification: "service", repoID: "repo-ecs",
	}
	billingWorkload := simWorkloadDef{
		id: "workload:repo-billing:billing", name: "billing", kind: "service", classification: "service", repoID: "repo-billing",
	}
	sim.workloads[apiWorkload.id] = apiWorkload
	sim.workloads[jobWorkload.id] = jobWorkload
	sim.workloads[checkoutWorkload.id] = checkoutWorkload
	sim.workloads[billingWorkload.id] = billingWorkload

	svcUID := ecsBindingCloudUID("api")
	taskUID := cloudjoin.CloudResourceUID(ecsBindingTestAccount, "us-east-1", "aws_ecs_task",
		"arn:aws:ecs:us-east-1:"+ecsBindingTestAccount+":task/prod/task-api")
	fnB := "arn:aws:lambda:us-east-1:" + ecsBindingTestAccount + ":function:api-worker"
	fnBUID := cloudjoin.CloudResourceUID(ecsBindingTestAccount, "us-east-1", "aws_lambda_function", fnB)
	fnC := "arn:aws:lambda:us-east-1:" + ecsBindingTestAccount + ":function:job-runner"
	fnCUID := cloudjoin.CloudResourceUID(ecsBindingTestAccount, "us-east-1", "aws_lambda_function", fnC)
	checkoutSvcUID := ecsBindingCloudUID("checkout")
	checkoutTaskUID := cloudjoin.CloudResourceUID(ecsBindingTestAccount, "us-east-1", "aws_ecs_task",
		"arn:aws:ecs:us-east-1:"+ecsBindingTestAccount+":task/prod/task-checkout")
	fnE := "arn:aws:lambda:us-east-1:" + ecsBindingTestAccount + ":function:billing-runner"
	fnEUID := cloudjoin.CloudResourceUID(ecsBindingTestAccount, "us-east-1", "aws_lambda_function", fnE)

	for _, uid := range []string{svcUID, taskUID, fnBUID, fnCUID, checkoutSvcUID, checkoutTaskUID, fnEUID} {
		sim.cloudResources[uid] = struct{}{}
	}
	sim.runsImageBuiltFrom[taskUID] = []string{apiWorkload.id}
	sim.lambdaImageBuiltFrom[fnBUID] = []string{apiWorkload.id}
	sim.lambdaImageBuiltFrom[fnCUID] = []string{jobWorkload.id}
	sim.runsImageBuiltFrom[checkoutTaskUID] = []string{checkoutWorkload.id}
	sim.lambdaImageBuiltFrom[fnEUID] = []string{billingWorkload.id}

	// Pre-seed a reducer/workloads-owned WorkloadInstance and a
	// finalization/workloads-owned WorkloadInstance that must never be
	// overwritten or deleted across provenance writes and retracts.
	workloadsOwnedID := "workload-instance:repo-worker:job:prod"
	sim.instances[workloadsOwnedID] = &simMaterializedInstance{
		id:             workloadsOwnedID,
		workloadID:     jobWorkload.id,
		environment:    "prod",
		evidenceSource: "reducer/workloads",
		scopeID:        "repo-worker",
		generationID:   "repo-gen-1",
	}
	sim.instanceOf[workloadsOwnedID] = jobWorkload.id

	finalizationOwnedID := "workload-instance:repo-billing:billing:prod"
	sim.instances[finalizationOwnedID] = &simMaterializedInstance{
		id:             finalizationOwnedID,
		workloadID:     billingWorkload.id,
		environment:    "prod",
		evidenceSource: EvidenceSourceWorkloads,
		scopeID:        "repo-billing",
		generationID:   "repo-gen-1",
	}
	sim.instanceOf[finalizationOwnedID] = billingWorkload.id

	scopeAFacts := []facts.Envelope{
		ecsBindingServiceEnvelope("fact-svc-api", "api", "prod", map[string]any{
			"tags": map[string]string{"Environment": "prod"},
		}),
		ecsBindingTaskEnvelope("fact-task-api", "api", "prod", []string{
			"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		}),
	}
	scopeAFactsNoEnv := []facts.Envelope{
		ecsBindingServiceEnvelope("fact-svc-api-noenv", "api", "prod", nil),
		ecsBindingTaskEnvelope("fact-task-api", "api", "prod", []string{
			"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		}),
	}
	scopeBFacts := []facts.Envelope{
		workloadCloudAWSResourceEnvelope("fact-fn-b", map[string]any{
			"account_id":    ecsBindingTestAccount,
			"region":        "us-east-1",
			"resource_type": "aws_lambda_function",
			"resource_id":   fnB,
			"arn":           fnB,
			"tags":          map[string]string{"env": "prod"},
		}),
	}
	scopeCFacts := []facts.Envelope{
		workloadCloudAWSResourceEnvelope("fact-fn-c", map[string]any{
			"account_id":    ecsBindingTestAccount,
			"region":        "us-east-1",
			"resource_type": "aws_lambda_function",
			"resource_id":   fnC,
			"arn":           fnC,
			"tags":          map[string]string{"Environment": "prod"},
		}),
	}
	scopeDFacts := []facts.Envelope{
		ecsBindingServiceEnvelope("fact-svc-checkout", "checkout", "prod", map[string]any{
			"tags": map[string]string{"Environment": "prod"},
		}),
		ecsBindingTaskEnvelope("fact-task-checkout", "checkout", "prod", []string{
			"sha256:dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd",
		}),
	}
	// Untagged Lambda falling back to sole non-provenance WorkloadInstance env.
	scopeEFacts := []facts.Envelope{
		workloadCloudAWSResourceEnvelope("fact-fn-e", map[string]any{
			"account_id":    ecsBindingTestAccount,
			"region":        "us-east-1",
			"resource_type": "aws_lambda_function",
			"resource_id":   fnE,
			"arn":           fnE,
		}),
	}

	loader := &scopeGenerationFactLoader{
		byScopeGen: map[string][]facts.Envelope{
			scopeA + "\x00gen-a1": scopeAFacts,
			scopeA + "\x00gen-a2": scopeAFacts,
			scopeA + "\x00gen-a3": nil,
			scopeA + "\x00gen-a4": scopeAFacts,
			scopeA + "\x00gen-a5": scopeAFactsNoEnv,
			scopeB + "\x00gen-b1": scopeBFacts,
			scopeB + "\x00gen-b2": scopeBFacts,
			scopeB + "\x00gen-b3": nil,
			scopeC + "\x00gen-c1": scopeCFacts,
			scopeC + "\x00gen-c2": scopeCFacts,
			scopeC + "\x00gen-c3": nil,
			scopeD + "\x00gen-d1": scopeDFacts,
			scopeD + "\x00gen-d2": scopeDFacts,
			scopeE + "\x00gen-e1": scopeEFacts,
			scopeE + "\x00gen-e2": nil,
		},
	}

	instWriter := workloadinstance.CypherProvenanceInstanceWriter{Executor: sim, Graph: sim}
	var _ workloadinstance.ProvenanceInstanceRetractCandidateLookup = instWriter

	var priorMu sync.Mutex
	priorGens := map[string]bool{}
	handler := WorkloadCloudRelationshipMaterializationHandler{
		FactLoader:                loader,
		EdgeWriter:                sim,
		ReadinessLookup:           readyLookup(true, true),
		WorkloadInstanceExistence: workloadinstance.GraphExistenceLookup{Graph: sim},
		PriorGenerationCheck: func(_ context.Context, scopeID, _ string) (bool, error) {
			priorMu.Lock()
			defer priorMu.Unlock()
			return priorGens[scopeID], nil
		},
		ProvenanceWorkloads:      workloadinstance.GraphProvenanceWorkloadLookup{Graph: sim},
		ProvenanceInstanceWriter: instWriter,
	}

	runIntent := func(t *testing.T, h WorkloadCloudRelationshipMaterializationHandler, scopeID, genID string) reducercontract.Result {
		t.Helper()
		res, err := h.Handle(ctx, reducercontract.Intent{
			IntentID:     "intent-" + scopeID + "-" + genID,
			ScopeID:      scopeID,
			GenerationID: genID,
			Domain:       reducercontract.DomainWorkloadCloudRelationshipMaterialization,
			EntityKeys:   []string{"aws_resource_materialization:" + scopeID},
			EnqueuedAt:   time.Now(),
			AvailableAt:  time.Now(),
		})
		if err != nil {
			t.Fatalf("Handle(%s, %s) error = %v", scopeID, genID, err)
		}
		if res.Status != reducercontract.ResultStatusSucceeded {
			t.Fatalf("Handle(%s, %s) status = %q, want succeeded", scopeID, genID, res.Status)
		}
		priorMu.Lock()
		priorGens[scopeID] = true
		priorMu.Unlock()
		return res
	}

	sharedID := "workload-instance:repo-app:api:prod"

	t.Run("gen2_rescan_multi_scope_and_orphan_gc", func(t *testing.T) {
		// (a) Gen-1 -> Gen-2 rescan of scopeA preserves WorkloadInstance, INSTANCE_OF, and USES edge.
		resA1 := runIntent(t, handler, scopeA, "gen-a1")
		if resA1.CanonicalWrites != 1 {
			t.Fatalf("scopeA gen-1 CanonicalWrites = %d, want 1", resA1.CanonicalWrites)
		}
		resA2 := runIntent(t, handler, scopeA, "gen-a2")
		if resA2.CanonicalWrites != 1 {
			t.Fatalf("scopeA gen-2 CanonicalWrites = %d, want 1", resA2.CanonicalWrites)
		}
		hasInst, inst, hasIO, uses := sim.snapshotCounts(sharedID)
		if !hasInst || !hasIO || uses[scopeA] != 1 {
			t.Fatalf("after scopeA gen-2: hasInst=%v hasIO=%v uses=%v, want instance=true instanceOf=true scopeA=1",
				hasInst, hasIO, uses)
		}
		if !slices.Equal(inst.provenanceScopeIDs, []string{scopeA}) {
			t.Fatalf("after scopeA gen-2: provenance_scope_ids = %v, want [%s]", inst.provenanceScopeIDs, scopeA)
		}

		// (b) Multi-scope scopeA -> scopeB -> scopeA retract -> scopeB rescan keeps I alive with provenance_scope_ids=[scopeB].
		resB1 := runIntent(t, handler, scopeB, "gen-b1")
		if resB1.CanonicalWrites != 1 {
			t.Fatalf("scopeB gen-1 CanonicalWrites = %d, want 1", resB1.CanonicalWrites)
		}
		hasInst, inst, hasIO, uses = sim.snapshotCounts(sharedID)
		sort.Strings(inst.provenanceScopeIDs)
		if !hasInst || !hasIO || uses[scopeA] != 1 || uses[scopeB] != 1 {
			t.Fatalf("after scopeB gen-1: hasInst=%v hasIO=%v uses=%v", hasInst, hasIO, uses)
		}
		if !slices.Equal(inst.provenanceScopeIDs, []string{scopeA, scopeB}) {
			t.Fatalf("after scopeB gen-1: provenance_scope_ids = %v, want [%s %s]", inst.provenanceScopeIDs, scopeA, scopeB)
		}

		// scopeA retracts via empty gen-a3 -> I survives with scopeB intact.
		runIntent(t, handler, scopeA, "gen-a3")
		hasInst, inst, hasIO, uses = sim.snapshotCounts(sharedID)
		if !hasInst || !hasIO || uses[scopeA] != 0 || uses[scopeB] != 1 {
			t.Fatalf("after scopeA retract: hasInst=%v hasIO=%v uses=%v", hasInst, hasIO, uses)
		}
		if !slices.Equal(inst.provenanceScopeIDs, []string{scopeB}) {
			t.Fatalf("after scopeA retract: provenance_scope_ids = %v, want [%s]", inst.provenanceScopeIDs, scopeB)
		}

		// scopeB rescans (gen-b2) -> I survives with provenance_scope_ids=[scopeB] and scopeB USES edge intact.
		resB2 := runIntent(t, handler, scopeB, "gen-b2")
		if resB2.CanonicalWrites != 1 {
			t.Fatalf("scopeB gen-2 CanonicalWrites = %d, want 1", resB2.CanonicalWrites)
		}
		hasInst, inst, hasIO, uses = sim.snapshotCounts(sharedID)
		if !hasInst || !hasIO || uses[scopeB] != 1 {
			t.Fatalf("after scopeB gen-2: hasInst=%v hasIO=%v uses=%v", hasInst, hasIO, uses)
		}
		if !slices.Equal(inst.provenanceScopeIDs, []string{scopeB}) {
			t.Fatalf("after scopeB gen-2: provenance_scope_ids = %v, want [%s]", inst.provenanceScopeIDs, scopeB)
		}

		// (c) scopeB empty rescan (both scopes retracted) garbage-collects I.
		runIntent(t, handler, scopeB, "gen-b3")
		hasInst, _, hasIO, uses = sim.snapshotCounts(sharedID)
		if hasInst || hasIO || len(uses) != 0 {
			t.Fatalf("after scopeB empty rescan: hasInst=%v hasIO=%v uses=%v, want all deleted", hasInst, hasIO, uses)
		}

		// Removing environment evidence on Gen-2 must not self-bootstrap from Gen-1's provenance node.
		runIntent(t, handler, scopeA, "gen-a4")
		resA5 := runIntent(t, handler, scopeA, "gen-a5")
		if resA5.CanonicalWrites != 0 {
			t.Fatalf("scopeA gen-a5 without env tag CanonicalWrites = %d, want 0 (fail-closed)", resA5.CanonicalWrites)
		}
		hasInst, _, hasIO, uses = sim.snapshotCounts(sharedID)
		if hasInst || hasIO || len(uses) != 0 {
			t.Fatalf("after removing env tag in scopeA gen-a5: hasInst=%v hasIO=%v uses=%v, want retracted", hasInst, hasIO, uses)
		}
	})

	t.Run("workloads_owned_instance_never_overwritten_or_deleted", func(t *testing.T) {
		// (d) reducer/workloads-owned WorkloadInstance is never overwritten or deleted.
		resC1 := runIntent(t, handler, scopeC, "gen-c1")
		resC2 := runIntent(t, handler, scopeC, "gen-c2")
		if resC1.CanonicalWrites != 1 || resC2.CanonicalWrites != 1 {
			t.Fatalf("scopeC writes = (%d,%d), want (1,1)", resC1.CanonicalWrites, resC2.CanonicalWrites)
		}
		hasInst, inst, hasIO, uses := sim.snapshotCounts(workloadsOwnedID)
		if !hasInst || !hasIO || uses[scopeC] != 1 || inst.evidenceSource != "reducer/workloads" || len(inst.provenanceScopeIDs) != 0 {
			t.Fatalf("workloads-owned instance mutated during active scopeC: hasInst=%v hasIO=%v uses=%v inst=%+v",
				hasInst, hasIO, uses, inst)
		}
		runIntent(t, handler, scopeC, "gen-c3")
		hasInst, inst, hasIO, uses = sim.snapshotCounts(workloadsOwnedID)
		if !hasInst || !hasIO || len(uses) != 0 || inst.evidenceSource != "reducer/workloads" {
			t.Fatalf("workloads-owned instance must survive scopeC empty retract: hasInst=%v hasIO=%v uses=%v inst=%+v",
				hasInst, hasIO, uses, inst)
		}

		// finalization/workloads-owned instance still resolves untagged resources via ExistingEnvironments
		// and is never overwritten or deleted.
		resE1 := runIntent(t, handler, scopeE, "gen-e1")
		if resE1.CanonicalWrites != 1 {
			t.Fatalf("scopeE gen-1 CanonicalWrites = %d, want 1", resE1.CanonicalWrites)
		}
		hasInst, inst, hasIO, uses = sim.snapshotCounts(finalizationOwnedID)
		if !hasInst || !hasIO || uses[scopeE] != 1 || inst.evidenceSource != EvidenceSourceWorkloads || len(inst.provenanceScopeIDs) != 0 {
			t.Fatalf("finalization-owned instance mutated during active scopeE: hasInst=%v hasIO=%v uses=%v inst=%+v",
				hasInst, hasIO, uses, inst)
		}
		runIntent(t, handler, scopeE, "gen-e2")
		hasInst, inst, hasIO, uses = sim.snapshotCounts(finalizationOwnedID)
		if !hasInst || !hasIO || len(uses) != 0 || inst.evidenceSource != EvidenceSourceWorkloads {
			t.Fatalf("finalization-owned instance must survive scopeE empty retract: hasInst=%v hasIO=%v uses=%v inst=%+v",
				hasInst, hasIO, uses, inst)
		}
	})

	t.Run("ecs_binding_existing_rows_preserves_provenance_instance", func(t *testing.T) {
		// (e) existingRowsByUID branch (ecs_binding on Gen-2 after provenance created WorkloadInstance on Gen-1)
		// must also keep provenance-owned WorkloadInstance alive.
		checkoutID := "workload-instance:repo-ecs:checkout:prod"
		runIntent(t, handler, scopeD, "gen-d1")
		ecsHandler := handler
		ecsHandler.ECSDeclarationCensus = &stubECSBindingCensus{
			result: ECSBindingCensusResult{
				Complete: true,
				Declarations: []ECSBindingDeclaration{
					ecsBindingDeclaration("repo-ecs", "main.tf", "checkout", `"checkout"`, `"arn:aws:ecs:us-east-1:`+ecsBindingTestAccount+`:cluster/prod"`, nil),
				},
			},
		}
		ecsHandler.WorkloadLookup = stubMultiWorkloadSiblingLookup{
			siblings: []WorkloadSibling{{ID: checkoutWorkload.id, Name: "checkout", RepoID: "repo-ecs"}},
		}
		resD2 := runIntent(t, ecsHandler, scopeD, "gen-d2")
		if resD2.CanonicalWrites != 1 {
			t.Fatalf("scopeD gen-2 CanonicalWrites = %d, want 1", resD2.CanonicalWrites)
		}
		hasInst, inst, hasIO, uses := sim.snapshotCounts(checkoutID)
		if !hasInst || !hasIO || uses[scopeD] != 1 {
			t.Fatalf("after scopeD gen-2 existingRowsByUID: hasInst=%v hasIO=%v uses=%v inst=%+v",
				hasInst, hasIO, uses, inst)
		}
	})
}
