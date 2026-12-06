// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

// TestFactRecordsKubernetesLiveNamespaceLookupIndexShape pins that migration
// 428 builds the concurrent partial btree the digest-bounded Kubernetes
// namespace runtime-context lookup uses (#12160): one concurrent statement
// keyed on (BTRIM(payload->>'cluster_id'), BTRIM(payload->>'namespace'),
// observed_at DESC, fact_id DESC) for active non-tombstoned
// kubernetes_live.namespace facts.
func TestFactRecordsKubernetesLiveNamespaceLookupIndexShape(t *testing.T) {
	t.Parallel()

	var found *Definition
	for _, def := range BootstrapDefinitions() {
		if def.Name == "fact_records_kubernetes_live_namespace_lookup_idx" {
			d := def
			found = &d
		}
	}
	if found == nil {
		t.Fatal("BootstrapDefinitions() has no fact_records_kubernetes_live_namespace_lookup_idx migration")
	}
	sql := found.SQL
	for _, want := range []string{
		"CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_kubernetes_live_namespace_lookup_idx",
		"ON fact_records (",
		"BTRIM(payload->>'cluster_id')",
		"BTRIM(payload->>'namespace')",
		"observed_at DESC",
		"fact_id DESC",
		"WHERE fact_kind = 'kubernetes_live.namespace'",
		"AND is_tombstone = FALSE",
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("428 missing required index clause %q:\n%s", want, sql)
		}
	}
	var code strings.Builder
	for line := range strings.Lines(sql) {
		if i := strings.Index(line, "--"); i >= 0 {
			line = line[:i]
		}
		code.WriteString(line + "\n")
	}
	if strings.Count(code.String(), ";") != 1 {
		t.Fatalf("428 must hold exactly one statement, got %d semicolons", strings.Count(code.String(), ";"))
	}
}
