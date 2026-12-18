// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/codequery"
	"github.com/eshu-hq/eshu/go/internal/query/contentread"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/graph"
)

// pagedBudgetStore adds the offset-aware entity search the real Postgres
// content store has, over the same oversized rows the source_cache budget
// fixtures use.
type pagedBudgetStore struct {
	*sourceCacheBudgetStore
}

func trimToBudgetPage(result *dispatchResult, toolName string, budget int) (budgetPage, bool) {
	return trimToBudgetPageWithCursors(result, toolName, budget, nil)
}

func (s pagedBudgetStore) SearchEntities(
	_ context.Context,
	_ string,
	_ []string,
	_ string,
	limit, offset int,
) ([]querycontract.EntityContent, error) {
	if offset > len(s.entities) {
		offset = len(s.entities)
	}
	end := offset + limit
	if end > len(s.entities) {
		end = len(s.entities)
	}
	return s.entities[offset:end], nil
}

func (s pagedBudgetStore) SearchFiles(context.Context, string, []string, string, int, int) ([]querycontract.FileContent, error) {
	return nil, nil
}

func pagedBudgetMux(store pagedBudgetStore) http.Handler {
	mux := http.NewServeMux()
	(&codequery.CodeHandler{
		Profile: querycontract.ProfileLocalAuthoritative,
		Neo4j:   graph.FakeGraphReader{},
		Content: store,
	}).Mount(mux)
	(&contentread.ContentHandler{
		Profile: querycontract.ProfileLocalAuthoritative,
		Content: store,
	}).Mount(mux)
	return mux
}

// newBudgetPageEntities builds count rows shaped like a common-name hit: a
// source body and a docstring that the read-time clips cut to 4,096 and 512
// bytes, so each row still carries several KiB after the clips.
func newBudgetPageEntities(count int) []querycontract.EntityContent {
	entities := make([]querycontract.EntityContent, 0, count)
	for index := 0; index < count; index++ {
		entities = append(entities, querycontract.EntityContent{
			EntityID:     fmt.Sprintf("entity-%03d", index),
			RepoID:       sourceCacheBudgetRepoID,
			RelativePath: fmt.Sprintf("src/decode%03d.php", index),
			EntityType:   "Function",
			EntityName:   "decode",
			StartLine:    10,
			EndLine:      40,
			Language:     "php",
			SourceCache:  strings.Repeat("a", sourceCacheBudgetTypicalLen),
			Metadata:     map[string]any{"docstring": strings.Repeat("d", 2048)},
		})
	}
	return entities
}

var budgetPageCalls = []struct {
	tool string
	args func(offset int) map[string]any
}{
	{"search_entity_content", func(offset int) map[string]any {
		return map[string]any{"query": "decode", "repo_id": sourceCacheBudgetRepoID, "limit": 200, "offset": offset}
	}},
	{"find_code", func(offset int) map[string]any {
		return map[string]any{"query": "decode", "repo_id": sourceCacheBudgetRepoID, "limit": 200, "offset": offset}
	}},
}

func dispatchBudgetPage(t *testing.T, handler http.Handler, tool string, args map[string]any, budget int) *dispatchResult {
	t.Helper()
	result, err := dispatchToolWithOptions(
		context.Background(), handler, tool, args, "",
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		dispatchOptions{responseByteBudget: budget},
	)
	if err != nil {
		t.Fatalf("dispatch %s error = %v, want nil", tool, err)
	}
	return result
}

func pageRowIDs(t *testing.T, result *dispatchResult) []string {
	t.Helper()
	data, ok := result.Envelope.Data.(map[string]any)
	if !ok {
		t.Fatalf("data type = %T, want map[string]any", result.Envelope.Data)
	}
	rows, _ := data["results"].([]any)
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.(map[string]any)["entity_id"].(string))
	}
	return ids
}

// TestBudgetPageAtAdvertisedMaximumReturnsAPage is the #7725 regression: a
// schema-valid request at limit 200 over rows that cannot all fit the response
// budget returns a success page of whole rows with the truncation markers and
// the offset that reaches the remainder, not mcp_response_over_budget.
func TestBudgetPageAtAdvertisedMaximumReturnsAPage(t *testing.T) {
	t.Parallel()

	for _, call := range budgetPageCalls {
		t.Run(call.tool, func(t *testing.T) {
			t.Parallel()

			handler := pagedBudgetMux(pagedBudgetStore{newSourceCacheStore(newBudgetPageEntities(260))})
			result := dispatchBudgetPage(t, handler, call.tool, call.args(0), defaultToolResponseByteBudget)
			if result.IsError {
				t.Fatalf("limit 200 reply is an error %+v, want a budget page", result.Envelope.Error)
			}
			ids := pageRowIDs(t, result)
			if len(ids) == 0 || len(ids) >= 200 {
				t.Fatalf("page rows = %d, want a non-empty page smaller than the 200 requested", len(ids))
			}
			if size := estimateResponseBytes(result); size > defaultToolResponseByteBudget {
				t.Fatalf("page is %d bytes, want <= %d", size, defaultToolResponseByteBudget)
			}
			data := result.Envelope.Data.(map[string]any)
			if data["truncated"] != true {
				t.Fatalf("truncated = %v, want true", data["truncated"])
			}
			if got := numberValue(data["count"]); got != len(ids) {
				t.Fatalf("count = %d, want %d", got, len(ids))
			}
			if got := numberValue(data["next_offset"]); got != len(ids) {
				t.Fatalf("next_offset = %v, want %d", data["next_offset"], len(ids))
			}
			page, _ := data["budget_page"].(map[string]any)
			if numberValue(page["rows_returned"]) != len(ids) || numberValue(page["budget_bytes"]) != defaultToolResponseByteBudget ||
				numberValue(page["rows_available"]) <= len(ids) || page["reason"] != "response_byte_budget" {
				t.Fatalf("budget_page = %#v, want rows_returned %d, the budget, more rows available, reason response_byte_budget", page, len(ids))
			}
			if !result.Envelope.Truth.Truncated {
				t.Fatalf("truth.truncated = false, want true on a budget page")
			}
			omissions := result.Envelope.Truth.Omissions
			if len(omissions) != 1 || omissions[0].Section != "results" || omissions[0].Detail != "response_byte_budget" ||
				omissions[0].Total != numberValue(page["rows_available"]) {
				t.Fatalf("truth.omissions = %#v, want one results/response_byte_budget entry", omissions)
			}
			if got := numberValue(data["source_cache_clipped_rows"]); got != len(ids) {
				t.Fatalf("source_cache_clipped_rows = %d, want %d (recounted over the kept rows)", got, len(ids))
			}
			if got := numberValue(data["docstring_clipped_rows"]); got != len(ids) {
				t.Fatalf("docstring_clipped_rows = %d, want %d (recounted over the kept rows)", got, len(ids))
			}
		})
	}
}

// TestBudgetPageOffsetsReachTheRemainderWithoutLossOrRepeat walks every page
// by next_offset and requires the concatenated ids to equal the ranked rows
// exactly: no row lost, repeated, or split across a page boundary.
func TestBudgetPageOffsetsReachTheRemainderWithoutLossOrRepeat(t *testing.T) {
	t.Parallel()

	for _, call := range budgetPageCalls {
		t.Run(call.tool, func(t *testing.T) {
			t.Parallel()

			entities := newBudgetPageEntities(260)
			// find_code pages inside its 200-row ranked window; the content
			// search pages through every row.
			want := len(entities)
			if call.tool == "find_code" {
				want = 200
			}
			handler := pagedBudgetMux(pagedBudgetStore{newSourceCacheStore(entities)})
			var got []string
			offset, pages := 0, 0
			for {
				pages++
				if pages > 80 {
					t.Fatalf("paging did not terminate after %d pages, offset=%d", pages, offset)
				}
				result := dispatchBudgetPage(t, handler, call.tool, call.args(offset), defaultToolResponseByteBudget)
				if result.IsError {
					t.Fatalf("page at offset %d is an error %+v", offset, result.Envelope.Error)
				}
				ids := pageRowIDs(t, result)
				if len(ids) == 0 {
					t.Fatalf("page at offset %d is empty", offset)
				}
				got = append(got, ids...)
				next, ok := result.Envelope.Data.(map[string]any)["next_offset"]
				// A terminal page answers next_offset: null (#12746).
				if !ok || next == nil {
					break
				}
				if numberValue(next) != offset+len(ids) {
					t.Fatalf("next_offset = %v, want %d", next, offset+len(ids))
				}
				offset = numberValue(next)
			}
			if len(got) != want {
				t.Fatalf("paged rows = %d, want %d", len(got), want)
			}
			for index, id := range got {
				if id != fmt.Sprintf("entity-%03d", index) {
					t.Fatalf("row %d = %s, want entity-%03d (lost, repeated, or reordered)", index, id, index)
				}
			}
			if pages < 3 {
				t.Fatalf("pages = %d, want the fixture to need at least 3", pages)
			}
		})
	}
}

// TestBudgetPageSingleOversizedRowKeepsTheOverBudgetEnvelope proves the error
// stays for the one case a page cannot help: the first row alone is over the
// budget.
func TestBudgetPageSingleOversizedRowKeepsTheOverBudgetEnvelope(t *testing.T) {
	t.Parallel()

	for _, call := range budgetPageCalls {
		t.Run(call.tool, func(t *testing.T) {
			t.Parallel()

			entities := newBudgetPageEntities(5)
			// metadata other than the docstring is not clipped, so this row
			// alone exceeds the budget.
			entities[0].Metadata = map[string]any{"blob": strings.Repeat("x", 2*defaultToolResponseByteBudget)}
			handler := pagedBudgetMux(pagedBudgetStore{newSourceCacheStore(entities)})
			result := dispatchBudgetPage(t, handler, call.tool, call.args(0), defaultToolResponseByteBudget)
			if !result.IsError || result.Envelope == nil || result.Envelope.Error == nil ||
				result.Envelope.Error.Code != errorCodeResponseOverBudget {
				t.Fatalf("result = %+v, want the mcp_response_over_budget error envelope", result)
			}
		})
	}
}

// TestBudgetPageLeavesFittingResponsesUnchanged proves a response that fits,
// including one the handler itself truncated at the limit, is byte-identical
// to the unbudgeted reply and carries no budget-page marker.
func TestBudgetPageLeavesFittingResponsesUnchanged(t *testing.T) {
	t.Parallel()

	for _, call := range budgetPageCalls {
		t.Run(call.tool, func(t *testing.T) {
			t.Parallel()

			handler := pagedBudgetMux(pagedBudgetStore{newSourceCacheStore(newBudgetPageEntities(30))})
			args := call.args(0)
			args["limit"] = 4
			budgeted := dispatchBudgetPage(t, handler, call.tool, args, defaultToolResponseByteBudget)
			plain := dispatchBudgetPage(t, handler, call.tool, args, 0)
			gotBytes, _ := json.Marshal(renderToolResult(call.tool, budgeted))
			wantBytes, _ := json.Marshal(renderToolResult(call.tool, plain))
			if string(gotBytes) != string(wantBytes) {
				t.Fatalf("fitting response changed under the budget guard")
			}
			data := budgeted.Envelope.Data.(map[string]any)
			if _, present := data["budget_page"]; present {
				t.Fatalf("fitting response carries budget_page %v", data["budget_page"])
			}
			// The handler's own next_offset (#12746) passes through; the budget
			// guard must not mint or change one for a fitting response.
			plainData := plain.Envelope.Data.(map[string]any)
			if numberValue(data["next_offset"]) != numberValue(plainData["next_offset"]) {
				t.Fatalf("fitting response next_offset %v, want the handler's %v", data["next_offset"], plainData["next_offset"])
			}
			if budgeted.Envelope.Truth.Truncated {
				t.Fatalf("fitting response carries truth.truncated")
			}
			if len(budgeted.Envelope.Truth.Omissions) != 0 {
				t.Fatalf("fitting response carries truth.omissions %#v", budgeted.Envelope.Truth.Omissions)
			}
			// The claim on the wire: a fitting response keeps its existing
			// bytes, so the rendered truth carries neither key. Dropping
			// omitempty from TruthEnvelope.Truncated would add "truncated":false
			// to both renders, leave the equality above true, and fail here.
			rendered := renderToolResult(call.tool, budgeted)
			var wire struct {
				Truth map[string]json.RawMessage `json:"truth"`
			}
			if err := json.Unmarshal([]byte(rendered.Content[1].Resource.Text), &wire); err != nil || wire.Truth == nil {
				t.Fatalf("decode rendered truth: %v (truth=%v)", err, wire.Truth)
			}
			for _, key := range []string{"truncated", "omissions"} {
				if value, present := wire.Truth[key]; present {
					t.Fatalf("fitting response renders truth.%s = %s, want the key absent", key, value)
				}
			}
		})
	}
}

// TestListCloudResourcesKeysetBudgetPageWalksEveryRowWithoutOverBudget proves
// that an unfiltered list_cloud_resources response exceeding 64 KiB auto-trims
// to the largest whole-row prefix that fits, re-mints next_cursor and
// pagination.next_args from the last retained row, and walks the full dataset
// across pages with zero drops or duplicates (#12976).
func TestListCloudResourcesKeysetBudgetPageWalksEveryRowWithoutOverBudget(t *testing.T) {
	t.Parallel()

	type rowDef struct {
		id, rtype, pad string
	}
	all := make([]rowDef, 0, 40)
	for i := 0; i < 40; i++ {
		all = append(all, rowDef{
			id:    fmt.Sprintf("cloud_resource:%04d", i),
			rtype: "aws_lambda_function",
			pad:   strings.Repeat("x", 2400),
		})
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		afterType := r.URL.Query().Get("after_resource_type")
		afterID := r.URL.Query().Get("after_id")
		var pageRows []map[string]any
		for _, item := range all {
			if afterID != "" && (item.rtype < afterType || (item.rtype == afterType && item.id <= afterID)) {
				continue
			}
			pageRows = append(pageRows, map[string]any{
				"id":            item.id,
				"resource_type": item.rtype,
				"name":          item.id,
				"arn":           "arn:aws:lambda:us-east-1:123456789012:function:" + item.id,
				"attributes":    map[string]any{"runtime": "nodejs26.x", "image_uri": item.pad},
			})
		}
		querycontract.WriteSuccess(w, r, http.StatusOK, map[string]any{
			"resources":  pageRows,
			"count":      len(pageRows),
			"limit":      50,
			"truncated":  false,
			"pagination": pagination.CursorLowerBoundScan(len(pageRows), 50, afterID != "", false, false, nil, "count_cloud_resources"),
			"scope":      map[string]string{},
		}, querycontract.BuildTruthEnvelope(
			querycontract.ProfileLocalAuthoritative,
			"platform_impact.cloud_resource_list",
			querycontract.TruthBasisAuthoritativeGraph,
			"keyset paged cloud resources",
		))
	})

	// Unbudgeted response exceeds 64 KiB (~100+ KiB single copy, ~200+ KiB dual).
	if plainSize := estimateResponseBytes(dispatchBudgetPage(t, handler, "list_cloud_resources", map[string]any{"limit": 50}, 0)); plainSize <= defaultToolResponseByteBudget {
		t.Fatalf("fixture unbudgeted size = %d, want > %d", plainSize, defaultToolResponseByteBudget)
	}

	var seen []string
	var afterType, afterID string
	for pages := 0; pages < 10; pages++ {
		args := map[string]any{"limit": 50}
		if afterID != "" {
			args["after_resource_type"] = afterType
			args["after_id"] = afterID
		}
		res := dispatchBudgetPage(t, handler, "list_cloud_resources", args, defaultToolResponseByteBudget)
		if res.IsError {
			t.Fatalf("page %d returned error (must auto-trim, not mcp_response_over_budget): %+v", pages, res.Envelope)
		}
		if gotSize := estimateResponseBytes(res); gotSize > defaultToolResponseByteBudget {
			t.Fatalf("page %d serialized size %d exceeds budget %d", pages, gotSize, defaultToolResponseByteBudget)
		}
		data := res.Envelope.Data.(map[string]any)
		rows := data["resources"].([]any)
		if len(rows) == 0 {
			t.Fatalf("page %d returned 0 rows", pages)
		}
		for _, raw := range rows {
			seen = append(seen, raw.(map[string]any)["id"].(string))
		}
		if data["truncated"] != true {
			break
		}
		cursor, ok := data["next_cursor"].(map[string]any)
		if !ok {
			t.Fatalf("page %d truncated without next_cursor: %#v", pages, data)
		}
		last := rows[len(rows)-1].(map[string]any)
		if cursor["after_id"] != last["id"] || cursor["after_resource_type"] != last["resource_type"] {
			t.Fatalf("page %d next_cursor = %#v, want last row %v/%v", pages, cursor, last["resource_type"], last["id"])
		}
		pag := data["pagination"].(map[string]any)
		nextArgs := pag["next_args"].(map[string]any)
		if nextArgs["after_id"] != last["id"] || nextArgs["after_resource_type"] != last["resource_type"] {
			t.Fatalf("page %d pagination.next_args = %#v, want last row", pages, nextArgs)
		}
		afterType = cursor["after_resource_type"].(string)
		afterID = cursor["after_id"].(string)
	}
	if len(seen) != len(all) {
		t.Fatalf("walked %d unique rows, want %d", len(seen), len(all))
	}
	for i, item := range all {
		if seen[i] != item.id {
			t.Fatalf("row %d = %q, want %q", i, seen[i], item.id)
		}
	}
}

// TestListCloudResourcesKeysetBudgetPageWithFieldsStrippingIDAndResourceType
// proves applyResponseBudget snapshots keyset cursors before fields projection,
// so a fields filter that strips id and resource_type still trims an over-budget
// response and re-mints an accurate next_cursor and pagination.next_args.
func TestListCloudResourcesKeysetBudgetPageWithFieldsStrippingIDAndResourceType(t *testing.T) {
	t.Parallel()

	const totalRows = 35
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pageRows := make([]map[string]any, 0, totalRows)
		for i := 0; i < totalRows; i++ {
			id := fmt.Sprintf("cloud_resource:%04d", i)
			pageRows = append(pageRows, map[string]any{
				"id":            id,
				"resource_type": "aws_lambda_function",
				"name":          "fn-" + id,
				"arn":           "arn:aws:lambda:us-east-1:123456789012:function:" + id,
				"attributes":    map[string]any{"runtime": "nodejs26.x", "image_uri": strings.Repeat("p", 2600)},
			})
		}
		querycontract.WriteSuccess(w, r, http.StatusOK, map[string]any{
			"resources":  pageRows,
			"count":      len(pageRows),
			"limit":      50,
			"truncated":  false,
			"pagination": pagination.CursorLowerBoundScan(len(pageRows), 50, false, false, false, nil, "count_cloud_resources"),
			"scope":      map[string]string{},
		}, querycontract.BuildTruthEnvelope(
			querycontract.ProfileLocalAuthoritative,
			"platform_impact.cloud_resource_list",
			querycontract.TruthBasisAuthoritativeGraph,
			"keyset paged cloud resources",
		))
	})

	args := map[string]any{
		"limit":  50,
		"fields": []any{"name", "arn", "attributes"},
	}
	res := dispatchBudgetPage(t, handler, "list_cloud_resources", args, defaultToolResponseByteBudget)
	if res.IsError {
		t.Fatalf("dispatch with fields stripping id/resource_type returned error: %+v", res.Envelope)
	}
	if size := estimateResponseBytes(res); size > defaultToolResponseByteBudget {
		t.Fatalf("serialized size %d exceeds budget %d", size, defaultToolResponseByteBudget)
	}
	data := res.Envelope.Data.(map[string]any)
	rows := data["resources"].([]any)
	if len(rows) == 0 || len(rows) >= totalRows {
		t.Fatalf("retained rows = %d, want trimmed non-empty prefix < %d", len(rows), totalRows)
	}
	for i, raw := range rows {
		row := raw.(map[string]any)
		if _, hasID := row["id"]; hasID {
			t.Fatalf("row %d retained id despite fields projection: %#v", i, row)
		}
		if _, hasRT := row["resource_type"]; hasRT {
			t.Fatalf("row %d retained resource_type despite fields projection: %#v", i, row)
		}
	}
	wantLastID := fmt.Sprintf("cloud_resource:%04d", len(rows)-1)
	cursor, ok := data["next_cursor"].(map[string]any)
	if !ok {
		t.Fatalf("trimmed response missing next_cursor: %#v", data)
	}
	if cursor["after_id"] != wantLastID || cursor["after_resource_type"] != "aws_lambda_function" {
		t.Fatalf("next_cursor = %#v, want after_id=%q after_resource_type=aws_lambda_function", cursor, wantLastID)
	}
	nextArgs := data["pagination"].(map[string]any)["next_args"].(map[string]any)
	if nextArgs["after_id"] != wantLastID || nextArgs["after_resource_type"] != "aws_lambda_function" {
		t.Fatalf("pagination.next_args = %#v, want after_id=%q after_resource_type=aws_lambda_function", nextArgs, wantLastID)
	}
}

func TestCloudResourcesRouteForwardsAttributeFilters(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		tool string
		path string
	}{
		{"list_cloud_resources", "/api/v0/cloud/resources"},
		{"count_cloud_resources", "/api/v0/cloud/resources/summary"},
	} {
		req, err := resolveRoute(tc.tool, map[string]any{
			"account_id":       "123456789012",
			"service_kind":     "lambda",
			"attributes":       map[string]any{"runtime": "nodejs26.x"},
			"attribute_prefix": map[string]any{"vpc_id": "vpc-prod"},
		})
		if err != nil {
			t.Fatalf("resolveRoute(%s) error = %v", tc.tool, err)
		}
		if req.Path != tc.path {
			t.Fatalf("%s path = %q, want %q", tc.tool, req.Path, tc.path)
		}
		if got, want := req.Query["attributes"], `{"runtime":"nodejs26.x"}`; got != want {
			t.Fatalf("%s attributes query = %q, want %q", tc.tool, got, want)
		}
		if got, want := req.Query["attribute_prefix"], `{"vpc_id":"vpc-prod"}`; got != want {
			t.Fatalf("%s attribute_prefix query = %q, want %q", tc.tool, got, want)
		}
	}
}
