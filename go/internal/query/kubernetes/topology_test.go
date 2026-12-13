// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
)

// fakeGraph answers each statement from rowsFor, keyed by a substring of
// the statement, and records every statement and its parameters.
type fakeGraph struct {
	rowsFor map[string][]map[string]any
	seen    []string
	params  []map[string]any
}

func (g *fakeGraph) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	g.seen = append(g.seen, cypher)
	g.params = append(g.params, params)
	for key, rows := range g.rowsFor {
		if strings.Contains(cypher, key) {
			return rows, nil
		}
	}
	return nil, nil
}

func (g *fakeGraph) RunSingle(context.Context, string, map[string]any) (map[string]any, error) {
	return nil, nil
}

var anchorPattern = regexp.MustCompile(`^MATCH \(a:Kubernetes[A-Za-z]+ \{uid: \$uid\}\)\n`)

func TestTopologyCypherIsUIDAnchoredAndBounded(t *testing.T) {
	t.Parallel()
	for label := range topologyHops {
		for _, stmt := range TopologyCypherFor(label) {
			if !anchorPattern.MatchString(stmt) {
				t.Errorf("%s hop not uid-anchored:\n%s", label, stmt)
			}
			if !strings.Contains(stmt, "\n  LIMIT $limit\n  RETURN collect(") || strings.Contains(stmt, "*") {
				t.Errorf("%s hop unbounded or variable-length:\n%s", label, stmt)
			}
			for _, banned := range []string{"data", "string_data", "annotations"} {
				if strings.Contains(stmt, "m."+banned) {
					t.Errorf("%s hop reads secret payload property %q", label, banned)
				}
			}
		}
	}
	for _, kind := range []string{
		"Deployment", "Service", "Ingress", "Node", "PersistentVolumeClaim", "Secret",
		"ExternalSecret", "HTTPRoute", "Application", "Namespace",
	} {
		label, ok := GraphLabelForKind(kind)
		if !ok || len(topologyHops[label]) == 0 {
			t.Errorf("kind %s has no hop table", kind)
		}
	}
}

func TestTopologyCoversEverySectionFromAWorkload(t *testing.T) {
	t.Parallel()
	covered := map[string]bool{}
	for _, h := range topologyHops[labelWorkload] {
		covered[h.section] = true
	}
	for _, s := range TopologySections {
		if !covered[s] {
			t.Errorf("workload hop table has no %s hop", s)
		}
	}
}

func topologyHandler(rows []ResourceRow, graph *fakeGraph) *Handler {
	return &Handler{LiveObjects: &fakeLiveObjectStore{rows: rows}, Topology: GraphTopologyReader{Graph: graph}}
}

func TestGetTopologyAnchorNotFoundAndAmbiguous(t *testing.T) {
	t.Parallel()
	rows := []ResourceRow{liveRow("c1", "n", "Deployment", "api", "o1"), liveRow("c2", "n", "Deployment", "api", "o1")}
	w, _ := serve(t, topologyHandler(rows, &fakeGraph{}), "/api/v0/kubernetes/topology/missing", nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("missing anchor status = %d", w.Code)
	}
	w, _ = serve(t, topologyHandler(rows, &fakeGraph{}), "/api/v0/kubernetes/topology/o1", nil)
	if w.Code != http.StatusConflict {
		t.Fatalf("cross-cluster anchor status = %d, want 409", w.Code)
	}
	w, _ = serve(t, topologyHandler(rows, &fakeGraph{}), "/api/v0/kubernetes/topology/o1?cluster_id=c2", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("disambiguated anchor status = %d body=%s", w.Code, w.Body.String())
	}
	w, _ = serve(t, &Handler{LiveObjects: &fakeLiveObjectStore{rows: rows}}, "/api/v0/kubernetes/topology/o1?cluster_id=c2", nil)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil topology reader status = %d", w.Code)
	}
}

func TestGetTopologySectionsCapsGrantAndProvenance(t *testing.T) {
	t.Parallel()
	var many []any
	for i := TopologySectionLimit; i >= 0; i-- {
		many = append(many, map[string]any{
			"neighbor_id": fmt.Sprintf("svc-%02d", i), "neighbor_label": "KubernetesService",
			"evidence_source": "reducer/kubernetes-topology", "resolution_method": "selector_match",
		})
	}
	graph := &fakeGraph{rowsFor: map[string][]map[string]any{
		"MATCH (a)<-[rl:SELECTS_POD]-(m:KubernetesService)\n": {{"neighbors": many, "withheld": int64(0)}},
		"MATCH (a)-[:SCHEDULED_ON]->(:KubernetesNode)-[rl:BACKED_BY]->(m:CloudResource)\n": {{
			"neighbors": []any{}, "withheld": int64(2),
		}},
	}}
	rows := []ResourceRow{liveRow("c1", "n", "Deployment", "api", "o1")}
	scoped := &auth.AuthContext{Mode: auth.AuthModeScoped, TenantID: "t", AllowedScopeIDs: []string{"scope-a"}}
	w, body := serve(t, topologyHandler(rows, graph), "/api/v0/kubernetes/topology/o1", scoped)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
	}
	for _, stmt := range graph.seen {
		if !strings.HasPrefix(stmt, "MATCH (a:KubernetesWorkload {uid: $uid})") {
			t.Fatalf("workload anchor used another label: %s", stmt)
		}
	}
	data := body["data"].(map[string]any)
	sections := data["sections"].(map[string]any)
	if len(sections) != len(TopologySections) {
		t.Fatalf("sections = %v", sections)
	}
	traffic := sections["traffic"].(map[string]any)
	if traffic["truncated"] != true || traffic["count"].(float64) != TopologySectionLimit {
		t.Fatalf("traffic = %v", traffic)
	}
	first := traffic["neighbors"].([]any)[0].(map[string]any)
	if first["id"] != "svc-00" {
		t.Fatalf("first neighbor = %v, want the reader to re-sort by id", first["id"])
	}
	if first["evidence_source"] != "reducer/kubernetes-topology" || first["resolution_method"] != "selector_match" {
		t.Fatalf("neighbor provenance = %v", first)
	}
	if _, leaked := first["scope_id"]; leaked {
		t.Fatal("neighbor leaked scope_id")
	}
	compute := sections["compute"].(map[string]any)
	if compute["count"].(float64) != 0 || compute["grant_filtered"].(float64) != 2 {
		t.Fatalf("ungranted cloud neighbor not filtered: %v", compute)
	}
	omissions := fmt.Sprint(body["truth"].(map[string]any)["omissions"])
	if !strings.Contains(omissions, "traffic") || !strings.Contains(omissions, "compute.grant_filtered") {
		t.Fatalf("omissions = %s", omissions)
	}
	if data["truncated"] != true || data["offset"].(float64) != 0 || data["next_offset"].(float64) != TopologySectionLimit {
		t.Fatalf("topology truncation metadata = %+v", data)
	}
	pageMeta := data["pagination"].(map[string]any)
	if pageMeta["mode"] != "offset" || pageMeta["has_more"] != true || pageMeta["limit"].(float64) != TopologySectionLimit {
		t.Fatalf("topology pagination = %+v", pageMeta)
	}
}

func TestGetTopologyConfigurableLimitAndOffset(t *testing.T) {
	t.Parallel()
	var neighbors []any
	for i := 0; i < 5; i++ {
		neighbors = append(neighbors, map[string]any{
			"neighbor_id": fmt.Sprintf("svc-%02d", i), "neighbor_label": "KubernetesService",
			"evidence_source": "reducer/kubernetes-topology", "resolution_method": "selector_match",
		})
	}
	graph := &fakeGraph{rowsFor: map[string][]map[string]any{
		"MATCH (a)<-[rl:SELECTS_POD]-(m:KubernetesService)\n": {{"neighbors": neighbors, "withheld": int64(0)}},
	}}
	rows := []ResourceRow{liveRow("c1", "n", "Deployment", "api", "o1")}
	h := topologyHandler(rows, graph)

	for _, bad := range []string{
		"/api/v0/kubernetes/topology/o1?limit=0",
		"/api/v0/kubernetes/topology/o1?limit=101",
		"/api/v0/kubernetes/topology/o1?limit=abc",
		"/api/v0/kubernetes/topology/o1?offset=-1",
		"/api/v0/kubernetes/topology/o1?offset=1001",
		"/api/v0/kubernetes/topology/o1?offset=abc",
	} {
		w, _ := serve(t, h, bad, nil)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("%s: status=%d, want 400", bad, w.Code)
		}
	}

	w, body := serve(t, h, "/api/v0/kubernetes/topology/o1?limit=2&offset=2", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("page 2 status=%d body=%s", w.Code, w.Body.String())
	}
	data := body["data"].(map[string]any)
	if data["section_limit"].(float64) != 2 || data["offset"].(float64) != 2 || data["truncated"] != true || data["next_offset"].(float64) != 4 {
		t.Fatalf("page 2 data = %+v", data)
	}
	traffic := data["sections"].(map[string]any)["traffic"].(map[string]any)
	got := traffic["neighbors"].([]any)
	if len(got) != 2 || got[0].(map[string]any)["id"] != "svc-02" || got[1].(map[string]any)["id"] != "svc-03" {
		t.Fatalf("page 2 neighbors = %+v", got)
	}
	pageMeta := data["pagination"].(map[string]any)
	if pageMeta["current_page"].(float64) != 2 || pageMeta["has_more"] != true || pageMeta["next_args"].(map[string]any)["offset"].(float64) != 4 {
		t.Fatalf("page 2 pagination = %+v", pageMeta)
	}

	w, body = serve(t, h, "/api/v0/kubernetes/topology/o1?limit=2&offset=4", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("page 3 status=%d body=%s", w.Code, w.Body.String())
	}
	data3 := body["data"].(map[string]any)
	if data3["truncated"] != false {
		t.Fatalf("page 3 expected truncated=false: %+v", data3)
	}
	if _, hasNext := data3["next_offset"]; hasNext {
		t.Fatalf("page 3 expected no next_offset: %+v", data3)
	}
	page3Meta := data3["pagination"].(map[string]any)
	if page3Meta["total_count"].(float64) != 5 || page3Meta["total_count_accuracy"] != "exact" || page3Meta["has_more"] != false {
		t.Fatalf("page 3 pagination = %+v", page3Meta)
	}
}

func TestGetTopologyWithholdsNextOffsetPastMaxOffsetCap(t *testing.T) {
	t.Parallel()
	const totalNeighbors = TopologyMaxSectionOffset + 6
	neighbors := make([]any, 0, totalNeighbors)
	for i := 0; i < totalNeighbors; i++ {
		neighbors = append(neighbors, map[string]any{
			"neighbor_id": fmt.Sprintf("svc-%04d", i), "neighbor_label": "KubernetesService",
			"evidence_source": "reducer/kubernetes-topology", "resolution_method": "selector_match",
		})
	}
	graph := &fakeGraph{rowsFor: map[string][]map[string]any{
		"MATCH (a)<-[rl:SELECTS_POD]-(m:KubernetesService)\n": {{"neighbors": neighbors, "withheld": int64(0)}},
	}}
	h := topologyHandler([]ResourceRow{liveRow("c1", "n", "Deployment", "api", "o1")}, graph)

	w, body := serve(t, h, "/api/v0/kubernetes/topology/o1?limit=10&offset=995", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	data := body["data"].(map[string]any)
	if data["truncated"] != true {
		t.Fatalf("expected truncated=true near offset cap: %+v", data)
	}
	if _, hasNext := data["next_offset"]; hasNext {
		t.Fatalf("expected next_offset withheld past cap %d, got %v", TopologyMaxSectionOffset, data["next_offset"])
	}
	pageMeta := data["pagination"].(map[string]any)
	if pageMeta["has_more"] != true {
		t.Fatalf("expected pagination.has_more=true: %+v", pageMeta)
	}
	if _, hasNextArgs := pageMeta["next_args"]; hasNextArgs {
		t.Fatalf("expected pagination.next_args withheld past cap, got %+v", pageMeta["next_args"])
	}
}

func TestGetTopologyUnmappedKindReturnsAnchorWithOmission(t *testing.T) {
	t.Parallel()
	graph := &fakeGraph{}
	rows := []ResourceRow{liveRow("c1", "n", "ConfigMap", "cfg", "o9")}
	w, body := serve(t, topologyHandler(rows, graph), "/api/v0/kubernetes/topology/o9", nil)
	if w.Code != http.StatusOK || len(graph.seen) != 0 {
		t.Fatalf("status=%d graph calls=%d", w.Code, len(graph.seen))
	}
	if !strings.Contains(fmt.Sprint(body["truth"]), "graph") {
		t.Fatalf("missing graph omission: %v", body["truth"])
	}
}

func TestBindRepoLiveObjectsMergesBothStatements(t *testing.T) {
	t.Parallel()
	graph := &fakeGraph{rowsFor: map[string][]map[string]any{
		"RETURN DISTINCT app.cluster_id": {{"cluster_id": "c1", "uid": "app-1"}},
		"RETURN DISTINCT w.cluster_id":   {{"cluster_id": "c1", "uid": "w-1"}, {"cluster_id": "c1", "uid": "app-1"}},
	}}
	binding, err := GraphTopologyReader{Graph: graph}.BindRepoLiveObjects(context.Background(), "repo-1", ResourceGrant{AllScopes: true}, 10)
	if err != nil || len(binding.Keys) != 2 || binding.Truncated {
		t.Fatalf("binding = %+v err=%v", binding, err)
	}
	if len(graph.seen) != 2 {
		t.Fatalf("statements run = %d, want 2", len(graph.seen))
	}
}

func TestNewGraphReadersNilWithoutGraph(t *testing.T) {
	t.Parallel()
	binder, reader := NewGraphReaders(nil)
	if binder != nil || reader != nil {
		t.Fatalf("readers without a graph = %v %v, want nil interfaces", binder, reader)
	}
	binder, reader = NewGraphReaders(&fakeGraph{})
	if binder == nil || reader == nil {
		t.Fatal("readers with a graph are nil")
	}
}

// TestTopologyEdgeHopsProjectEveryWriterResolutionProperty pins that an
// edge hop reports the resolution its writer actually stamps: topology and
// bridge edges set resolution_method, RUNS_IMAGE sets resolution_mode
// (edge/writer/kubernetes_correlation.go), and
// SECRETS_IAM_USES_SERVICE_ACCOUNT sets only confidence
// (cloud/aws/iam/secrets_graph_writer.go). Reading resolution_method alone
// returned null for the last two.
func TestTopologyEdgeHopsProjectEveryWriterResolutionProperty(t *testing.T) {
	t.Parallel()
	const want = "coalesce(rl.resolution_method, rl.resolution_mode, rl.confidence, '') AS resolution_method"
	for label, hops := range topologyHops {
		for i, h := range hops {
			stmt := TopologyCypherFor(label)[i]
			if h.resolution != "" {
				continue
			}
			if !strings.Contains(stmt, want) {
				t.Errorf("%s %v does not project every resolution property:\n%s", label, h.path, stmt)
			}
		}
	}
}
