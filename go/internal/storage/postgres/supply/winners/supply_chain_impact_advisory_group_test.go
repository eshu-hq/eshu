// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	supplyimpact "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/impact"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
)

// TestAdvisoryGroupWinnersQueryShape pins the qualifying-winners read to its
// contract: group match on winners columns only, the qualifying impact set,
// expiry-aware effective suppression over the shared hidden set, the static
// scan exclusions, and the winner-fact payload join. Guards are derived from
// the shipped constant and the shared reducer vocabulary, never a hand-copied
// whole query.
func TestAdvisoryGroupWinnersQueryShape(t *testing.T) {
	t.Parallel()

	query := winners.AdvisoryGroupWinnersQuery

	if !strings.Contains(query, "FROM supply_chain_impact_canonical_winners") {
		t.Fatalf("winners query must read FROM supply_chain_impact_canonical_winners:\n%s", query)
	}
	if !strings.Contains(query, "btrim(w.cve_id)") || !strings.Contains(query, "ELSE w.advisory_id END) = $1") {
		t.Fatalf("winners query must match the group on (CASE WHEN btrim(w.cve_id) <> '' THEN w.cve_id ELSE w.advisory_id END) = $1:\n%s", query)
	}

	qualifying := []supplychaincore.SupplyChainImpactStatus{
		supplychaincore.SupplyChainImpactAffectedExact,
		supplychaincore.SupplyChainImpactAffectedDerived,
		supplychaincore.SupplyChainImpactPossiblyAffected,
	}
	for _, status := range qualifying {
		if !strings.Contains(query, "'"+string(status)+"'") {
			t.Fatalf("winners query must qualify impact_status %q:\n%s", status, query)
		}
	}
	for _, excluded := range []supplychaincore.SupplyChainImpactStatus{
		supplychaincore.SupplyChainImpactNotAffectedKnownFixed,
		supplychaincore.SupplyChainImpactUnknown,
	} {
		if strings.Contains(query, "'"+string(excluded)+"'") {
			t.Fatalf("winners query must not qualify impact_status %q:\n%s", excluded, query)
		}
	}

	var hidden []string
	for _, state := range supplychaincore.SupplyChainSuppressionHiddenStates() {
		hidden = append(hidden, "'"+string(state)+"'")
	}
	for _, state := range hidden {
		if !strings.Contains(query, state) {
			t.Fatalf("winners query must exclude hidden suppression state %s:\n%s", state, query)
		}
	}
	for _, visible := range []string{"'expired'", "'provider_dismissed'", "'scope_mismatch'"} {
		if strings.Contains(query, "NOT IN ("+visible) || strings.Contains(query, ","+visible) {
			t.Fatalf("winners query must keep visible suppression state %s out of the hidden set:\n%s", visible, query)
		}
	}
	if strings.Contains(query, "suppression_state = 'active'") || strings.Contains(query, "suppression_state='active'") {
		t.Fatalf("winners query must not filter on a raw suppression_state='active' equality; expiry-aware effective state decides:\n%s", query)
	}
	if !strings.Contains(query, "suppression_expires_at") || !strings.Contains(query, "NOW()") {
		t.Fatalf("winners query must evaluate suppression expiry at read time:\n%s", query)
	}

	if !strings.Contains(query, "w.repository_id <> ''") {
		t.Fatalf("winners query must drop blank repository rows:\n%s", query)
	}
	if !strings.Contains(query, "w.winner_scope_id NOT LIKE 'image://derived/%'") {
		t.Fatalf("winners query must exclude derived image scopes:\n%s", query)
	}
	if !strings.Contains(query, "scanner_image_result_fact_associations") || !strings.Contains(query, "NOT EXISTS") {
		t.Fatalf("winners query must exclude scan-associated winners via NOT EXISTS:\n%s", query)
	}

	if !strings.Contains(query, "LEFT JOIN fact_records") || !strings.Contains(query, "f.fact_id = w.winner_fact_id") {
		t.Fatalf("winners query must join payload only via LEFT JOIN fact_records on winner_fact_id:\n%s", query)
	}
	if !strings.Contains(query, winners.AdvisoryGroupWinnerPayloadSQL+" #> '{provenance,advisory_group_members}'") || !strings.Contains(query, "->>'purl'") {
		t.Fatalf("winners query must select provenance.advisory_group_members via #> and purl from the winner fact payload:\n%s", query)
	}
	if strings.Contains(query, winners.AdvisoryGroupWinnerPayloadSQL+"->'advisory_group_members'") {
		t.Fatalf("winners query must not read top-level advisory_group_members; production writes members only under provenance (#10475):\n%s", query)
	}
	if !strings.Contains(query, "ORDER BY") {
		t.Fatalf("winners query must end in a deterministic ORDER BY:\n%s", query)
	}
}

// TestAdvisoryGroupWinnersQuerySelectsImpactColumns pins the #12258 impact
// columns: the winners read must select the winner's own subject_digest and
// workload_ids columns so the group can reconcile its direct image and
// workload links from the same qualifying rows as its repository edges.
func TestAdvisoryGroupWinnersQuerySelectsImpactColumns(t *testing.T) {
	t.Parallel()
	selectList, _, found := strings.Cut(winners.AdvisoryGroupWinnersQuery, "FROM supply_chain_impact_canonical_winners")
	if !found {
		t.Fatalf("winners query lost its canonical winners FROM clause:\n%s", winners.AdvisoryGroupWinnersQuery)
	}
	for _, column := range []string{"w.subject_digest", "w.workload_ids"} {
		if !strings.Contains(selectList, column) {
			t.Fatalf("winners query must select %s:\n%s", column, winners.AdvisoryGroupWinnersQuery)
		}
	}
}

func advisoryGroupWinnerFakeRow(subjectDigest string, workloadsJSON []byte) []any {
	return []any{
		"repository:r1", "pkg:npm/a", "npm", "pkg:npm/a@1.0.0", "CVE-2026-0001", "GHSA-aaaa-bbbb-cccc",
		[]byte(`["GHSA-aaaa-bbbb-cccc"]`), subjectDigest, workloadsJSON,
	}
}

// TestQualifyingAdvisoryGroupWinnersScansImpactColumns proves the #12258
// impact columns decode: workload_ids JSON becomes WorkloadIDs in stored
// order, an absent (NULL) column leaves them nil, and malformed JSON fails
// the read with the decode cause wrapped.
func TestQualifyingAdvisoryGroupWinnersScansImpactColumns(t *testing.T) {
	t.Parallel()

	digest := "sha256:aa"
	queryer := &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{
		advisoryGroupWinnerFakeRow(digest, []byte(`["workload:b","workload:a"]`)),
		advisoryGroupWinnerFakeRow("", nil),
	}}}}
	winners, err := supplyimpact.NewWinnersReader(queryer).QualifyingAdvisoryGroupWinners(context.Background(), "CVE-2026-0001")
	if err != nil {
		t.Fatalf("QualifyingAdvisoryGroupWinners: %v", err)
	}
	if len(winners) != 2 {
		t.Fatalf("winners = %+v", winners)
	}
	if winners[0].SubjectDigest != digest || !reflect.DeepEqual(winners[0].WorkloadIDs, []string{"workload:b", "workload:a"}) {
		t.Fatalf("winner 0 = %+v", winners[0])
	}
	if winners[1].WorkloadIDs != nil || winners[1].SubjectDigest != "" {
		t.Fatalf("a NULL workload_ids column must leave WorkloadIDs nil: %+v", winners[1])
	}

	bad := &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{advisoryGroupWinnerFakeRow("", []byte(`{"not":"a list"`))}}}}
	_, err = supplyimpact.NewWinnersReader(bad).QualifyingAdvisoryGroupWinners(context.Background(), "CVE-2026-0001")
	var syntax *json.SyntaxError
	if !errors.As(err, &syntax) {
		t.Fatalf("malformed workload_ids error = %v, want the JSON syntax error wrapped", err)
	}
}

// TestAdvisoryGroupWinnersFullSweepStateWrapsErrorChain pins %w wrapping on
// every failure of the bounded full-sweep singleton read: a caller matching
// on the query, iteration, scan, or tail error with errors.Is must see the
// driver cause. It kills the four AdvisoryGroupWinnersFullSweepState errwrap
// mutants (:222/:227/:237/:240), each of which downgrades one %w to %v and
// drops the chain that subtest asserts.
func TestAdvisoryGroupWinnersFullSweepStateWrapsErrorChain(t *testing.T) {
	t.Parallel()

	boom := errors.New("full sweep boom")
	t.Run("query", func(t *testing.T) {
		t.Parallel()
		queryer := &fake.ExecQueryer{QueryResponses: []fake.Rows{{FailWith: boom}}}
		_, err := supplyimpact.NewWinnersReader(queryer).AdvisoryGroupWinnersFullSweepState(context.Background())
		if !errors.Is(err, boom) {
			t.Fatalf("query error = %v, want it to wrap %v", err, boom)
		}
	})
	t.Run("iteration", func(t *testing.T) {
		t.Parallel()
		queryer := &fake.ExecQueryer{QueryResponses: []fake.Rows{{IterErr: boom}}}
		_, err := supplyimpact.NewWinnersReader(queryer).AdvisoryGroupWinnersFullSweepState(context.Background())
		if !errors.Is(err, boom) {
			t.Fatalf("iteration error = %v, want it to wrap %v", err, boom)
		}
	})
	t.Run("scan", func(t *testing.T) {
		t.Parallel()
		queryer := &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{{"not-a-bool"}}}}}
		_, err := supplyimpact.NewWinnersReader(queryer).AdvisoryGroupWinnersFullSweepState(context.Background())
		if err == nil || errors.Unwrap(err) == nil {
			t.Fatalf("scan error = %v, want a wrapped decode cause", err)
		}
	})
	t.Run("tail", func(t *testing.T) {
		t.Parallel()
		queryer := &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{{
			true,
			sql.NullInt64{Int64: 7, Valid: true},
			sql.NullInt64{Int64: 3, Valid: true},
			sql.NullTime{},
			sql.NullTime{},
		}}, IterErr: boom}}}
		_, err := supplyimpact.NewWinnersReader(queryer).AdvisoryGroupWinnersFullSweepState(context.Background())
		if !errors.Is(err, boom) {
			t.Fatalf("tail error = %v, want it to wrap %v", err, boom)
		}
	})
}
