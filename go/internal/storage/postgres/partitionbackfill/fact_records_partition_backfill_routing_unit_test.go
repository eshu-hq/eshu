// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package partitionbackfill

import (
	"errors"
	"strings"
	"testing"
)

// Offline unit tests for the routing helpers' adversarial branches: the
// identifier-character truth table, WHERE-split boundaries (identifier
// prefixes, position zero, quotes, case), WITH-strip shapes, multibyte
// truncation, the all-families parent route, and the error-chain guard on
// unmapped kinds.

func TestIsPartitionIdentCharUnit(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		char byte
		want bool
	}{
		{'_', true},
		{'$', true},
		{'a', true},
		{'Z', true},
		{'0', true},
		{'-', false},
		{' ', false},
		{'.', false},
	} {
		if got := isPartitionIdentChar(tc.char); got != tc.want {
			t.Errorf("isPartitionIdentChar(%q) = %v, want %v", tc.char, got, tc.want)
		}
	}
}

func TestSplitPartitionIndexWhereUnit(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		definition string
		wantHead   string
		wantWhere  string
	}{
		{
			name:       "where at position zero splits an empty head",
			definition: "WHERE (fact_kind = 'file')",
			wantHead:   "",
			wantWhere:  "(fact_kind = 'file')",
		},
		{
			name:       "where inside an identifier never splits",
			definition: "USING btree (a) WHEREAS (x = 1)",
			wantHead:   "USING btree (a) WHEREAS (x = 1)",
			wantWhere:  "",
		},
		{
			name:       "identifier containing where splits only at the keyword",
			definition: "USING btree (somewhere) WHERE (fact_kind = 'file'::text)",
			wantHead:   "USING btree (somewhere)",
			wantWhere:  "(fact_kind = 'file'::text)",
		},
		{
			name:       "escaped quote stays inside the predicate",
			definition: "USING btree ((c ->> 'it''s')) WHERE (fact_kind = 'file'::text)",
			wantHead:   "USING btree ((c ->> 'it''s'))",
			wantWhere:  "(fact_kind = 'file'::text)",
		},
		{
			name:       "lowercase where still splits",
			definition: "USING btree (a) where (fact_kind = 'file')",
			wantHead:   "USING btree (a)",
			wantWhere:  "(fact_kind = 'file')",
		},
		{
			name:       "quoted where before the keyword does not split early",
			definition: "USING btree ((c ->> 'where')) WHERE (fact_kind = 'file'::text)",
			wantHead:   "USING btree ((c ->> 'where'))",
			wantWhere:  "(fact_kind = 'file'::text)",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			head, where := splitPartitionIndexWhere(tc.definition)
			if head != tc.wantHead || where != tc.wantWhere {
				t.Fatalf("splitPartitionIndexWhere(%q) = (%q, %q), want (%q, %q)", tc.definition, head, where, tc.wantHead, tc.wantWhere)
			}
		})
	}
}

func TestStripPartitionIndexWithUnit(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		head string
		want string
	}{
		{
			name: "storage parameters strip cleanly",
			head: "USING btree (a) WITH (fillfactor=70)",
			want: "USING btree (a)",
		},
		{
			name: "trigram options strip to the bare key",
			head: "USING gin (lower((payload)::text) gin_trgm_ops) WITH (fastupdate=off)",
			want: "USING gin (lower((payload)::text) gin_trgm_ops)",
		},
		{
			name: "bare key stays untouched",
			head: "USING btree (a)",
			want: "USING btree (a)",
		},
		{
			name: "quoted with inside an expression survives",
			head: "USING btree ((c ->> 'within x')) WITH (fillfactor=70)",
			want: "USING btree ((c ->> 'within x'))",
		},
		{
			name: "with inside parentheses never strips",
			head: "USING btree (a WITH (x))",
			want: "USING btree (a WITH (x))",
		},
		{
			name: "identifier containing with never strips",
			head: "USING btree (within (x))",
			want: "USING btree (within (x))",
		},
		{
			name: "with without options stays untouched",
			head: "USING btree (a) WITH",
			want: "USING btree (a) WITH",
		},
		{
			name: "unterminated with drops the marker",
			head: "USING btree (a) WITH (fillfactor=70",
			want: "USING btree (a)",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := stripPartitionIndexWith(tc.head); got != tc.want {
				t.Fatalf("stripPartitionIndexWith(%q) = %q, want %q", tc.head, got, tc.want)
			}
		})
	}
}

func TestTruncatePostgresIdentifierMultibyteUnit(t *testing.T) {
	t.Parallel()

	name := strings.Repeat("a", 62) + "é"
	if len(name) != 64 {
		t.Fatalf("fixture has %d bytes, want 64", len(name))
	}
	got := truncatePostgresIdentifier(name)
	if got != strings.Repeat("a", 62) {
		t.Fatalf("truncatePostgresIdentifier(multibyte) = %q, want the 62-byte boundary", got)
	}
	if isUTF8Boundary("aé", 2) {
		t.Fatal("isUTF8Boundary at a continuation byte = true, want false")
	}
	if !isUTF8Boundary("aé", 1) {
		t.Fatal("isUTF8Boundary at a character boundary = false, want true")
	}
}

func TestRoutePartitionShadowIndexEightFamiliesAttachToParent(t *testing.T) {
	t.Parallel()

	def := `CREATE INDEX fact_records_all_families_idx ON s.fact_records USING btree (scope_id) WHERE (fact_kind IN ('file', 'documentation_document', 'gcp_cloud_relationship', 'aws_iam_permission', 'oci_registry.image_manifest', 'vulnerability.cve', 'incident.alert', 'reducer_package_ownership_correlation'))`
	route, err := routePartitionShadowIndex("fact_records_all_families_idx", def)
	if err != nil {
		t.Fatalf("routePartitionShadowIndex = (%+v, %v), want no error", route, err)
	}
	if !route.parentAttached {
		t.Fatalf("routePartitionShadowIndex = %+v, want the parent-attached route for all eight families", route)
	}
}

func TestRoutePartitionShadowIndexUnmappedKindKeepsItsCause(t *testing.T) {
	t.Parallel()

	_, err := routePartitionShadowIndex("fact_records_future_kind_idx", `CREATE INDEX fact_records_future_kind_idx ON s.fact_records USING btree (scope_id) WHERE (fact_kind = 'future.not_a_kind'::text)`)
	if err == nil {
		t.Fatal("routePartitionShadowIndex(unmapped) = nil, want an error")
	}
	if !strings.Contains(err.Error(), "unmapped fact_kind") {
		t.Fatalf("routePartitionShadowIndex error = %q, want the unmapped-kind failure", err)
	}
	if errors.Unwrap(err) == nil {
		t.Fatalf("routePartitionShadowIndex error %q drops the domain-family cause", err)
	}
}

func TestRenderPartitionIndexBuildWithoutWhereUnit(t *testing.T) {
	t.Parallel()

	got, err := renderPartitionIndexBuild(`CREATE INDEX fact_records_scope_generation_idx ON s.fact_records USING btree (scope_id, generation_id)`, "fact_records_scope_generation_idx", `"eshu_partition_stage"."fact_records"`, " ")
	if err != nil {
		t.Fatalf("renderPartitionIndexBuild = (%q, %v), want no error", got, err)
	}
	want := `CREATE INDEX IF NOT EXISTS "fact_records_scope_generation_idx" ON "eshu_partition_stage"."fact_records" USING btree (scope_id, generation_id)`
	if got != want {
		t.Fatalf("renderPartitionIndexBuild = %q, want %q", got, want)
	}
}
