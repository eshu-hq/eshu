// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testfixtures

import (
	"regexp"
	"strings"
	"testing"
)

// TestDeferredPartitionScopesCarryTheTopologyEpochColumns pins the hand-rolled
// ingestion_scopes table to the columns the kubernetes topology reopen epoch
// reads (#12231). Every correlation maintenance pass probes that epoch, so a
// fixture missing s.status or s.source_system fails every deferred-partition
// live proof with "column does not exist" instead of testing anything.
func TestDeferredPartitionScopesCarryTheTopologyEpochColumns(t *testing.T) {
	t.Parallel()

	table := regexp.MustCompile(`(?s)CREATE TABLE ingestion_scopes \((.*?)\n\);`).FindStringSubmatch(DeferredPartitionProofSchemaSQL)
	if table == nil {
		t.Fatal("DeferredPartitionProofSchemaSQL defines no ingestion_scopes table")
	}
	for _, column := range []string{"status", "source_system", "active_generation_id"} {
		if !regexp.MustCompile(`(?m)^\s+` + column + `\s`).MatchString(table[1]) {
			t.Errorf("ingestion_scopes lacks column %q:\n%s", column, strings.TrimSpace(table[1]))
		}
	}
}
