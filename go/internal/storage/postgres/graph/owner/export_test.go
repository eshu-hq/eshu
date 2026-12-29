// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownerstore

// CloudResourceOwnerBackfillKey exposes the backfill completion marker's
// private stable key to backfill_test.go, which lives in package
// ownerstore_test (it also needs the parent postgres package, so it must be an
// external test package). Production code never needs this key outside the
// backfill store itself.
const CloudResourceOwnerBackfillKey = cloudResourceOwnerBackfillKey

// The origin materializer statement texts, exposed so the live prune
// plan guard can EXPLAIN the exact shipped SQL (never a hand copy)
// from the external test package.
var (
	CloudResourceOriginUpsertSQLForTest          = cloudResourceOriginUpsertSQL
	CloudResourceOriginGenerationPruneSQLForTest = cloudResourceOriginGenerationPruneSQL
	CloudResourceOriginFactPruneSQLForTest       = cloudResourceOriginFactPruneSQL
)

// CloudResourceOriginCandidateKeysForTest exposes the shipped
// per-kind candidate expansion so the live plan guard passes the
// reconciled delete exactly the $3/$4 arrays upsertPage builds.
func CloudResourceOriginCandidateKeysForTest(kind string, factIDs []string) ([]string, []string) {
	return cloudResourceOriginCandidateKeys(kind, factIDs)
}
