// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
)

// boundTestActivePage builds one full raw page of active supports rows, fact
// ids base+0000..base+0499, so a drain of several such pages models a hot key
// without a live database.
func boundTestActivePage(base int) [][]any {
	rows := make([][]any, 0, pgshared.ListFactsByKindPageSize)
	for i := 0; i < pgshared.ListFactsByKindPageSize; i++ {
		rows = append(rows, supportsPageRowForTest(
			fmt.Sprintf("fact-%04d", base+i), true,
			`{"repository_id":"hotspot","package_id":"pkg:hot","cve_id":"CVE-HOT","impact_status":"affected_exact"}`))
	}
	return rows
}

// withDrainMaxActiveRows shrinks the package drain cap for one test. The cap is
// a package var (not a const) so tests can model a hot key with three pages
// instead of two hundred; the shipped binary keeps the default. Callers must not run in
// parallel while the cap is shrunk.
func withDrainMaxActiveRows(t *testing.T, max int) {
	t.Helper()
	old := fanout.SupplyChainImpactSupportsDrainMaxActiveRows
	fanout.SupplyChainImpactSupportsDrainMaxActiveRows = max
	t.Cleanup(func() { fanout.SupplyChainImpactSupportsDrainMaxActiveRows = old })
}
