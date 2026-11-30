// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"database/sql/driver"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// rowAnsweringStore records every statement through the probe's Recorder, like
// the Recorder itself, but answers a single-row read whose SQL contains a key
// of rows with that row instead of sql.ErrNoRows. A `SELECT EXISTS (...)`
// always returns one row in Postgres; the Recorder's empty single-row answer
// is an error no production database gives, and the handler stops there.
type rowAnsweringStore struct {
	*audit.Recorder
	rows map[string][]any
}

var _ db.ReadStore = rowAnsweringStore{}

// QueryRowContext records the statement and answers it from rows.
func (s rowAnsweringStore) QueryRowContext(ctx context.Context, query string, args ...any) db.Row {
	empty := s.Recorder.QueryRowContext(ctx, query, args...)
	for fragment, row := range s.rows {
		if strings.Contains(query, fragment) {
			cursor := audit.StaticRows(row)
			cursor.Next()
			return cursor
		}
	}
	return empty
}

// BeginReadOnlySnapshot returns a transaction that reads through s.
func (s rowAnsweringStore) BeginReadOnlySnapshot(context.Context) (db.ReadTransaction, error) {
	return answeringSnapshot{s}, nil
}

type answeringSnapshot struct{ store rowAnsweringStore }

func (a answeringSnapshot) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return a.store.QueryContext(ctx, query, args...)
}

func (a answeringSnapshot) QueryRowContext(ctx context.Context, query string, args ...any) db.Row {
	return a.store.QueryRowContext(ctx, query, args...)
}

func (answeringSnapshot) Commit() error   { return nil }
func (answeringSnapshot) Rollback() error { return nil }

// contentReferenceIndexRows answers the content file reference index check
// (ContentReader.SearchFileReferenceAnyRepo) as present, so a found service
// walks past it into the deployment source, Kubernetes, ECS and image reads.
var contentReferenceIndexRows = map[string][]any{"FROM content_file_references": {true}}

// deployedServiceRow is hitRow widened with an ECS service cloud resource and a
// Kubernetes Deployment: the anchors the trace needs before it reads the ECS
// task facts (ECSServicesFromCloudResources) and the live pod template facts
// (ResolveLiveIdentityAnchors with image refs).
func deployedServiceRow() map[string]any {
	row := hitRow()
	for key, value := range map[string]any{
		"resource_type": "aws_ecs_service", "arn": "arn:aws:ecs:us-east-1:" + probeAccount + ":service/cluster/handle",
		"kind": "Deployment", "entity_name": "handle", "namespace": "default", "api_version": "apps/v1",
		"container_images": []any{probeImage},
	} {
		row[key] = value
	}
	return row
}

// probeImage is the container image the Kubernetes Deployment declares.
const probeImage = "registry.example/team/app:1"

// k8sDeploymentEntity answers the content entity name search with one
// Kubernetes Deployment named like the service, in the column order
// scanEntityContentRows reads, so the trace has image refs and a declared
// object anchor for the live pod template read.
func k8sDeploymentEntity(query string) db.Rows {
	if !strings.Contains(query, "FROM content_entities") || !strings.Contains(query, "entity_name ILIKE") {
		return nil
	}
	metadata := []byte(`{"kind":"Deployment","namespace":"default","api_version":"apps/v1","container_images":["` + probeImage + `"]}`)
	return audit.StaticRows([]any{"k1", canonicalProbeRepo, "deploy.yaml", "K8sResource", "handle", 1, 2, "yaml", "", metadata})
}

// foundServiceProbes drives the deployment chain and deployment config
// influence routes for a service the graph finds (only the trace route reaches
// the ECS task and live pod template stores): the graph answers every
// statement with deployedServiceRow, whose name the request sends, the content
// entity search finds the service's Deployment, and the content reference
// index check answers present.
func foundServiceProbes() []handlerProbe {
	found := func(capability, variant, target, body string) handlerProbe {
		return handlerProbe{capability, variant, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			graph.Rows = func(string) []map[string]any { return []map[string]any{deployedServiceRow()} }
			sql.Rows = k8sDeploymentEntity
			store := rowAnsweringStore{Recorder: sql, rows: contentReferenceIndexRows}
			return serve(ctx, wiredImpactHandler(store, graph), target, body)
		}}
	}
	return []handlerProbe{
		found("platform_impact.deployment_chain", "trace deployment chain, service found",
			"/api/v0/impact/trace-deployment-chain", `{"service_name":"handle"}`),
		found("platform_impact.deployment_chain", "trace deployment chain, service found, related module usage",
			"/api/v0/impact/trace-deployment-chain", `{"service_name":"handle","include_related_module_usage":true}`),
		found("platform_impact.deployment_config_influence", "service found",
			"/api/v0/impact/deployment-config-influence", `{"service_name":"handle","limit":10}`),
	}
}

// graphLaneCorrections records, per capability the graph lane probes, the
// declaration it carried before its handler probes (#11212) and the one the
// probes prove. A found service in the deployment chain and deployment config
// influence routes reads the content store (entity and file hydration), the
// resolved relationship read model with its generation table, and collector
// facts (file framework semantics); the trace deployment chain route alone
// also reads the ECS service and task facts and the live pod templates. The
// runtime declaration route reads the RuntimeDeclaration graph
// nodes, which [status_fixed] never named. The SSM host inventory readback
// overlays the committed graph nodes with the active generation's admitted
// aws_ssm_host_application and aws_ssm_host_platform collector facts. The
// delta-union completeness check reads every fact of a generation with no kind
// predicate (it needs rows of every kind), so it declares both fact tokens.
var graphLaneCorrections = map[string]struct{ before, after []string }{
	"runtime_declaration.version.list": {before: []string{"status_fixed"}, after: []string{"graph"}},
	"platform_impact.deployment_chain": {before: []string{"graph"}, after: foundServiceStores},
	"operator.delta_union_completeness.check": {
		before: []string{"graph"}, after: []string{"graph", "fact_records_collector", "fact_records_reducer"},
	},
	"ssm_host_inventory.readback.list": {
		before: []string{"graph"}, after: []string{"graph", "fact_records_collector"},
	},
	"platform_impact.deployment_config_influence": {
		before: []string{"graph"}, after: foundServiceStores,
	},
}

var foundServiceStores = []string{
	"graph", "content_search", "fact_records_collector",
	"read_table:resolved_relationships", "read_table:relationship_generations",
}

// TestAuditCatchesTheGraphLaneDeclarations is the seeded RED/GREEN pair for
// each graphLaneCorrections entry. RED: the old declaration fails on every
// store the correction gained. GREEN: the matrix names exactly the corrected
// set, and the probes read nothing outside it.
func TestAuditCatchesTheGraphLaneDeclarations(t *testing.T) {
	declared := declaredStores(t)
	used := map[string]audit.Used{}
	for _, r := range registeredProbeRuns() {
		if _, ok := graphLaneCorrections[r.probe.capability]; ok {
			used[r.probe.capability] = audit.Union(used[r.probe.capability], r.used)
		}
	}
	for _, capability := range sortedKeys(graphLaneCorrections) {
		correction := graphLaneCorrections[capability]
		if got := slices.Sorted(slices.Values(declared[capability])); !slices.Equal(got, slices.Sorted(slices.Values(correction.after))) {
			t.Errorf("%s: the matrix declares %v, want %v", capability, declared[capability], correction.after)
		}
		violations := audit.UndeclaredFor(capability, correction.before, used[capability])
		for _, store := range correction.after {
			if slices.Contains(correction.before, store) {
				continue
			}
			if !slices.ContainsFunc(violations, func(v audit.Violation) bool { return v.Store == store }) {
				t.Errorf("RED: %s under its old declaration %v did not fail on %s; got %v", capability, correction.before, store, violations)
			}
		}
		if got := audit.UndeclaredFor(capability, correction.after, used[capability]); len(got) != 0 {
			t.Errorf("GREEN: %s fails under %v: %v", capability, correction.after, got)
		}
	}
}

// TestFoundServiceProbeReachesTheLiveStores pins that foundServiceProbes drives
// the trace into the ECS task and live pod template stores, the reads no other
// probe reaches. GREEN: the found-service trace issues both stores'
// statements. RED: the same request on a Recorder with no default answer
// (NoDefault) stops at the content reference index check, so neither
// statement is issued.
func TestFoundServiceProbeReachesTheLiveStores(t *testing.T) {
	t.Parallel()
	// Fragments unique to each store: the ECS task store's service CTE (its
	// statement is unexported) and the live pod template image-refs filter every
	// pod template statement carries, whichever identity anchor it uses.
	const ecsServiceCTE = "WITH service AS MATERIALIZED"
	const podImageRefs = "fact.payload->'image_refs' ?|"
	issued := func(statements []audit.Statement) (sawECS, sawPod bool) {
		for _, statement := range statements {
			sawECS = sawECS || strings.Contains(statement.SQL, ecsServiceCTE)
			sawPod = sawPod || strings.Contains(statement.SQL, podImageRefs)
		}
		return sawECS, sawPod
	}
	const body = `{"service_name":"handle"}`
	sql, graph := &audit.Recorder{}, &audit.GraphRecorder{}
	foundServiceProbes()[0].run(context.Background(), sql, graph)
	if sawECS, sawPod := issued(sql.Statements()); !sawECS || !sawPod {
		t.Fatalf("GREEN: the found-service trace issued ECS=%v pod template=%v; want both", sawECS, sawPod)
	}

	plain, plainGraph := &audit.Recorder{Rows: k8sDeploymentEntity, NoDefault: true}, &audit.GraphRecorder{}
	plainGraph.Rows = func(string) []map[string]any { return []map[string]any{deployedServiceRow()} }
	serve(context.Background(), wiredImpactHandler(plain, plainGraph), "/api/v0/impact/trace-deployment-chain", body)
	if sawECS, sawPod := issued(plain.Statements()); sawECS || sawPod {
		t.Fatalf("RED: the Recorder with no default answer reached ECS=%v pod template=%v; the reference index answer is not what walks the trace", sawECS, sawPod)
	}
}

// deltaUnionProbeRepo is the repository the canned delta-union fact row names.
var deltaUnionProbeRepo = canonicalProbeRepo

// deltaUnionAnswers answers the four delta-union completeness statements
// (storage/postgres/delta_union_completeness.go) for one delta-active scope: an
// active delta generation with a baseline, its base full generation, one file
// fact of the active generation, and the delta's touched paths. The checker
// reads them through the writer, so they are seeded as driver rows
// (recordingDBAnswering). Without the active delta row the check stops after
// its first statement and never reads the other facts or the graph.
func deltaUnionAnswers(query string) [][]driver.Value {
	switch {
	case strings.Contains(query, "WHERE status = 'active'"):
		return [][]driver.Value{{"scope:r", "gen-delta", true, "sha-base"}}
	case strings.Contains(query, "DISTINCT ON (a.scope_id)"):
		return [][]driver.Value{{"scope:r", "gen-base"}}
	case strings.Contains(query, "fr.stable_fact_key"):
		return [][]driver.Value{{"scope:r", deltaUnionProbeRepo, "gen-delta", "active", true, "file", "k1", "a.go", false, false}}
	case strings.Contains(query, "delta_relative_paths"):
		return [][]driver.Value{{"scope:r", []byte(`["a.go"]`), []byte(`[]`)}}
	}
	return nil
}

// deltaUnionCompletenessProbe drives GET /api/v0/admin/delta-union/completeness
// for one delta-active scope through the one AdminHandler builder.
func deltaUnionCompletenessProbe() handlerProbe {
	return handlerProbe{
		"operator.delta_union_completeness.check", "delta-active scope",
		func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			return serve(ctx, wiredAdminHandlerAnswering(sql, graph, deltaUnionAnswers), "/api/v0/admin/delta-union/completeness?scope=scope:r", "")
		},
	}
}

// TestDeltaUnionProbeReachesEveryRead pins that the delta-union probe issues
// the all-kinds fact statement, the delta repository statement and the graph
// read (GREEN), and that without the canned active delta row it issues only
// the active-generation statement (RED), so a probe that stops early cannot
// pass for one that reads everything.
func TestDeltaUnionProbeReachesEveryRead(t *testing.T) {
	t.Parallel()
	sql, graph := &audit.Recorder{}, &audit.GraphRecorder{}
	deltaUnionCompletenessProbe().run(context.Background(), sql, graph)
	var sawFacts, sawRepository bool
	for _, statement := range sql.Statements() {
		sawFacts = sawFacts || strings.Contains(statement.SQL, "fr.stable_fact_key")
		sawRepository = sawRepository || strings.Contains(statement.SQL, "delta_relative_paths")
	}
	if !sawFacts || !sawRepository || len(graph.Reads()) == 0 {
		t.Fatalf("GREEN: the delta-union probe read facts=%v repository=%v graph=%d; want all three",
			sawFacts, sawRepository, len(graph.Reads()))
	}

	bare, bareGraph := &audit.Recorder{}, &audit.GraphRecorder{}
	serve(context.Background(), wiredAdminReindexHandler(bare, bareGraph), "/api/v0/admin/delta-union/completeness?scope=scope:r", "")
	if got := len(bare.Statements()); got != 1 || len(bareGraph.Reads()) != 0 {
		t.Fatalf("RED: with no active delta row the check issued %d statements and %d graph reads; want 1 and 0",
			got, len(bareGraph.Reads()))
	}
}

// TestPortGuardSeesRouterFieldAssignments is the seeded pair for
// routerFieldLiteral. GREEN: the ports production assigns on router.Admin
// after the router is built count as production ports, and the wired admin
// handler reports no gap. RED: the same handler with Recovery classified as a
// never-assigned field reports a stale unset entry, so a port assigned only
// through the router field cannot be waved through as unwired.
func TestPortGuardSeesRouterFieldAssignments(t *testing.T) {
	production := productionPorts(t)["AdminHandler"]
	for _, port := range []string{"Recovery", "Reindexer", "Repositories", "RepositoryReindexer", "ReindexProgress"} {
		if !slices.Contains(production, port) {
			t.Errorf("GREEN: productionPorts misses AdminHandler.%s, assigned on router.Admin; got %v", port, production)
		}
	}
	wired := wiredAdminReindexHandler(&audit.Recorder{}, &audit.GraphRecorder{})
	if gaps := portGaps(wired, catalogLookupAdminPorts, production); len(gaps) != 0 {
		t.Fatalf("GREEN: the wired admin handler reports gaps: %v", gaps)
	}
	planted := catalogLookupAdminPorts
	planted.omitted = maps.Clone(catalogLookupAdminPorts.omitted)
	planted.unset = maps.Clone(catalogLookupAdminPorts.unset)
	delete(planted.omitted, "Recovery")
	planted.unset["Recovery"] = "planted: claims production never assigns it"
	gaps := portGaps(wired, planted, production)
	if !slices.ContainsFunc(gaps, func(gap string) bool { return strings.Contains(gap, "unset entry admin.Handler.Recovery is stale") }) {
		t.Fatalf("RED: Recovery classified as never assigned did not report a stale unset entry; got %v", gaps)
	}
}
