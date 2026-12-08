// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package host

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

type recordingGraph struct {
	calls []string
	fn    func(cypher string, params map[string]any) ([]map[string]any, error)
}

func (g *recordingGraph) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	g.calls = append(g.calls, cypher)
	if g.fn != nil {
		return g.fn(cypher, params)
	}
	return nil, nil
}

func (g *recordingGraph) RunSingle(ctx context.Context, cypher string, params map[string]any) (map[string]any, error) {
	rows, err := g.Run(ctx, cypher, params)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

func TestSelectorResolutionPriorityAndSpanEmission(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	prev := queryHandlerTracer
	queryHandlerTracer = tp.Tracer("test")
	t.Cleanup(func() {
		queryHandlerTracer = prev
		_ = tp.Shutdown(context.Background())
	})

	graph := &recordingGraph{}
	cases := []struct {
		body       string
		wantCypher string
	}{
		{`{"uid":"u-1","arn":"a-1","instance_id":"i-1","hostname":"h-1"}`, "MATCH (h:CloudResource {uid: $uid})"},
		{`{"arn":"a-1","instance_id":"i-1","hostname":"h-1"}`, "MATCH (h:CloudResource {arn: $arn})"},
		{`{"instance_id":"i-1","hostname":"h-1"}`, "MATCH (h:CloudResource {resource_id: $instance_id})"},
		{`{"hostname":"h-1"}`, "MATCH (h:CloudResource {name: $hostname})"},
	}

	for _, tc := range cases {
		graph.calls = nil
		req := httptest.NewRequest(http.MethodPost, RoutePath, bytes.NewBufferString(tc.body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		Serve(rec, req, Dependencies{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative})
		if rec.Code != http.StatusOK {
			t.Fatalf("body=%s status=%d", tc.body, rec.Code)
		}
		if len(graph.calls) == 0 || !strings.Contains(graph.calls[0], tc.wantCypher) {
			t.Fatalf("body=%s calls=%v want %s", tc.body, graph.calls, tc.wantCypher)
		}
	}

	ended := exp.GetSpans()
	if len(ended) == 0 || ended[0].Name != telemetry.SpanQueryHostBlastRadius {
		t.Fatalf("ended spans = %v, want %q", ended, telemetry.SpanQueryHostBlastRadius)
	}
}

func TestMaxLimitPayloadStaysUnder256KiB(t *testing.T) {
	t.Parallel()

	bigStr := strings.Repeat("x", 1500)
	graph := &recordingGraph{
		fn: func(cypher string, params map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "imds_v2_required"):
				return []map[string]any{{"uid": "u-big", "resource_id": "i-big", "resource_type": "aws_ec2_instance"}}, nil
			case strings.Contains(cypher, "SSMHostApplication"):
				rows := make([]map[string]any, 50)
				for i := range rows {
					rows[i] = map[string]any{"name": fmt.Sprintf("pkg-%d", i), "version": bigStr, "release": bigStr, "architecture": "x86_64"}
				}
				return rows, nil
			case strings.Contains(cypher, "CAN_PERFORM]->"):
				rows := make([]map[string]any, 50)
				for i := range rows {
					rows[i] = map[string]any{"role_uid": "r1", "target_uid": fmt.Sprintf("t-%d", i), "target_arn": bigStr, "actions": []any{bigStr, bigStr}}
				}
				return rows, nil
			case strings.Contains(cypher, "USES_PROFILE"):
				return []map[string]any{{"profile_uid": "p1", "role_uid": "r1"}}, nil
			case strings.Contains(cypher, "CAN_REACH_LATERALLY"):
				rows := make([]map[string]any, 50)
				for i := range rows {
					rows[i] = map[string]any{"peer_uid": fmt.Sprintf("peer-%d", i), "peer_arn": bigStr, "port_ranges": []any{bigStr}}
				}
				return rows, nil
			default:
				return nil, nil
			}
		},
	}

	req := httptest.NewRequest(http.MethodPost, RoutePath, bytes.NewBufferString(`{"uid":"u-big","limit":50}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	Serve(rec, req, Dependencies{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative})

	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec.Body.Len() >= MaxResponseBytes {
		t.Fatalf("response size = %d, want < %d", rec.Body.Len(), MaxResponseBytes)
	}
	var env querycontract.ResponseEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("invalid envelope json: %v", err)
	}
}
