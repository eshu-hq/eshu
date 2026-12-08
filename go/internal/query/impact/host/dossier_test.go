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
	"time"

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

func TestHostBlastRadius_AdversarialBudgetNeverExceeds256KiB(t *testing.T) {
	t.Parallel()

	makeStrings := func(prefix string, count int) []any {
		out := make([]any, count)
		for i := range out {
			out[i] = fmt.Sprintf("%s-%04d-padding-payload-to-stretch-json-size", prefix, i)
		}
		return out
	}
	actions200 := makeStrings("ec2:DescribeExtremelyLongActionNameForBudgetStress", 200)
	viaUIDs50 := makeStrings("aws:111122223333:us-east-1:aws_elbv2_target_group:tg", 50)
	cves100 := makeStrings("CVE-2026-9999", 100)

	graph := &recordingGraph{
		fn: func(cypher string, params map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "imds_v2_required"):
				return []map[string]any{{"uid": "u-adv", "resource_id": "i-adv", "resource_type": "aws_ec2_instance"}}, nil
			case strings.Contains(cypher, "EXPOSED_VIA"):
				rows := make([]map[string]any, 50)
				for i := range rows {
					rows[i] = map[string]any{
						"uid": fmt.Sprintf("alb-%d", i), "name": fmt.Sprintf("alb-%d", i),
						"via_uids": viaUIDs50, "source_fact_ids": viaUIDs50, "hop_count": int64(1),
					}
				}
				return rows, nil
			case strings.Contains(cypher, "USES_PROFILE"):
				return []map[string]any{{"profile_uid": "p1", "role_uid": "r1"}}, nil
			case strings.Contains(cypher, "CAN_PERFORM_BROAD"):
				rows := make([]map[string]any, 50)
				for i := range rows {
					rows[i] = map[string]any{
						"role_uid": "r1", "wildcard_tier": "full_admin", "service": fmt.Sprintf("svc-%d", i),
						"actions": actions200, "resource_pattern": "*",
					}
				}
				return rows, nil
			case strings.Contains(cypher, "AFFECTED_BY"):
				rows := make([]map[string]any, 50)
				for i := range rows {
					rows[i] = map[string]any{
						"repo_id": "repo-adv", "advisory_group_id": fmt.Sprintf("ag-%d", i),
						"cve_ids": cves100, "advisory_ids": cves100,
					}
				}
				return rows, nil
			case strings.Contains(cypher, "WorkloadInstance)-[:USES]->"):
				return []map[string]any{{"instance_id": "wi-1", "repo_id": "repo-adv", "def_repo_id": "repo-adv"}}, nil
			default:
				return nil, nil
			}
		},
	}

	req := httptest.NewRequest(http.MethodPost, RoutePath, bytes.NewBufferString(`{"uid":"u-adv","limit":50}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	Serve(rec, req, Dependencies{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative})

	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec.Body.Len() >= MaxResponseBytes {
		t.Fatalf("adversarial response size = %d bytes, MUST stay strictly < %d bytes", rec.Body.Len(), MaxResponseBytes)
	}
	var env struct {
		Data  Response                     `json:"data"`
		Truth *querycontract.TruthEnvelope `json:"truth"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal adversarial envelope: %v", err)
	}
	if env.Truth == nil || !env.Truth.Truncated {
		t.Fatalf("expected truth.Truncated=true after budget trimming, got %+v", env.Truth)
	}
}

func TestEvaluateHostEOL_SSMProductNormalizationAndTruncation(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	apps := []SSMApplication{
		{Name: "python3", Version: "3.7.17"},
	}
	runtimeRows := []map[string]any{
		{"repo_id": "repo-1", "runtime": "nodejs", "raw_spec": "16.20.0", "version_major": int64(16), "version_minor": int64(20)},
	}

	gotAll, truncAll := evaluateHostEOL(nil, apps, nil, 1, now)
	if len(gotAll) != 1 || gotAll[0].Product != "python" {
		t.Fatalf("normalized python3 EOL findings = %+v, want 1 python finding", gotAll)
	}
	if truncAll {
		t.Fatalf("expected truncated=false when total distinct EOL findings == limit (1), got true")
	}

	gotCapped, truncCapped := evaluateHostEOL(nil, apps, runtimeRows, 1, now)
	if len(gotCapped) != 1 {
		t.Fatalf("capped EOL findings len = %d, want 1", len(gotCapped))
	}
	if !truncCapped {
		t.Fatalf("expected truncated=true when combined SSM + declared runtime EOL findings exceed limit=1")
	}
}
