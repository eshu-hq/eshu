// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sql

import (
	"strings"
	"testing"
)

// TestListCICDRunsForRepositoryWindowQueryShape pins the non-container
// incident run lookup: repository equality and grant filters bind before the
// ordering and limit, blank repository ids are excluded, and runs without a
// start time cannot be placed in the incident window.
func TestListCICDRunsForRepositoryWindowQueryShape(t *testing.T) {
	t.Parallel()

	q := ListCICDRunsForRepositoryWindowQuery
	for _, want := range []string{
		"FROM cicd_runs_current",
		"repository_id = $1",
		"repository_id <> ''",
		"started_at IS NOT NULL",
		"started_at >= $2::timestamptz",
		"started_at <= $3::timestamptz",
		"LIMIT $4",
	} {
		if !strings.Contains(q, want) {
			t.Fatalf("ListCICDRunsForRepositoryWindowQuery missing %q", want)
		}
	}
	grant := "COALESCE(cardinality($5::text[]), 0) = 0 AND COALESCE(cardinality($6::text[]), 0) = 0"
	order := "ORDER BY started_at DESC, scope_id ASC, provider ASC, run_id ASC, run_attempt ASC"
	if grantIdx, orderIdx := strings.Index(q, grant), strings.Index(q, order); grantIdx < 0 || orderIdx < 0 || grantIdx >= orderIdx {
		t.Fatalf("grant filter must precede ORDER BY (grant=%d, order=%d)", grantIdx, orderIdx)
	}
	if strings.Count(q, "ORDER BY") != 1 {
		t.Fatal("ListCICDRunsForRepositoryWindowQuery must have exactly one deterministic ORDER BY")
	}
}
