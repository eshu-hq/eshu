// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/impact/deployment"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil"
)

// stubImpactPathProbe is the PathProbeBackend double for tests whose
// fixture rows carry no relationships(path) projection: production
// resourceInvestigationHopList maps a missing projection to empty, so the
// stub reports empty hops and zero values elsewhere. Per the PathProbe field
// contract, tests in this package inject fakes per-handler instead of
// touching the DefaultPathProbe global (which package query's init wires).
// See #6060.
type stubImpactPathProbe struct{}

func (stubImpactPathProbe) ResolveAnchor(context.Context, querycontract.GraphQuery, string, string) (*deployment.ResolvedImpactAnchor, error) {
	return nil, nil
}

func (stubImpactPathProbe) ResolveAnchorCandidates(context.Context, querycontract.GraphQuery, string, string) ([]deployment.ResolvedImpactAnchor, error) {
	return nil, nil
}

func (stubImpactPathProbe) TraceHops(any) []map[string]any { return []map[string]any{} }

func (stubImpactPathProbe) DependencyHops(_, _ any) []map[string]any {
	return []map[string]any{}
}

func (stubImpactPathProbe) PathHasNodes(any) bool { return false }

func (stubImpactPathProbe) PathNodes(any) []deployment.ImpactNodeIdentity { return nil }

func (stubImpactPathProbe) ResourceInvestigationHops(any) []map[string]any {
	return []map[string]any{}
}

// recordingResourceInvestigationGraph keeps the original lowercase field
// names and delegates every call to
// testutil.RecordingResourceInvestigationGraph through promoted(), so
// the dispatch lives in exactly one place (see the adapter rule in
// testutil/README.md). Config and recorded state are copied into the
// delegate per call and the mutated state (recorded calls, consumed queued
// rows) is taken back, so consumers keep reading graph.runCalls with no
// edits.
type recordingResourceInvestigationGraph struct {
	mu                   sync.Mutex
	runCalls             []resourceInvestigationRunCall
	runRows              [][]map[string]any
	workloadRows         []map[string]any
	instanceWorkloadRows []map[string]any
	incomingRows         []map[string]any
	outgoingRows         []map[string]any
	workloadErr          error
	instanceWorkloadErr  error
	incomingErr          error
	outgoingErr          error
	selectorLabel        string
	cloudConsumerRows    []map[string]any
	cloudConsumerErr     error
	derivedBuildRows     []map[string]any
	derivedBuildErr      error
}

type resourceInvestigationRunCall struct {
	cypher string
	params map[string]any
}

func (g *recordingResourceInvestigationGraph) promoted() *testutil.RecordingResourceInvestigationGraph {
	calls := make([]testutil.ResourceInvestigationRunCall, len(g.runCalls))
	for i, c := range g.runCalls {
		calls[i] = testutil.ResourceInvestigationRunCall{Cypher: c.cypher, Params: c.params}
	}
	return &testutil.RecordingResourceInvestigationGraph{
		RunCalls:             calls,
		RunRows:              g.runRows,
		WorkloadRows:         g.workloadRows,
		InstanceWorkloadRows: g.instanceWorkloadRows,
		IncomingRows:         g.incomingRows,
		OutgoingRows:         g.outgoingRows,
		WorkloadErr:          g.workloadErr,
		InstanceWorkloadErr:  g.instanceWorkloadErr,
		IncomingErr:          g.incomingErr,
		OutgoingErr:          g.outgoingErr,
		SelectorLabel:        g.selectorLabel,
		CloudConsumerRows:    g.cloudConsumerRows,
		CloudConsumerErr:     g.cloudConsumerErr,
		DerivedBuildRows:     g.derivedBuildRows,
		DerivedBuildErr:      g.derivedBuildErr,
	}
}

func (g *recordingResourceInvestigationGraph) takeBack(d *testutil.RecordingResourceInvestigationGraph) {
	calls := make([]resourceInvestigationRunCall, len(d.RunCalls))
	for i, c := range d.RunCalls {
		calls[i] = resourceInvestigationRunCall{cypher: c.Cypher, params: c.Params}
	}
	g.runCalls = calls
	g.runRows = d.RunRows
}

func (g *recordingResourceInvestigationGraph) Run(
	ctx context.Context,
	cypher string,
	params map[string]any,
) ([]map[string]any, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	d := g.promoted()
	rows, err := d.Run(ctx, cypher, params)
	g.takeBack(d)
	return rows, err
}

func (g *recordingResourceInvestigationGraph) RunSingle(
	ctx context.Context,
	cypher string,
	params map[string]any,
) (map[string]any, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	d := g.promoted()
	row, err := d.RunSingle(ctx, cypher, params)
	g.takeBack(d)
	return row, err
}

func TestInvestigateResourceReturnsAmbiguityWithoutTraversal(t *testing.T) {
	t.Parallel()

	graph := &recordingResourceInvestigationGraph{runRows: [][]map[string]any{{
		{"id": "cloud:queue:orders", "name": "orders", "labels": []any{"CloudResource"}, "environment": "prod"},
		{"id": "k8s:queue:orders", "name": "orders", "labels": []any{"K8sResource"}, "environment": "prod"},
	}}}
	handler := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v0/impact/resource-investigation",
		bytes.NewBufferString(`{"query":"orders","resource_type":"queue","limit":1}`),
	)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d body=%s", got, want, w.Body.String())
	}
	if got, want := len(graph.runCalls), len(resourceInvestigationDefaultLabels); got != want {
		t.Fatalf("graph Run calls = %d, want only %d exact selector reads", got, want)
	}
	for _, call := range graph.runCalls {
		if !strings.HasPrefix(strings.TrimSpace(call.cypher), "MATCH (n:") {
			t.Fatalf("ambiguous resolution unexpectedly traversed graph: %s", call.cypher)
		}
	}
	data := testutil.DecodeImpactEnvelopeData(t, w)
	resolution := data["target_resolution"].(map[string]any)
	if got, want := resolution["status"], "ambiguous"; got != want {
		t.Fatalf("resolution.status = %#v, want %#v", got, want)
	}
	candidates := resolution["candidates"].([]any)
	if got, want := len(candidates), 1; got != want {
		t.Fatalf("candidate count = %d, want %d", got, want)
	}
	if got, want := data["truncated"], true; got != want {
		t.Fatalf("truncated = %#v, want %#v", got, want)
	}
}

func TestInvestigateResourceReturnsBoundedResourcePacket(t *testing.T) {
	t.Parallel()

	graph := &recordingResourceInvestigationGraph{
		runRows: [][]map[string]any{{
			{
				"id": "cloud:rds:orders", "name": "orders-db", "labels": []any{"CloudResource"},
				"resource_type": "aws_db_instance", "provider": "aws", "environment": "prod",
				"repo_id": "repo-infra", "config_path": "terraform/orders/main.tf",
			},
		}},
		workloadRows: []map[string]any{
			{
				"instance_id": "instance:orders-api:prod", "environment": "prod",
				"workload_id_raw": "workload:orders-api", "instance_name": "orders-api",
				"relationship_type": "USES", "relationship_reason": "env DATABASE_URL",
				"confidence": 0.95,
			},
			{
				"instance_id": "instance:orders-worker:prod", "environment": "prod",
				"workload_id_raw": "workload:orders-worker", "instance_name": "orders-worker",
				"relationship_type": "USES", "relationship_reason": "queue consumer",
			},
		},
		instanceWorkloadRows: []map[string]any{
			{
				"instance_id": "instance:orders-api:prod",
				"workload_id": "workload:orders-api", "workload_name": "orders-api",
			},
			{
				"instance_id": "instance:orders-worker:prod",
				"workload_id": "workload:orders-worker", "workload_name": "orders-worker",
			},
		},
		incomingRows: []map[string]any{
			{
				"repo_id": "repo-infra", "repo_name": "infra", "direction": "incoming", "depth": int64(2),
				"hops": []any{map[string]any{"type": "PROVISIONS", "reason": "terraform"}},
			},
		},
		outgoingRows: []map[string]any{
			{
				"repo_id": "repo-app", "repo_name": "orders-api", "direction": "outgoing", "depth": int64(3),
				"hops": []any{map[string]any{"type": "DEFINED_IN", "reason": "manifest"}},
			},
		},
	}
	handler := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v0/impact/resource-investigation",
		bytes.NewBufferString(`{"query":"orders-db","environment":"prod","max_depth":3,"limit":1}`),
	)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d body=%s", got, want, w.Body.String())
	}
	// +6: workload instances, instance-of resolve, both path reads, and the
	// CloudResource-only cloud-consumer and derived-build reads (#12978).
	if got, want := len(graph.runCalls), len(resourceInvestigationDefaultLabels)+6; got != want {
		t.Fatalf("graph Run calls = %d, want exact selector fanout plus workload instances, instance-of resolve, both path reads, cloud consumers, and derived builds", got)
	}
	var depthQueries int
	for i, call := range graph.runCalls {
		// The INSTANCE_OF workload-resolve read is bounded by the (already
		// limited) instance-id set, not a LIMIT clause.
		if strings.Contains(call.cypher, "-[:INSTANCE_OF]->(workload:Workload)") {
			continue
		}
		if !strings.Contains(call.cypher, "LIMIT $limit") {
			t.Fatalf("call %d cypher missing LIMIT $limit: %s", i+1, call.cypher)
		}
		if got, want := call.params["limit"], 2; got != want {
			t.Fatalf("call %d params[limit] = %#v, want %#v", i+1, got, want)
		}
		if strings.Contains(call.cypher, "*1..3") {
			depthQueries++
		}
	}
	if got, want := depthQueries, 2; got != want {
		t.Fatalf("path query count with requested depth = %d, want %d", got, want)
	}

	data := testutil.DecodeImpactEnvelopeData(t, w)
	if got, want := data["truncated"], true; got != want {
		t.Fatalf("truncated = %#v, want %#v", got, want)
	}
	workloads := data["workloads"].([]any)
	if got, want := len(workloads), 1; got != want {
		t.Fatalf("workload count after limit = %d, want %d", got, want)
	}
	firstWorkload := workloads[0].(map[string]any)
	if got, want := firstWorkload["confidence"], 0.95; got != want {
		t.Fatalf("workload confidence = %#v, want numeric %#v", got, want)
	}
	repos := data["provisioning_paths"].([]any)
	if got, want := len(repos), 2; got != want {
		t.Fatalf("provisioning path count = %d, want %d", got, want)
	}
	nextCalls := data["recommended_next_calls"].([]any)
	if got, want := len(nextCalls), 2; got < want {
		t.Fatalf("recommended_next_calls = %d, want at least %d", got, want)
	}
	coverage := data["coverage"].(map[string]any)
	if got, want := coverage["query_shape"], "resolved_resource_investigation"; got != want {
		t.Fatalf("coverage.query_shape = %#v, want %#v", got, want)
	}
}

func TestInvestigateResourceResolvesExactCloudARN(t *testing.T) {
	t.Parallel()

	arn := "arn:aws:ssm:us-east-1:123456789012:parameter/configd/sample-service/client/port"
	graph := &recordingResourceInvestigationGraph{
		runRows: [][]map[string]any{{
			{
				"id": "cloud:ssm:sample-service-client-port", "name": "/configd/sample-service/client/port",
				"labels": []any{"CloudResource"}, "resource_type": "ssm_parameter",
				"provider": "aws", "environment": "dev", "resource_id": "/configd/sample-service/client/port",
				"arn": arn,
			},
		}},
	}
	handler := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v0/impact/resource-investigation",
		bytes.NewBufferString(`{"resource_id":"`+arn+`","resource_type":"cloud","limit":5}`),
	)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d body=%s", got, want, w.Body.String())
	}
	// +5: workloads, both path reads, and the CloudResource-only
	// cloud-consumer and derived-build reads (#12978).
	if got, want := len(graph.runCalls), len(ResourceInvestigationSelectorLabels("cloud"))+5; got != want {
		t.Fatalf("graph Run calls = %d, want exact selector fanout plus workloads, both path reads, cloud consumers, and derived builds", got)
	}
	var resolverCall *resourceInvestigationRunCall
	for i := range graph.runCalls {
		call := &graph.runCalls[i]
		if strings.Contains(call.cypher, "coalesce(n.arn, '') = $selector") {
			resolverCall = call
			break
		}
	}
	if resolverCall == nil {
		t.Fatal("exact selector fanout does not include the ARN property")
	}
	if got, want := resolverCall.params["selector"], arn; got != want {
		t.Fatalf("resolver selector = %#v, want %#v", got, want)
	}
	for i, call := range graph.runCalls {
		if strings.HasPrefix(strings.TrimSpace(call.cypher), "MATCH (n:") {
			continue
		}
		if !strings.Contains(call.cypher, "resource.arn = $resource_arn") {
			t.Fatalf("section call %d cypher does not carry selected ARN: %s", i+1, call.cypher)
		}
		if got, want := call.params["resource_arn"], arn; got != want {
			t.Fatalf("section call %d resource_arn = %#v, want %#v", i+1, got, want)
		}
	}
	data := testutil.DecodeImpactEnvelopeData(t, w)
	resolution := data["target_resolution"].(map[string]any)
	if got, want := resolution["status"], "resolved"; got != want {
		t.Fatalf("resolution.status = %#v, want %#v", got, want)
	}
	resource := data["resource"].(map[string]any)
	if got, want := resource["arn"], arn; got != want {
		t.Fatalf("resource.arn = %#v, want %#v", got, want)
	}
	missingEvidence := querycontract.StringSliceVal(data, "missing_evidence")
	for _, want := range []string{"resource_usage_relationship_missing", "repository_provenance_path_missing"} {
		if !slices.Contains(missingEvidence, want) {
			t.Fatalf("missing_evidence = %#v, want %q", missingEvidence, want)
		}
	}
}

func TestResourceInvestigationResolverNarrowsQueueAndDatabaseTypes(t *testing.T) {
	t.Parallel()

	queueCypher := ResourceInvestigationSelectorLabelCypher(ResourceInvestigationRequest{
		Query:        "orders",
		ResourceType: "queue",
		Limit:        25,
	}, querycontract.RepositoryAccessFilter{AllScopes: true}, "CloudResource", ResourceInvestigationExactSelectorPredicates)
	for _, want := range []string{"CONTAINS 'queue'", "CONTAINS 'sqs'"} {
		if !strings.Contains(queueCypher, want) {
			t.Fatalf("queue resolver cypher missing %q: %s", want, queueCypher)
		}
	}

	databaseCypher := ResourceInvestigationSelectorLabelCypher(ResourceInvestigationRequest{
		Query:        "orders",
		ResourceType: "database",
		Limit:        25,
	}, querycontract.RepositoryAccessFilter{AllScopes: true}, "CloudResource", ResourceInvestigationExactSelectorPredicates)
	for _, want := range []string{"CONTAINS 'database'", "CONTAINS 'rds'", "CONTAINS 'postgres'"} {
		if !strings.Contains(databaseCypher, want) {
			t.Fatalf("database resolver cypher missing %q: %s", want, databaseCypher)
		}
	}
}

func TestLoadResourceInvestigationSectionsJoinsParallelErrors(t *testing.T) {
	t.Parallel()

	workloadErr := errors.New("workload query failed")
	incomingErr := errors.New("incoming query failed")
	handler := &Handler{Neo4j: &recordingResourceInvestigationGraph{
		workloadErr: workloadErr,
		incomingErr: incomingErr,
	}}

	_, _, _, _, _, _, err := handler.loadResourceInvestigationSections(
		context.Background(),
		ResourceInvestigationRequest{Limit: 1, MaxDepth: 1},
		&ResourceInvestigationCandidate{ID: "cloud:rds:orders", Labels: []string{"CloudResource"}},
		querycontract.RepositoryAccessFilter{AllScopes: true},
	)
	if !errors.Is(err, workloadErr) {
		t.Fatalf("joined error missing workload error: %v", err)
	}
	if !errors.Is(err, incomingErr) {
		t.Fatalf("joined error missing incoming error: %v", err)
	}
}

func TestLoadResourceInvestigationSectionsRejectsUnknownAnchorLabel(t *testing.T) {
	t.Parallel()

	graph := &recordingResourceInvestigationGraph{}
	handler := &Handler{Neo4j: graph}
	_, _, _, _, _, _, err := handler.loadResourceInvestigationSections(
		context.Background(),
		ResourceInvestigationRequest{Limit: 1, MaxDepth: 1},
		&ResourceInvestigationCandidate{ID: "proof", Labels: []string{"Repository"}},
		querycontract.RepositoryAccessFilter{AllScopes: true},
	)
	if err == nil || !strings.Contains(err.Error(), "supported infrastructure label") {
		t.Fatalf("loadResourceInvestigationSections() error = %v, want fail-closed label error", err)
	}
	if len(graph.runCalls) != 0 {
		t.Fatalf("graph calls = %d, want 0", len(graph.runCalls))
	}
}

// TestResourceInvestigationWorkloadsGrantFiltersBeforeTruncation is the #5167
// W3 P1 mutation-check for resourceInvestigationWorkloads: a cross-tenant
// workload sorted ahead of two granted ones (in the raw fetched instance-id
// order) must not consume a limit slot and drop a granted workload past the
// boundary. With the prior trim-before-filter order, limit=2 returned only one
// granted workload; filtering the full fetched set before trimming returns
// both. The grated rows are deliberately NOT all within the first `limit`
// positions of the raw set.
func TestResourceInvestigationWorkloadsGrantFiltersBeforeTruncation(t *testing.T) {
	t.Parallel()

	graph := &recordingResourceInvestigationGraph{
		workloadRows: []map[string]any{
			{"instance_id": "inst-b", "workload_id_raw": "wl-b", "instance_name": "svc-b", "relationship_type": "USES"},
			{"instance_id": "inst-a1", "workload_id_raw": "wl-a1", "instance_name": "svc-a1", "relationship_type": "USES"},
			{"instance_id": "inst-a2", "workload_id_raw": "wl-a2", "instance_name": "svc-a2", "relationship_type": "USES"},
		},
		instanceWorkloadRows: []map[string]any{
			{"instance_id": "inst-b", "workload_id": "wl-b", "workload_name": "svc-b", "workload_repo_id": "repo-b"},
			{"instance_id": "inst-a1", "workload_id": "wl-a1", "workload_name": "svc-a1", "workload_repo_id": "repo-a"},
			{"instance_id": "inst-a2", "workload_id": "wl-a2", "workload_name": "svc-a2", "workload_repo_id": "repo-a"},
		},
	}
	handler := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
	access := querycontract.RepositoryAccessFilterFromContext(auth.ContextWithAuthContext(context.Background(), testutil.ScopedTestAuthContext("tenant-a", []string{"repo-a"})))

	workloads, _, err := handler.ResourceInvestigationWorkloads(
		context.Background(),
		ResourceInvestigationRequest{Limit: 2, MaxDepth: 2},
		&ResourceInvestigationCandidate{ID: "res", Labels: []string{"CloudResource"}},
		access,
	)
	if err != nil {
		t.Fatalf("resourceInvestigationWorkloads() error = %v", err)
	}
	if got, want := len(workloads), 2; got != want {
		t.Fatalf("granted workload count = %d, want %d (both repo-a workloads must survive; trim-before-filter drops one): %#v", got, want, workloads)
	}
	for _, workload := range workloads {
		if id := querycontract.StringVal(workload, "workload_id"); id == "wl-b" {
			t.Fatalf("cross-tenant workload wl-b (repo-b) present for repo-a caller: %#v", workloads)
		}
	}
}

// TestResourceInvestigationRepoPathsGrantFiltersBeforeTruncation is the same
// #5167 W3 P1 proof for resourceInvestigationRepoPaths: a cross-tenant path
// sorted ahead of two granted paths must not steal a limit slot.
func TestResourceInvestigationRepoPathsGrantFiltersBeforeTruncation(t *testing.T) {
	t.Parallel()

	graph := &recordingResourceInvestigationGraph{
		outgoingRows: []map[string]any{
			{"repo_id": "repo-b", "repo_name": "svc-b", "depth": int64(1)},
			{"repo_id": "repo-a", "repo_name": "svc-a1", "depth": int64(1)},
			{"repo_id": "repo-a", "repo_name": "svc-a2", "depth": int64(2)},
		},
	}
	handler := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative, PathProbe: stubImpactPathProbe{}}
	access := querycontract.RepositoryAccessFilterFromContext(auth.ContextWithAuthContext(context.Background(), testutil.ScopedTestAuthContext("tenant-a", []string{"repo-a"})))

	paths, _, err := handler.ResourceInvestigationRepoPaths(
		context.Background(),
		ResourceInvestigationRequest{Limit: 2, MaxDepth: 2},
		&ResourceInvestigationCandidate{ID: "res", Labels: []string{"CloudResource"}},
		"outgoing",
		access,
	)
	if err != nil {
		t.Fatalf("resourceInvestigationRepoPaths() error = %v", err)
	}
	if got, want := len(paths), 2; got != want {
		t.Fatalf("granted path count = %d, want %d (both repo-a paths must survive; trim-before-filter drops one): %#v", got, want, paths)
	}
	for _, path := range paths {
		if repoID := querycontract.StringVal(path, "repo_id"); repoID == "repo-b" {
			t.Fatalf("cross-tenant repo-b path present for repo-a caller: %#v", paths)
		}
	}
}
