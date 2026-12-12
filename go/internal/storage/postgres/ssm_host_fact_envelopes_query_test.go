// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"

	ssmhostfacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/ssmhost"
)

// TestListSSMHostFactEnvelopesQueryShape pins the load-bearing contract of
// the cross-scope SSM host read: both inventory kinds, the instance-ID
// narrowing, the tombstone exclusion, the shared last-complete-capture
// resolution, and the deterministic order. The assertions derive from the shipped query
// constant, never a hand copy, so the guard cannot drift false-green.
func TestListSSMHostFactEnvelopesQueryShape(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"aws_ssm_host_application",
		"aws_ssm_host_platform",
		`payload->>'instance_id'`,
		"is_tombstone = FALSE",
		"active_generation_id",
		ssmhostfacts.LastCaptureSQLHead,
		ssmhostfacts.LastCaptureSQLTail,
		"ORDER BY candidate.fact_id ASC",
	} {
		if !strings.Contains(listSSMHostFactEnvelopesQuery, want) {
			t.Errorf("SSM host query is missing %q", want)
		}
	}
}
