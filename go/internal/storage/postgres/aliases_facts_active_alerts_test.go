// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	securityalert "github.com/eshu-hq/eshu/go/internal/reducer/security/alert"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	activefacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/active"
)

// Test-only aliases binding the historical root names of the security-alert
// reconciliation readers (now in facts/active) for staying root unit tests
// and legacy-exempt live tests.
const (
	listActiveSecurityAlertReconciliationFactsQuery = activefacts.ListActiveSecurityAlertReconciliationFactsQuery
	listSecurityAlertPartitionFactsQuery            = activefacts.ListSecurityAlertPartitionFactsQuery
	supplyChainImpactContainerImageIdentityFactKind = "reducer_container_image_identity"
)

var (
	listActiveSecurityAlertReconciliationFactsKeyedQuery = activefacts.ListActiveSecurityAlertReconciliationFactsKeyedQuery
	securityAlertReconciliationSupportsArms              = activefacts.SecurityAlertReconciliationSupportsArms
	securityAlertReconciliationSupportsScoped            = activefacts.SecurityAlertReconciliationSupportsScoped
)

// reconciliationFactRow is one fact_records row as the reconciliation loader
// reads it (the full envelope select list).
func reconciliationFactRow(factID, kind, payloadJSON string) []any {
	return supplyChainImpactFindingFactRowForTest(factID, kind, payloadJSON)
}

// supportsPageRowForTest is one supports page row in the page statement's select
// list: fact id, scope, generation, source confidence, is_active, payload (nil
// when the row is not active).
func supportsPageRowForTest(factID string, active bool, payloadJSON string) []any {
	var payload []byte
	if active {
		payload = []byte(payloadJSON)
	}
	return []any{factID, "scope-1", "gen-1", "exact", active, payload}
}

// supplyChainImpactFindingFactRowForTest is a fact_records row in the loader's
// full select-list order.
func supplyChainImpactFindingFactRowForTest(factID, kind, payloadJSON string) []any {
	return []any{
		factID, "scope-1", "gen-1", kind, "stable:" + factID, "1.0.0", "reducer", int64(0),
		"exact", "reducer", "key:" + factID, "", "", fixedFactObservedAtForTest(), false, []byte(payloadJSON),
	}
}

func fixedFactObservedAtForTest() time.Time {
	return time.Date(2026, time.November, 1, 12, 0, 0, 0, time.UTC)
}

// scopedReconciliationWant narrows the frozen unscoped oracle to the scoped
// contract (#12346, #12981): when repositories are named alongside package,
// CVE, or advisory keys, both the fact stream and the supports drain bind only
// RepositoryIDs; fact-stream rows pass for the filter's repositories, and
// impact rows additionally pass the Go key predicate.
func scopedReconciliationWant(
	t *testing.T,
	filter securityalert.SecurityAlertReconciliationFactFilter,
	want []b2cRow,
) []b2cRow {
	t.Helper()
	if !securityAlertReconciliationSupportsScoped(filter) {
		return want
	}
	var out []b2cRow
	for _, row := range want {
		var payload map[string]any
		if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
			t.Fatalf("decode oracle payload: %v", err)
		}
		if !slices.Contains(filter.RepositoryIDs, payloadString(payload, "repository_id")) {
			continue
		}
		if row.Kind != facts.ReducerSupplyChainImpactFindingFactKind ||
			securityalert.SecurityAlertSupportsKeyMatches(filter, payload) {
			out = append(out, row)
		}
	}
	return out
}

type oneShotRowsQueryer struct {
	rows db.Rows
}

func (q oneShotRowsQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("unexpected exec")
}

func (q oneShotRowsQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return q.rows, nil
}

type oneShotScanErrRows struct {
	seen    bool
	scanErr error
}

func (r *oneShotScanErrRows) Next() bool {
	if r.seen {
		return false
	}
	r.seen = true
	return true
}

func (r *oneShotScanErrRows) Scan(...any) error { return r.scanErr }
func (r *oneShotScanErrRows) Err() error        { return nil }
func (r *oneShotScanErrRows) Close() error      { return nil }

func identityRoutingDB(identityRows int) *supplyChainImpactRoutingDB {
	routed := &supplyChainImpactRoutingDB{
		branchRows: map[string][][2]string{
			"vulnerability_cve_id":      {{"vuln-affected-package:core", "vulnerability.affected_package"}},
			"vulnerability_suppression": {{"vuln-suppression:one", "vulnerability.suppression"}},
		},
		facts: map[string]string{
			"vuln-affected-package:core": "vulnerability.affected_package",
			"vuln-suppression:one":       "vulnerability.suppression",
		},
	}
	for n := 1; n <= identityRows; n++ {
		routed.identity = append(routed.identity, supplyChainImpactSupportID(n))
	}
	return routed
}
