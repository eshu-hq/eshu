// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workloadid

import (
	"slices"
	"testing"
)

func TestIsCanonicalWorkloadID(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		id   string
		want bool
	}{
		{"standard repository-scoped id", "workload:repository:r_8477a002:checkout", true},
		{"plain repo without colon", "workload:repo-a:checkout", true},
		{"internal space in workload name", "workload:repository:r_1:my svc", true},
		{"legacy name-only id", "workload:checkout", false},
		{"empty string", "", false},
		{"bare prefix", "workload:", false},
		{"blank repo segment", "workload::checkout", false},
		{"blank name segment", "workload:repository:r_1:", false},
		{"whitespace-only repo segment", "workload:   :checkout", false},
		{"whitespace-only name segment", "workload:repository:r_1:   ", false},
		{"padded repo segment", "workload: repository:r_1 :checkout", false},
		{"padded name segment", "workload:repository:r_1: checkout ", false},
		{"leading whitespace", " workload:repository:r_1:checkout", false},
		{"trailing whitespace", "workload:repository:r_1:checkout ", false},
		{"wrong scheme", "workload-instance:repository:r_1:checkout:prod", false},
		{"bare name", "checkout", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := IsCanonicalWorkloadID(tc.id); got != tc.want {
				t.Fatalf("IsCanonicalWorkloadID(%q) = %v, want %v", tc.id, got, tc.want)
			}
		})
	}
}

func TestIsLegacyWorkloadID(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		id   string
		want bool
	}{
		{"plain legacy id", "workload:checkout", true},
		{"hyphenated legacy id", "workload:api-gateway", true},
		{"internal space in name", "workload:my svc", true},
		{"canonical repository-scoped id", "workload:repository:r_8477a002:checkout", false},
		{"canonical two-segment id", "workload:repo:checkout", false},
		{"empty string", "", false},
		{"bare prefix", "workload:", false},
		{"blank remainder", "workload:   ", false},
		{"leading space after prefix", "workload: checkout", false},
		{"trailing space after name", "workload:checkout ", false},
		{"surrounding whitespace", " workload:checkout ", false},
		{"wrong scheme", "service:checkout", false},
		{"bare name", "checkout", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := IsLegacyWorkloadID(tc.id); got != tc.want {
				t.Fatalf("IsLegacyWorkloadID(%q) = %v, want %v", tc.id, got, tc.want)
			}
		})
	}
}

func TestCanonicalAndLegacyWorkloadIDAreMutuallyExclusive(t *testing.T) {
	t.Parallel()

	samples := []string{
		"",
		"workload:",
		"workload:   ",
		"workload:checkout",
		"workload: checkout",
		"workload:checkout ",
		"workload:repo:checkout",
		"workload:repository:r_1:checkout",
		"workload::checkout",
		"workload:repo:",
		"workload-instance:repo:checkout:prod",
		"checkout",
	}
	for _, s := range samples {
		if IsCanonicalWorkloadID(s) && IsLegacyWorkloadID(s) {
			t.Errorf("%q classified as both canonical and legacy", s)
		}
	}
}

type workloadRow struct {
	id     string
	name   string
	repoID string
	tag    string
}

func rowRef(r workloadRow) WorkloadRef {
	return WorkloadRef{ID: r.id, Name: r.name, RepoID: r.repoID}
}

func TestPreferCanonicalWorkloads(t *testing.T) {
	t.Parallel()

	legacyA := workloadRow{id: "workload:checkout", name: "checkout", repoID: "repository:a", tag: "legacy-a"}
	canonA := workloadRow{id: "workload:repository:a:checkout", name: "checkout", repoID: "repository:a", tag: "canon-a"}
	canonB := workloadRow{id: "workload:repository:b:checkout", name: "checkout", repoID: "repository:b", tag: "canon-b"}
	legacyC := workloadRow{id: "workload:checkout", name: "checkout", repoID: "repository:c", tag: "legacy-c"}
	legacyBlankRepo := workloadRow{id: "workload:checkout", name: "checkout", repoID: "", tag: "legacy-blank-repo"}
	legacyPaddedRepo := workloadRow{id: "workload:checkout", name: "checkout", repoID: " repository:a ", tag: "legacy-padded-repo"}
	legacyPaddedName := workloadRow{id: "workload: checkout", name: " checkout", repoID: "repository:a", tag: "legacy-padded-name"}
	canonWrongRepoField := workloadRow{id: "workload:repository:a:checkout", name: "checkout", repoID: "repository:other", tag: "canon-wrong-repo"}

	cases := []struct {
		name string
		in   []workloadRow
		want []workloadRow
	}{
		{
			name: "1. same-repo legacy + canonical drops legacy (legacy first)",
			in:   []workloadRow{legacyA, canonA},
			want: []workloadRow{canonA},
		},
		{
			name: "1b. same-repo legacy + canonical drops legacy (canonical first)",
			in:   []workloadRow{canonA, legacyA},
			want: []workloadRow{canonA},
		},
		{
			name: "2. cross-repo legacy + canonical keeps both in order",
			in:   []workloadRow{legacyA, canonB},
			want: []workloadRow{legacyA, canonB},
		},
		{
			name: "3. orphan legacy without twin is kept",
			in:   []workloadRow{legacyA},
			want: []workloadRow{legacyA},
		},
		{
			name: "4. two canonical workloads in different repos are both kept (ambiguous)",
			in:   []workloadRow{canonA, canonB},
			want: []workloadRow{canonA, canonB},
		},
		{
			name: "5. mixed preserves input order and drops only matched legacy",
			in:   []workloadRow{canonB, legacyA, legacyC, canonA},
			want: []workloadRow{canonB, legacyC, canonA},
		},
		{
			name: "6. blank repo_id on legacy is never dropped",
			in:   []workloadRow{legacyBlankRepo, canonA},
			want: []workloadRow{legacyBlankRepo, canonA},
		},
		{
			name: "7. padded repo_id or padded name on legacy matches trimmed canonical twin",
			in:   []workloadRow{legacyPaddedRepo, legacyPaddedName, canonA},
			want: []workloadRow{canonA},
		},
		{
			name: "8. twin with mismatched repo_id field does not suppress legacy",
			in:   []workloadRow{legacyA, canonWrongRepoField},
			want: []workloadRow{legacyA, canonWrongRepoField},
		},
		{
			name: "9. empty input returns empty",
			in:   []workloadRow{},
			want: []workloadRow{},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := PreferCanonicalWorkloads(tc.in, rowRef)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("PreferCanonicalWorkloads() = %+v, want %+v", got, tc.want)
			}
		})
	}
}
