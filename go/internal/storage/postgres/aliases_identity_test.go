// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/identity"
)

// reenrollBootstrapCredentialRecoveryFactor binds the root live recovery-scope
// proof to the canonical implementation in the identity subpackage so the
// proof can never drift from shipped SQL.
var reenrollBootstrapCredentialRecoveryFactor = identity.ReenrollBootstrapCredentialRecoveryFactor

// fakeResultWithRowsAffected is a tiny sql.Result stand-in for tests that only
// need to control RowsAffected().
type fakeResultWithRowsAffected struct {
	rowsAffected int64
}

func (r fakeResultWithRowsAffected) LastInsertId() (int64, error) { return 0, nil }

func (r fakeResultWithRowsAffected) RowsAffected() (int64, error) { return r.rowsAffected, nil }
