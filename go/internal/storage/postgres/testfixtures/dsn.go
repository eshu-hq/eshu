// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testfixtures

import (
	"os"
	"testing"
)

// DSNForDeferredPartitionMemoProof is the disposable proof DSN, or a skip.
// It merges the identical dsnForDeferredPartitionMemoProof twins from
// ingestion_backfill_partition_memo_proof_helpers_test.go and
// activation/fixtures_test.go (#7648). The environment lookup is inlined
// here so this storage package carries no testutil production import.
func DSNForDeferredPartitionMemoProof(t *testing.T) string {
	t.Helper()
	if dsn := os.Getenv("ESHU_DEFERRED_PARTITION_PROOF_DSN"); dsn != "" {
		return dsn
	}
	if dsn := os.Getenv("ESHU_LATEST_GENERATION_PROOF_DSN"); dsn != "" {
		return dsn
	}
	t.Skip("set ESHU_DEFERRED_PARTITION_PROOF_DSN (or ESHU_LATEST_GENERATION_PROOF_DSN) to run the deferred backfill partition-memo Postgres proof")
	return ""
}
