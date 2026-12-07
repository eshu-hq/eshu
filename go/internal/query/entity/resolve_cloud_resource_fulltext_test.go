// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package entity

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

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
					for _, pred := range []string{
						"coalesce(n.name, '') CONTAINS $name",
						"coalesce(n.resource_id, '') CONTAINS $name",
						"coalesce(n.arn, '') CONTAINS $name",
						"coalesce(n.uid, '') CONTAINS $name",
						"coalesce(n.id, '') CONTAINS $name",
					} {
						if !strings.Contains(cypher, pred) {
							t.Fatalf("fulltext query missing identifier recheck predicate %q (overflowed nodes would match unconditionally):\n%s", pred, cypher)
						}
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

func TestResolveEntityCloudResourceFulltextRejectsNonMatchingOverflowPredicate(t *testing.T) {
	t.Parallel()

	// Verify that buildCloudResourceFulltextQuery enforces the case-sensitive
	// identifier CONTAINS predicate so an overflowed node (infra_search_ovf='T')
	// whose name/resource_id/arn/uid/id do not contain $name cannot pass WHERE,
	// and ranks fulltext hits by score DESC with deterministic UID tie-break.
	ftCypher, ftParams := buildCloudResourceFulltextQuery("orders", "", map[string]any{"name": "orders", "limit": 5})
	if !strings.Contains(ftCypher, "YIELD node AS n, score\nWITH n, score\n") {
		t.Fatalf("buildCloudResourceFulltextQuery missing score projection:\n%s", ftCypher)
	}
	if !strings.Contains(ftCypher, "(coalesce(n.name, '') CONTAINS $name OR coalesce(n.resource_id, '') CONTAINS $name OR coalesce(n.arn, '') CONTAINS $name OR coalesce(n.uid, '') CONTAINS $name OR coalesce(n.id, '') CONTAINS $name)") {
		t.Fatalf("buildCloudResourceFulltextQuery missing grouped identifier predicate:\n%s", ftCypher)
	}
	if strings.Contains(ftCypher, "ORDER BY CASE") {
		t.Fatalf("buildCloudResourceFulltextQuery must not use ORDER BY CASE:\n%s", ftCypher)
	}
	if !strings.Contains(ftCypher, "ORDER BY score DESC, coalesce(n.uid, n.id) ASC\nLIMIT $limit") {
		t.Fatalf("buildCloudResourceFulltextQuery missing score-ordered LIMIT clause:\n%s", ftCypher)
	}
	if got, want := ftParams[fulltext.LuceneParam], "infra_search_key:*orders* OR infra_search_ovf:T"; got != want {
		t.Fatalf("lucene param = %q, want %q", got, want)
	}
}

func TestResolveEntityCloudResourceFulltextFallbackRedactsErrorAndEmitsSignal(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name             string
		err              error
		wantFailureClass string
	}{
		{
			name:             "deadline_classified",
			err:              fmt.Errorf("Neo.ClientError: MATCH (secret_cypher) WHERE x = 'secret': %w", querycontract.ErrGraphReadDeadline),
			wantFailureClass: "deadline",
		},
		{
			name:             "unavailable_classified",
			err:              fmt.Errorf("dial bolt://internal-host:7687: %w", querycontract.ErrGraphUnavailable),
			wantFailureClass: "graph_unavailable",
		},
		{
			name:             "driver_error_classified_without_raw_leak",
			err:              errors.New("Neo.ClientError.Statement.SyntaxError: CALL db.index.fulltext.queryNodes('secret_cypher')"),
			wantFailureClass: "graph_read_error",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var logBuf bytes.Buffer
			recorder := tracetest.NewSpanRecorder()
			tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
			defer func() { _ = tp.Shutdown(context.Background()) }()

			ctx, span := tp.Tracer("test").Start(allScopesContext(context.Background()), "POST /api/v0/entities/resolve")

			handler := &Handler{
				GraphBackend:   querycontract.GraphBackendNeo4j,
				InfraSearchKey: newReadyCloudResourceFulltextReader(t, true),
				Logger:         slog.New(slog.NewJSONHandler(&logBuf, nil)),
				Neo4j: graph.FakeGraphReader{RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
					if strings.Contains(cypher, "db.index.fulltext.queryNodes('infra_search_key_ft'") {
						return nil, tc.err
					}
					if strings.Contains(cypher, "n.name = $name") {
						return []map[string]any{{"id": "cloud:exact-hit", "name": "orders"}}, nil
					}
					return nil, nil
				}},
				Profile: querycontract.ProfileLocalAuthoritative,
			}

			entities, err := handler.ResolveCloudResourceEntities(ctx, "orders", "", 5)
			span.End()
			if err != nil {
				t.Fatalf("ResolveCloudResourceEntities() error = %v, want degraded success", err)
			}
			if len(entities) != 1 || entities[0]["id"] != "cloud:exact-hit" {
				t.Fatalf("entities = %#v, want exact-hit kept", entities)
			}

			logOut := logBuf.String()
			for _, forbidden := range []string{"secret_cypher", "internal-host", "SyntaxError", tc.err.Error()} {
				if strings.Contains(logOut, forbidden) {
					t.Fatalf("degraded fulltext log leaked raw driver text %q:\n%s", forbidden, logOut)
				}
			}
			for _, want := range []string{
				`"event_name":"query.cloud_resource_resolve.fulltext_fallback"`,
				`"failure_class":"` + tc.wantFailureClass + `"`,
			} {
				if !strings.Contains(logOut, want) {
					t.Fatalf("degraded fulltext log missing %s:\n%s", want, logOut)
				}
			}

			ended := recorder.Ended()
			if len(ended) != 1 {
				t.Fatalf("ended spans = %d, want 1", len(ended))
			}
			attrs := map[string]attribute.Value{}
			for _, a := range ended[0].Attributes() {
				attrs[string(a.Key)] = a.Value
			}
			if v, ok := attrs["eshu.cloud_resource_resolve.fulltext_degraded"]; !ok || !v.AsBool() {
				t.Fatalf("span missing eshu.cloud_resource_resolve.fulltext_degraded=true: %#v", attrs)
			}
			if v, ok := attrs["eshu.cloud_resource_resolve.fulltext_failure_class"]; !ok || v.AsString() != tc.wantFailureClass {
				t.Fatalf("span failure_class = %#v, want %q", v, tc.wantFailureClass)
			}
		})
	}
}
