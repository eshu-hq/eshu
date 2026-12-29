// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"testing"
)

// TestContentEntitiesK8sSelectPartialIndexExcludesUnboundedMetadata is the
// regression guard for the PR #5745 codex P1: metadata is an unbounded JSONB
// payload for K8sResource rows (no size cap on labels/container
// images/backend references), and a btree INCLUDE value is stored in the
// index leaf tuple, which cannot exceed Postgres's ~2.7 KiB per-tuple limit.
// INCLUDE-ing metadata risks CREATE INDEX CONCURRENTLY failing with "index
// row size exceeds btree maximum" on a real, valid K8s manifest, leaving an
// INVALID index and failing schema bootstrap. This test fails if metadata
// (or any other unbounded JSONB/text-blob column) is ever added back to the
// INCLUDE list.
func TestContentEntitiesK8sSelectPartialIndexExcludesUnboundedMetadata(t *testing.T) {
	t.Parallel()

	sql := baselineSQLForTest()
	for _, forbidden := range []string{
		"INCLUDE (entity_name, metadata)",
		"INCLUDE (metadata)",
		"INCLUDE (entity_name, metadata,",
	} {
		if containsSQLForTest(sql, forbidden) {
			t.Fatalf("content_entities_k8s_select_partial_index must not INCLUDE the unbounded metadata JSONB column (PR #5745 codex P1: btree ~2.7 KiB per-tuple limit); found %q", forbidden)
		}
	}
}
