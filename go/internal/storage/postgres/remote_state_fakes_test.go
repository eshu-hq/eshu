// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import "strings"

// isTerraformRemoteStateReaderScan reports whether query is the tfstate
// terraform_remote_state reader scan both deferred maintenance passes run
// (issue #12701), matched on its load-bearing containment predicate. The
// shared root fakes answer it with no rows, independent of their FIFO order:
// their fixtures carry no remote-state data source. Remote-state behavior is
// proven in the backfill, targeted, and tfstate packages and on live
// PostgreSQL.
func isTerraformRemoteStateReaderScan(query string) bool {
	return strings.Contains(query, `@> '[{"data_type": "terraform_remote_state"}]'`)
}
