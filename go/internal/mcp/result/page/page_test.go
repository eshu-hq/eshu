// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package page_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/mcp/result/page"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func decode(t *testing.T, raw string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return out
}

func TestCollection(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		data string
		want string
	}{
		"offset pagination mode":   {`{"findings":[{},{}],"pagination":{"mode":"offset","returned":2}}`, "findings"},
		"numeric offset and limit": {`{"findings":[{},{}],"offset":0,"limit":5}`, "findings"},
		"count picks the rows":     {`{"findings":[{},{}],"services":[{},{},{}],"count":2,"offset":0,"limit":5}`, "findings"},
		"offset cursor object":     {`{"images":[{},{}],"count":2,"offset":0,"limit":2,"next_cursor":{"offset":2}}`, "images"},
		"cursor mode":              {`{"findings":[{},{}],"offset":0,"limit":5,"pagination":{"mode":"cursor"}}`, ""},
		"opaque next cursor":       {`{"findings":[{},{}],"offset":0,"limit":5,"next_cursor":"abc"}`, ""},
		"keyset next cursor":       {`{"findings":[{},{}],"offset":0,"limit":5,"next_cursor":{"after_id":"a"}}`, ""},
		"no offset paging":         {`{"findings":[{},{}]}`, ""},
		"two arrays match count":   {`{"findings":[{},{}],"results":[{},{}],"count":2,"offset":0,"limit":5}`, ""},
		"unlisted twin of count":   {`{"mystery":[{},{}],"services":[{},{}],"count":2,"offset":0,"limit":5}`, ""},
		"count matches no array":   {`{"findings":[{},{}],"count":40,"offset":0,"limit":5}`, ""},
		"two arrays and no count":  {`{"findings":[{},{}],"services":[{}],"offset":0,"limit":5}`, ""},
		"unlisted only array":      {`{"mystery":[{},{}],"offset":0,"limit":5}`, ""},
		"one row cannot be cut":    {`{"findings":[{}],"offset":0,"limit":5}`, ""},
	} {
		got, ok := page.Collection(decode(t, test.data))
		if got != test.want || ok != (test.want != "") {
			t.Errorf("%s: Collection() = %q, %v, want %q", name, got, ok, test.want)
		}
	}
}

func TestTrimKeepsOffsetPrefixAndLeavesInputUntouched(t *testing.T) {
	t.Parallel()

	raw := `{"findings":[{"i":0},{"i":1},{"i":2},{"i":3}],"count":4,"offset":10,"limit":4,"next_offset":14,
		"pagination":{"mode":"offset","returned":4,"has_more":true,"total_count":99,"next_args":{"offset":14},"suggested_rollup_tool":"count_x"}}`
	envelope := &querycontract.ResponseEnvelope{Data: decode(t, raw), Truth: &querycontract.TruthEnvelope{}}
	out, ok := page.Trim(page.Input{
		Tool: "list_x", Collection: "findings", Envelope: envelope, Budget: 100,
		Args: map[string]any{"offset": 10, "repo_id": "r"},
		Size: func(e *querycontract.ResponseEnvelope) int {
			return 40 * len(e.Data.(map[string]any)["findings"].([]any))
		},
	})
	if !ok || out.Returned != 2 || out.Available != 4 {
		t.Fatalf("Trim() = %+v, %v, want 2 of 4", out, ok)
	}
	got, _ := json.Marshal(out.Envelope.Data.(map[string]any)["pagination"])
	want := `{"has_more":true,"mode":"offset","next_args":{"offset":12},"returned":2,"suggested_rollup_tool":"count_x","total_count":99}`
	if string(got) != want {
		t.Errorf("pagination = %s, want %s", got, want)
	}
	data := out.Envelope.Data.(map[string]any)
	if data["next_offset"] != 12 || data["count"] != 2 || data["truncated"] != true {
		t.Errorf("next_offset/count/truncated = %v/%v/%v", data["next_offset"], data["count"], data["truncated"])
	}
	if !out.Envelope.Truth.Truncated || len(out.Envelope.Truth.Omissions) != 1 || out.Envelope.Truth.Omissions[0].Section != "findings" {
		t.Errorf("truth = %+v", out.Envelope.Truth)
	}
	hints, _ := json.Marshal(data["response_hints"])
	if wantCall := `"recommended_next_calls":[{"arguments":{"offset":12,"repo_id":"r"},"tool":"list_x"}]`; !strings.Contains(string(hints), wantCall) {
		t.Errorf("response_hints = %s, want %s", hints, wantCall)
	}
	after, _ := json.Marshal(envelope.Data)
	before, _ := json.Marshal(decode(t, raw))
	if string(after) != string(before) || envelope.Truth.Truncated {
		t.Error("Trim mutated its input")
	}
}

func TestAnnotate(t *testing.T) {
	t.Parallel()

	data := decode(t, `{"truncated":true,"pagination":{"suggested_rollup_tool":"count_x"}}`)
	got, ok := page.Annotate(data)
	if !ok {
		t.Fatal("Annotate() = false for a truncated response")
	}
	hints := got["response_hints"].(map[string]any)
	if hints["fields_hint"] == nil || hints["suggested_rollup_tool"] != "count_x" {
		t.Errorf("hints = %#v", hints)
	}
	if _, mutated := data["response_hints"]; mutated {
		t.Error("Annotate mutated its input")
	}
	if _, ok := page.Annotate(decode(t, `{"truncated":false}`)); ok {
		t.Error("Annotate() added hints to a complete response")
	}
}

func TestTrimKeysetReMintsCursorAndSupportsFieldsFallback(t *testing.T) {
	t.Parallel()

	raw := `{"resources":[
		{"id":"cloud_resource:1","resource_type":"aws_lambda_function","name":"fn-1"},
		{"id":"cloud_resource:2","resource_type":"aws_lambda_function","name":"fn-2"},
		{"id":"cloud_resource:3","resource_type":"aws_s3_bucket","name":"bkt-3"}
	],"count":3,"limit":50,"truncated":false,
	"pagination":{"mode":"cursor","returned":3,"has_more":false,"suggested_rollup_tool":"count_cloud_resources"}}`
	orig := decode(t, raw)
	cursors := page.SnapshotCloudResourceCursors(orig)
	// Simulate fields projection stripping id and resource_type from each row.
	projected := decode(t, `{"resources":[{"name":"fn-1"},{"name":"fn-2"},{"name":"bkt-3"}],"count":3,"limit":50,"truncated":false,"pagination":{"mode":"cursor","returned":3,"has_more":false,"suggested_rollup_tool":"count_cloud_resources"}}`)
	envelope := &querycontract.ResponseEnvelope{Data: projected, Truth: &querycontract.TruthEnvelope{}}

	out, ok := page.Trim(page.Input{
		Tool: "list_cloud_resources", Collection: "resources", Envelope: envelope, Budget: 90,
		Args:         map[string]any{"account_id": "123456789012", "limit": 50},
		KeysetCursor: page.CloudResourceKeysetCursor(cursors),
		Size: func(e *querycontract.ResponseEnvelope) int {
			return 40 * len(e.Data.(map[string]any)["resources"].([]any))
		},
	})
	if !ok || out.Returned != 2 || out.Available != 3 {
		t.Fatalf("Trim(keyset) = %+v, %v, want 2 of 3", out, ok)
	}
	data := out.Envelope.Data.(map[string]any)
	if data["count"] != 2 || data["truncated"] != true {
		t.Fatalf("count/truncated = %v/%v, want 2/true", data["count"], data["truncated"])
	}
	if _, hasOffset := data["next_offset"]; hasOffset {
		t.Fatalf("keyset budget page must not emit next_offset: %v", data["next_offset"])
	}
	wantCursor := `{"after_id":"cloud_resource:2","after_resource_type":"aws_lambda_function"}`
	gotCursor, _ := json.Marshal(data["next_cursor"])
	if string(gotCursor) != wantCursor {
		t.Fatalf("next_cursor = %s, want %s", gotCursor, wantCursor)
	}
	gotPagination, _ := json.Marshal(data["pagination"])
	wantPagination := `{"has_more":true,"mode":"cursor","next_args":{"after_id":"cloud_resource:2","after_resource_type":"aws_lambda_function"},"returned":2,"suggested_rollup_tool":"count_cloud_resources"}`
	if string(gotPagination) != wantPagination {
		t.Fatalf("pagination = %s, want %s", gotPagination, wantPagination)
	}
	hints, _ := json.Marshal(data["response_hints"])
	if !strings.Contains(string(hints), `"after_id":"cloud_resource:2"`) || !strings.Contains(string(hints), `"after_resource_type":"aws_lambda_function"`) {
		t.Fatalf("response_hints missing keyset continuation: %s", hints)
	}
	if !out.Envelope.Truth.Truncated || len(out.Envelope.Truth.Omissions) != 1 || out.Envelope.Truth.Omissions[0].Section != "resources" {
		t.Fatalf("truth = %+v", out.Envelope.Truth)
	}
	// Fail closed when even the first row lacks an id.
	missingIDEnv := &querycontract.ResponseEnvelope{
		Data:  decode(t, `{"resources":[{"name":"a"},{"name":"b"}],"count":2}`),
		Truth: &querycontract.TruthEnvelope{},
	}
	if _, ok := page.Trim(page.Input{
		Tool: "list_cloud_resources", Collection: "resources", Envelope: missingIDEnv, Budget: 100,
		KeysetCursor: page.CloudResourceKeysetCursor(nil),
		Size:         func(*querycontract.ResponseEnvelope) int { return 10 },
	}); ok {
		t.Fatal("Trim(keyset) must fail closed when id is missing")
	}

	// Fail closed when even a single row exceeds the byte budget (fits(1) == false).
	oversizedEnv := &querycontract.ResponseEnvelope{
		Data:  decode(t, raw),
		Truth: &querycontract.TruthEnvelope{},
	}
	if _, ok := page.Trim(page.Input{
		Tool: "list_cloud_resources", Collection: "resources", Envelope: oversizedEnv, Budget: 50,
		KeysetCursor: page.CloudResourceKeysetCursor(cursors),
		Size:         func(*querycontract.ResponseEnvelope) int { return 51 },
	}); ok {
		t.Fatal("Trim(keyset) must fail closed when single row exceeds budget")
	}

	// Clone-then-set pagination.next_args preserves existing keys without mutating input.
	withExistingNextArgs := decode(t, `{"resources":[
		{"id":"cloud_resource:1","resource_type":"aws_lambda_function","name":"fn-1"},
		{"id":"cloud_resource:2","resource_type":"aws_lambda_function","name":"fn-2"}
	],"count":2,"limit":50,"truncated":true,
	"pagination":{"mode":"cursor","returned":2,"has_more":true,"next_args":{"account_id":"123456789012","after_id":"old"}}}`)
	existingEnv := &querycontract.ResponseEnvelope{Data: withExistingNextArgs, Truth: &querycontract.TruthEnvelope{}}
	trimmed, ok := page.Trim(page.Input{
		Tool: "list_cloud_resources", Collection: "resources", Envelope: existingEnv, Budget: 50,
		KeysetCursor: page.CloudResourceKeysetCursor(nil),
		Size: func(e *querycontract.ResponseEnvelope) int {
			return 40 * len(e.Data.(map[string]any)["resources"].([]any))
		},
	})
	if !ok || trimmed.Returned != 1 {
		t.Fatalf("Trim(keyset existing next_args) = %+v, %v, want 1", trimmed, ok)
	}
	gotNextArgs, _ := json.Marshal(trimmed.Envelope.Data.(map[string]any)["pagination"].(map[string]any)["next_args"])
	wantNextArgs := `{"account_id":"123456789012","after_id":"cloud_resource:1","after_resource_type":"aws_lambda_function"}`
	if string(gotNextArgs) != wantNextArgs {
		t.Fatalf("pagination.next_args = %s, want %s", gotNextArgs, wantNextArgs)
	}
	origNextArgs := withExistingNextArgs["pagination"].(map[string]any)["next_args"].(map[string]any)
	if origNextArgs["after_id"] != "old" {
		t.Fatalf("Trim(keyset) mutated input pagination.next_args: %#v", origNextArgs)
	}
}
