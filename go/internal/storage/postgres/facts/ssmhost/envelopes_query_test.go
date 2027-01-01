// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ssmhost

import (
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// TestListSSMHostFactEnvelopesQueryShape pins the load-bearing contract of
// the cross-scope SSM host read: both inventory kinds, the instance-ID
// narrowing, the tombstone exclusion, the shared last-complete-capture
// resolution, and the deterministic order. The assertions derive from the shipped query
// constant, never a hand copy, so the guard cannot drift false-green.
func TestListSSMHostFactEnvelopesQueryShape(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"aws_ssm_host_application",
		"aws_ssm_host_platform",
		`payload->>'instance_id'`,
		"is_tombstone = FALSE",
		"active_generation_id",
		LastCaptureSQLHead,
		LastCaptureSQLTail,
		"ORDER BY candidate.fact_id ASC",
	} {
		if !strings.Contains(listSSMHostFactEnvelopesQuery, want) {
			t.Errorf("SSM host query is missing %q", want)
		}
	}
}

func TestCleanStringFilterValuesMatchesPGShared(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		input []string
	}{
		{name: "nil", input: nil},
		{name: "empty", input: []string{}},
		{name: "blanks_only", input: []string{"", " ", "\t\n"}},
		{name: "trim_dedup_sort_case", input: []string{" i-02 ", "i-01", "", "i-02", "I-01", "\ti-03\n", "   "}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := cleanStringFilterValues(tc.input)
			want := pgshared.CleanStringFilterValues(tc.input)
			if !slices.Equal(got, want) {
				t.Fatalf("cleanStringFilterValues(%q) = %q, want %q (pgshared.CleanStringFilterValues)", tc.input, got, want)
			}
		})
	}
}
