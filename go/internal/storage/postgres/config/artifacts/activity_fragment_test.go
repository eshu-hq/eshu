// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package artifacts_test

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/generation"
)

// activityQuerySizeLimit is PostgreSQL's default track_activity_query_size.
// pg_stat_activity.query holds at most this many bytes of a statement, so a
// lock-waiter probe can only match text inside that prefix.
const activityQuerySizeLimit = 1024

// retentionCycleActivityFragment is the shared head of the content-file
// retention statements (PruneContentFileReferencesForGenerationsQuery and
// PruneContentFilesForGenerationsQuery). Both statements share an identical
// >1,024-byte WITH prefix whose DELETE sits past byte 1,200, so no fragment
// inside PostgreSQL's default 1,024-byte track_activity_query_size window can
// distinguish them; the live test identifies the retention cycle via this
// fragment and relies on the lock holder owning a content_file_references row
// to know which delete is parked.
const retentionCycleActivityFragment = "SELECT DISTINCT fact.repo_id, fact.relative_path"

// TestRetentionCycleActivityFragmentSurvivesQueryTruncation pins the lock
// probe's fragment to what pg_stat_activity can show: it must sit wholly
// inside the first activityQuerySizeLimit bytes of both content-file retention
// statements (whose prefixes are identical across that window), and must not
// occur in the content_entities prune statement. A rewrite that moves the
// fragment past the limit fails here instead of timing out a live proof.
func TestRetentionCycleActivityFragmentSurvivesQueryTruncation(t *testing.T) {
	t.Parallel()

	refsStmt := generation.PruneContentFileReferencesForGenerationsQuery
	filesStmt := generation.PruneContentFilesForGenerationsQuery
	at := strings.Index(refsStmt, retentionCycleActivityFragment)
	if at < 0 {
		t.Fatalf("fragment %q is not in the content_file_references prune statement", retentionCycleActivityFragment)
	}
	if end := at + len(retentionCycleActivityFragment); end > activityQuerySizeLimit {
		t.Fatalf("fragment %q ends at byte %d, past the %d bytes pg_stat_activity keeps of a statement",
			retentionCycleActivityFragment, end, activityQuerySizeLimit)
	}
	if !strings.Contains(filesStmt, retentionCycleActivityFragment) {
		t.Fatalf("fragment %q no longer appears in content_files prune; update the probe comment if the statements diverged inside the %d-byte window",
			retentionCycleActivityFragment, activityQuerySizeLimit)
	}
	if len(refsStmt) < activityQuerySizeLimit || len(filesStmt) < activityQuerySizeLimit ||
		refsStmt[:activityQuerySizeLimit] != filesStmt[:activityQuerySizeLimit] {
		t.Fatalf("content_file_references and content_files prune prefixes diverged inside the %d-byte pg_stat_activity window; narrow the fragment to identify the references delete directly",
			activityQuerySizeLimit)
	}
	if strings.Contains(generation.PruneContentEntitiesForGenerationsQuery, retentionCycleActivityFragment) {
		t.Fatalf("fragment %q also occurs in the content_entities prune statement, so it does not isolate the content-file retention cycle",
			retentionCycleActivityFragment)
	}
}
