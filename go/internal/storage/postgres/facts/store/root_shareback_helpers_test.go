// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	activefacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/active"
	factimpact "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/impact"
)

// root_facts_active_root_shareback_helpers_test.go holds copies of the
// facts_active harness helpers that root-retained proofs still share
// after the cluster moved to facts/active; the originals live there.

func assertCodeCallManifestShape(t *testing.T, query string, pathPredicates ...string) {
	t.Helper()
	// The manifest read must stay a MATERIALIZED CTE. Inlined, the planner
	// misestimates the scope join at one row and probes content_files once per
	// repository scope (QA replica, 2026-10-04: 125 ms warm, 758 ms cold,
	// 155k buffers) instead of one trigram-index read (15 to 21 ms, 3,497 buffers).
	if !strings.Contains(query, "WITH manifest AS MATERIALIZED (") {
		t.Fatalf("manifest query must read content_files in a MATERIALIZED CTE:\n%s", query)
	}
	for _, want := range append([]string{
		"scope.source_key = tagged.repo_id",
		"tag.generation_id = manifest.generation_id",
		"scope.scope_kind = 'repository'",
		"generation.generation_id = scope.active_generation_id",
		"generation.status = 'active'",
	}, pathPredicates...) {
		if !strings.Contains(query, want) {
			t.Fatalf("manifest query missing %q:\n%s", want, query)
		}
	}
}

func codeCallDefinitionScanRow(factID string) []any {
	return []any{
		factID,
		"scope:producer",
		"generation-producer",
		"file",
		"file:scope:producer:client.go",
		"1.0.0",
		"git",
		int64(0),
		"unknown",
		"git",
		"file:scope:producer:client.go",
		"file:///producer/client.go",
		"client.go",
		time.Date(2026, time.October, 9, 9, 0, 0, 0, time.UTC),
		false,
		[]byte(`{"repo_id":"scope:producer","relative_path":"client.go","parsed_file_data":{"functions":[{"uid":"uid:producer","scip_symbol":"scip-go gomod github.com/acme/lib Client#Request()."}]}}`),
	}
}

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

const (
	listActiveSecurityAlertReconciliationFactsQuery = activefacts.ListActiveSecurityAlertReconciliationFactsQuery
	listSecurityAlertPartitionFactsQuery            = activefacts.ListSecurityAlertPartitionFactsQuery
	supplyChainImpactContainerImageIdentityFactKind = "reducer_container_image_identity"
)

const manifestDependencyEntityNameFold = `(LOWER(TRIM(fact.payload->>'entity_name') COLLATE "C") COLLATE "default")`

type oneShotRowsQueryer struct {
	rows db.Rows
}

type oneShotScanErrRows struct {
	seen    bool
	scanErr error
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

func supportsPageRowForTest(factID string, active bool, payloadJSON string) []any {
	var payload []byte
	if active {
		payload = []byte(payloadJSON)
	}
	return []any{factID, "scope-1", "gen-1", "exact", active, payload}
}

func (q oneShotRowsQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("unexpected exec")
}

func (q oneShotRowsQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return q.rows, nil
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
