// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

// TestFactRecordsCloudRuntimeDriftKeyIndexShapes pins migrations 492 and 493
// (#12489): the partial expression btrees the cloud resource list enrichment
// uses to fetch a page's drift findings by key. Each is one concurrent
// statement whose expression and predicate match the enrichment probe
// byte-for-byte, so the planner can use it.
func TestFactRecordsCloudRuntimeDriftKeyIndexShapes(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		on   string
		pred string
	}{
		{
			name: "fact_records_multi_cloud_drift_uid_idx",
			on:   "ON fact_records ((payload->>'cloud_resource_uid'))",
			pred: "WHERE fact_kind = 'reducer_multi_cloud_runtime_drift_finding'\n      AND is_tombstone = FALSE",
		},
		{
			name: "fact_records_aws_cloud_drift_arn_idx",
			on:   "ON fact_records ((payload->>'arn'))",
			pred: "WHERE fact_kind = 'reducer_aws_cloud_runtime_drift_finding'\n      AND is_tombstone = FALSE",
		},
	} {
		var found *Definition
		for _, def := range BootstrapDefinitions() {
			if def.Name == tc.name {
				d := def
				found = &d
			}
		}
		if found == nil {
			t.Fatalf("BootstrapDefinitions() has no %s migration", tc.name)
		}
		sql := found.SQL
		for _, want := range []string{"CREATE INDEX CONCURRENTLY IF NOT EXISTS " + tc.name, tc.on, tc.pred} {
			if !strings.Contains(sql, want) {
				t.Fatalf("%s must contain %q:\n%s", tc.name, want, sql)
			}
		}
		var code strings.Builder
		for line := range strings.Lines(sql) {
			if i := strings.Index(line, "--"); i >= 0 {
				line = line[:i]
			}
			code.WriteString(line + "\n")
		}
		if got := strings.Count(code.String(), ";"); got != 1 {
			t.Fatalf("%s must hold exactly one statement, got %d semicolons", tc.name, got)
		}
	}
}

// TestFactRecordsCloudResourceEnrichmentKeyStatisticsShape pins migration 494
// (#12489): whole-table extended statistics on the two enrichment lookup
// expressions whose only indexes are partial. The planner ignores a partial
// index's expression statistics, so without these objects each per-key
// lookup estimated the default 0.5% selectivity (295 rows for one ARN on a
// 60k corpus) and the inflated plan cost crossed jit_above_cost, spending
// ~80 ms compiling a 6 ms query. The raw-identity expression must be
// byte-identical to CloudResourceIdentityRawIdentitySQL so it matches the
// probe and migration 469's index.
func TestFactRecordsCloudResourceEnrichmentKeyStatisticsShape(t *testing.T) {
	t.Parallel()

	const wantFile = "494_fact_records_cloud_resource_enrichment_key_stats.sql"
	var found *Definition
	for _, def := range BootstrapDefinitions() {
		if strings.HasSuffix(def.Path, "/"+wantFile) {
			d := def
			found = &d
		}
	}
	if found == nil {
		t.Fatalf("bootstrap has no %s", wantFile)
	}
	for _, want := range []string{
		"CREATE STATISTICS IF NOT EXISTS fact_records_cloud_resource_arn_stats\n    ON ((payload->>'arn'))\n    FROM fact_records;",
		"CREATE STATISTICS IF NOT EXISTS fact_records_cloud_resource_identity_raw_stats\n    ON ((" + CloudResourceIdentityRawIdentitySQL("") + "))\n    FROM fact_records;",
		"ANALYZE fact_records;",
	} {
		if !strings.Contains(found.SQL, want) {
			t.Errorf("%s does not contain %q:\n%s", wantFile, want, found.SQL)
		}
	}
	if strings.Contains(found.SQL, "CONCURRENTLY") {
		t.Errorf("%s must not mix a concurrent index build into a multi-statement file", wantFile)
	}
}
