// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	securityalert "github.com/eshu-hq/eshu/go/internal/reducer/security/alert"
	activefacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/active"
	factimpact "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/impact"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// root_facts_active_root_shareback_helpers_test.go holds copies of the
// facts_active harness helpers that root-retained proofs still share
// after the cluster moved to facts/active; the originals live there.

// The manifest read must stay a MATERIALIZED CTE. Inlined, the planner
// misestimates the scope join at one row and probes content_files once per
// repository scope (QA replica, 2026-10-04: 125 ms warm, 758 ms cold,
// 155k buffers) instead of one trigram-index read (15 to 21 ms, 3,497 buffers).

var (
	listActiveSecurityAlertReconciliationFactsKeyedQuery = activefacts.ListActiveSecurityAlertReconciliationFactsKeyedQuery
	securityAlertReconciliationSupportsArms              = activefacts.SecurityAlertReconciliationSupportsArms
	securityAlertReconciliationSupportsScoped            = activefacts.SecurityAlertReconciliationSupportsScoped
)

const (
	listActiveSecurityAlertReconciliationFactsQuery = activefacts.ListActiveSecurityAlertReconciliationFactsQuery
	listSecurityAlertPartitionFactsQuery            = activefacts.ListSecurityAlertPartitionFactsQuery
	supplyChainImpactContainerImageIdentityFactKind = "reducer_container_image_identity"
)

func reconciliationFactRow(factID, kind, payloadJSON string) []any {
	return supplyChainImpactFindingFactRowForTest(factID, kind, payloadJSON)
}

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
		repoID, _ := payload["repository_id"].(string)
		if !slices.Contains(filter.RepositoryIDs, strings.TrimSpace(repoID)) {
			continue
		}
		if row.Kind != facts.ReducerSupplyChainImpactFindingFactKind ||
			securityalert.SecurityAlertSupportsKeyMatches(filter, payload) {
			out = append(out, row)
		}
	}
	return out
}

func sqlWithoutLineComments(query string) string {
	lines := strings.Split(query, "\n")
	for i, line := range lines {
		if commentStart := strings.Index(line, "--"); commentStart >= 0 {
			lines[i] = line[:commentStart]
		}
	}
	return strings.Join(lines, "\n")
}

func supplyChainImpactBranch(t *testing.T, name string) factimpact.Branch {
	t.Helper()
	for _, branch := range factimpact.Branches() {
		if branch.Name == name {
			return branch
		}
	}
	t.Fatalf("catalog has no branch %s", name)
	return factimpact.Branch{}
}

func supplyChainImpactCatalogSQL() string {
	var parts []string
	for _, branch := range factimpact.Branches() {
		parts = append(parts, branch.SQL)
	}
	return strings.Join(parts, "\n;\n")
}

func supportsPageRowForTest(factID string, active bool, payloadJSON string) []any {
	var payload []byte
	if active {
		payload = []byte(payloadJSON)
	}
	return []any{factID, "scope-1", "gen-1", "exact", active, payload}
}

func supplyChainImpactFindingFactRowForTest(factID, kind, payloadJSON string) []any {
	return []any{
		factID, "scope-1", "gen-1", kind, "stable:" + factID, "1.0.0", "reducer", int64(0),
		"exact", "reducer", "key:" + factID, "", "", fixedFactObservedAtForTest(), false, []byte(payloadJSON),
	}
}

func fixedFactObservedAtForTest() time.Time {
	return time.Date(2026, time.November, 1, 12, 0, 0, 0, time.UTC)
}
