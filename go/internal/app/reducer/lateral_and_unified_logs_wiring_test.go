// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	appgraph "github.com/eshu-hq/eshu/go/internal/app/reducer/graph"

	graphowner "github.com/eshu-hq/eshu/go/internal/graph/owner"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/s3logsto"
	"github.com/eshu-hq/eshu/go/internal/reducer/secgroup"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	awslogs "github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/logs"
	awslateral "github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/security/lateral"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type recordingLateralAndLogsCypherExecutor struct {
	mu    sync.Mutex
	stmts []sourcecypher.Statement
}

func (r *recordingLateralAndLogsCypherExecutor) Execute(_ context.Context, stmt sourcecypher.Statement) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stmts = append(r.stmts, stmt)
	return nil
}

func (r *recordingLateralAndLogsCypherExecutor) hasStatement(cypher, evidenceSource string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, stmt := range r.stmts {
		if stmt.Cypher == cypher && stmt.Parameters["evidence_source"] == evidenceSource {
			return true
		}
	}
	return false
}

type readyLateralAndLogsWiringDB struct {
	fakeReducerDB
}

func (f *readyLateralAndLogsWiringDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	if strings.Contains(query, "FROM graph_projection_phase_state") {
		return &fakeExistsRows{value: true}, nil
	}
	if strings.Contains(query, "FROM projected_source_edge") {
		return &fakeEmptyRows{}, nil
	}
	return f.fakeReducerDB.QueryContext(ctx, query, args...)
}

func TestBuildReducerServiceWiresLateralAndUnifiedLogsToWriters(t *testing.T) {
	t.Parallel()

	// Structural check: canonicalGraphWriters constructs both Phase 2 writers
	// and NewDefaultRegistry attaches them onto the wired handlers.
	writers := appgraph.NewCanonicalWritersWithGates(stubGraphExecutor{}, stubCypherReader{}, 0, (*graphowner.Gate)(nil), (*graphowner.LockOnlyGate)(nil), search.On)
	if writers.VPCLateralReachability == nil {
		t.Fatal("appgraph.NewCanonicalWritersWithGates().vpcLateralReachability = nil, want non-nil")
	}
	if writers.UnifiedLogsTo == nil {
		t.Fatal("appgraph.NewCanonicalWritersWithGates().unifiedLogsTo = nil, want non-nil")
	}

	reg, err := reducer.NewDefaultRegistry(reducer.DefaultHandlers{
		FactLoader:                      postgres.NewFactStore(nil),
		SecurityGroupReachabilityWriter: writers.SecurityGroupReachability,
		VPCLateralReachabilityWriter:    writers.VPCLateralReachability,
		S3LogsToEdgeWriter:              writers.S3LogsToEdge,
		UnifiedLogsToWriter:             writers.UnifiedLogsTo,
	})
	if err != nil {
		t.Fatalf("NewDefaultRegistry() error = %v", err)
	}

	sgDef, ok := reg.Definition(reducer.DomainSecurityGroupReachabilityMaterialization)
	if !ok {
		t.Fatalf("missing domain %s", reducer.DomainSecurityGroupReachabilityMaterialization)
	}
	sgHandler, ok := sgDef.Handler.(secgroup.SecurityGroupReachabilityMaterializationHandler)
	if !ok {
		t.Fatalf("handler type = %T, want secgroup.SecurityGroupReachabilityMaterializationHandler", sgDef.Handler)
	}
	if sgHandler.LateralWriter == nil {
		t.Fatal("SecurityGroupReachabilityMaterializationHandler.LateralWriter = nil, want non-nil")
	}

	logsDef, ok := reg.Definition(reducer.DomainS3LogsToMaterialization)
	if !ok {
		t.Fatalf("missing domain %s", reducer.DomainS3LogsToMaterialization)
	}
	logsHandler, ok := logsDef.Handler.(s3logsto.S3LogsToMaterializationHandler)
	if !ok {
		t.Fatalf("handler type = %T, want s3logsto.S3LogsToMaterializationHandler", logsDef.Handler)
	}
	if logsHandler.UnifiedWriter == nil {
		t.Fatal("S3LogsToMaterializationHandler.UnifiedWriter = nil, want non-nil")
	}

	// Production wiring proof: drive buildReducerService's wired Executor for
	// both domains with AttemptCount=2 (forcing retract on Phase 2 writers) and
	// confirm both Phase 2 retract statements reach the graph executor.
	database := &readyLateralAndLogsWiringDB{}
	recorder := &recordingLateralAndLogsCypherExecutor{}
	service, err := buildReducerService(
		context.Background(),
		database,
		recorder,
		stubCypherExecutor{},
		postgres.NewSharedIntentStore(database),
		stubCypherReader{},
		stubCypherReader{},
		obligationConsumerDisabledGetenv(func(string) string { return "" }),
		nil, nil, nil, nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}

	now := time.Date(2026, time.December, 7, 21, 0, 0, 0, time.UTC)
	for _, domain := range []reducercontract.Domain{
		reducer.DomainSecurityGroupReachabilityMaterialization,
		reducer.DomainS3LogsToMaterialization,
	} {
		intent := reducercontract.Intent{
			IntentID:        "intent-wiring-" + string(domain),
			ScopeID:         "scope-123",
			GenerationID:    "generation-456",
			SourceSystem:    "aws_cloud",
			Domain:          domain,
			Cause:           "wiring verification",
			EntityKeys:      []string{"scope-123"},
			RelatedScopeIDs: []string{"scope-123"},
			AttemptCount:    2,
			EnqueuedAt:      now,
			AvailableAt:     now,
			Status:          reducer.IntentStatusPending,
		}
		if _, execErr := service.Executor.Execute(context.Background(), intent); execErr != nil {
			t.Fatalf("service.Executor.Execute(%s) error = %v", domain, execErr)
		}
	}

	if !recorder.hasStatement(awslateral.RetractVPCLateralReachabilityEdgesCypher, "reducer/vpc-lateral-reachability") {
		t.Fatal("production buildReducerService wiring did not invoke LateralWriter retract on SecurityGroupReachabilityMaterializationHandler")
	}
	if !recorder.hasStatement(awslogs.RetractUnifiedLogsToEdgesCypher, s3logsto.UnifiedLogsToEvidenceSource()) {
		t.Fatal("production buildReducerService wiring did not invoke UnifiedWriter retract on S3LogsToMaterializationHandler")
	}
}
