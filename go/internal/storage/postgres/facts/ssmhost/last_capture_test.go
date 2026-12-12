// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ssmhost

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

// lastCaptureClauses are the load-bearing clauses that resolve each host's
// last complete capture instead of the active generation alone (eshu#12589).
var lastCaptureClauses = []string{
	"WITH candidate AS MATERIALIZED",
	"SELECT DISTINCT",
	"CASE WHEN EXISTS",
	"generation.status IN ('superseded', 'completed')",
	"generation.activated_at IS NOT NULL",
	"ORDER BY generation.ingested_at DESC, generation.generation_id DESC",
	"member.fact_kind IN ('aws_ssm_host_application', 'aws_ssm_host_platform')",
	"member.payload->>'instance_id' = stream.instance_id",
	"count(DISTINCT COALESCE(member.payload->>'capture_time', '')) = 1",
	"latest.generation_id = candidate.generation_id",
}

func TestActiveHostSQLResolvesLastCompleteCapture(t *testing.T) {
	t.Parallel()

	builds := map[string]func() (string, []any, error){
		"instance": func() (string, []any, error) {
			return BuildActiveHostFactsSQL(Filter{InstanceIDs: []string{"i-1"}}, "", 10)
		},
		"host_tuple": func() (string, []any, error) {
			return BuildActiveHostFactsSQL(Filter{Hosts: []cloud.SSMHostTuple{{InstanceID: "i-1"}}}, "", 10)
		},
		"scope_only": func() (string, []any, error) {
			return BuildActiveHostFactsSQL(Filter{ScopeIDs: []string{"scope-1"}}, "", 10)
		},
		"application": func() (string, []any, error) {
			return BuildActiveApplicationFactsSQL(PackageFilter{Names: []string{"openssl"}}, "", 10)
		},
	}
	for name, build := range builds {
		query, _, err := build()
		if err != nil {
			t.Fatalf("%s: build: %v", name, err)
		}
		for _, want := range lastCaptureClauses {
			if !strings.Contains(query, want) {
				t.Errorf("%s: SQL missing %q:\n%s", name, want, query)
			}
		}
	}
}

// TestApplicationSQLNameFilterDoesNotNarrowCaptureResolution guards the
// resurrection case: a newer capture without the matched application must
// still supersede the older capture that had it, so the name and cursor
// predicates belong to the candidate rows only.
func TestApplicationSQLNameFilterDoesNotNarrowCaptureResolution(t *testing.T) {
	t.Parallel()

	query, _, err := BuildActiveApplicationFactsSQL(
		PackageFilter{Names: []string{"openssl"}}, "fact-9", 10,
	)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	candidate, resolution, found := strings.Cut(query, "host_stream AS")
	if !found {
		t.Fatalf("SQL has no host_stream resolution stage:\n%s", query)
	}
	for _, predicate := range []string{"payload->>'name'", "fact.fact_id >"} {
		if !strings.Contains(candidate, predicate) {
			t.Errorf("candidate stage missing %q", predicate)
		}
		if strings.Contains(resolution, predicate) {
			t.Errorf("capture resolution must not filter on %q", predicate)
		}
	}
}
