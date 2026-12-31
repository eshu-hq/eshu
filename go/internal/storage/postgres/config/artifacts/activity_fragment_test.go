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

// referencePruneActivityFragment names the retention statement that deletes
// content_file_references rows. It is the head of
// PruneContentFileReferencesForGenerationsQuery: that statement is a WITH
// query whose DELETE sits past byte 1,200, so a probe that waits for the
// "DELETE FROM content_file_references" text never matches the truncated
// pg_stat_activity.query even while the statement is parked on a held row.
const referencePruneActivityFragment = "SELECT DISTINCT fact.repo_id, fact.relative_path"

// TestReferencePruneActivityFragmentSurvivesQueryTruncation pins the lock
// probe's fragment to what pg_stat_activity can show: it must sit wholly
// inside the first activityQuerySizeLimit bytes of the production statement,
// and it must not occur in the content_entities prune statement, which parks
// on a different table. A rewrite of the statement that moves the fragment
// past the limit fails here instead of timing out a live proof.
func TestReferencePruneActivityFragmentSurvivesQueryTruncation(t *testing.T) {
	t.Parallel()

	statement := generation.PruneContentFileReferencesForGenerationsQuery
	at := strings.Index(statement, referencePruneActivityFragment)
	if at < 0 {
		t.Fatalf("fragment %q is not in the content_file_references prune statement", referencePruneActivityFragment)
	}
	if end := at + len(referencePruneActivityFragment); end > activityQuerySizeLimit {
		t.Fatalf("fragment %q ends at byte %d, past the %d bytes pg_stat_activity keeps of a statement",
			referencePruneActivityFragment, end, activityQuerySizeLimit)
	}
	if strings.Contains(generation.PruneContentEntitiesForGenerationsQuery, referencePruneActivityFragment) {
		t.Fatalf("fragment %q also occurs in the content_entities prune statement, so it does not identify the references delete",
			referencePruneActivityFragment)
	}
}
