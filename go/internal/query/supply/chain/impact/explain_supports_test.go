// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// explainRouteQueryer returns no rows for every statement, recording each.
// It is a plain db.Queryer, so the explain runs without a snapshot, like the
// other legacy test doubles. Supports need no readiness probe since #12921.
type explainRouteQueryer struct {
	queries []string
}

func (q *explainRouteQueryer) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	q.queries = append(q.queries, query)
	return &cov7StoreRows{}, nil
}

// The explain reads of #10880 PR-B2a: a granted call, and a lookup by public
// finding id, read the supports table; an ungranted selector or identity
// lookup without a finding id keeps the legacy read (a finding id with no
// CVE or advisory takes the identity-first read, #11370).
func TestExplainRoutesByGrantAndLookup(t *testing.T) {
	t.Parallel()
	granted := []string{"scope:a"}
	supportsPublicID := func(q string) bool {
		return strings.Contains(q, "fact.has_payload_finding_id = 1") && strings.Contains(q, "FROM supply_chain_impact_finding_supports AS fact")
	}
	supportsGrantArms := func(q string) bool {
		return strings.Contains(q, "FROM (SELECT * FROM supply_chain_impact_finding_supports WHERE owner_scope_id = ANY($12::text[])")
	}
	legacy := func(q string) bool { return strings.Contains(q, "FROM fact_records AS fact") }
	// identityFirst is the identity-first statement itself: the ungranted
	// finding-id fallback with no CVE or advisory (#11370). The store issues
	// the routed statement verbatim, so equality pins it exactly.
	identityFirst := func(q string) bool { return q == ExplainFindingIdentityFirstQuery }
	// ungranted is the whole-table supports read of an ungranted selector or
	// identity lookup (#10880 PR-C1 f): the supports table as the source, no grant
	// arms, no image fence, and no read of the finding facts. (The runtime filter's
	// legs read other fact kinds from fact_records on every route, so the check is
	// the legacy candidate source, not the table name.)
	ungranted := func(q string) bool {
		return strings.Contains(q, "key_supports AS MATERIALIZED (") && strings.Contains(q, "FROM key_supports AS fact") &&
			!strings.Contains(q, "image_supports") && !strings.Contains(q, "SELECT * FROM supply_chain_impact_finding_supports WHERE scope_id") &&
			!strings.Contains(q, "FROM fact_records AS fact")
	}
	imageSource := func(q string) bool {
		return strings.Contains(q, "image_supports AS MATERIALIZED") && strings.Contains(q, "image_ref = $10 AND image_ref <> ''") &&
			!strings.Contains(q, "FROM fact_records AS fact")
	}

	for name, tc := range map[string]struct {
		gate   bool
		filter packet.ExplanationFilter
		want   []func(string) bool
	}{
		"granted selector": {
			true,
			packet.ExplanationFilter{CVEID: "CVE-2026-1", PackageID: "pkg:npm/p", AllowedScopeIDs: granted},
			[]func(string) bool{supportsGrantArms},
		},
		"granted public id then identity fallback": {
			true,
			packet.ExplanationFilter{FindingID: "finding:a", AllowedScopeIDs: granted},
			[]func(string) bool{supportsPublicID, supportsGrantArms},
		},
		"ungranted public id then the identity-first fallback": {
			true,
			packet.ExplanationFilter{FindingID: "finding:a"},
			[]func(string) bool{supportsPublicID, identityFirst},
		},
		"ungranted public id with a CVE then the key-first identity fallback": {
			true,
			packet.ExplanationFilter{FindingID: "finding:a", CVEID: "CVE-2026-1"},
			[]func(string) bool{supportsPublicID, ungranted},
		},
		"ungranted selector reads supports": {
			true,
			packet.ExplanationFilter{CVEID: "CVE-2026-1", PackageID: "pkg:npm/p"},
			[]func(string) bool{ungranted},
		},
		"ungranted image selector reads the image index": {
			true,
			packet.ExplanationFilter{CVEID: "CVE-2026-1", ImageRef: "registry.example/a:1"},
			[]func(string) bool{imageSource},
		},
		"ungranted public id with an image then image identity fallback": {
			true,
			packet.ExplanationFilter{FindingID: "finding:a", ImageRef: "registry.example/a:1"},
			[]func(string) bool{supportsPublicID, imageSource},
		},
		"gate off keeps legacy for a granted public id": {
			false,
			packet.ExplanationFilter{FindingID: "finding:a", AllowedScopeIDs: granted},
			[]func(string) bool{legacy, legacy},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			reader := &explainRouteQueryer{}
			store := NewPostgresFindingStoreWithReadStore(reader, tc.gate)
			if _, err := store.ExplainSupplyChainImpact(t.Context(), tc.filter); !errors.Is(err, ErrExplanationNotFound) {
				t.Fatalf("explain = %v, want ErrExplanationNotFound for an empty store", err)
			}
			if len(reader.queries) != len(tc.want) {
				t.Fatalf("issued %d statements, want %d", len(reader.queries), len(tc.want))
			}
			for i, check := range tc.want {
				if !check(reader.queries[i]) {
					t.Fatalf("statement %d is not the expected read:\n%s", i, reader.queries[i])
				}
			}
		})
	}
}

func TestExplainSupportsDerivationFailsOnALostMarker(t *testing.T) {
	t.Parallel()
	legacy := supplyChainImpactSplitCanonicalWinnerCTEs("$13::timestamptz")
	for name, mutate := range map[string]func(string) string{
		"operator overrides": func(q string) string { return strings.Replace(q, "operator_overrides AS (", "renamed AS (", 1) },
		"joined winners":     func(q string) string { return strings.Replace(q, "joined_winners AS (", "renamed AS (", 1) },
		"override join": func(q string) string {
			return strings.Replace(q, "LEFT JOIN operator_overrides AS override\n    ON override.canonical_key = source.canonical_key", "LEFT JOIN renamed AS override", 1)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			mutated := mutate(legacy)
			if mutated == legacy {
				t.Fatalf("mutation %q changed nothing: the marker text moved", name)
			}
			if _, err := deriveSupportsExplainWinners(mutated); err == nil {
				t.Fatalf("derivation accepted a winner CTE text that lost the %s marker", name)
			}
		})
	}
	if _, err := deriveSupportsExplainWinners(legacy); err != nil {
		t.Fatalf("derivation of the shipped winner CTEs failed: %v", err)
	}
}

// TestExplainSupportsReadsReferenceEveryBindAndOnlySupports proves every one of
// the 19 explain arguments is referenced (Postgres rejects an untyped one) and
// that no finding row is read from the fact table.
func TestExplainSupportsReadsReferenceEveryBindAndOnlySupports(t *testing.T) {
	t.Parallel()
	for name, query := range map[string]string{
		"public id": ExplainFindingByPublicIDFromSupportsQuery,
		"selector":  ExplainFindingFromSupportsQuery,
		"image":     ExplainFindingFromImageQuery,
	} {
		for n := 1; n <= 19; n++ {
			token := fmt.Sprintf("$%d", n)
			found := false
			for _, at := range indexAll(query, token) {
				if next := at + len(token); next >= len(query) || query[next] < '0' || query[next] > '9' {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("%s read never references %s", name, token)
			}
		}
		for _, banned := range []string{"FROM fact_records AS fact", "operator_candidates", "operator_overrides AS"} {
			if strings.Contains(query, banned) {
				t.Errorf("%s read still contains %q", name, banned)
			}
		}
	}
}
