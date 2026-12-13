// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package language

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/graph"
)

// languageOffsetGraph serves total function rows in entity_id order and
// honours $limit, recording every limit the route asked for.
func languageOffsetGraph(total int, limits *[]int) graph.FakeGraphReader {
	return graph.FakeGraphReader{RunFn: func(_ context.Context, _ string, params map[string]any) ([]map[string]any, error) {
		limit, _ := params["limit"].(int)
		*limits = append(*limits, limit)
		rows := make([]map[string]any, 0, min(limit, total))
		for i := 0; i < total && len(rows) < limit; i++ {
			rows = append(rows, map[string]any{"entity_id": fmt.Sprintf("fn-%03d", i), "name": "Foo"})
		}
		return rows, nil
	}}
}

func languageOffsetPage(t *testing.T, mux *http.ServeMux, limit, offset int) map[string]any {
	t.Helper()
	body := fmt.Sprintf(`{"language":"go","entity_type":"function","query":"Foo","limit":%d,"offset":%d}`, limit, offset)
	rec := serveLanguageQueryRequest(t, mux, "/api/v0/code/language-query", body, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusOK {
		t.Fatalf("limit %d offset %d status = %d body=%s", limit, offset, rec.Code, rec.Body.String())
	}
	var envelope querycontract.ResponseEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return envelope.Data.(map[string]any)
}

// TestLanguageQueryOffsetFetchStaysInsideIDLookupBound is the #12746
// regression: the route fetched offset+limit+1 rows, past the 200-id
// anchored metadata lookup the content reader refuses, so a full page or any
// deep offset could only answer 500.
func TestLanguageQueryOffsetFetchStaysInsideIDLookupBound(t *testing.T) {
	t.Parallel()
	var limits []int
	mux := mountLanguageQueryOnly(t, LanguageQueryDeps{Neo4j: languageOffsetGraph(500, &limits)})

	full := languageOffsetPage(t, mux, 200, 0)
	if got := full["count"]; got != float64(200) {
		t.Fatalf("full page count = %#v, want 200", got)
	}
	if full["truncated"] != true || full["next_offset"] != nil {
		t.Fatalf("full page truncated=%#v next_offset=%#v, want true and withheld at the window", full["truncated"], full["next_offset"])
	}
	deep := languageOffsetPage(t, mux, 50, 180)
	if got := deep["count"]; got != float64(20) {
		t.Fatalf("deep page count = %#v, want the 20 rows left in the window", got)
	}
	if deep["next_offset"] != nil {
		t.Fatalf("deep page next_offset = %#v, want withheld", deep["next_offset"])
	}
	for _, limit := range limits {
		if limit > languageQueryMaxLimit {
			t.Fatalf("graph limit = %d, want <= %d (seen %v)", limit, languageQueryMaxLimit, limits)
		}
	}
}

func TestLanguageQueryOffsetPagesDeterministically(t *testing.T) {
	t.Parallel()
	var limits []int
	mux := mountLanguageQueryOnly(t, LanguageQueryDeps{Neo4j: languageOffsetGraph(5, &limits)})

	var ids []string
	offset := 0
	for page := 0; page < 4; page++ {
		data := languageOffsetPage(t, mux, 2, offset)
		for _, item := range data["results"].([]any) {
			ids = append(ids, item.(map[string]any)["entity_id"].(string))
		}
		next, ok := data["next_offset"].(float64)
		if !ok {
			break
		}
		offset = int(next)
	}
	if got := fmt.Sprint(ids); got != "[fn-000 fn-001 fn-002 fn-003 fn-004]" {
		t.Fatalf("paged ids = %s", got)
	}
}

func TestLanguageQueryOffsetRejections(t *testing.T) {
	t.Parallel()
	var limits []int
	mux := mountLanguageQueryOnly(t, LanguageQueryDeps{Neo4j: languageOffsetGraph(5, &limits)})
	for _, offset := range []string{"-1", "200", "9223372036854775807"} {
		body := `{"language":"go","entity_type":"function","query":"Foo","offset":` + offset + `}`
		rec := serveLanguageQueryRequest(t, mux, "/api/v0/code/language-query", body, "")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("offset %s status = %d, want 400 body=%s", offset, rec.Code, rec.Body.String())
		}
	}
	if len(limits) != 0 {
		t.Fatalf("graph reads = %v, want none for rejected offsets", limits)
	}
}
