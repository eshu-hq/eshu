// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/crossscope"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/workloadinstance"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// TestBuildReducerServiceWiresCrossScopeProducerReadiness guards the two lines
// in buildReducerService that hand the #5709 readiness floor its store and its
// logger.
//
// Nothing else notices if they go. The handler treats a nil readiness seam as
// "no floor" on purpose, so a deployment that has not adopted it keeps working
// rather than stranding every consumer -- which means deleting the wiring makes
// the floor inert in production while every unit test stays green. The floor's
// own tests run against a hand-built handler, not against this literal.
//
// So this drives the real buildReducerService, executes a
// ci_cd_run_correlation intent, and asserts the deferral actually comes out.
// The fake database answers the producer-quiescence probe with a registered
// oci_registry scope that has NOT finished publishing, which is the exact
// condition the floor exists to catch.
func TestBuildReducerServiceWiresCrossScopeProducerReadiness(t *testing.T) {
	t.Parallel()

	database := &crossScopeReadinessWiringDB{}
	logged := &bytes.Buffer{}
	logger := slog.New(slog.NewTextHandler(logged, nil))
	service, err := buildReducerService(
		context.Background(), database, stubGraphExecutor{}, stubCypherExecutor{},
		postgres.NewSharedIntentStore(database), stubCypherReader{}, stubCypherReader{},
		obligationConsumerDisabledGetenv(func(string) string { return "" }), nil, nil, logger, nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}

	_, execErr := service.Executor.Execute(context.Background(), reducercontract.Intent{
		IntentID:       "cross-scope-readiness-wiring",
		Domain:         reducer.DomainCICDRunCorrelation,
		ScopeID:        "scope-123",
		GenerationID:   "generation-456",
		SourceSystem:   "github_actions",
		CycleStartedAt: time.Now().UTC(),
		EnqueuedAt:     time.Now().UTC(),
	})
	if execErr == nil {
		t.Fatal("execution error = nil, want a readiness deferral: the floor is not wired into buildReducerService")
	}

	var classified interface{ FailureClass() string }
	if !errors.As(execErr, &classified) {
		t.Fatalf("execution error = %v, want an error carrying a failure class", execErr)
	}
	if got := classified.FailureClass(); got != crossscope.ProducerNotReadyFailureClass {
		t.Fatalf(
			"failure class = %q, want %q",
			got, crossscope.ProducerNotReadyFailureClass,
		)
	}
	if !database.probedProducerQuiescence {
		t.Fatal("the producer-quiescence probe never ran: the readiness store is not wired")
	}
	// The deferral anchors its bound on the readiness-wait ledger (#6814), so
	// the pass must read the row and record its wait even on the first defer.
	if !database.readReadinessWait {
		t.Fatal("the readiness-wait ledger was never read: the #6814 anchor is not wired")
	}
	recorded := false
	for _, exec := range database.execs {
		if strings.Contains(exec.query, "reducer_readiness_waits") {
			recorded = true
			break
		}
	}
	if !recorded {
		t.Fatal("the deferral recorded no readiness wait: the #6814 anchor is not wired")
	}

	// The logger is wired separately and fails silently on its own. Without it
	// a deferral leaves no elapsed-versus-bound signal anywhere, because this
	// failure class freezes attempt_count and the queue row therefore cannot
	// say how long the consumer has been waiting.
	for _, want := range []string{
		"cross-scope consumer deferred",
		"elapsed_since_cycle_start",
		"max_wait",
	} {
		if !strings.Contains(logged.String(), want) {
			t.Fatalf("deferral log is missing %q; got:\n%s", want, logged.String())
		}
	}
}

// TestBuildReducerServiceWiresCrossScopeProducerReadinessForSupplyChainImpact
// is the same guard for the SECOND registered cross-scope consumer.
//
// supply_chain_impact sat in the cross-scope catalog ungated for the whole life
// of the floor's first release, and nothing failed, because the handler treats a
// nil readiness seam as "no floor" by design. Deleting the two lines that hand
// this handler its store and its logger therefore makes the floor inert in
// production while every unit test stays green.
//
// So this drives the real buildReducerService, executes a supply_chain_impact
// intent, and asserts the deferral comes back out. The fake database gives the
// pass one fact carrying a repository ID -- one of the three filter dimensions
// the active-evidence query can match a producer row on, which is what arms the
// floor -- and answers the producer-quiescence probe with a registered scope
// that has NOT finished publishing.
func TestBuildReducerServiceWiresCrossScopeProducerReadinessForSupplyChainImpact(t *testing.T) {
	// Not parallel: this test executes a supply_chain_impact intent through
	// the entry gate, which reads the reject-trigger state through the
	// process-global write-stop watch. The reset below binds that watch to
	// this test's fake; running parallel with another service builder would
	// rebind it mid-test and read pg_trigger through the wrong fake.
	resetFactWriteStopWatchForTest()

	database := &supplyChainReadinessWiringDB{}
	logged := &bytes.Buffer{}
	logger := slog.New(slog.NewTextHandler(logged, nil))
	service, err := buildReducerService(
		context.Background(), database, stubGraphExecutor{}, stubCypherExecutor{},
		postgres.NewSharedIntentStore(database), stubCypherReader{}, stubCypherReader{},
		obligationConsumerDisabledGetenv(func(string) string { return "" }), nil, nil, logger, nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}

	_, execErr := service.Executor.Execute(context.Background(), reducercontract.Intent{
		IntentID:       "cross-scope-readiness-wiring-supply-chain",
		Domain:         reducer.DomainSupplyChainImpact,
		ScopeID:        "scope-123",
		GenerationID:   "generation-456",
		SourceSystem:   "osv",
		CycleStartedAt: time.Now().UTC(),
		EnqueuedAt:     time.Now().UTC(),
	})
	if execErr == nil {
		t.Fatal("execution error = nil, want a readiness deferral: the floor is not wired into the supply_chain_impact registration")
	}

	var classified interface{ FailureClass() string }
	if !errors.As(execErr, &classified) {
		t.Fatalf("execution error = %v, want an error carrying a failure class", execErr)
	}
	if got := classified.FailureClass(); got != crossscope.ProducerNotReadyFailureClass {
		t.Fatalf(
			"failure class = %q, want %q",
			got, crossscope.ProducerNotReadyFailureClass,
		)
	}
	if !database.probedProducerQuiescence {
		t.Fatal("the producer-quiescence probe never ran: the readiness store is not wired")
	}
	// #11197: the registration must hand the handler a fan-out port with the
	// supports gate, or the holder reads run against a table that may not be
	// ready with every logic test green.
	if !database.probedSupportsReadiness {
		t.Fatal("the supports-readiness probe never ran: the handler-entry gate is not wired")
	}
	// The registration must hand the handler the Postgres fencing-token issuer
	// (#7142); nothing else at this level pins that wiring.
	// #11105: the registration must hand the handler the attachment
	// readiness store; a nil port would let a pass run ahead of its own
	// retrying attachment with every logic test green.
	if !database.probedAttachmentReadiness {
		t.Fatal("the sbom attestation attachment probe never ran: the readiness store is not wired into the supply_chain_impact registration")
	}
	if !database.issuedFencingToken {
		t.Fatal("the fencing token was never issued: the issuer is not wired into the supply_chain_impact registration")
	}
	// The deferral anchors its bound on the readiness-wait ledger (#6814), so
	// the pass must read the row and record its wait even on the first defer.
	if !database.readReadinessWait {
		t.Fatal("the readiness-wait ledger was never read: the #6814 anchor is not wired")
	}
	recorded := false
	for _, exec := range database.execs {
		if strings.Contains(exec.query, "reducer_readiness_waits") {
			recorded = true
			break
		}
	}
	if !recorded {
		t.Fatal("the deferral recorded no readiness wait: the #6814 anchor is not wired")
	}

	// The logger is wired separately and fails silently on its own. Without it
	// a deferral leaves no elapsed-versus-bound signal anywhere, because this
	// failure class freezes attempt_count and the queue row therefore cannot
	// say how long the consumer has been waiting.
	for _, want := range []string{
		"cross-scope consumer deferred",
		"elapsed_since_cycle_start",
		"max_wait",
	} {
		if !strings.Contains(logged.String(), want) {
			t.Fatalf("deferral log is missing %q; got:\n%s", want, logged.String())
		}
	}
}

// crossScopeReadinessWiringDB answers the handful of queries one
// ci_cd_run_correlation pass makes, with the two answers this test turns on:
// one ci.artifact fact carrying a digest (so the pass has something to look up,
// which is what arms the floor), and a producer scope that is registered but not
// quiescent (so the floor defers).
type crossScopeReadinessWiringDB struct {
	fakeReducerDB
	probedProducerQuiescence bool
	readReadinessWait        bool
}

func (f *crossScopeReadinessWiringDB) QueryContext(
	ctx context.Context,
	query string,
	args ...any,
) (db.Rows, error) {
	// The producer-scope quiescence probe. Identified by the projector-drain
	// fence, which no other reducer query carries.
	if strings.Contains(query, "FROM fact_work_items AS projector_work") {
		f.probedProducerQuiescence = true
		return &crossScopeReadinessRows{rows: [][]any{
			{"oci_registry:ghcr.io/acme", false},
		}}, nil
	}
	// The cross-scope identity read-back resolves nothing. Combined with the
	// not-quiescent probe answer above, that is the #5709 condition: an empty
	// join whose producer has not published yet.
	if strings.Contains(query, "container_image_identity_current_support_facts_for") {
		return &crossScopeReadinessRows{}, nil
	}
	if strings.Contains(query, "FROM fact_records") {
		return &crossScopeReadinessRows{rows: [][]any{
			crossScopeReadinessArtifactFactRow("scope-123", "generation-456"),
		}}, nil
	}
	// The readiness-wait ledger read (#6814). No wait stands, so the deferral
	// anchors at the claimed row exactly as before the ledger existed.
	if strings.Contains(query, "FROM reducer_readiness_waits") {
		f.readReadinessWait = true
		return &crossScopeReadinessRows{}, nil
	}
	return f.fakeReducerDB.QueryContext(ctx, query, args...)
}

// BeginReadOnlyRepeatableRead satisfies the snapshot seam the identity
// read-back requires. The transaction routes straight back to this fake.
func (f *crossScopeReadinessWiringDB) BeginReadOnlyRepeatableRead(
	context.Context,
) (db.Transaction, error) {
	return crossScopeReadinessTx{database: f}, nil
}

// crossScopeReadinessTx is a pass-through transaction over the fake database.
type crossScopeReadinessTx struct {
	database *crossScopeReadinessWiringDB
}

func (t crossScopeReadinessTx) ExecContext(
	ctx context.Context,
	query string,
	args ...any,
) (sql.Result, error) {
	return t.database.ExecContext(ctx, query, args...)
}

func (t crossScopeReadinessTx) QueryContext(
	ctx context.Context,
	query string,
	args ...any,
) (db.Rows, error) {
	return t.database.QueryContext(ctx, query, args...)
}

func (crossScopeReadinessTx) Commit() error { return nil }

func (crossScopeReadinessTx) Rollback() error { return nil }

// crossScopeReadinessArtifactFactRow builds one fact_records row in
// listFactsQuery column order for a ci.artifact fact carrying a digest.
func crossScopeReadinessArtifactFactRow(scopeID, generationID string) []any {
	payload, err := json.Marshal(map[string]any{
		"provider":        "github_actions",
		"run_id":          "run-1",
		"run_attempt":     "1",
		"artifact_type":   "container_image",
		"artifact_digest": "sha256:" + strings.Repeat("a", 64),
	})
	if err != nil {
		panic(err)
	}
	return []any{
		"fact-artifact-1",
		scopeID,
		generationID,
		facts.CICDArtifactFactKind,
		"github_actions/run-1/1/artifact",
		"",
		"ci_cd_run",
		int64(1),
		facts.SourceConfidenceReported,
		"github_actions",
		"github_actions/run-1/1/artifact",
		"",
		"",
		time.Now().UTC(),
		false,
		payload,
	}
}

// crossScopeReadinessRows is a minimal db.Rows over pre-built values.
type crossScopeReadinessRows struct {
	rows  [][]any
	index int
}

func (r *crossScopeReadinessRows) Next() bool {
	if r.index >= len(r.rows) {
		return false
	}
	r.index++
	return true
}

func (r *crossScopeReadinessRows) Scan(dest ...any) error {
	row := r.rows[r.index-1]
	if len(dest) != len(row) {
		return errors.New("scan destination count does not match the fixture row width")
	}
	for i := range dest {
		if err := crossScopeReadinessAssign(dest[i], row[i]); err != nil {
			return err
		}
	}
	return nil
}

func (r *crossScopeReadinessRows) Err() error { return nil }

func (r *crossScopeReadinessRows) Close() error { return nil }

// crossScopeReadinessAssign copies one fixture value into one scan target.
func crossScopeReadinessAssign(dest, value any) error {
	switch target := dest.(type) {
	case *string:
		v, ok := value.(string)
		if !ok {
			return errors.New("fixture value is not a string")
		}
		*target = v
	case *bool:
		v, ok := value.(bool)
		if !ok {
			return errors.New("fixture value is not a bool")
		}
		*target = v
	case *int64:
		v, ok := value.(int64)
		if !ok {
			return errors.New("fixture value is not an int64")
		}
		*target = v
	case *int:
		v, ok := value.(int)
		if !ok {
			return errors.New("fixture value is not an int")
		}
		*target = v
	case *time.Time:
		v, ok := value.(time.Time)
		if !ok {
			return errors.New("fixture value is not a time.Time")
		}
		*target = v
	case *sql.NullTime:
		if value == nil {
			*target = sql.NullTime{}
			return nil
		}
		v, ok := value.(time.Time)
		if !ok {
			return errors.New("fixture value is not a time.Time")
		}
		*target = sql.NullTime{Time: v, Valid: true}
	case *[]byte:
		v, ok := value.([]byte)
		if !ok {
			return errors.New("fixture value is not a []byte")
		}
		*target = v
	default:
		return errors.New("unsupported scan target")
	}
	return nil
}

// TestBuildReducerCrossScopeHandlersWiresAWSAndProvenance guards the direct
// #12221 helper builders and buildReducerCrossScopeHandlers wiring in
// cross_scope_readiness_wiring.go and wiring_handlers.go.
func TestBuildReducerCrossScopeHandlersWiresAWSAndProvenance(t *testing.T) {
	t.Parallel()

	database := &fakeReducerDB{}
	if got := awsRelationshipCrossScopeTargetsFor(database); got == nil {
		t.Fatal("awsRelationshipCrossScopeTargetsFor(database) = nil, want non-nil store")
	}
	if got := ecsBindingTfstateLookupFor(nil); got != nil {
		t.Fatalf("ecsBindingTfstateLookupFor(nil) = %v, want nil", got)
	}
	if got := ecsBindingTfstateLookupFor(database); got == nil {
		t.Fatal("ecsBindingTfstateLookupFor(database) = nil, want non-nil ECSTfstateStore")
	}
	if got := provenanceWorkloadsFor(nil); got != nil {
		t.Fatalf("provenanceWorkloadsFor(nil) = %v, want nil", got)
	}
	if got := provenanceWorkloadsFor(stubCypherReader{}); got == nil {
		t.Fatal("provenanceWorkloadsFor(reader) = nil, want non-nil GraphProvenanceWorkloadLookup")
	}
	if got := provenanceInstanceWriterFor(nil, nil); got != nil {
		t.Fatalf("provenanceInstanceWriterFor(nil, nil) = %v, want nil", got)
	}
	if got := provenanceInstanceWriterFor(stubCypherExecutor{}, stubCypherReader{}); got == nil {
		t.Fatal("provenanceInstanceWriterFor(exec, reader) = nil, want non-nil CypherProvenanceInstanceWriter")
	}

	nilGraphHandlers := buildReducerCrossScopeHandlers(database, nil, nil, slog.Default())
	if nilGraphHandlers.AWSRelationshipCrossScopeTargets == nil {
		t.Fatal("AWSRelationshipCrossScopeTargets = nil even when database is present")
	}
	if nilGraphHandlers.ProvenanceWorkloads != nil {
		t.Fatalf("ProvenanceWorkloads = %v with nil graphReader, want nil", nilGraphHandlers.ProvenanceWorkloads)
	}
	if nilGraphHandlers.ProvenanceInstanceWriter != nil {
		t.Fatalf("ProvenanceInstanceWriter = %v with nil cypherExec, want nil", nilGraphHandlers.ProvenanceInstanceWriter)
	}

	wired := buildReducerCrossScopeHandlers(database, stubCypherReader{}, stubCypherExecutor{}, slog.Default())
	if wired.AWSRelationshipCrossScopeTargets == nil {
		t.Fatal("AWSRelationshipCrossScopeTargets = nil, want wired store")
	}
	if wired.ProvenanceWorkloads == nil {
		t.Fatal("ProvenanceWorkloads = nil, want wired lookup")
	}
	if wired.ProvenanceInstanceWriter == nil {
		t.Fatal("ProvenanceInstanceWriter = nil, want wired writer")
	}
}

// TestBuildReducerServiceWiresAWSRelationshipSiblingAndECSTfstate exercises
// real buildReducerService wiring for DomainAWSRelationshipMaterialization's
// cross-scope sibling target store and DomainWorkloadCloudRelationshipMaterialization's
// ECS tfstate lookup and provenance lookups/writer.
func TestBuildReducerServiceWiresAWSRelationshipSiblingAndECSTfstate(t *testing.T) {
	t.Parallel()

	database := &awsECSWiringDB{}
	ecsUID := cloudjoin.CloudResourceUID("123456789012", "us-east-1", "aws_ecs_service", "orders-service")
	reader := &recordingCypherReader{provenanceCloudUID: ecsUID}
	exec := &recordingCypherExecutor{}
	logger := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	service, err := buildReducerService(
		context.Background(), database, stubGraphExecutor{}, exec,
		postgres.NewSharedIntentStore(database), reader, reader,
		obligationConsumerDisabledGetenv(func(string) string { return "" }), nil, nil, logger, nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}

	if _, err := service.Executor.Execute(context.Background(), reducercontract.Intent{
		IntentID:       "aws-sibling-wiring-check",
		Domain:         reducer.DomainAWSRelationshipMaterialization,
		ScopeID:        "aws:123456789012:us-east-1:ec2",
		GenerationID:   "generation-456",
		EntityKeys:     []string{"aws_resource_materialization:aws:123456789012:us-east-1:ec2"},
		SourceSystem:   "aws",
		CycleStartedAt: time.Now().UTC(),
		EnqueuedAt:     time.Now().UTC(),
	}); err != nil {
		t.Fatalf("AWSRelationship Execute() error = %v", err)
	}
	if !database.queriedAWSSiblingScopes {
		t.Fatal("AWS relationship handler did not probe cross-scope siblings: AWSRelationshipCrossScopeTargets not wired in buildReducerService")
	}

	if _, err := service.Executor.Execute(context.Background(), reducercontract.Intent{
		IntentID:       "ecs-tfstate-wiring-check",
		Domain:         reducer.DomainWorkloadCloudRelationshipMaterialization,
		ScopeID:        "aws:123456789012:us-east-1:ecs",
		GenerationID:   "generation-456",
		EntityKeys:     []string{"aws_resource_materialization:aws:123456789012:us-east-1:ecs"},
		SourceSystem:   "aws",
		CycleStartedAt: time.Now().UTC(),
		EnqueuedAt:     time.Now().UTC(),
	}); err != nil {
		t.Fatalf("WorkloadCloudRelationship Execute() error = %v", err)
	}
	if !database.queriedECSTfstate {
		t.Fatal("workload cloud handler did not query terraform_state_resource: ECSBindingTfstateLookup not wired in buildReducerService")
	}
	if !reader.sawQuerySubstring("RUNS_IMAGE") || !reader.sawQuerySubstring("MATCHES_STATE") {
		t.Fatal("workload cloud handler did not execute provenance Cypher lookups: ProvenanceWorkloads not wired in buildReducerService")
	}
	if !exec.sawQuerySubstring("MERGE (i:WorkloadInstance") {
		t.Fatal("workload cloud handler did not write provenance WorkloadInstance: ProvenanceInstanceWriter not wired in buildReducerService")
	}
}

type awsECSWiringDB struct {
	fakeReducerDB
	queriedAWSSiblingScopes bool
	queriedECSTfstate       bool
}

func (f *awsECSWiringDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	if strings.Contains(query, "starts_with(scope.scope_id, 'aws:'") {
		f.queriedAWSSiblingScopes = true
		return &crossScopeReadinessRows{}, nil
	}
	if strings.Contains(query, "FROM graph_projection_phase_state") {
		return &crossScopeReadinessRows{rows: [][]any{{true}}}, nil
	}
	if strings.Contains(query, "FROM projected_source_edges") {
		return &crossScopeReadinessRows{}, nil
	}
	if strings.Contains(query, "fact.fact_kind = 'terraform_state_resource'") {
		f.queriedECSTfstate = true
		return &crossScopeReadinessRows{}, nil
	}
	if strings.Contains(query, "WITH c1 AS MATERIALIZED") || strings.Contains(query, "fact.fact_kind = 'terraform_config_resource'") {
		return &crossScopeReadinessRows{}, nil
	}
	if strings.Contains(query, "FROM fact_records") {
		scopeID := ""
		if len(args) > 0 {
			if s, ok := args[0].(string); ok {
				scopeID = s
			}
		}
		if strings.HasSuffix(scopeID, ":ec2") {
			return &crossScopeReadinessRows{rows: awsRelationshipWiringFactRows(scopeID, "generation-456")}, nil
		}
		if strings.HasSuffix(scopeID, ":ecs") {
			return &crossScopeReadinessRows{rows: awsECSWiringFactRows(scopeID, "generation-456")}, nil
		}
		return &crossScopeReadinessRows{}, nil
	}
	if strings.Contains(query, "FROM reducer_readiness_waits") {
		return &crossScopeReadinessRows{}, nil
	}
	return f.fakeReducerDB.QueryContext(ctx, query, args...)
}

func awsRelationshipWiringFactRows(scopeID, generationID string) [][]any {
	resPayload, _ := json.Marshal(map[string]any{
		"account_id":    "123456789012",
		"region":        "us-east-1",
		"resource_type": "aws_instance",
		"resource_id":   "i-0123456789abcdef0",
		"arn":           "arn:aws:ec2:us-east-1:123456789012:instance/i-0123456789abcdef0",
	})
	relPayload, _ := json.Marshal(map[string]any{
		"account_id":         "123456789012",
		"region":             "us-east-1",
		"relationship_type":  "USES_ROLE",
		"source_resource_id": "i-0123456789abcdef0",
		"source_arn":         "arn:aws:ec2:us-east-1:123456789012:instance/i-0123456789abcdef0",
		"target_resource_id": "role-app",
		"target_arn":         "arn:aws:iam::123456789012:role/app",
		"target_type":        "aws_iam_role",
	})
	now := time.Now().UTC()
	return [][]any{
		{
			"fact-res-1", scopeID, generationID, string(cloud.AWSResourceFactKind),
			"aws/123456789012/us-east-1/aws_instance/i-0123456789abcdef0", "", "aws",
			int64(1), facts.SourceConfidenceObserved, "aws", "fact-res-1", "", "", now, false, resPayload,
		},
		{
			"fact-rel-1", scopeID, generationID, string(cloud.AWSRelationshipFactKind),
			"aws/123456789012/us-east-1/uses_role/1", "", "aws",
			int64(1), facts.SourceConfidenceObserved, "aws", "fact-rel-1", "", "", now, false, relPayload,
		},
	}
}

func awsECSWiringFactRows(scopeID, generationID string) [][]any {
	clusterARN := "arn:aws:ecs:us-east-1:123456789012:cluster/prod"
	ecsPayload, _ := json.Marshal(map[string]any{
		"account_id":    "123456789012",
		"region":        "us-east-1",
		"resource_type": "aws_ecs_service",
		"resource_id":   "orders-service",
		"name":          "orders-service",
		"arn":           "arn:aws:ecs:us-east-1:123456789012:service/prod/orders-service",
		"tags":          map[string]any{"environment": "prod"},
		"attributes": map[string]any{
			"cluster_arn": clusterARN,
		},
	})
	taskPayload, _ := json.Marshal(map[string]any{
		"account_id":    "123456789012",
		"region":        "us-east-1",
		"resource_type": "aws_ecs_task",
		"resource_id":   "task-1",
		"arn":           "arn:aws:ecs:us-east-1:123456789012:task/prod/task-1",
		"state":         "RUNNING",
		"attributes": map[string]any{
			"cluster_arn": clusterARN,
			"group":       "service:orders-service",
			"containers": []map[string]any{
				{
					"name":         "orders",
					"image":        "123456789012.dkr.ecr.us-east-1.amazonaws.com/orders:v1",
					"image_digest": "sha256:" + strings.Repeat("b", 64),
				},
			},
		},
	})
	now := time.Now().UTC()
	return [][]any{
		{
			"fact-ecs-1", scopeID, generationID, string(cloud.AWSResourceFactKind),
			"aws/123456789012/us-east-1/aws_ecs_service/orders-service", "", "aws",
			int64(1), facts.SourceConfidenceObserved, "aws", "fact-ecs-1", "", "", now, false, ecsPayload,
		},
		{
			"fact-task-1", scopeID, generationID, string(cloud.AWSResourceFactKind),
			"aws/123456789012/us-east-1/aws_ecs_task/task-1", "", "aws",
			int64(1), facts.SourceConfidenceObserved, "aws", "fact-task-1", "", "", now, false, taskPayload,
		},
	}
}

type recordingCypherReader struct {
	mu                 sync.Mutex
	queries            []string
	provenanceCloudUID string
}

func (r *recordingCypherReader) QueryCypherExists(_ context.Context, cypher string, _ map[string]any) (bool, error) {
	r.record(cypher)
	return false, nil
}

func (r *recordingCypherReader) Run(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
	r.record(cypher)
	if strings.Contains(cypher, "RUNS_IMAGE") && r.provenanceCloudUID != "" {
		return []map[string]any{{
			"target_cloud_uid":   r.provenanceCloudUID,
			"res_workload_id":    "workload:repository:r_orders:orders",
			"res_workload_name":  "orders",
			"res_workload_kind":  "service",
			"res_classification": "backend",
			"res_repo_id":        "repository:r_orders",
		}}, nil
	}
	return nil, nil
}

func (r *recordingCypherReader) RunSingle(_ context.Context, cypher string, _ map[string]any) (map[string]any, error) {
	r.record(cypher)
	return nil, nil
}

func (r *recordingCypherReader) record(cypher string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.queries = append(r.queries, cypher)
}

func (r *recordingCypherReader) sawQuerySubstring(sub string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, q := range r.queries {
		if strings.Contains(q, sub) {
			return true
		}
	}
	return false
}

type recordingCypherExecutor struct {
	mu      sync.Mutex
	queries []string
}

func (e *recordingCypherExecutor) ExecuteCypher(_ context.Context, cypher string, _ map[string]any) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.queries = append(e.queries, cypher)
	return nil
}

func (e *recordingCypherExecutor) sawQuerySubstring(sub string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, q := range e.queries {
		if strings.Contains(q, sub) {
			return true
		}
	}
	return false
}

var (
	_ workloadinstance.ProvenanceWorkloadLookup = provenanceWorkloadsFor(stubCypherReader{})
	_ workloadinstance.ProvenanceInstanceWriter = provenanceInstanceWriterFor(stubCypherExecutor{}, stubCypherReader{})
)
