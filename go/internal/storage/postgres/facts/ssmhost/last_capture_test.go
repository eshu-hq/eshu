// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ssmhost

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

// lastCaptureClauses are the load-bearing clauses that resolve each host's
// last complete capture instead of the active generation alone (eshu#12589).
var lastCaptureClauses = []string{
	"WITH candidate AS MATERIALIZED",
	"SELECT DISTINCT",
	"WHEN EXISTS (",
	"generation.status IN ('superseded', 'completed')",
	"generation.activated_at IS NOT NULL",
	"ORDER BY generation.activated_at DESC, generation.ingested_at DESC, generation.generation_id DESC",
	"ORDER BY prior.activated_at DESC, prior.ingested_at DESC, prior.generation_id DESC",
	"COALESCE(candidate.payload->>'instance_id', '') AS instance_id",
	"WHEN stream.instance_id !~ '[^[:space:]]'",
	"latest.instance_id = COALESCE(candidate.payload->>'instance_id', '')",
	"stream.source_type = 'describe_instance_information'",
	"bool_and(COALESCE(member.payload->>'capture_time', '') = ''",
	"COALESCE(member.payload->>'observation_time', '') ~ '" + captureTimePattern + "'",
	"min(COALESCE(member.payload->>'capture_time', '')) ~ '" + captureTimePattern + "'",
	"fact.domain_family = 'cloud_infra'",
	"member.domain_family = 'cloud_infra'",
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

// TestCaptureTimePatternMatchesGoRFC3339 pins the SQL completeness pattern to
// the parser the consumer verdict uses. A looser pattern lets a capture the
// consumer drops evict the last complete one; a stricter one hides a capture
// the consumer would accept. The pattern stays within the syntax Postgres
// regular expressions and Go's regexp read alike.
func TestCaptureTimePatternMatchesGoRFC3339(t *testing.T) {
	t.Parallel()

	pattern := regexp.MustCompile(captureTimePattern)
	values := []string{
		"", " ", "garbage", "123", "2026-12-07", "2026-12-07 00:00:00Z",
		"2026-12-07T00:00:00Z", "2026-12-07T00:00:00", "2026-12-07t00:00:00Z",
		"2026-12-07T00:00:00z", " 2026-12-07T00:00:00Z", "2026-12-07T00:00:00Z ",
		"2026-12-07T00:00:00Z\n", "2026-12-07T00:00:00.5Z", "2026-12-07T00:00:00,5Z",
		"2026-12-07T00:00:00.Z", "2026-12-07T00:00:00.123456789012Z",
		"2026-12-07T5:00:00Z", "2026-12-07T24:00:00Z", "2026-12-07T00:60:00Z",
		"2026-12-07T00:00:60Z", "2026-12-07T00:00:00+05:30", "2026-12-07T00:00:00-08:00",
		"2026-12-07T00:00:00+24:60", "2026-12-07T00:00:00+25:00", "2026-12-07T00:00:00+00:61",
		"2026-12-07T00:00:00+0530", "2026-12-07T00:00:00+05", "26-12-07T00:00:00Z",
	}
	// Every month and day slot, including the invalid ones, across leap and
	// common years.
	for _, year := range []int{0, 1900, 2000, 2025, 2026, 2028, 2100, 2400} {
		for month := 0; month <= 13; month++ {
			for day := 0; day <= 32; day++ {
				values = append(values, fmt.Sprintf("%04d-%02d-%02dT00:00:00Z", year, month, day))
			}
		}
	}
	for _, value := range values {
		_, err := time.Parse(time.RFC3339, value)
		if got, want := pattern.MatchString(value), err == nil; got != want {
			t.Errorf("captureTimePattern.MatchString(%q) = %v, time.Parse accepts = %v", value, got, want)
		}
	}
}
