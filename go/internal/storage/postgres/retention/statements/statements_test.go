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
		name      string
		sql       string
		exactOnce []string
		wants     []string
	}{
		{
			name: "CandidateQuery",
			sql:  CandidateQuery,
			exactOnce: []string{
				"bool_or(work.status IN ('claimed', 'running', 'retrying')) AS has_active_work",
				"WHERE work.status IN ('pending', 'claimed', 'running', 'retrying')",
				"AND (live_work.has_active_work OR ranked.status = 'failed')",
				"AND generation.projection_write_started_at > candidate.full_write_started_at",
			},
			wants: []string{
				"COALESCE(generation.payload->>'retention_predrain_fenced', '') = 'true'",
				"AND NOT (generation.activated_at IS NULL",
			},
		},
		{
			name: "TargetedCandidateLock",
			sql:  TargetedCandidateLock,
			exactOnce: []string{
				"work.status IN ('claimed', 'running', 'retrying')\n                OR (generation.status = 'failed' AND work.status = 'pending')",
				"AND generation.projection_write_started_at > provisional.full_write_started_at",
			},
			wants: []string{
				"COALESCE(generation.payload->>'retention_predrain_fenced', '') = 'true'",
				"AND NOT (newer.activated_at IS NULL",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, want := range tc.exactOnce {
				if got := strings.Count(tc.sql, want); got != 1 {
					t.Fatalf("%s count(%q) = %d, want 1", tc.name, want, got)
				}
			}
			for _, want := range tc.wants {
				if !strings.Contains(tc.sql, want) {
					t.Fatalf("%s missing %q", tc.name, want)
				}
			}
		})
	}
}

func TestLockAndRecheckCandidateWorkContract(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"FOR UPDATE NOWAIT",
		`ORDER BY work.work_item_id COLLATE "C"`,
		"bool_or(work.status IN ('claimed', 'running', 'retrying')) AS has_active_work",
		"bool_or(work.status = 'pending') AS has_pending_work",
		"(COALESCE(flags.has_active_work, false)\n         OR (generation.status = 'failed' AND COALESCE(flags.has_pending_work, false))) AS has_protected_work",
	} {
		if got := strings.Count(LockAndRecheckCandidateWork, want); got != 1 {
			t.Fatalf("LockAndRecheckCandidateWork count(%q) = %d, want 1", want, got)
		}
	}
}

func TestTerraformCatalogDeleteStatementsContract(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		sql   string
		table string
	}{
		{
			name:  "DeleteTerraformProviderDeclarationsForGenerations",
			sql:   DeleteTerraformProviderDeclarationsForGenerations,
			table: "terraform_provider_declarations",
		},
		{
			name:  "DeleteTerraformModuleDeclarationsForGenerations",
			sql:   DeleteTerraformModuleDeclarationsForGenerations,
			table: "terraform_module_declarations",
		},
	}
	for _, tc := range cases {
		if !strings.Contains(tc.sql, "DELETE FROM "+tc.table) {
			t.Fatalf("%s missing DELETE FROM %s:\n%s", tc.name, tc.table, tc.sql)
		}
		if !strings.Contains(tc.sql, "WHERE generation_id = ANY($1::text[])") {
			t.Fatalf("%s missing indexed ANY($1::text[]) predicate:\n%s", tc.name, tc.sql)
		}
	}
}

func TestLiveContentFactFlagsQueryPrunesCodeDomainFamily(t *testing.T) {
	t.Parallel()

	want := "fact.domain_family = 'code'"
	if !strings.Contains(LiveContentFactFlagsQuery, want) {
		t.Fatalf("LiveContentFactFlagsQuery missing code domain_family predicate %q:\n%s", want, LiveContentFactFlagsQuery)
	}
	if strings.Contains(LiveContentFactFlagsQuery, "domain_family IS NULL") {
		t.Fatalf("LiveContentFactFlagsQuery retains pre-NOT-NULL IS NULL branch:\n%s", LiveContentFactFlagsQuery)
	}
}

func TestRetentionDeltaBaseClockSkewProtection(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		sql   string
		wants []string
	}{
		{
			name: "CandidateQuery",
			sql:  CandidateQuery,
			wants: []string{
				"generation.activated_at AS base_activated_at",
				"ranked.activated_at >= base.base_activated_at",
			},
		},
		{
			name: "TargetedCandidateLock",
			sql:  TargetedCandidateLock,
			wants: []string{
				"generation.activated_at AS base_activated_at",
				"generation.activated_at >= base.base_activated_at",
			},
		},
	} {
		for _, want := range tc.wants {
			if !strings.Contains(tc.sql, want) {
				t.Fatalf("%s missing clock-skew delta protection %q", tc.name, want)
			}
		}
	}
}
