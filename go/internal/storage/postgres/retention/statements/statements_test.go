// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package statements

import (
	"strings"
	"testing"
)

func TestCandidateAndTargetedLockQueriesProtectFailedPendingWork(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		sql   string
		wants []string
	}{
		{
			name: "CandidateQuery",
			sql:  CandidateQuery,
			wants: []string{
				"work.status IN ('pending', 'claimed', 'running', 'retrying')",
				"projection_write_started_at",
			},
		},
		{
			name: "TargetedCandidateLock",
			sql:  TargetedCandidateLock,
			wants: []string{
				"generation.status = 'failed' AND work.status = 'pending'",
				"generation.projection_write_started_at > provisional.full_write_started_at",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, want := range tc.wants {
				if !strings.Contains(tc.sql, want) {
					t.Fatalf("%s missing %q", tc.name, want)
				}
			}
		})
	}
}

func TestLockAndRecheckCandidateWorkAndPredrainFenceContracts(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"FOR UPDATE NOWAIT",
		`ORDER BY work.work_item_id COLLATE "C"`,
		"generation.status = 'failed' AND COALESCE(flags.has_pending_work, false)",
	} {
		if !strings.Contains(LockAndRecheckCandidateWork, want) {
			t.Fatalf("LockAndRecheckCandidateWork missing %q", want)
		}
	}

	for _, want := range []string{
		"UPDATE scope_generations",
		"SET status = 'superseded'",
		"AND superseded_at IS NULL",
		"UPDATE fact_work_items",
		"AND status IN ('dead_letter', 'failed')",
	} {
		if !strings.Contains(FenceFailedGenerationForPredrain, want) {
			t.Fatalf("FenceFailedGenerationForPredrain missing %q", want)
		}
	}
}
