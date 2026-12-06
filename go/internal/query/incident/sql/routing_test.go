// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sql

import (
	"strings"
	"testing"
)

func TestIncidentRoutingQueriesFilterGrantsBeforeOrderByLimit(t *testing.T) {
	t.Parallel()

	declaredGrant := "COALESCE(cardinality($3::text[]), 0) = 0 AND COALESCE(cardinality($4::text[]), 0) = 0"
	declaredOrder := "ORDER BY repo_id ASC, relative_path ASC, start_line ASC, entity_id ASC"
	if grantIdx, orderIdx := strings.Index(ListDeclaredPagerDutyRoutingQuery, declaredGrant),
		strings.Index(ListDeclaredPagerDutyRoutingQuery, declaredOrder); grantIdx < 0 || orderIdx < 0 || grantIdx >= orderIdx {
		t.Fatalf("ListDeclaredPagerDutyRoutingQuery grant filter must precede ORDER BY (grant=%d, order=%d)", grantIdx, orderIdx)
	}
	if !strings.Contains(ListDeclaredPagerDutyRoutingQuery, "repo_id <> ''") {
		t.Fatal("ListDeclaredPagerDutyRoutingQuery must exclude blank repo_id")
	}

	observedGrant := "AND ($4 = '' OR fact.scope_id = $4)"
	observedOrder := "ORDER BY fact.scope_id ASC, fact.observed_at DESC, fact.fact_id ASC"
	if grantIdx, orderIdx := strings.Index(ListObservedPagerDutyRoutingQuery, observedGrant),
		strings.Index(ListObservedPagerDutyRoutingQuery, observedOrder); grantIdx < 0 || orderIdx < 0 || grantIdx >= orderIdx {
		t.Fatalf("ListObservedPagerDutyRoutingQuery scope filter must precede ORDER BY (grant=%d, order=%d)", grantIdx, orderIdx)
	}
}
