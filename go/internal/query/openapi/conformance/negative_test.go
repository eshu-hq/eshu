// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package conformance

import (
	"strings"
	"testing"
)

// fixtureSpec is a synthetic OpenAPI document: one compliant list route, one
// lookalike list route, two byte-window routes that resume by byte_offset
// (only /window has aliases), one scalar route, and one mutation.
const fixtureSpec = `{
  "paths": {
    "/list": {"get": {
      "parameters": [
        {"name": "limit", "in": "query", "schema": {"type": "integer", "minimum": 1, "maximum": 100}},
        {"name": "cursor", "in": "query", "schema": {"type": "string"}}
      ],
      "responses": {"200": {"content": {"application/json": {"schema": {"type": "object", "properties": {
        "rows": {"type": "array", "items": {"type": "object"}},
        "pagination": {"$ref": "#/components/schemas/PaginationMetadata"}
      }}}}}}
    }},
    "/lookalike": {"get": {
      "parameters": [
        {"name": "limit", "in": "query", "schema": {"type": "integer"}},
        {"name": "offset", "in": "query", "schema": {"type": "integer"}}
      ],
      "responses": {"200": {"content": {"application/json": {"schema": {"type": "object", "properties": {
        "rows": {"type": "array", "items": {"type": "object"}},
        "pagination": {"type": "object", "properties": {"limit": {"type": "integer"}, "has_more": {"type": "boolean"}}}
      }}}}}}
    }},
    "/window": {"get": {
      "parameters": [
        {"name": "max_bytes", "in": "query", "schema": {"type": "integer", "minimum": 1, "maximum": 1024}},
        {"name": "byte_offset", "in": "query", "schema": {"type": "integer", "minimum": 0}},
        {"name": "label", "in": "query", "schema": {"type": "string"}}
      ],
      "responses": {"200": {"content": {"application/json": {"schema": {"type": "object", "properties": {
        "content": {"type": "string"},
        "pagination": {"$ref": "#/components/schemas/PaginationMetadata"}
      }}}}}}
    }},
    "/window2": {"get": {
      "parameters": [
        {"name": "max_bytes", "in": "query", "schema": {"type": "integer", "minimum": 1, "maximum": 1024}},
        {"name": "byte_offset", "in": "query", "schema": {"type": "integer", "minimum": 0}},
        {"name": "label", "in": "query", "schema": {"type": "string"}}
      ],
      "responses": {"200": {"content": {"application/json": {"schema": {"type": "object", "properties": {
        "content": {"type": "string"},
        "pagination": {"$ref": "#/components/schemas/PaginationMetadata"}
      }}}}}}
    }},
    "/item/{id}": {"get": {
      "parameters": [{"name": "id", "in": "path", "required": true, "schema": {"type": "string"}}],
      "responses": {"200": {"content": {"application/json": {"schema": {"type": "object", "properties": {
        "name": {"type": "string"},
        "detail": {"type": "object", "properties": {"tags": {"type": "array", "items": {"type": "string"}}}}
      }}}}}}
    }},
    "/write": {"post": {"responses": {"200": {"description": "ok"}}}}
  },
  "components": {"schemas": {"PaginationMetadata": {"type": "object"}}}
}`

func fixtureOwnership() map[string]string {
	return map[string]string{
		"GET /list":      channelRead,
		"GET /lookalike": channelRead,
		"GET /item/{id}": channelRead,
		"GET /window":    channelRead,
		"GET /window2":   channelRead,
		"POST /write":    channelMutation,
	}
}

// fixtureLedgers classifies the fixture cleanly.
func fixtureLedgers() ledgers {
	return ledgers{
		scalar: map[string]scalarEntry{
			"GET /item/{id}": {Category: "single_item", Reason: "one item", Arrays: []string{"detail.tags"}, Bound: "go/go.mod:1"},
		},
		pending: map[string][]string{
			"GET /lookalike": {facetLimitMaximumAbsent, facetLimitMinimumAbsent, facetResponsePagination},
			"GET /window2":   {facetContinuationAbsent, facetLimitParamAbsent},
		},
		aliases: map[string]limitAlias{
			"GET /window": {Param: "max_bytes", Reason: "byte window size"},
		},
		continuations: map[string]continuationAlias{
			"GET /window": {Param: "byte_offset", Reason: "byte window resume offset"},
		},
	}
}

func TestClassifyAcceptsCleanFixture(t *testing.T) {
	t.Parallel()

	r := classify(parseDocument(t, fixtureSpec), fixtureOwnership(), fixtureLedgers())
	if len(r.violations) != 0 {
		t.Fatalf("violations = %v, want none", r.violations)
	}
	if len(r.compliant) != 2 || len(r.scalar) != 1 || len(r.pending) != 2 || len(r.mutation) != 1 {
		t.Fatalf("buckets = %d/%d/%d/%d, want 2/1/2/1", len(r.compliant), len(r.scalar), len(r.pending), len(r.mutation))
	}
}

func TestClassifyRejectsMisclassification(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		mutate func(o map[string]string, l *ledgers)
		want   string
	}{
		"new non-compliant list route": {
			mutate: func(_ map[string]string, l *ledgers) { delete(l.pending, "GET /lookalike") },
			want:   "GET /lookalike: read route is not list-pagination compliant",
		},
		"pending facet drift": {
			mutate: func(_ map[string]string, l *ledgers) {
				l.pending["GET /lookalike"] = []string{facetLimitMinimumAbsent}
			},
			want: "GET /lookalike: pending row records",
		},
		"stale pending row": {
			mutate: func(_ map[string]string, l *ledgers) { l.pending["GET /gone"] = []string{facetContinuationAbsent} },
			want:   "GET /gone: stale pending ledger row",
		},
		"pending row on compliant route": {
			mutate: func(_ map[string]string, l *ledgers) { l.pending["GET /list"] = []string{facetContinuationAbsent} },
			want:   "GET /list: pending row is stale",
		},
		"scalar row on list route": {
			mutate: func(_ map[string]string, l *ledgers) {
				delete(l.pending, "GET /lookalike")
				l.scalar["GET /lookalike"] = scalarEntry{Category: "count", Reason: "r", Arrays: []string{"rows"}, Bound: "go/go.mod:1"}
			},
			want: "GET /lookalike: scalar allowlist row declares list pagination",
		},
		"scalar row with unpinned array": {
			mutate: func(_ map[string]string, l *ledgers) {
				l.scalar["GET /item/{id}"] = scalarEntry{Category: "single_item", Reason: "r", Arrays: []string{}}
			},
			want: "GET /item/{id}: scalar row pins arrays",
		},
		"scalar array without citation": {
			mutate: func(_ map[string]string, l *ledgers) {
				l.scalar["GET /item/{id}"] = scalarEntry{Category: "single_item", Reason: "r", Arrays: []string{"detail.tags"}, Bound: "go/no-such-file.go:3"}
			},
			want: "GET /item/{id}: array-bearing scalar row needs a bound citation",
		},
		"unknown scalar category": {
			mutate: func(_ map[string]string, l *ledgers) {
				l.scalar["GET /item/{id}"] = scalarEntry{Category: "tiny", Reason: "r", Arrays: []string{"detail.tags"}, Bound: "go/go.mod:1"}
			},
			want: `GET /item/{id}: scalar category "tiny"`,
		},
		"route missing from ownership": {
			mutate: func(o map[string]string, _ *ledgers) { delete(o, "GET /list") },
			want:   "GET /list: in the OpenAPI spec but has no row",
		},
		"unknown channel": {
			mutate: func(o map[string]string, _ *ledgers) { o["GET /list"] = "maybe" },
			want:   `GET /list: unknown ownership channel "maybe"`,
		},
		"ownership row without operation": {
			mutate: func(o map[string]string, _ *ledgers) { o["GET /orphan"] = channelRead },
			want:   "GET /orphan: has an ownership row but no OpenAPI operation",
		},
		"mutation in ledger": {
			mutate: func(_ map[string]string, l *ledgers) { l.pending["POST /write"] = []string{facetContinuationAbsent} },
			want:   "POST /write: pending ledger row names a mutation route",
		},
		"alias naming an undeclared input": {
			mutate: func(_ map[string]string, l *ledgers) {
				l.aliases["GET /list"] = limitAlias{Param: "max_rows", Reason: "r"}
			},
			want: `GET /list: limit alias names "max_rows"`,
		},
		"continuation alias naming an undeclared input": {
			mutate: func(_ map[string]string, l *ledgers) {
				l.continuations["GET /window"] = continuationAlias{Param: "byte_cursor", Reason: "r"}
			},
			want: `GET /window: continuation alias names "byte_cursor", which the operation does not declare`,
		},
		"continuation alias without reason": {
			mutate: func(_ map[string]string, l *ledgers) {
				l.continuations["GET /window"] = continuationAlias{Param: "byte_offset", Reason: " "}
			},
			want: "GET /window: continuation alias needs a param and a reason",
		},
		"stale continuation alias": {
			mutate: func(_ map[string]string, l *ledgers) {
				l.continuations["GET /gone"] = continuationAlias{Param: "byte_offset", Reason: "r"}
			},
			want: "GET /gone: stale continuation alias row",
		},
		"continuation alias on non-integer input": {
			mutate: func(_ map[string]string, l *ledgers) {
				l.continuations["GET /window"] = continuationAlias{Param: "label", Reason: "r"}
			},
			want: `GET /window: continuation alias "label" must be an integer input with minimum >= 0`,
		},
		"continuation alias on canonical name": {
			mutate: func(_ map[string]string, l *ledgers) {
				l.continuations["GET /lookalike"] = continuationAlias{Param: "offset", Reason: "r"}
			},
			want: `GET /lookalike: continuation alias names "offset", which already counts`,
		},
		"continuation alias on limit input": {
			mutate: func(_ map[string]string, l *ledgers) {
				l.continuations["GET /window"] = continuationAlias{Param: "max_bytes", Reason: "r"}
			},
			want: `GET /window: continuation alias names "max_bytes", which is the route's limit input`,
		},
		"continuation alias does not cover another route": {
			mutate: func(_ map[string]string, l *ledgers) { delete(l.pending, "GET /window2") },
			want:   "GET /window2: read route is not list-pagination compliant (missing continuation_absent, limit_param_absent)",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ownership := fixtureOwnership()
			l := fixtureLedgers()
			tc.mutate(ownership, &l)
			r := classify(parseDocument(t, fixtureSpec), ownership, l)
			if !containsPrefix(r.violations, tc.want) {
				t.Fatalf("violations = %v, want one starting %q", r.violations, tc.want)
			}
		})
	}
}

// containsPrefix reports whether any violation starts with want.
func containsPrefix(violations []string, want string) bool {
	for _, violation := range violations {
		if strings.HasPrefix(violation, want) {
			return true
		}
	}
	return false
}
