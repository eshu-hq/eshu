// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// platformFilteredRepos keeps the repositories qualifying under the platform
// EXISTS signals found in cypher, evaluated against the fake's edges and
// contained labels. It derives directions, verbs, source_tool constraints,
// and labels from the emitted statement, so widening a direction or tool
// list in the handler changes the rows this fake returns.
func (f *ecosystemDependencyGraphFakeReader) platformFilteredRepos(cypher string) []map[string]any {
	out := make([]map[string]any, 0, len(f.repos))
	for _, repo := range f.repos {
		if f.platformQualifies(querycontract.StringVal(repo, "id"), cypher) {
			out = append(out, repo)
		}
	}
	return out
}

func (f *ecosystemDependencyGraphFakeReader) platformQualifies(repoID, cypher string) bool {
	for _, block := range strings.Split(cypher, "EXISTS {")[1:] {
		if end := strings.Index(block, " }"); end >= 0 {
			block = block[:end]
		}
		if label, ok := ecosystemPlatformBlockLabel(block); ok {
			for _, got := range f.labels[repoID] {
				if got == label {
					return true
				}
			}
			continue
		}
		verbs, tools, outgoing, incoming, ok := ecosystemPlatformBlockEdge(block)
		if !ok {
			continue
		}
		for _, edge := range f.edges {
			if !ecosystemPlatformEdgeMatches(edge, repoID, verbs, tools, outgoing, incoming) {
				continue
			}
			return true
		}
	}
	return false
}

// ecosystemPlatformBlockLabel extracts the contained entity label from a
// label EXISTS branch, reported only for REPO_CONTAINS/File/CONTAINS blocks.
func ecosystemPlatformBlockLabel(block string) (string, bool) {
	if !strings.Contains(block, "REPO_CONTAINS") || !strings.Contains(block, "(:File)") {
		return "", false
	}
	idx := strings.LastIndex(block, "(:")
	if idx < 0 {
		return "", false
	}
	rest := block[idx+2:]
	end := strings.Index(rest, ")")
	if end <= 0 {
		return "", false
	}
	return rest[:end], true
}

// ecosystemPlatformBlockEdge parses one repository-edge EXISTS branch: its
// direction relative to r, its verb set, and its optional source_tool set
// (nil means unconstrained).
func ecosystemPlatformBlockEdge(block string) (verbs, tools []string, outgoing, incoming, ok bool) {
	outgoing = strings.Contains(block, "MATCH (r)-[")
	incoming = strings.Contains(block, "MATCH (other:Repository)-[")
	if !outgoing && !incoming {
		return nil, nil, false, false, false
	}
	start := strings.Index(block, "-[")
	end := strings.Index(block[start:], "]->")
	if start < 0 || end < 0 {
		return nil, nil, false, false, false
	}
	spec := block[start+2 : start+end]
	spec = strings.TrimPrefix(spec, "rel:")
	spec = strings.TrimPrefix(spec, ":")
	verbs = strings.Split(spec, "|")
	if idx := strings.Index(block, "rel.source_tool IN ["); idx >= 0 {
		rest := block[idx+len("rel.source_tool IN ["):]
		closeIdx := strings.Index(rest, "]")
		if closeIdx < 0 {
			return nil, nil, false, false, false
		}
		for _, tool := range strings.Split(rest[:closeIdx], ",") {
			tools = append(tools, strings.Trim(strings.TrimSpace(tool), "'"))
		}
	} else if idx := strings.Index(block, "rel.source_tool = '"); idx >= 0 {
		rest := block[idx+len("rel.source_tool = '"):]
		closeIdx := strings.Index(rest, "'")
		if closeIdx < 0 {
			return nil, nil, false, false, false
		}
		tools = []string{rest[:closeIdx]}
	}
	return verbs, tools, outgoing, incoming, true
}

func ecosystemPlatformEdgeMatches(
	edge map[string]any, repoID string, verbs, tools []string, outgoing, incoming bool,
) bool {
	verbOK := false
	for _, verb := range verbs {
		if querycontract.StringVal(edge, "verb") == verb {
			verbOK = true
		}
	}
	if !verbOK {
		return false
	}
	if tools != nil {
		toolOK := false
		for _, tool := range tools {
			if querycontract.StringVal(edge, "source_tool") == tool {
				toolOK = true
			}
		}
		if !toolOK {
			return false
		}
	}
	src := querycontract.StringVal(edge, "source_id")
	tgt := querycontract.StringVal(edge, "target_id")
	if src == "" || tgt == "" || src == tgt {
		return false
	}
	return (outgoing && src == repoID) || (incoming && tgt == repoID)
}

func ecosystemPlatformRepo(name string) map[string]any {
	return map[string]any{
		"id": "repository:acme/" + name, "name": name, "repo_slug": "acme/" + name,
	}
}

func ecosystemPlatformEdge(src, tgt, verb, tool string) map[string]any {
	return map[string]any{
		"source_id": "repository:acme/" + src, "source_name": src, "source_slug": "acme/" + src,
		"target_id": "repository:acme/" + tgt, "target_name": tgt, "target_slug": "acme/" + tgt,
		"verb": verb, "source_tool": tool,
	}
}

func ecosystemPlatformNames(t *testing.T, reader *ecosystemDependencyGraphFakeReader) map[string]bool {
	t.Helper()
	handler := &InfraHandler{Profile: ProfileProduction, Neo4j: reader}
	rec := serveEcosystemDependencyGraph(t, handler,
		"/api/v0/ecosystem/dependency-graph?scope=platform&include_summaries=false")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	data := decodeEcosystemDependencyGraph(t, rec)
	repos, _ := data["repositories"].([]any)
	names := map[string]bool{}
	for _, raw := range repos {
		repo, _ := raw.(map[string]any)
		names[repo["name"].(string)] = true
	}
	if got := data["total_count"]; got != float64(len(names)) {
		t.Fatalf("total_count = %v, want %d platform repositories; data=%v", got, len(names), data)
	}
	return names
}

// TestPlatformHelmDeploysFromDoesNotPullConsumerApp proves behaviorally that
// a values-holder hub -[DEPLOYS_FROM helm]-> app edge does not classify the
// consumer app as platform, while a repository containing HelmChart does.
func TestPlatformHelmDeploysFromDoesNotPullConsumerApp(t *testing.T) {
	t.Parallel()
	reader := &ecosystemDependencyGraphFakeReader{
		evaluatePlatform: true,
		repos: []map[string]any{
			ecosystemPlatformRepo("hub"), ecosystemPlatformRepo("app"), ecosystemPlatformRepo("chart-repo"),
		},
		edges:  []map[string]any{ecosystemPlatformEdge("hub", "app", "DEPLOYS_FROM", "helm")},
		labels: map[string][]string{"repository:acme/chart-repo": {"HelmChart"}},
	}
	names := ecosystemPlatformNames(t, reader)
	if names["app"] {
		t.Fatalf("platform names = %v, want app excluded (helm DEPLOYS_FROM target is a consumer)", names)
	}
	if !names["chart-repo"] {
		t.Fatalf("platform names = %v, want chart-repo included via HelmChart label", names)
	}
	if len(names) != 1 {
		t.Fatalf("platform names = %v, want exactly {chart-repo}", names)
	}
}

// TestPlatformDiscoversConfigSplitsBySourceToolAndDirection proves an app's
// outgoing github_actions discovery excludes the app and includes the shared
// target, while a hub's outgoing argocd discovery includes only the hub.
func TestPlatformDiscoversConfigSplitsBySourceToolAndDirection(t *testing.T) {
	t.Parallel()
	reader := &ecosystemDependencyGraphFakeReader{
		evaluatePlatform: true,
		repos: []map[string]any{
			ecosystemPlatformRepo("app"), ecosystemPlatformRepo("shared-automation"),
			ecosystemPlatformRepo("argocd-hub"), ecosystemPlatformRepo("deployed-app"),
		},
		edges: []map[string]any{
			ecosystemPlatformEdge("app", "shared-automation", "DISCOVERS_CONFIG_IN", "github_actions"),
			ecosystemPlatformEdge("argocd-hub", "deployed-app", "DISCOVERS_CONFIG_IN", "argocd"),
		},
	}
	names := ecosystemPlatformNames(t, reader)
	want := map[string]bool{"shared-automation": true, "argocd-hub": true}
	if len(names) != len(want) {
		t.Fatalf("platform names = %v, want %v", names, want)
	}
	for name := range want {
		if !names[name] {
			t.Fatalf("platform names = %v, want %v", names, want)
		}
	}
}

// TestEcosystemTruthDistinguishesPagingFromEdgeCap proves an ordinary
// has_more page reports a clean paging truth reason without
// edges_truncated, while an edge-capped page sets edges_truncated and the
// bound-truncation truth reason.
func TestEcosystemTruthDistinguishesPagingFromEdgeCap(t *testing.T) {
	t.Parallel()
	const boundReason = "result truncated at the dependency-graph repository or edge bound"

	reader := ecosystemPaginationFixture(7)
	handler := &InfraHandler{Profile: ProfileProduction, Neo4j: reader}
	rec := serveEcosystemDependencyGraphEnveloped(t, handler,
		"/api/v0/ecosystem/dependency-graph?scope=all&include_summaries=false&limit=3")
	if rec.Code != http.StatusOK {
		t.Fatalf("paging status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	data := decodeEcosystemDependencyGraph(t, rec)
	if data["has_more"] != true || data["truncated"] != true {
		t.Fatalf("ordinary page has_more/truncated = %v/%v, want true/true", data["has_more"], data["truncated"])
	}
	if _, present := data["edges_truncated"]; present {
		t.Fatalf("ordinary page must omit edges_truncated; data=%v", data)
	}
	reason, _ := decodeEcosystemDependencyGraphTruth(t, rec)["reason"].(string)
	if strings.Contains(reason, boundReason) {
		t.Fatalf("ordinary page truth reason = %q, want a paging reason without the bound note", reason)
	}
	if !strings.Contains(reason, "next_cursor") {
		t.Fatalf("ordinary page truth reason = %q, want a next_cursor paging note", reason)
	}

	capped := &ecosystemDependencyGraphFakeReader{repos: []map[string]any{ecosystemPlatformRepo("src")}}
	for i := 0; i <= ecosystemDependencyGraphMaxEdges; i++ {
		target := fmt.Sprintf("target-%05d", i)
		capped.edges = append(capped.edges, ecosystemPlatformEdge("src", target, "USES_MODULE", "terraform"))
	}
	cappedHandler := &InfraHandler{Profile: ProfileProduction, Neo4j: capped}
	cappedRec := serveEcosystemDependencyGraphEnveloped(t, cappedHandler,
		"/api/v0/ecosystem/dependency-graph?scope=all&include_summaries=false")
	if cappedRec.Code != http.StatusOK {
		t.Fatalf("edge-capped status = %d, want 200", cappedRec.Code)
	}
	cappedData := decodeEcosystemDependencyGraph(t, cappedRec)
	if cappedData["edges_truncated"] != true || cappedData["truncated"] != true {
		t.Fatalf("edge-capped edges_truncated/truncated = %v/%v, want true/true",
			cappedData["edges_truncated"], cappedData["truncated"])
	}
	cappedReason, _ := decodeEcosystemDependencyGraphTruth(t, cappedRec)["reason"].(string)
	if !strings.Contains(cappedReason, boundReason) {
		t.Fatalf("edge-capped truth reason = %q, want the bound-truncation note", cappedReason)
	}
}

// ecosystemOrderedFakeReader returns repositories in exactly the order its
// fixture lists them, standing in for Cypher ORDER BY name, id output whose
// collation differs from a Go string sort on non-ASCII names.
type ecosystemOrderedFakeReader struct {
	repos []map[string]any
}

func (f *ecosystemOrderedFakeReader) RunSingle(
	_ context.Context, _ string, _ map[string]any,
) (map[string]any, error) {
	return nil, nil
}

func (f *ecosystemOrderedFakeReader) Run(
	_ context.Context, cypher string, params map[string]any,
) ([]map[string]any, error) {
	switch {
	case strings.Contains(cypher, "count(r) AS total_count"):
		return []map[string]any{{"total_count": len(f.repos)}}, nil
	case strings.Contains(cypher, "source_id"):
		return nil, nil
	default:
		rows := f.repos
		if strings.Contains(cypher, "$cursor_name") {
			return nil, nil
		}
		if limit, ok := params["limit"].(int); ok && limit > 0 && len(rows) > limit {
			rows = rows[:limit]
		}
		return rows, nil
	}
}

// TestNoMatchPagePreservesCypherOrderForNextCursor proves the no-match path
// keeps Cypher's row order, so next_cursor encodes the page's last Cypher
// row even when a Go sort would reorder a non-ASCII name.
func TestNoMatchPagePreservesCypherOrderForNextCursor(t *testing.T) {
	t.Parallel()
	reader := &ecosystemOrderedFakeReader{repos: []map[string]any{
		{"id": "repository:acme/eclair", "name": "éclair", "repo_slug": "acme/eclair"},
		{"id": "repository:acme/zebra", "name": "zebra", "repo_slug": "acme/zebra"},
	}}
	handler := &InfraHandler{Profile: ProfileProduction, Neo4j: reader}
	rec := serveEcosystemDependencyGraph(t, handler,
		"/api/v0/ecosystem/dependency-graph?scope=all&include_summaries=false&limit=1")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	data := decodeEcosystemDependencyGraph(t, rec)
	repos, _ := data["repositories"].([]any)
	if len(repos) != 1 {
		t.Fatalf("repositories = %v, want one page row", repos)
	}
	first, _ := repos[0].(map[string]any)
	if first["name"] != "éclair" {
		t.Fatalf("first repository = %v, want éclair in Cypher order (a Go sort returns zebra)", first["name"])
	}
	cursor, err := decodeEcosystemDependencyGraphCursor(data["next_cursor"].(string))
	if err != nil {
		t.Fatalf("decode next_cursor: %v", err)
	}
	if cursor.Name != "éclair" || cursor.ID != "repository:acme/eclair" {
		t.Fatalf("next_cursor = %+v, want the éclair row", cursor)
	}
}
