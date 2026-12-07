// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package entity

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/infra/fulltext"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/graph"
)

type readyFulltextProbe struct{}

func (readyFulltextProbe) Run(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
	if strings.Contains(cypher, "SHOW INDEXES") {
		return []map[string]any{{"state": "ONLINE"}}, nil
	}
	return []map[string]any{{"c": int64(0)}}, nil
}

func newReadyCloudResourceFulltextReader(t *testing.T, enabled bool) *fulltext.Reader {
	t.Helper()
	readiness := fulltext.NewReadiness(readyFulltextProbe{}, nil, nil)
	if !readiness.Refresh(context.Background()).Ready {
		t.Fatal("readiness not ready")
	}
	return &fulltext.Reader{Enabled: enabled, Readiness: readiness}
}

func TestResolveEntityCloudResourceExactFillsLimitSkipsPrefix(t *testing.T) {
	t.Parallel()

	var seen []string
	handler := &Handler{
		GraphBackend: querycontract.GraphBackendNeo4j,
		Neo4j: graph.FakeGraphReader{RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
			seen = append(seen, cypher)
			if strings.Contains(cypher, "STARTS WITH") {
				t.Fatalf("prefix query ran even though exact seeks already filled limit+1:\n%s", cypher)
			}
			if strings.Contains(cypher, "n.name = $name") {
				return []map[string]any{
					{"id": "cloud:1", "labels": []any{"CloudResource"}, "name": "orders"},
					{"id": "cloud:2", "labels": []any{"CloudResource"}, "name": "orders"},
				}, nil
			}
			return nil, nil
		}},
		Profile: querycontract.ProfileLocalAuthoritative,
	}

	rec := doCloudResourceResolve(handler, `{"name":"orders","type":"cloud_resource","limit":1}`, allScopesContext(context.Background()))
	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d body=%s", got, want, rec.Body.String())
	}
	assertNoCypherCallToken(t, seen)

	body := testutil.DecodeResponseBody(t, rec)
	if got := body["truncated"]; got != true {
		t.Fatalf("truncated = %#v, want true", got)
	}
	entities := body["entities"].([]any)
	if len(entities) != 1 || entities[0].(map[string]any)["id"] != "cloud:1" {
		t.Fatalf("entities = %#v, want [cloud:1]", entities)
	}
}

func TestResolveEntityCloudResourceOptionalFulltextFallback(t *testing.T) {
	t.Parallel()

	t.Run("enabled_and_ready_on_neo4j_runs_after_exact_and_prefix", func(t *testing.T) {
		t.Parallel()
		var ftSeen bool
		handler := &Handler{
			GraphBackend:   querycontract.GraphBackendNeo4j,
			InfraSearchKey: newReadyCloudResourceFulltextReader(t, true),
			Neo4j: graph.FakeGraphReader{RunFn: func(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
				switch {
				case strings.Contains(cypher, "db.index.fulltext.queryNodes('infra_search_key_ft'"):
					ftSeen = true
					if !strings.Contains(cypher, "n:CloudResource") || !strings.Contains(cypher, "aws_appsync_api_key") {
						t.Fatalf("fulltext query missing CloudResource or legacy key guard:\n%s", cypher)
					}
					if _, ok := params[fulltext.LuceneParam]; !ok {
						t.Fatalf("fulltext query missing %q param: %#v", fulltext.LuceneParam, params)
					}
					return []map[string]any{{
						"id": "cloud:ft-hit", "labels": []any{"CloudResource"}, "name": "my-orders-cluster",
					}}, nil
				case strings.Contains(cypher, "n.name = $name"):
					return []map[string]any{{
						"id": "cloud:exact-hit", "labels": []any{"CloudResource"}, "name": "orders",
					}}, nil
				default:
					return nil, nil
				}
			}},
			Profile: querycontract.ProfileLocalAuthoritative,
		}
		rec := doCloudResourceResolve(handler, `{"name":"orders","type":"cloud_resource","limit":5}`, allScopesContext(context.Background()))
		if got, want := rec.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d body=%s", got, want, rec.Body.String())
		}
		if !ftSeen {
			t.Fatal("expected optional fulltext fallback to run when enabled+ready and exact+prefix < limit+1")
		}
		body := testutil.DecodeResponseBody(t, rec)
		entities := body["entities"].([]any)
		if len(entities) != 2 {
			t.Fatalf("len(entities) = %d, want 2 (%#v)", len(entities), entities)
		}
		if entities[0].(map[string]any)["id"] != "cloud:exact-hit" || entities[1].(map[string]any)["id"] != "cloud:ft-hit" {
			t.Fatalf("unexpected ordering = %#v, want exact before fulltext", entities)
		}
	})

	t.Run("disabled_or_non_neo4j_never_emits_call", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name    string
			backend querycontract.GraphBackend
			reader  *fulltext.Reader
		}{
			{"nil_reader_neo4j", querycontract.GraphBackendNeo4j, nil},
			{"disabled_reader_neo4j", querycontract.GraphBackendNeo4j, newReadyCloudResourceFulltextReader(t, false)},
			{"enabled_reader_nornicdb", querycontract.GraphBackendNornicDB, newReadyCloudResourceFulltextReader(t, true)},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				var seen []string
				handler := &Handler{
					GraphBackend:   tc.backend,
					InfraSearchKey: tc.reader,
					Neo4j: graph.FakeGraphReader{RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
						seen = append(seen, cypher)
						return nil, nil
					}},
					Profile: querycontract.ProfileLocalAuthoritative,
				}
				rec := doCloudResourceResolve(handler, `{"name":"orders","type":"cloud_resource","limit":5}`, allScopesContext(context.Background()))
				if got, want := rec.Code, http.StatusOK; got != want {
					t.Fatalf("status = %d, want %d body=%s", got, want, rec.Body.String())
				}
				assertNoCypherCallToken(t, seen)
			})
		}
	})
}

func TestResolveEntityCloudResourceNameFallbackAndOmitEmptyOptionalFields(t *testing.T) {
	t.Parallel()

	handler := &Handler{
		GraphBackend: querycontract.GraphBackendNeo4j,
		Neo4j: graph.FakeGraphReader{RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
			if strings.Contains(cypher, "n.arn = $name") {
				return []map[string]any{{
					"id":            "cloud:arn-only",
					"labels":        []any{"CloudResource"},
					"name":          "",
					"resource_id":   "",
					"arn":           "arn:aws:sqs:us-east-1:123456789012:orders-q",
					"resource_type": "",
					"data_type":     "aws_sqs_queue",
					"provider":      "",
					"source_system": "aws",
				}}, nil
			}
			return nil, nil
		}},
		Profile: querycontract.ProfileLocalAuthoritative,
	}

	rec := doCloudResourceResolve(handler, `{"name":"arn:aws:sqs:us-east-1:123456789012:orders-q","type":"cloud_resource"}`, allScopesContext(context.Background()))
	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d body=%s", got, want, rec.Body.String())
	}
	body := testutil.DecodeResponseBody(t, rec)
	row := body["entities"].([]any)[0].(map[string]any)
	if got, want := row["name"], "arn:aws:sqs:us-east-1:123456789012:orders-q"; got != want {
		t.Fatalf("name fallback = %#v, want %q", got, want)
	}
	if got, want := row["resource_type"], "aws_sqs_queue"; got != want {
		t.Fatalf("resource_type fallback from data_type = %#v, want %q", got, want)
	}
	if got, want := row["provider"], "aws"; got != want {
		t.Fatalf("provider fallback from source_system = %#v, want %q", got, want)
	}
	for _, omitted := range []string{"resource_id", "account_id", "region", "environment", "repo_id", "repo_name"} {
		if _, present := row[omitted]; present {
			t.Fatalf("empty optional field %q must be omitted, got %#v", omitted, row[omitted])
		}
	}
}
