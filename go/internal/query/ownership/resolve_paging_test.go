// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
)

// pagingSelectors are five selectors: four anchored resources with distinct
// exact owners and one that matches nothing.
var pagingSelectors = []string{"arn:p1", "arn:p2", "arn:p3", "arn:p4", "missing"}

func pagingGraph() *fakeOwnershipGraph {
	rows := make([]map[string]any, 0, 4)
	for i := 1; i <= 4; i++ {
		rows = append(rows, map[string]any{
			"matched_selector": fmt.Sprintf("arn:p%d", i),
			"node_label":       "CloudResource",
			"uid":              fmt.Sprintf("cr:p%d", i),
			"resource_type":    "aws_s3_bucket",
			"name":             fmt.Sprintf("p%d", i),
			"arn":              fmt.Sprintf("arn:p%d", i),
			"owning_repo_id":   fmt.Sprintf("repository:r_p%d", i),
		})
	}
	return &fakeOwnershipGraph{anchorRows: rows}
}

func resolveBody(t *testing.T, resources []string, extra string) string {
	t.Helper()
	raw, err := json.Marshal(resources)
	if err != nil {
		t.Fatalf("marshal resources: %v", err)
	}
	return fmt.Sprintf(`{"resources":%s%s}`, raw, extra)
}

func decodeResolve(t *testing.T, h *Handler, body string) ResolveResponse {
	t.Helper()
	rec := invokeResolve(t, h, body, nil, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data ResolveResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	return env.Data
}

func TestResolveDefaultCallMatchesExplicitFullWindow(t *testing.T) {
	t.Parallel()
	h := &Handler{Neo4j: pagingGraph()}

	def := invokeResolve(t, h, resolveBody(t, pagingSelectors, ""), nil, true)
	explicit := invokeResolve(t, h, resolveBody(t, pagingSelectors, `,"limit":100,"offset":0`), nil, true)
	if def.Code != http.StatusOK || explicit.Code != http.StatusOK {
		t.Fatalf("status default=%d explicit=%d, want 200", def.Code, explicit.Code)
	}
	if def.Body.String() != explicit.Body.String() {
		t.Fatalf("default body differs from explicit limit=100 offset=0:\n%s\n%s", def.Body.String(), explicit.Body.String())
	}

	resp := decodeResolve(t, h, resolveBody(t, pagingSelectors, ""))
	want := pagination.OffsetExact(5, MaxResources, 0, 5, false, "")
	if resp.Pagination.Limit != want.Limit || resp.Pagination.Returned != 5 ||
		resp.Pagination.TotalCount != 5 || resp.Pagination.HasMore || resp.Pagination.NextArgs != nil {
		t.Fatalf("pagination = %+v, want %+v", resp.Pagination, want)
	}
	if resp.Count != 5 || resp.ResolvedCount != 4 || resp.UnresolvedCount != 1 {
		t.Fatalf("counts = %+v, want count=5 resolved=4 unresolved=1", resp)
	}
}

func TestResolveMultiPageWalkReassemblesToOneShot(t *testing.T) {
	t.Parallel()
	h := &Handler{Neo4j: pagingGraph()}
	oneShot := decodeResolve(t, h, resolveBody(t, pagingSelectors, ""))

	var stitched []ResolutionResult
	var resolved, unresolved, pages int
	offset := 0
	for {
		resp := decodeResolve(t, h, resolveBody(t, pagingSelectors, fmt.Sprintf(`,"limit":2,"offset":%d`, offset)))
		pages++
		page := resp.Pagination
		if page.Limit != 2 || page.TotalCount != 5 || page.TotalCountAccuracy != pagination.AccuracyExact {
			t.Fatalf("page %d pagination = %+v, want limit 2 exact total 5", pages, page)
		}
		if resp.Count != len(resp.Results) || page.Returned != len(resp.Results) {
			t.Fatalf("page %d count=%d returned=%d results=%d, want page-scoped", pages, resp.Count, page.Returned, len(resp.Results))
		}
		stitched = append(stitched, resp.Results...)
		resolved += resp.ResolvedCount
		unresolved += resp.UnresolvedCount
		if !page.HasMore {
			if page.NextArgs != nil {
				t.Fatalf("final page next_args = %v, want nil", page.NextArgs)
			}
			break
		}
		next, ok := page.NextArgs["offset"].(float64)
		if !ok || int(next) != offset+page.Returned {
			t.Fatalf("page %d next_args = %v, want offset %d", pages, page.NextArgs, offset+page.Returned)
		}
		offset = int(next)
	}
	if pages != 3 {
		t.Fatalf("pages = %d, want 3", pages)
	}
	if len(stitched) != len(oneShot.Results) {
		t.Fatalf("stitched %d results, want %d", len(stitched), len(oneShot.Results))
	}
	for i := range stitched {
		got, _ := json.Marshal(stitched[i])
		want, _ := json.Marshal(oneShot.Results[i])
		if string(got) != string(want) {
			t.Fatalf("result[%d] = %s, want %s", i, got, want)
		}
		if stitched[i].Selector != pagingSelectors[i] {
			t.Fatalf("result[%d].selector = %q, want %q", i, stitched[i].Selector, pagingSelectors[i])
		}
	}
	if resolved != oneShot.ResolvedCount || unresolved != oneShot.UnresolvedCount {
		t.Fatalf("summed counts resolved=%d unresolved=%d, want %d/%d",
			resolved, unresolved, oneShot.ResolvedCount, oneShot.UnresolvedCount)
	}
}

func TestResolveRejectsInvalidPageWindow(t *testing.T) {
	t.Parallel()
	h := &Handler{Neo4j: pagingGraph()}
	for name, extra := range map[string]string{
		"limit zero":      `,"limit":0`,
		"limit over max":  `,"limit":101`,
		"limit negative":  `,"limit":-1`,
		"offset negative": `,"offset":-1`,
		"limit fraction":  `,"limit":1.5`,
	} {
		t.Run(name, func(t *testing.T) {
			rec := invokeResolve(t, h, resolveBody(t, pagingSelectors, extra), nil, false)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestResolveValidatesFullResourcesBeforePaging(t *testing.T) {
	t.Parallel()
	g := pagingGraph()
	h := &Handler{Neo4j: g}
	// The blank selector sits outside the requested page; it must still 400.
	rec := invokeResolve(t, h, `{"resources":["arn:p1","arn:p2","  "],"limit":1}`, nil, false)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if g.callCount() != 0 {
		t.Fatalf("backend calls = %d, want 0 on validation failure", g.callCount())
	}
}

func TestResolveOffsetPastEndReturnsEmptyExactPage(t *testing.T) {
	t.Parallel()
	for name, offset := range map[string]int{"offset equals total": 5, "offset beyond total": 500} {
		t.Run(name, func(t *testing.T) {
			g := pagingGraph()
			h := &Handler{Neo4j: g}
			resp := decodeResolve(t, h, resolveBody(t, pagingSelectors, fmt.Sprintf(`,"limit":2,"offset":%d`, offset)))
			page := resp.Pagination
			if resp.Results == nil || len(resp.Results) != 0 || resp.Count != 0 {
				t.Fatalf("results = %#v count=%d, want empty non-nil page", resp.Results, resp.Count)
			}
			if page.Returned != 0 || page.TotalCount != 5 || page.TotalCountAccuracy != pagination.AccuracyExact ||
				page.HasMore || page.NextArgs != nil {
				t.Fatalf("pagination = %+v, want empty exact page total 5 without continuation", page)
			}
			if g.callCount() != 0 {
				t.Fatalf("backend calls = %d, want 0 for an empty page", g.callCount())
			}
		})
	}
}

func TestResolveEmptyGrantPagesLikeGraphPath(t *testing.T) {
	t.Parallel()
	g := pagingGraph()
	h := &Handler{Neo4j: g}
	ctx := scopedAuthContext(nil)

	var stitched []string
	offset := 0
	for pages := 0; ; pages++ {
		rec := invokeResolve(t, h, resolveBody(t, pagingSelectors, fmt.Sprintf(`,"limit":2,"offset":%d`, offset)), ctx, true)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		var env struct {
			Data ResolveResponse `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		resp := env.Data
		if resp.Pagination.Limit != 2 || resp.Pagination.TotalCount != 5 || resp.Count != len(resp.Results) ||
			resp.UnresolvedCount != len(resp.Results) {
			t.Fatalf("page %d = %+v, want page-scoped counts and total 5", pages, resp)
		}
		for _, item := range resp.Results {
			stitched = append(stitched, item.Selector)
		}
		if !resp.Pagination.HasMore {
			break
		}
		offset += resp.Pagination.Returned
		if pages > 5 {
			t.Fatal("empty-grant walk did not terminate")
		}
	}
	if !slices.Equal(stitched, pagingSelectors) {
		t.Fatalf("stitched = %v, want %v", stitched, pagingSelectors)
	}
	if g.callCount() != 0 {
		t.Fatalf("backend calls = %d, want 0 on empty grant", g.callCount())
	}
}

func TestResolveSpanRecordsPageWindow(t *testing.T) {
	origTracer := queryHandlerTracer
	recorder := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	queryHandlerTracer = tp.Tracer("test")
	t.Cleanup(func() {
		queryHandlerTracer = origTracer
		_ = tp.Shutdown(context.Background())
	})

	h := &Handler{Neo4j: pagingGraph()}
	decodeResolve(t, h, resolveBody(t, pagingSelectors, `,"limit":2,"offset":2`))

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("ended spans = %d, want 1", len(spans))
	}
	got := map[string]int64{}
	for _, kv := range spans[0].Attributes() {
		got[string(kv.Key)] = kv.Value.AsInt64()
	}
	want := map[string]int64{
		"eshu.ownership.limit":           2,
		"eshu.ownership.offset":          2,
		"eshu.ownership.selectors_total": 5,
		"eshu.ownership.requested":       2,
	}
	for key, value := range want {
		if got[key] != value {
			t.Fatalf("span attribute %s = %d, want %d (all: %v)", key, got[key], value, got)
		}
	}
}
