// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intents

import (
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// Exported SQL constants for external intents_test proofs.
const (
	ScopeHasPriorGenerationSQLForTest  = scopeHasPriorGenerationSQL
	ClaimPartitionLeaseSQLForTest      = claimPartitionLeaseSQL
	ReleasePartitionLeaseSQLForTest    = releasePartitionLeaseSQL
	LockPartitionLeaseDomainSQLForTest = lockPartitionLeaseDomainSQL
)

// StoreDatabaseForTest returns the underlying database handle of s for external tests.
func StoreDatabaseForTest(s *SharedIntentStore) db.ExecQueryer {
	return s.database
}
