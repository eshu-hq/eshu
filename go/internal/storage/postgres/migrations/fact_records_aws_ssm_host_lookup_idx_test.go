// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

func TestFactRecordsAWSSSMHostLookupIndexesShape(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		clauses []string
	}{
		{
			name: "fact_records_aws_ssm_host_app_name_lookup_idx",
			clauses: []string{
				"CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_aws_ssm_host_app_name_lookup_idx",
				"ON fact_records (",
				"(LOWER(COALESCE(payload->>'name', ''))) text_pattern_ops",
				"WHERE fact_kind = 'aws_ssm_host_application'",
				"AND is_tombstone = FALSE",
			},
		},
		{
			name: "fact_records_aws_ssm_host_instance_lookup_idx",
			clauses: []string{
				"CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_aws_ssm_host_instance_lookup_idx",
				"ON fact_records (",
				"fact_kind",
				"(payload->>'instance_id')",
				"WHERE fact_kind IN ('aws_ssm_host_application', 'aws_ssm_host_platform')",
				"AND is_tombstone = FALSE",
			},
		},
	}

	defs := make(map[string]Definition)
	for _, def := range BootstrapDefinitions() {
		defs[def.Name] = def
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			def, ok := defs[tc.name]
			if !ok {
				t.Fatalf("BootstrapDefinitions() missing %q", tc.name)
			}
			for _, want := range tc.clauses {
				if !strings.Contains(def.SQL, want) {
					t.Fatalf("%s missing required index clause %q:\n%s", tc.name, want, def.SQL)
				}
			}
			var code strings.Builder
			for line := range strings.Lines(def.SQL) {
				if i := strings.Index(line, "--"); i >= 0 {
					line = line[:i]
				}
				code.WriteString(line + "\n")
			}
			if strings.Count(code.String(), ";") != 1 {
				t.Fatalf("%s must hold exactly one statement, got %d semicolons", tc.name, strings.Count(code.String(), ";"))
			}
		})
	}
}
