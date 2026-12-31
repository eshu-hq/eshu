// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package liveness

import (
	"database/sql"
	"testing"
)

// AcquirePooledBaselineSchemaForTest exposes the pooled isolated-schema
// bootstrap helper to external liveness_test live proofs.
func AcquirePooledBaselineSchemaForTest(t *testing.T, sqlDB *sql.DB) string {
	t.Helper()
	return acquirePooledBaselineSchema(t, sqlDB)
}

// ReducerDomainFairnessDSNForTest exposes the fairness-family DSN resolver to
// external liveness_test live proofs.
func ReducerDomainFairnessDSNForTest() string {
	return reducerDomainFairnessDSN()
}

// ReducerFairnessProofOptInForTest exposes the fairness-family disposable-DB
// opt-in resolver to external liveness_test live proofs.
func ReducerFairnessProofOptInForTest(t *testing.T, dsn string) string {
	t.Helper()
	return reducerFairnessProofOptIn(t, dsn)
}
