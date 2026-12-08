// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package declaration

import "testing"

func TestRowFromGraphEnrichesEOLRisk(t *testing.T) {
	t.Parallel()

	java8Row := rowFromGraph(map[string]any{
		"repo_id":       "repo-legacy",
		"relative_path": ".sdkmanrc",
		"scope_dir":     ".",
		"line_number":   1,
		"order_index":   0,
		"runtime":       "java",
		"source_kind":   "sdkmanrc",
		"raw_spec":      "1.8.0_292",
		"spec_kind":     "exact",
		"version_major": 8,
	})
	if java8Row.EOLRisk == nil {
		t.Fatalf("java8Row.EOLRisk = nil, want non-nil")
	}
	if java8Row.EOLRisk.Product != "java" || java8Row.EOLRisk.EOLDate == "" || java8Row.EOLRisk.MaintenanceStatus == "" || java8Row.EOLRisk.Reason == "" {
		t.Fatalf("java8Row.EOLRisk = %+v, want product=java + eol_date + maintenance_status + reason", java8Row.EOLRisk)
	}

	java7Row := rowFromGraph(map[string]any{
		"repo_id":       "repo-legacy",
		"relative_path": ".tool-versions",
		"scope_dir":     ".",
		"line_number":   2,
		"order_index":   0,
		"runtime":       "java",
		"source_kind":   "tool_versions",
		"raw_spec":      "1.7.0_80",
		"spec_kind":     "exact",
		"version_major": 7,
	})
	if java7Row.EOLRisk == nil || java7Row.EOLRisk.Status != "eol" {
		t.Fatalf("java7Row.EOLRisk = %+v, want eol status", java7Row.EOLRisk)
	}

	aliasRow := rowFromGraph(map[string]any{
		"repo_id":       "repo-legacy",
		"relative_path": ".nvmrc",
		"scope_dir":     ".",
		"line_number":   1,
		"order_index":   0,
		"runtime":       "node",
		"source_kind":   "nvmrc",
		"raw_spec":      "lts/*",
		"spec_kind":     "alias",
	})
	if aliasRow.EOLRisk != nil {
		t.Fatalf("aliasRow.EOLRisk = %+v, want nil for alias spec", aliasRow.EOLRisk)
	}
}
