// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

// verifyFakeResult is the sql.Result the online-fill fake DBs return; its name
// predates #12921, when it lived with the retired Gen-1 backfill's verify
// tests, and the surviving fill tests still share it.
type verifyFakeResult int64

func (r verifyFakeResult) LastInsertId() (int64, error) { return 0, nil }
func (r verifyFakeResult) RowsAffected() (int64, error) { return int64(r), nil }
