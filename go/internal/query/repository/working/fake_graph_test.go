// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package working

import (
	"context"
	"sort"
	"strings"
	"sync"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// fakeEdge is one Repository-to-Repository edge in a fixture, seen from the
// anchor repository.
type fakeEdge struct {
	otherID      string
	otherName    string
	relType      string
	evidenceType string
	sourceTool   string
	ciKind       bool
}

// fakePlatformLink is one aggregated Claim -> XRD repository link.
type fakePlatformLink struct {
	otherID    string
	otherName  string
	xrdCount   int
	claimCount int
}

// fakeEnvRow is one aggregated environment row.
type fakeEnvRow struct {
	environment   string
	sourceRepoID  string
	workloadCount int
	instanceCount int
	evidenceCount int
}

// fakeFixture is the graph state a fake reader answers for one anchor repo.
type fakeFixture struct {
	repoID             string
	repoName           string
	outgoing           []fakeEdge
	incoming           []fakeEdge
	providers          []fakePlatformLink
	consumers          []fakePlatformLink
	instanceEnvs       []fakeEnvRow
	ownedEvidenceEnvs  []fakeEnvRow
	targetEvidenceEnvs []fakeEnvRow
	failOn             string
	failErr            error
}

type recordedCall struct {
	cypher string
	params map[string]any
}

// fakeGraph answers the working-context queries from a fixture. It honors
// $scan_limit and the caller grant the way the Cypher does, so a passing test
// proves the handler relies on bounded, grant-filtered reads rather than
// trimming an unbounded result in Go.
type fakeGraph struct {
	mu      sync.Mutex
	calls   []recordedCall
	fixture fakeFixture
}

func (f *fakeGraph) record(cypher string, params map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, recordedCall{cypher: cypher, params: querycontract.CopyMap(params)})
}

func (f *fakeGraph) recorded() []recordedCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedCall(nil), f.calls...)
}

func (f *fakeGraph) RunSingle(_ context.Context, cypher string, params map[string]any) (map[string]any, error) {
	f.record(cypher, params)
	if f.fixture.failOn != "" && strings.Contains(cypher, f.fixture.failOn) {
		return nil, f.fixture.failErr
	}
	if params["repo_id"] != f.fixture.repoID {
		return nil, nil
	}
	return map[string]any{"id": f.fixture.repoID, "name": f.fixture.repoName, "repo_slug": "acme/" + f.fixture.repoName}, nil
}

func (f *fakeGraph) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	f.record(cypher, params)
	if f.fixture.failOn != "" && strings.Contains(cypher, f.fixture.failOn) {
		return nil, f.fixture.failErr
	}
	if params["repo_id"] != f.fixture.repoID {
		return nil, nil
	}
	allowed := grantFromParams(params)
	limit := intParam(params, "scan_limit")
	switch {
	case strings.Contains(cypher, "AS reverse_dependents"):
		seen := map[string]struct{}{}
		for _, edge := range f.fixture.incoming {
			if allowed(edge.otherID) {
				seen[edge.otherID] = struct{}{}
			}
		}
		return []map[string]any{{"reverse_dependents": int64(len(seen))}}, nil
	case strings.Contains(cypher, "-[rel:") && strings.Contains(cypher, "]->(other:Repository)"):
		return edgeRows(f.fixture.outgoing, allowed, limit), nil
	case strings.Contains(cypher, "<-[rel:"):
		return edgeRows(f.fixture.incoming, allowed, limit), nil
	case strings.Contains(cypher, "-[:SATISFIED_BY]->(xrd:CrossplaneXRD)"):
		return platformRows(f.fixture.providers, allowed, limit), nil
	case strings.Contains(cypher, "<-[:SATISFIED_BY]-(claim:K8sResource)"):
		return platformRows(f.fixture.consumers, allowed, limit), nil
	case strings.Contains(cypher, "(inst:WorkloadInstance)"):
		return envRows(f.fixture.instanceEnvs, limit, true), nil
	case strings.Contains(cypher, "(r:Repository {id: $repo_id})-[:HAS_DEPLOYMENT_EVIDENCE]->"):
		return envRows(f.fixture.ownedEvidenceEnvs, limit, false), nil
	case strings.Contains(cypher, "-[:EVIDENCES_REPOSITORY_RELATIONSHIP]->(r:Repository {id: $repo_id})"):
		targetAllowed := allowed
		if !strings.Contains(cypher, "$allowed_repository_ids") {
			targetAllowed = func(string) bool { return true }
		}
		return targetEnvRows(f.fixture.targetEvidenceEnvs, targetAllowed, limit), nil
	}
	return nil, nil
}

func grantFromParams(params map[string]any) func(string) bool {
	ids, scoped := params["allowed_repository_ids"].([]string)
	if !scoped {
		return func(string) bool { return true }
	}
	set := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		set[id] = struct{}{}
	}
	return func(id string) bool {
		_, ok := set[id]
		return ok
	}
}

func intParam(params map[string]any, key string) int {
	switch v := params[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	}
	return 1 << 30
}

func edgeRows(edges []fakeEdge, allowed func(string) bool, limit int) []map[string]any {
	type group struct {
		name  string
		edges []any
	}
	groups := map[string]*group{}
	for _, edge := range edges {
		if !allowed(edge.otherID) {
			continue
		}
		g, ok := groups[edge.otherID]
		if !ok {
			g = &group{name: edge.otherName}
			groups[edge.otherID] = g
		}
		ci := ""
		if edge.ciKind {
			ci = "ci"
		}
		g.edges = append(g.edges, []any{edge.relType, edge.evidenceType, edge.sourceTool, ci})
	}
	ids := make([]string, 0, len(groups))
	for id := range groups {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		if groups[ids[i]].name != groups[ids[j]].name {
			return groups[ids[i]].name < groups[ids[j]].name
		}
		return ids[i] < ids[j]
	})
	rows := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		if len(rows) >= limit {
			break
		}
		rows = append(rows, map[string]any{"other_id": id, "other_name": groups[id].name, "edges": groups[id].edges})
	}
	return rows
}

func platformRows(links []fakePlatformLink, allowed func(string) bool, limit int) []map[string]any {
	sorted := append([]fakePlatformLink(nil), links...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].otherName != sorted[j].otherName {
			return sorted[i].otherName < sorted[j].otherName
		}
		return sorted[i].otherID < sorted[j].otherID
	})
	rows := make([]map[string]any, 0, len(sorted))
	for _, link := range sorted {
		if !allowed(link.otherID) {
			continue
		}
		if len(rows) >= limit {
			break
		}
		rows = append(rows, map[string]any{
			"other_id": link.otherID, "other_name": link.otherName,
			"xrd_count": int64(link.xrdCount), "claim_count": int64(link.claimCount),
		})
	}
	return rows
}

func envRows(envs []fakeEnvRow, limit int, instances bool) []map[string]any {
	sorted := append([]fakeEnvRow(nil), envs...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].environment < sorted[j].environment })
	rows := make([]map[string]any, 0, len(sorted))
	for _, env := range sorted {
		if len(rows) >= limit {
			break
		}
		if instances {
			rows = append(rows, map[string]any{
				"environment": env.environment, "workload_count": int64(env.workloadCount), "instance_count": int64(env.instanceCount),
			})
			continue
		}
		rows = append(rows, map[string]any{"environment": env.environment, "evidence_count": int64(env.evidenceCount)})
	}
	return rows
}

func targetEnvRows(envs []fakeEnvRow, allowed func(string) bool, limit int) []map[string]any {
	counts := map[string]int{}
	for _, env := range envs {
		if env.sourceRepoID != "" && !allowed(env.sourceRepoID) {
			continue
		}
		counts[env.environment] += env.evidenceCount
	}
	names := make([]string, 0, len(counts))
	for name := range counts {
		names = append(names, name)
	}
	sort.Strings(names)
	rows := make([]map[string]any, 0, len(names))
	for _, name := range names {
		if len(rows) >= limit {
			break
		}
		rows = append(rows, map[string]any{"environment": name, "evidence_count": int64(counts[name])})
	}
	return rows
}
