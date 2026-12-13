// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repository

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/repository"
	"github.com/eshu-hq/eshu/go/internal/query/testutil"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/content"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/graph"
)

// contextDegradedReadMarkers maps each auxiliary graph read the repository
// context handler runs to a fragment of its Cypher and the partial reason the
// response must carry when that read fails (#6810).
var contextDegradedReadMarkers = []struct {
	name   string
	marker string
	reason string
}{
	{"consumers", "AS consumer_name", consumersReadDegradedReason},
	{"relationship_overview", "rel.rationale AS rationale", relationshipOverviewReadDegradedReason},
	{"relationships", "AS target_name,", relationshipsReadDegradedReason},
	{"languages", "AS language", languagesReadDegradedReason},
	{"source_tool_breakdown", "AS source_tool", sourceToolBreakdownReadDegradedReason},
	{"entry_points", "(fn:Function)", entryPointsReadDegradedReason},
	{"api_surface", "endpoint.path AS path", apiSurfaceReadDegradedReason},
	{"runtime_declarations", "AS lowest_resolved_major", runtimeDeclarationsReadDegradedReason},
}

// TestRepositoryContextReportsDegradedGraphReads is the #6810 regression: a
// graph read that fails (deadline, unavailable backend) in an auxiliary
// context panel must surface as a named partial reason instead of rendering
// as an authoritative empty list. Every count read succeeds, so the response
// stays 200 and the failure is attributable only through partial_reasons.
func TestRepositoryContextReportsDegradedGraphReads(t *testing.T) {
	t.Parallel()

	readErr := errors.New("graph query exceeded its deadline")
	reader := graph.FakeGraphReader{
		RunSingleFn: func(_ context.Context, cypher string, _ map[string]any) (map[string]any, error) {
			if strings.Contains(cypher, "MATCH (r:Repository {id: $repo_id})") {
				return map[string]any{"id": "repository:repo-a", "name": "repo-a"}, nil
			}
			return nil, nil
		},
		RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
			for _, read := range contextDegradedReadMarkers {
				if strings.Contains(cypher, read.marker) {
					return nil, readErr
				}
			}
			if strings.Contains(cypher, "AS endpoint_count") {
				// A real endpoint count makes the handler issue the detail read,
				// which is the read that fails above.
				return []map[string]any{{"endpoint_count": int64(3)}}, nil
			}
			if strings.Contains(cypher, "RETURN count(") {
				return []map[string]any{{"count": int64(0)}}, nil
			}
			return nil, nil
		},
	}
	var logs bytes.Buffer
	handler := &Handler{Neo4j: reader, Logger: slog.New(slog.NewJSONHandler(&logs, nil))}
	req := httptest.NewRequest(http.MethodGet, "/api/v0/repositories/repository:repo-a/context", nil)
	req.SetPathValue("repo_id", "repository:repo-a")
	rec := httptest.NewRecorder()
	handler.getRepositoryContext(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	body := decodeRepositoryAuthzBody(t, rec)
	reasons := testutil.RequireStringAnySlice(t, body, "partial_reasons")
	for _, read := range contextDegradedReadMarkers {
		if !testutil.AnySliceContains(reasons, read.reason) {
			t.Errorf("%s read failed but partial_reasons = %#v lacks %q", read.name, reasons, read.reason)
		}
		if !strings.Contains(logs.String(), `"failure_class":"`+read.reason+`"`) {
			t.Errorf("%s read failed but no stage log carries failure_class=%s; logs = %s", read.name, read.reason, logs.String())
		}
	}
	for _, key := range []string{"consumers", "relationships", "languages", "entry_points"} {
		if rows, ok := body[key].([]any); !ok || len(rows) != 0 {
			t.Errorf("%s = %#v, want an empty list alongside its partial reason", key, body[key])
		}
	}
}

// TestRepositoryContextEmptyReadsAreNotDegraded is the other half: a healthy
// read that returns no rows is a true empty answer and must not add a reason.
func TestRepositoryContextEmptyReadsAreNotDegraded(t *testing.T) {
	t.Parallel()

	reader := graph.FakeGraphReader{
		RunSingleFn: func(_ context.Context, cypher string, _ map[string]any) (map[string]any, error) {
			if strings.Contains(cypher, "MATCH (r:Repository {id: $repo_id})") {
				return map[string]any{"id": "repository:repo-a", "name": "repo-a"}, nil
			}
			return nil, nil
		},
		RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
			if strings.Contains(cypher, "RETURN count(") {
				return []map[string]any{{"count": int64(0)}}, nil
			}
			return []map[string]any{}, nil
		},
	}
	var logs bytes.Buffer
	handler := &Handler{Neo4j: reader, Logger: slog.New(slog.NewJSONHandler(&logs, nil))}
	req := httptest.NewRequest(http.MethodGet, "/api/v0/repositories/repository:repo-a/context", nil)
	req.SetPathValue("repo_id", "repository:repo-a")
	rec := httptest.NewRecorder()
	handler.getRepositoryContext(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	body := decodeRepositoryAuthzBody(t, rec)
	reasons := testutil.RequireStringAnySlice(t, body, "partial_reasons")
	for _, read := range contextDegradedReadMarkers {
		if testutil.AnySliceContains(reasons, read.reason) {
			t.Errorf("healthy empty %s read reported %q in partial_reasons = %#v", read.name, read.reason, reasons)
		}
	}
	if strings.Contains(logs.String(), "failure_class") {
		t.Errorf("healthy empty reads emitted a failure_class stage log; logs = %s", logs.String())
	}
}

// TestRepositoryContextReportsDegradedDeployableUnitRead covers the read that
// only runs on the read-model-primary path: with a relationship read model
// available from the content store, a failed CORRELATES_DEPLOYABLE_UNIT graph
// supplement must surface as deployable_unit_relationships_read_degraded
// while the read-model relationships and consumers still render.
func TestRepositoryContextReportsDegradedDeployableUnitRead(t *testing.T) {
	t.Parallel()

	readErr := errors.New("graph query exceeded its deadline")
	reader := graph.FakeGraphReader{
		RunSingleFn: func(_ context.Context, cypher string, _ map[string]any) (map[string]any, error) {
			if strings.Contains(cypher, "MATCH (r:Repository {id: $repo_id})") {
				return map[string]any{"id": "repository:repo-a", "name": "repo-a"}, nil
			}
			return nil, nil
		},
		RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
			if strings.Contains(cypher, "CORRELATES_DEPLOYABLE_UNIT]->(target:Repository)") || strings.Contains(cypher, "CORRELATES_DEPLOYABLE_UNIT]-(source:Repository)") {
				return nil, readErr
			}
			if strings.Contains(cypher, "AS endpoint_count") {
				// The API surface's count read fails here (the detail read fails
				// in TestRepositoryContextReportsDegradedGraphReads), so both of
				// its error branches are covered.
				return nil, readErr
			}
			if strings.Contains(cypher, "RETURN count(") {
				return []map[string]any{{"count": int64(0)}}, nil
			}
			return []map[string]any{}, nil
		},
	}
	content := content.FakePortContentStore{
		RelationshipReadModel: repository.RepositoryRelationshipReadModel{
			Available: true,
			Relationships: []map[string]any{{
				"direction": "outgoing", "type": "DEPENDS_ON",
				"source_id": "repository:repo-a", "source_name": "repo-a",
				"target_id": "repository:repo-b", "target_name": "repo-b",
			}},
			Consumers: []map[string]any{{"id": "repository:repo-c", "name": "repo-c"}},
		},
	}
	var logs bytes.Buffer
	handler := &Handler{Neo4j: reader, Content: content, Logger: slog.New(slog.NewJSONHandler(&logs, nil))}
	req := httptest.NewRequest(http.MethodGet, "/api/v0/repositories/repository:repo-a/context", nil)
	req.SetPathValue("repo_id", "repository:repo-a")
	rec := httptest.NewRecorder()
	handler.getRepositoryContext(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	body := decodeRepositoryAuthzBody(t, rec)
	reasons := testutil.RequireStringAnySlice(t, body, "partial_reasons")
	for _, reason := range []string{deployableUnitRelationshipsReadDegradedReason, apiSurfaceReadDegradedReason} {
		if !testutil.AnySliceContains(reasons, reason) {
			t.Fatalf("partial_reasons = %#v, want %q", reasons, reason)
		}
		if !strings.Contains(logs.String(), `"failure_class":"`+reason+`"`) {
			t.Fatalf("no stage log carries failure_class=%s; logs = %s", reason, logs.String())
		}
	}
	if !strings.Contains(logs.String(), `"stage":"deployable_unit_relationships"`) {
		t.Fatalf("logs missing the deployable_unit_relationships stage; logs = %s", logs.String())
	}
	for _, reason := range []string{relationshipsReadDegradedReason, relationshipOverviewReadDegradedReason, consumersReadDegradedReason} {
		if testutil.AnySliceContains(reasons, reason) {
			t.Errorf("read-model-served panel reported %q; partial_reasons = %#v", reason, reasons)
		}
	}
	if consumers, ok := body["consumers"].([]any); !ok || len(consumers) != 1 {
		t.Fatalf("consumers = %#v, want the one read-model consumer", body["consumers"])
	}
}

func TestContextHelpersEnforceCypherLimitAndTruncation(t *testing.T) {
	t.Parallel()

	params := map[string]any{"repo_id": "repository:repo-a"}
	cases := []struct {
		name      string
		wantLimit int
		row       map[string]any
		call      func(reader graph.FakeRepoGraphReader) ([]map[string]any, bool, bool)
	}{
		{
			name:      "entry_points",
			wantLimit: repoEntryPointsLimit,
			row:       map[string]any{"name": "main", "relative_path": "cmd/main.go", "language": "go"},
			call: func(reader graph.FakeRepoGraphReader) ([]map[string]any, bool, bool) {
				return queryRepoEntryPointsBounded(t.Context(), reader, nil, params)
			},
		},
		{
			name:      "language_distribution",
			wantLimit: repoLanguageDistributionLimit,
			row:       map[string]any{"language": "go", "file_count": int64(3)},
			call: func(reader graph.FakeRepoGraphReader) ([]map[string]any, bool, bool) {
				return queryRepoLanguageDistribution(t.Context(), reader, params)
			},
		},
		{
			name:      "dependencies",
			wantLimit: repoDependenciesLimit,
			row:       map[string]any{"type": "DEPENDS_ON", "target_name": "dep", "target_id": "repository:dep"},
			call: func(reader graph.FakeRepoGraphReader) ([]map[string]any, bool, bool) {
				return queryRepoDependenciesBounded(t.Context(), reader, params)
			},
		},
		{
			name:      "relationship_overview",
			wantLimit: repoRelationshipOverviewDirectionLimit,
			row:       map[string]any{"direction": "outgoing", "type": "DEPENDS_ON", "source_name": "a", "source_id": "repository:repo-a", "target_name": "b", "target_id": "repository:b"},
			call: func(reader graph.FakeRepoGraphReader) ([]map[string]any, bool, bool) {
				return queryRepoRelationshipOverview(t.Context(), reader, params)
			},
		},
		{
			name:      "source_tool_breakdown",
			wantLimit: repoSourceToolBreakdownLimit,
			row:       map[string]any{"source_tool": "go_mod", "edge_count": int64(2)},
			call: func(reader graph.FakeRepoGraphReader) ([]map[string]any, bool, bool) {
				return queryRepoSourceToolBreakdownBounded(t.Context(), reader, params)
			},
		},
		{
			name:      "consumers",
			wantLimit: repoConsumersLimit,
			row:       map[string]any{"consumer_name": "consumer", "consumer_id": "repository:consumer"},
			call: func(reader graph.FakeRepoGraphReader) ([]map[string]any, bool, bool) {
				return queryRepoConsumers(t.Context(), reader, params)
			},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var cyphers []string
			var gotLimits []any
			reader := graph.FakeRepoGraphReader{
				RunFn: func(_ context.Context, cypher string, gotParams map[string]any) ([]map[string]any, error) {
					cyphers = append(cyphers, cypher)
					gotLimits = append(gotLimits, gotParams["limit"])
					overflow := make([]map[string]any, tc.wantLimit+1)
					for i := range overflow {
						overflow[i] = tc.row
					}
					return overflow, nil
				},
			}
			rows, degraded, truncated := tc.call(reader)
			if degraded {
				t.Fatalf("%s degraded = true, want false", tc.name)
			}
			if !truncated {
				t.Fatalf("%s truncated = false, want true", tc.name)
			}
			wantRows := tc.wantLimit
			if tc.name == "relationship_overview" {
				wantRows = tc.wantLimit * 2
			}
			if len(rows) != wantRows {
				t.Fatalf("%s len(rows) = %d, want %d", tc.name, len(rows), wantRows)
			}
			for i, cypher := range cyphers {
				if !strings.Contains(cypher, "LIMIT $limit") {
					t.Fatalf("%s query %d missing LIMIT $limit:\n%s", tc.name, i, cypher)
				}
				if gotLimits[i] != tc.wantLimit+1 {
					t.Fatalf("%s query %d $limit = %#v, want %d", tc.name, i, gotLimits[i], tc.wantLimit+1)
				}
			}
		})
	}
}

func TestContextHelpersPushTenantGrantAndDeterministicTieBreakers(t *testing.T) {
	t.Parallel()

	scopedCtx := auth.ContextWithAuthContext(t.Context(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		TenantID:             "tenant-a",
		WorkspaceID:          "ws-a",
		SubjectClass:         "team",
		SubjectIDHash:        "sha256:team-a",
		PolicyRevisionHash:   "sha256:policy",
		AllowedRepositoryIDs: []string{"repository:repo-a", "repository:allowed"},
	})
	params := map[string]any{"repo_id": "repository:repo-a"}

	t.Run("dependencies pushes grant before LIMIT and hides ungranted truncation", func(t *testing.T) {
		t.Parallel()
		var gotCypher string
		var gotParams map[string]any
		reader := graph.FakeRepoGraphReader{
			RunFn: func(_ context.Context, cypher string, p map[string]any) ([]map[string]any, error) {
				gotCypher = cypher
				gotParams = p
				rows := make([]map[string]any, 0, repoDependenciesLimit+2)
				for i := 0; i < repoDependenciesLimit+1; i++ {
					rows = append(rows, map[string]any{"type": "DEPENDS_ON", "target_name": "other", "target_id": "repository:other"})
				}
				rows = append(rows, map[string]any{"type": "DEPENDS_ON", "target_name": "allowed", "target_id": "repository:allowed"})
				return rows, nil
			},
		}
		rows, degraded, truncated := queryRepoDependenciesBounded(scopedCtx, reader, params)
		if degraded {
			t.Fatal("degraded = true, want false")
		}
		if truncated {
			t.Fatal("truncated = true, want false when only ungranted rows exceed limit")
		}
		if len(rows) != 1 {
			t.Fatalf("len(rows) = %d, want 1", len(rows))
		}
		if !strings.Contains(gotCypher, "$allowed_repository_ids") || !strings.Contains(gotCypher, "target_id") {
			t.Fatalf("dependencies cypher missing grant predicate or tie-breaker:\n%s", gotCypher)
		}
		if _, ok := gotParams["allowed_repository_ids"]; !ok {
			t.Fatalf("missing allowed_repository_ids param: %#v", gotParams)
		}
	})

	t.Run("consumers pushes grant before LIMIT and hides ungranted truncation", func(t *testing.T) {
		t.Parallel()
		var gotCypher string
		reader := graph.FakeRepoGraphReader{
			RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
				gotCypher = cypher
				rows := make([]map[string]any, 0, repoConsumersLimit+2)
				for i := 0; i < repoConsumersLimit+1; i++ {
					rows = append(rows, map[string]any{"consumer_name": "other", "consumer_id": "repository:other"})
				}
				rows = append(rows, map[string]any{"consumer_name": "allowed", "consumer_id": "repository:allowed"})
				return rows, nil
			},
		}
		rows, degraded, truncated := queryRepoConsumers(scopedCtx, reader, params)
		if degraded || truncated || len(rows) != 1 {
			t.Fatalf("consumers got (len=%d, degraded=%v, truncated=%v), want (1, false, false)", len(rows), degraded, truncated)
		}
		if !strings.Contains(gotCypher, "$allowed_repository_ids") || !strings.Contains(gotCypher, "ORDER BY consumer_name, consumer_id") {
			t.Fatalf("consumers cypher missing grant predicate or tie-breaker:\n%s", gotCypher)
		}
	})

	t.Run("relationship_overview pushes grant and tie-breakers on both directions", func(t *testing.T) {
		t.Parallel()
		var cyphers []string
		reader := graph.FakeRepoGraphReader{
			RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
				cyphers = append(cyphers, cypher)
				return []map[string]any{}, nil
			},
		}
		_, degraded, truncated := queryRepoRelationshipOverview(scopedCtx, reader, params)
		if degraded || truncated {
			t.Fatalf("unexpected degraded=%v truncated=%v", degraded, truncated)
		}
		if len(cyphers) != 2 {
			t.Fatalf("len(cyphers) = %d, want 2", len(cyphers))
		}
		for i, c := range cyphers {
			if !strings.Contains(c, "$allowed_repository_ids") || !strings.Contains(c, "resolved_id") {
				t.Fatalf("direction %d cypher missing grant predicate or tie-breaker:\n%s", i, c)
			}
		}
	})

	t.Run("entry_points and language_distribution include deterministic tie-breakers", func(t *testing.T) {
		t.Parallel()
		var epCypher, langCypher string
		reader := graph.FakeRepoGraphReader{
			RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
				if strings.Contains(cypher, "fn:Function") {
					epCypher = cypher
				}
				if strings.Contains(cypher, "file_count") {
					langCypher = cypher
				}
				return nil, nil
			},
		}
		_, _, _ = queryRepoEntryPointsBounded(t.Context(), reader, nil, params)
		_, _, _ = queryRepoLanguageDistribution(t.Context(), reader, params)
		if !strings.Contains(epCypher, "ORDER BY fn.name, f.relative_path") {
			t.Fatalf("entry_points cypher missing tie-breaker:\n%s", epCypher)
		}
		if !strings.Contains(langCypher, "ORDER BY file_count DESC, language") {
			t.Fatalf("language_distribution cypher missing tie-breaker:\n%s", langCypher)
		}
	})
}
