// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestPartitionTerms(t *testing.T) {
	terms := []string{"a", "b", "c", "d", "e"}
	want := [][]string{{"a", "d"}, {"b", "e"}, {"c"}}
	if got := partitionTerms(terms, 3); !reflect.DeepEqual(got, want) {
		t.Fatalf("partitionTerms() = %v, want %v", got, want)
	}
}

func TestHashStringsPreservesOrder(t *testing.T) {
	if hashStrings([]string{"a", "b"}) == hashStrings([]string{"b", "a"}) {
		t.Fatal("assembled page hash must preserve row order")
	}
}

func TestSnapshotIDValidation(t *testing.T) {
	if !validSnapshotID("00000004-00000A1B-1") {
		t.Fatal("valid exported snapshot ID rejected")
	}
	if validSnapshotID("a'; DROP TABLE content_entities; --") {
		t.Fatal("unsafe snapshot ID accepted")
	}
}

func TestValidateProofMode(t *testing.T) {
	if err := validateProofMode("fixed_canonical"); err != nil {
		t.Fatalf("fixed mode rejected: %v", err)
	}
	if err := validateProofMode("fixed_diagnostic"); err != nil {
		t.Fatalf("read-only fixed diagnostic rejected: %v", err)
	}
	if err := validateProofMode("fixed_canonical_reader"); err != nil {
		t.Fatalf("read-only standby proof rejected: %v", err)
	}
	for _, mode := range []string{"", "parallel", "parallel8", "balanced", "deterministic", "diagnostic_punctuation", "timing_canonical", "explain_p1"} {
		if err := validateProofMode(mode); err == nil {
			t.Errorf("unsupported mode %q accepted", mode)
		}
	}
}

func TestDynamicWorkloadsPreselected(t *testing.T) {
	cases := dynamicWorkloads()
	want := []string{"canonical"}
	if len(cases) != len(want) {
		t.Fatalf("got %d workloads, want %d", len(cases), len(want))
	}
	for i, workload := range cases {
		if workload.name != want[i] || len(workload.terms) != 16 {
			t.Fatalf("workload %d: name=%q terms=%d", i, workload.name, len(workload.terms))
		}
		if !reflect.DeepEqual(workload.terms, terms) || !reflect.DeepEqual(workload.filters, []string{"eshu_require_content_substring_indexes_ready()"}) ||
			len(workload.baseArgs) != 0 || len(workload.allowedRepos) != 0 || workload.language != "" {
			t.Fatalf("canonical workload changed: %#v", workload)
		}
	}
}

func TestRunFixedModeCancelsContextOnConnectFailure(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{"fixed_diagnostic", "fixed_canonical_reader", "fixed_canonical"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			config, err := pgx.ParseConfig("postgres://eshu7033@127.0.0.1:1/fixture")
			if err != nil {
				t.Fatal(err)
			}
			config.Host = t.TempDir()
			if err := runFixedMode(mode, config, "fixture"); err == nil {
				t.Fatalf("runFixedMode(%q) with missing socket = nil, want error", mode)
			}
		})
	}
}
