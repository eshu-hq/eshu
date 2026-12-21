// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// supportsEvidenceQueryer answers every statement with no rows, recording
// each statement. Supports need no readiness probe since #12921.
type supportsEvidenceQueryer struct {
	queries []string
}

func (q *supportsEvidenceQueryer) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	q.queries = append(q.queries, query)
	return &cov7EvidenceRows{}, nil
}

func TestEvidenceSupportsRouting(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		gate     bool
		filter   EvidenceFilter
		wantRead string
	}{
		"repository anchor reads supports":    {true, EvidenceFilter{RepositoryID: "repository:r1", Limit: 5}, "JOIN supply_chain_impact_finding_supports AS fact"},
		"service anchor reads supports":       {true, EvidenceFilter{ServiceID: "service:a", Limit: 5}, "JOIN supply_chain_impact_finding_supports AS fact"},
		"workload anchor reads supports":      {true, EvidenceFilter{WorkloadID: "workload:w", Limit: 5}, "JOIN supply_chain_impact_finding_supports AS fact"},
		"cve only reads no impact finding":    {true, EvidenceFilter{CVEID: "CVE-2026-1", Limit: 5}, "JOIN fact_records AS fact"},
		"gate off keeps the legacy fact read": {false, EvidenceFilter{RepositoryID: "repository:r1", Limit: 5}, "JOIN fact_records AS fact"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			reader := &supportsEvidenceQueryer{}
			store := NewPostgresEvidenceStoreWithReadModel(reader, tc.gate)
			if _, err := store.ListAdvisoryEvidence(t.Context(), tc.filter); err != nil {
				t.Fatalf("list = %v, want a page", err)
			}
			if len(reader.queries) != 1 {
				t.Fatalf("issued %d statements, want exactly the read (no readiness probe since #12921)", len(reader.queries))
			}
			read := reader.queries[len(reader.queries)-1]
			if !strings.Contains(read, tc.wantRead) {
				t.Fatalf("read does not contain %q:\n%s", tc.wantRead, read)
			}
			if tc.wantRead == "JOIN supply_chain_impact_finding_supports AS fact" &&
				strings.Contains(read, "fact.fact_kind = 'reducer_supply_chain_impact_finding'") {
				t.Fatal("a supports read still reads impact finding facts")
			}
		})
	}
}

func TestEvidenceSupportsDerivationFailsOnALostMarker(t *testing.T) {
	t.Parallel()
	for name, marker := range map[string]string{
		"repository probe": "AND fact.payload->>'repository_id' = selector.repository_id",
		"scope scan":       "        WHERE fact.fact_kind = 'reducer_supply_chain_impact_finding'\n          AND fact.is_tombstone = FALSE AND fact.domain_family = 'reducer_derived'",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			mutated := strings.Replace(ListEvidenceQuery, marker, "", 1)
			if mutated == ListEvidenceQuery {
				t.Fatalf("mutation %q changed nothing: the marker text moved", name)
			}
			if _, err := deriveEvidenceSupportsQuery(mutated); err == nil {
				t.Fatalf("derivation accepted a legacy query that lost the %s marker", name)
			}
		})
	}
	if _, err := deriveEvidenceSupportsQuery(ListEvidenceQuery); err != nil {
		t.Fatalf("derivation of the shipped query failed: %v", err)
	}
}

// TestEvidenceSupportsReadReferencesEveryBind proves all nine arguments are
// referenced and that only the advisory facts, never an impact finding row, read
// the fact table.
func TestEvidenceSupportsReadReferencesEveryBind(t *testing.T) {
	t.Parallel()
	for _, token := range []string{"$1", "$2", "$3", "$5", "$6", "$7", "$8", "$9"} {
		if !strings.Contains(ListEvidenceFromSupportsQuery, token) {
			t.Errorf("supports evidence read never references %s", token)
		}
	}
	if !strings.Contains(ListEvidenceFromSupportsQuery, "FROM fact_records AS fact") {
		t.Error("the advisory fact legs no longer read fact_records")
	}
	if strings.Contains(ListEvidenceFromSupportsQuery, "reducer_supply_chain_impact_finding") {
		t.Error("the supports evidence read still names the impact finding fact kind")
	}
}
