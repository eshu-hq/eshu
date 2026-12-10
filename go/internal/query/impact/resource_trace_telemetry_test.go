// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/query/impact/deployment"
	"github.com/eshu-hq/eshu/go/internal/query/impact/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/kubernetes"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/graph"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestTraceResourceToCodeTraversalSpanCarriesStageAttributes is the #7931
// option-C regression: the trace-resource-to-code traversal stage emits a
// span carrying the closed stage-timing attribute set, and observes the
// graph-stage duration histogram, without changing the traversal statement
// or the response. Not parallel: it swaps queryHandlerTracer.
func TestTraceResourceToCodeTraversalSpanCarriesStageAttributes(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	traceProvider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = traceProvider.Shutdown(context.Background()) })
	previous := queryHandlerTracer
	queryHandlerTracer = traceProvider.Tracer("impact-resource-trace-telemetry-test")
	t.Cleanup(func() { queryHandlerTracer = previous })

	metricReader := sdkmetric.NewManualReader()
	metricProvider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(metricReader))
	t.Cleanup(func() { _ = metricProvider.Shutdown(context.Background()) })
	instruments, err := telemetry.NewInstruments(metricProvider.Meter("impact-resource-trace-telemetry-test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}

	var gotCypher string
	traversalCalls := 0
	handler := &Handler{
		Profile:     querycontract.ProfileLocalAuthoritative,
		Instruments: instruments,
		Neo4j: graph.FakeGraphReaderWithSingle{
			RunFn: func(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
				if strings.Contains(cypher, "AS label,") {
					return []map[string]any{{"label": "CloudResource", "id": "resource:queue", "name": "queue", "labels": []any{"CloudResource"}}}, nil
				}
				if !strings.Contains(cypher, "MATCH path =") {
					return nil, nil
				}
				traversalCalls++
				gotCypher = cypher
				if got, want := params["limit"], 11; got != want {
					t.Errorf("params[limit] = %#v, want %#v (requested 10 + 1)", got, want)
				}
				return []map[string]any{
					{"repo_id": "repo-a", "repo_name": "api", "depth": int64(1), "rels": []any{}},
					{"repo_id": "repo-b", "repo_name": "worker", "depth": int64(3), "rels": []any{}},
				}, nil
			},
		},
	}
	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v0/impact/trace-resource-to-code",
		bytes.NewBufferString(`{"start":"resource:queue","max_depth":4,"limit":10}`),
	)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()

	handler.traceResourceToCode(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body = %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	data := testutil.DecodeImpactEnvelopeData(t, rec)
	paths, ok := data["paths"].([]any)
	if !ok || len(paths) != 2 {
		t.Fatalf("paths = %#v, want two rows", data["paths"])
	}
	if traversalCalls != 1 {
		t.Fatalf("traversal calls = %d, want 1 (observability must not add graph reads)", traversalCalls)
	}

	// The traversal statement itself is unchanged: byte-identical to the
	// deployment template formatted with the resolved anchor and depth.
	wantCypher := fmt.Sprintf(deployment.ImpactRepoPathCypher, "(start:CloudResource {id: $start_id})", 4)
	if gotCypher != wantCypher {
		t.Fatalf("traversal cypher mismatch:\n got: %q\nwant: %q", gotCypher, wantCypher)
	}

	span := findEndedSpan(t, recorder.Ended(), "query.resource_to_code.traversal")
	attrs := spanAttributes(span)
	assertSpanAttr(t, attrs, "eshu.query.resource_to_code.start_label", "CloudResource")
	assertSpanAttr(t, attrs, "eshu.query.resource_to_code.max_depth", "4")
	assertSpanAttr(t, attrs, "eshu.query.resource_to_code.limit", "10")
	assertSpanAttr(t, attrs, "eshu.query.resource_to_code.scoped", "false")
	assertSpanAttr(t, attrs, "eshu.query.resource_to_code.rows_expanded", "2")
	assertSpanAttr(t, attrs, "eshu.query.resource_to_code.rows_returned", "2")
	assertSpanAttr(t, attrs, "eshu.query.resource_to_code.max_depth_reached", "3")
	assertSpanAttr(t, attrs, "eshu.query.resource_to_code.anchor_outcome", "resolved")
	if _, ok := attrs["eshu.query.resource_to_code.anchor_ms"]; !ok {
		t.Errorf("span has no eshu.query.resource_to_code.anchor_ms attribute: %v", attrs)
	}
	if _, ok := attrs["eshu.query.resource_to_code.traversal_ms"]; !ok {
		t.Errorf("span has no eshu.query.resource_to_code.traversal_ms attribute: %v", attrs)
	}

	assertTraversalHistogram(t, metricReader, map[string]string{
		"route":      ownership.RouteTraceResourceToCode,
		"node_label": "CloudResource",
		"outcome":    "ok",
	})
}

func findEndedSpan(t *testing.T, ended []sdktrace.ReadOnlySpan, name string) sdktrace.ReadOnlySpan {
	t.Helper()
	for _, span := range ended {
		if span.Name() == name {
			return span
		}
	}
	names := make([]string, 0, len(ended))
	for _, span := range ended {
		names = append(names, span.Name())
	}
	t.Fatalf("no ended span named %q; ended spans = %v", name, names)
	return nil
}

func spanAttributes(span sdktrace.ReadOnlySpan) map[string]string {
	out := map[string]string{}
	for _, kv := range span.Attributes() {
		// String formats every attribute type (string, int64, bool,
		// float64); AsString only reads STRING values.
		out[string(kv.Key)] = kv.Value.String()
	}
	return out
}

func assertSpanAttr(t *testing.T, attrs map[string]string, key, want string) {
	t.Helper()
	got, ok := attrs[key]
	if !ok {
		t.Errorf("span has no %q attribute: %v", key, attrs)
		return
	}
	if got != want {
		t.Errorf("span attribute %q = %q, want %q", key, got, want)
	}
}

// assertTraversalHistogram collects eshu_dp_query_resource_to_code_traversal_duration_seconds
// and requires exactly one datapoint with the closed label set.
func assertTraversalHistogram(t *testing.T, reader *sdkmetric.ManualReader, wantLabels map[string]string) {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	found := 0
	for _, scope := range rm.ScopeMetrics {
		for _, record := range scope.Metrics {
			if record.Name != "eshu_dp_query_resource_to_code_traversal_duration_seconds" {
				continue
			}
			hist, ok := record.Data.(metricdata.Histogram[float64])
			if !ok {
				t.Fatalf("histogram data = %T, want Histogram[float64]", record.Data)
			}
			for _, point := range hist.DataPoints {
				labels := map[string]string{}
				for _, kv := range point.Attributes.ToSlice() {
					labels[string(kv.Key)] = kv.Value.AsString()
				}
				match := true
				for key, want := range wantLabels {
					if labels[key] != want {
						match = false
						break
					}
				}
				if !match {
					continue
				}
				found++
				if point.Count != 1 {
					t.Errorf("histogram count = %d, want 1", point.Count)
				}
			}
		}
	}
	if found != 1 {
		t.Fatalf("histogram datapoints with labels %v = %d, want 1", wantLabels, found)
	}
}

type impactLiveStore struct {
	rows []kubernetes.ResourceRow
	err  error
}

func (s impactLiveStore) ListLiveObjects(context.Context, kubernetes.ResourceFilter) ([]kubernetes.ResourceRow, error) {
	return nil, errors.New("not used")
}

func (s impactLiveStore) SummarizeLiveObjects(context.Context, kubernetes.ResourceSummaryFilter) (kubernetes.ResourceSummary, error) {
	return kubernetes.ResourceSummary{}, errors.New("not used")
}

func (s impactLiveStore) LookupLiveObjects(context.Context, kubernetes.LiveObjectLookup) ([]kubernetes.ResourceRow, error) {
	return s.rows, s.err
}

type impactTargetBinder struct{ label, uid *string }

func (b impactTargetBinder) BindTargetLiveObjects(_ context.Context, label, uid string, _ kubernetes.ResourceGrant, _ int) (kubernetes.RepoBinding, error) {
	*b.label, *b.uid = label, uid
	return kubernetes.RepoBinding{Keys: []kubernetes.ObjectKey{{ClusterID: "prod", ObjectID: "uid-ingress"}}}, nil
}

func impactLiveEnricher(label, uid *string, err error) kubernetes.LiveEnricher {
	return kubernetes.LiveEnricher{
		Store:        impactLiveStore{rows: []kubernetes.ResourceRow{{ObjectID: "uid-ingress", ClusterID: "prod", Kind: "Ingress", Name: "web"}}, err: err},
		TargetBinder: impactTargetBinder{label: label, uid: uid},
	}
}

func TestInvestigateResourceAttachesBridgedLiveKubernetesObjects(t *testing.T) {
	t.Parallel()
	var label, uid string
	graph := &recordingResourceInvestigationGraph{runRows: [][]map[string]any{{
		{"id": "cloud:alb-web", "name": "web-alb", "labels": []any{"CloudResource"}, "resource_type": "aws_lb", "provider": "aws"},
	}}}
	handler := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative, LiveKubernetes: impactLiveEnricher(&label, &uid, nil)}
	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(http.MethodPost, "/api/v0/impact/resource-investigation",
		bytes.NewBufferString(`{"resource_id":"cloud:alb-web","resource_type":"cloud","limit":5}`))
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
	}
	if label != "CloudResource" || uid != "cloud:alb-web" {
		t.Fatalf("target binding (%q, %q), want the resolved CloudResource id", label, uid)
	}
	live := querycontract.MapValue(testutil.DecodeImpactEnvelopeData(t, w), "live_kubernetes")
	if got := querycontract.StringVal(live, "status"); got != string(kubernetes.LiveSectionAttached) {
		t.Fatalf("live_kubernetes.status = %q, want attached; live=%v", got, live)
	}
	if objects := querycontract.MapSliceValue(live, "objects"); len(objects) != 1 || querycontract.StringVal(objects[0], "object_id") != "uid-ingress" {
		t.Fatalf("live_kubernetes.objects = %v, want the bridged Ingress", objects)
	}
}

func TestInvestigateResourceOmitsLiveKubernetesForUnkeyedAnchors(t *testing.T) {
	t.Parallel()
	var label, uid string
	graph := &recordingResourceInvestigationGraph{runRows: [][]map[string]any{{
		{"id": "k8s:queue:orders", "name": "orders", "labels": []any{"K8sResource"}},
	}}}
	handler := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative, LiveKubernetes: impactLiveEnricher(&label, &uid, nil)}
	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(http.MethodPost, "/api/v0/impact/resource-investigation",
		bytes.NewBufferString(`{"resource_id":"k8s:queue:orders","limit":5}`))
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
	}
	if label != "" {
		t.Fatalf("static K8sResource bound live objects through %q; it has no exact live key", label)
	}
	if _, ok := testutil.DecodeImpactEnvelopeData(t, w)["live_kubernetes"]; ok {
		t.Fatal("live_kubernetes attached for an anchor with no exact live key")
	}
}

func TestTraceResourceToCodeAttachesLiveKubernetesAndSurvivesReadFailure(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		err    error
		status kubernetes.LiveSectionStatus
	}{
		{name: "attached", status: kubernetes.LiveSectionAttached},
		{name: "read failed", err: errors.New("live read model down"), status: kubernetes.LiveSectionReadFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var label, uid string
			handler := &Handler{
				Profile:        querycontract.ProfileLocalAuthoritative,
				LiveKubernetes: impactLiveEnricher(&label, &uid, tc.err),
				Neo4j: graph.FakeGraphReaderWithSingle{
					RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
						if strings.Contains(cypher, "AS label,") {
							return []map[string]any{{"label": "CloudResource", "id": "resource:alb", "name": "alb", "labels": []any{"CloudResource"}}}, nil
						}
						return nil, nil
					},
				},
			}
			req := httptest.NewRequest(http.MethodPost, "/api/v0/impact/trace-resource-to-code",
				bytes.NewBufferString(`{"start":"resource:alb","max_depth":4,"limit":10}`))
			req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
			rec := httptest.NewRecorder()
			handler.traceResourceToCode(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200 even when the live read fails; body = %s", rec.Code, rec.Body.String())
			}
			if label != "CloudResource" || uid != "resource:alb" {
				t.Fatalf("target binding (%q, %q), want the resolved start", label, uid)
			}
			live := querycontract.MapValue(testutil.DecodeImpactEnvelopeData(t, rec), "live_kubernetes")
			if got := querycontract.StringVal(live, "status"); got != string(tc.status) {
				t.Fatalf("live_kubernetes.status = %q, want %q", got, tc.status)
			}
		})
	}
}

// TestTraceResourceToCodeBindsLiveKubernetesOnStartUID pins that the live
// binding seeks the start's uid, the key every bridge target binding
// statement matches ({uid: $uid}); a start whose id differs from its uid
// would otherwise bind nothing.
func TestTraceResourceToCodeBindsLiveKubernetesOnStartUID(t *testing.T) {
	t.Parallel()
	var label, uid string
	handler := &Handler{
		Profile:        querycontract.ProfileLocalAuthoritative,
		LiveKubernetes: impactLiveEnricher(&label, &uid, nil),
		Neo4j: graph.FakeGraphReaderWithSingle{
			RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
				if strings.Contains(cypher, "AS label,") {
					return []map[string]any{{"label": "CloudResource", "id": "resource:alb", "uid": "uid-alb", "name": "alb", "labels": []any{"CloudResource"}}}, nil
				}
				return nil, nil
			},
		},
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v0/impact/trace-resource-to-code",
		bytes.NewBufferString(`{"start":"resource:alb","max_depth":4,"limit":10}`))
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	handler.traceResourceToCode(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	if label != "CloudResource" || uid != "uid-alb" {
		t.Fatalf("target binding (%q, %q), want the start uid uid-alb", label, uid)
	}
}

// TestTraceResourceToCodeAnchorOutcomesAndAmbiguityFailFast is the #12461
// regression: bare selectors matching multiple non-DNS resources must fail fast
// with 409 Conflict (code=ambiguous) and bounded candidates without running any
// traversal; unmatched selectors return fast empty 200 OK without traversal;
// and every outcome records closed anchor telemetry on the request span.
func TestTraceResourceToCodeAnchorOutcomesAndAmbiguityFailFast(t *testing.T) {
	t.Parallel()

	runWithReqSpan := func(t *testing.T, handler *Handler, body string) (*httptest.ResponseRecorder, map[string]string) {
		t.Helper()
		recorder := tracetest.NewSpanRecorder()
		tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
		t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })
		ctx, reqSpan := tp.Tracer("test-request").Start(context.Background(), "http.request")
		req := httptest.NewRequest(http.MethodPost, "/api/v0/impact/trace-resource-to-code", bytes.NewBufferString(body)).WithContext(ctx)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		handler.traceResourceToCode(rec, req)
		reqSpan.End()
		return rec, spanAttributes(findEndedSpan(t, recorder.Ended(), "http.request"))
	}

	t.Run("ambiguous_cloud_resource_fails_fast_409_no_traversal", func(t *testing.T) {
		t.Parallel()
		traversalCalls := 0
		handler := &Handler{
			Profile: querycontract.ProfileLocalAuthoritative,
			Neo4j: graph.FakeGraphReaderWithSingle{
				RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
					if strings.Contains(cypher, "MATCH path =") {
						traversalCalls++
						return nil, nil
					}
					if strings.Contains(cypher, "AS label,") {
						return []map[string]any{
							{"label": "CloudResource", "id": "aws:ecr:us-east-1:111:payments", "uid": "aws:ecr:us-east-1:111:payments", "name": "payments", "labels": []any{"CloudResource"}},
							{"label": "CloudResource", "id": "aws:ecr:us-west-2:222:payments", "uid": "aws:ecr:us-west-2:222:payments", "name": "payments", "labels": []any{"CloudResource"}},
						}, nil
					}
					return nil, nil
				},
			},
		}
		rec, attrs := runWithReqSpan(t, handler, `{"start":"payments"}`)
		if rec.Code != http.StatusConflict || traversalCalls != 0 {
			t.Fatalf("status=%d traversalCalls=%d want 409/0; body=%s", rec.Code, traversalCalls, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), `"code":"ambiguous"`) ||
			!strings.Contains(rec.Body.String(), "aws:ecr:us-east-1:111:payments") ||
			!strings.Contains(rec.Body.String(), "aws:ecr:us-west-2:222:payments") {
			t.Fatalf("409 body missing ambiguous code or candidates: %s", rec.Body.String())
		}
		assertSpanAttr(t, attrs, "eshu.query.resource_to_code.anchor_outcome", "ambiguous")
		assertSpanAttr(t, attrs, "eshu.query.resource_to_code.anchor_candidates", "2")
		if _, ok := attrs["eshu.query.resource_to_code.anchor_ms"]; !ok {
			t.Errorf("request span missing eshu.query.resource_to_code.anchor_ms: %v", attrs)
		}
	})

	t.Run("unmatched_bare_selector_returns_fast_empty_200_and_not_found_telemetry", func(t *testing.T) {
		t.Parallel()
		traversalCalls := 0
		handler := &Handler{
			Profile: querycontract.ProfileLocalAuthoritative,
			Neo4j: graph.FakeGraphReaderWithSingle{
				RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
					if strings.Contains(cypher, "MATCH path =") {
						traversalCalls++
					}
					return nil, nil
				},
			},
		}
		rec, attrs := runWithReqSpan(t, handler, `{"start":"no-such-container-repo"}`)
		if rec.Code != http.StatusOK || traversalCalls != 0 {
			t.Fatalf("status=%d traversalCalls=%d want 200/0; body=%s", rec.Code, traversalCalls, rec.Body.String())
		}
		if got := querycontract.IntVal(testutil.DecodeImpactEnvelopeData(t, rec), "count"); got != 0 {
			t.Fatalf("count = %d, want 0", got)
		}
		assertSpanAttr(t, attrs, "eshu.query.resource_to_code.anchor_outcome", "not_found")
		assertSpanAttr(t, attrs, "eshu.query.resource_to_code.anchor_candidates", "0")
		if _, ok := attrs["eshu.query.resource_to_code.anchor_ms"]; !ok {
			t.Errorf("request span missing eshu.query.resource_to_code.anchor_ms: %v", attrs)
		}
	})

	t.Run("anchor_error_records_error_outcome_telemetry", func(t *testing.T) {
		t.Parallel()
		handler := &Handler{
			Profile: querycontract.ProfileLocalAuthoritative,
			Neo4j: graph.FakeGraphReaderWithSingle{
				RunFn: func(context.Context, string, map[string]any) ([]map[string]any, error) {
					return nil, errors.New("backend down")
				},
			},
		}
		rec, attrs := runWithReqSpan(t, handler, `{"start":"payments"}`)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500; body = %s", rec.Code, rec.Body.String())
		}
		assertSpanAttr(t, attrs, "eshu.query.resource_to_code.anchor_outcome", "error")
		if _, ok := attrs["eshu.query.resource_to_code.anchor_ms"]; !ok {
			t.Errorf("request span missing eshu.query.resource_to_code.anchor_ms: %v", attrs)
		}
	})
}
