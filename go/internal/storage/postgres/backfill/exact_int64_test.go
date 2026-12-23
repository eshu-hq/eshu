// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import "testing"

// TestRepositoryCatalogEntryFromPayloadToleratesExactInt64 proves a
// repository payload carrying a >2^53 integer alongside its string identity
// keys still yields its catalog entry through the exact fact decoder. The
// catalog consumer reads only string keys, so exactness is not observable in
// the entry itself; this pins that the exact decode neither rejects nor
// drops such rows (see scan_exact_int64_test.go for the exact-value proof
// on this package's envelope scan).
func TestRepositoryCatalogEntryFromPayloadToleratesExactInt64(t *testing.T) {
	t.Parallel()

	entry, ok := repositoryCatalogEntryFromPayload(
		[]byte(`{"repo_id":"repo-exact","name":"exact","exact_metric":9007199254740993}`),
	)
	if !ok {
		t.Fatal("repositoryCatalogEntryFromPayload() ok = false, want true")
	}
	if entry.RepoID != "repo-exact" {
		t.Fatalf("RepoID = %q, want repo-exact", entry.RepoID)
	}
}
