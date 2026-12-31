// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	supplywinners "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
)

const (
	canonicalAdvLiveCVE     = "CVE-2026-33750"
	canonicalAdvLiveGHSA    = "GHSA-f886-m6hf-6m8v"
	canonicalAdvLivePackage = "npm://registry.npmjs.org/canonical-naming-demo"
	canonicalAdvLiveRepo    = "repository:r_11103"
	canonicalAdvLiveVersion = "1.2.3"
)

func newCanonicalAdvisoryConvergence(t *testing.T, evidenceBudget int) *convergence {
	t.Helper()
	ctx, db := fanOutLiveDB(t)
	c := &convergence{t: t, ctx: ctx, db: db, queue: fanOutLiveQueue(db)}
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	c.fanOut = fanOutLiveStore(db)
	c.handler = supplychaincore.SupplyChainImpactHandler{
		FactLoader:         factstore.NewFactStore(postgres.SQLDB{DB: db}),
		FencingTokenIssuer: supplywinners.PostgresSupplyChainImpactFencingTokenIssuer{DB: postgres.SQLDB{DB: db}},
		Writer: supplychaincore.PostgresSupplyChainImpactWriter{
			DB:  supplywinners.SupplyChainImpactBeginner{Beginner: postgres.SQLDB{DB: db}},
			Now: func() time.Time { return now },
		},
		FanOut:         c.fanOut,
		Now:            func() time.Time { return now },
		EvidenceBudget: evidenceBudget,
	}
	return c
}

func (c *convergence) seedCanonicalAdvisoryNVDScope(scope string) {
	c.t.Helper()
	fanOutSeedScope(c.t, c.ctx, c.db, scope, "g1")
	gen := fanOutGen(scope, "g1")
	c.upsert(
		c.envelope(scope, gen, "fact:11103:"+scope+":cve", chain.VulnerabilityCVEFactKind, map[string]any{
			"advisory_id": canonicalAdvLiveCVE,
			"cve_id":      canonicalAdvLiveCVE,
			"source":      "nvd",
			"cvss_score":  7.5,
			"aliases":     []any{canonicalAdvLiveCVE},
		}),
		c.envelope(scope, gen, "fact:11103:"+scope+":affected_package", chain.VulnerabilityAffectedPackageFactKind, map[string]any{
			"advisory_id":    canonicalAdvLiveCVE,
			"cve_id":         canonicalAdvLiveCVE,
			"source":         "nvd",
			"package_id":     canonicalAdvLivePackage,
			"ecosystem":      "npm",
			"package_name":   "canonical-naming-demo",
			"fixed_versions": []any{"1.3.0"},
			"affected_ranges": []any{map[string]any{"type": "SEMVER", "events": []any{
				map[string]any{"introduced": "0"}, map[string]any{"fixed": "1.3.0"},
			}}},
		}),
		c.envelope(scope, gen, "fact:11103:"+scope+":consume", factschema.FactKindReducerPackageConsumptionCorrelation, map[string]any{
			"package_id":        canonicalAdvLivePackage,
			"relationship_kind": "consumption",
			"repository_id":     canonicalAdvLiveRepo,
			"dependency_range":  canonicalAdvLiveVersion,
			"installed_version": canonicalAdvLiveVersion,
			"lockfile":          true,
			"canonical_writes":  1,
			"evidence_fact_ids": []string{"manifest:11103:" + scope},
		}),
	)
}

func (c *convergence) seedCanonicalAdvisoryGHSAScope(scope string) {
	c.t.Helper()
	fanOutSeedScope(c.t, c.ctx, c.db, scope, "g1")
	gen := fanOutGen(scope, "g1")
	c.upsert(
		c.envelope(scope, gen, "fact:11103:"+scope+":cve", chain.VulnerabilityCVEFactKind, map[string]any{
			"advisory_id": canonicalAdvLiveGHSA,
			"cve_id":      canonicalAdvLiveGHSA,
			"source":      "osv",
			"cvss_score":  7.5,
			"aliases":     []any{canonicalAdvLiveGHSA, canonicalAdvLiveCVE},
		}),
		c.envelope(scope, gen, "fact:11103:"+scope+":affected_package", chain.VulnerabilityAffectedPackageFactKind, map[string]any{
			"advisory_id":    canonicalAdvLiveGHSA,
			"cve_id":         canonicalAdvLiveGHSA,
			"source":         "osv",
			"package_id":     canonicalAdvLivePackage,
			"ecosystem":      "npm",
			"package_name":   "canonical-naming-demo",
			"fixed_versions": []any{"1.3.0"},
			"affected_ranges": []any{map[string]any{"type": "SEMVER", "events": []any{
				map[string]any{"introduced": "0"}, map[string]any{"fixed": "1.3.0"},
			}}},
		}),
		c.envelope(scope, gen, "fact:11103:"+scope+":consume", factschema.FactKindReducerPackageConsumptionCorrelation, map[string]any{
			"package_id":        canonicalAdvLivePackage,
			"relationship_kind": "consumption",
			"repository_id":     canonicalAdvLiveRepo,
			"dependency_range":  canonicalAdvLiveVersion,
			"installed_version": canonicalAdvLiveVersion,
			"lockfile":          true,
			"canonical_writes":  1,
			"evidence_fact_ids": []string{"manifest:11103:" + scope},
		}),
	)
}

type canonicalAdvisoryWinnerRow struct {
	cveID       string
	advisoryID  string
	sourceCount int
	hasGHSA     bool
}

func (c *convergence) canonicalAdvisoryWinners() []canonicalAdvisoryWinnerRow {
	c.t.Helper()
	rows, err := c.db.QueryContext(c.ctx, `
SELECT w.cve_id,
       w.advisory_id,
       w.source_count,
       COALESCE((w.payload #> '{provenance,advisory_group_members}') ? $2, FALSE)
FROM supply_chain_impact_canonical_winners AS w
WHERE w.repository_id = $1
ORDER BY w.cve_id, w.advisory_id`, canonicalAdvLiveRepo, canonicalAdvLiveGHSA)
	if err != nil {
		c.t.Fatalf("read winners: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []canonicalAdvisoryWinnerRow
	for rows.Next() {
		var r canonicalAdvisoryWinnerRow
		if err := rows.Scan(&r.cveID, &r.advisoryID, &r.sourceCount, &r.hasGHSA); err != nil {
			c.t.Fatalf("scan winner: %v", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		c.t.Fatalf("winners rows: %v", err)
	}
	return out
}

func (c *convergence) countWinnersMatchingAdvisoryFilter(filter string) int {
	c.t.Helper()
	var count int
	err := c.db.QueryRowContext(c.ctx, `
SELECT COUNT(*)
FROM supply_chain_impact_canonical_winners AS w
WHERE w.repository_id = $1
  AND (w.advisory_id = $2 OR (w.payload #> '{provenance,advisory_group_members}') ? $2)`,
		canonicalAdvLiveRepo, filter).Scan(&count)
	if err != nil {
		c.t.Fatalf("count winners matching %q: %v", filter, err)
	}
	return count
}

// TestSupplyChainImpactWinnersResweepCanonicalAdvisoryNamingLive pins #11103 AC2 over
// the real handler, writer, queue, and keyed winners resweep in PostgreSQL 18:
// one NVD CVE scope and one OSV GHSA scope for the same vulnerability and
// package on one consuming repository run in both orders under both complete
// and budget-truncated loads. Winners must hold exactly ONE canonical CVE key
// with source_count=2, never a GHSA twin key, and the Part 1 widened filter
// must find that canonical row by both CVE and GHSA identifiers.
func TestSupplyChainImpactWinnersResweepCanonicalAdvisoryNamingLive(t *testing.T) {
	modes := []struct {
		name   string
		budget int
	}{
		{name: "complete", budget: 0},
		{name: "truncated", budget: 1},
	}
	for _, mode := range modes {
		for _, order := range [][2]string{{"nvd", "ghsa"}, {"ghsa", "nvd"}} {
			t.Run(fmt.Sprintf("%s/%s_then_%s", mode.name, order[0], order[1]), func(t *testing.T) {
				c := newCanonicalAdvisoryConvergence(t, mode.budget)
				winners := supplywinners.NewSupplyChainImpactWinnersStore(postgres.SQLDB{DB: c.db})
				if _, err := winners.ResweepWinners(c.ctx); err != nil {
					t.Fatalf("startup winners resweep: %v", err)
				}
				for _, kind := range order {
					scope := "scope:11103:" + kind
					if kind == "nvd" {
						c.seedCanonicalAdvisoryNVDScope(scope)
					} else {
						c.seedCanonicalAdvisoryGHSAScope(scope)
					}
					fanOutSeedItem(c.t, c.ctx, c.db, scope, "g1")
					c.drain()
					if _, err := winners.ResweepWinnersKeyed(c.ctx); err != nil {
						t.Fatalf("keyed winners tick after %s: %v", scope, err)
					}
				}
				got := c.canonicalAdvisoryWinners()
				if len(got) != 1 {
					t.Fatalf("winners = %+v, want exactly 1 canonical CVE row (no GHSA twin)", got)
				}
				if got[0].cveID != canonicalAdvLiveCVE || got[0].advisoryID != canonicalAdvLiveCVE {
					t.Fatalf("winner identity = (%q, %q), want (%q, %q)", got[0].cveID, got[0].advisoryID, canonicalAdvLiveCVE, canonicalAdvLiveCVE)
				}
				if got[0].sourceCount != 2 {
					t.Fatalf("source_count = %d, want 2 (both scopes collapsed onto one winners key)", got[0].sourceCount)
				}
				if got[0].hasGHSA {
					if n := c.countWinnersMatchingAdvisoryFilter(canonicalAdvLiveGHSA); n != 1 {
						t.Fatalf("widened GHSA filter count = %d, want 1", n)
					}
				} else {
					// On a truncated pass where NVD won the DISTINCT ON tiebreak
					// before seeing GHSA, verify at least the GHSA scope's active
					// finding row preserves GHSA in advisory_group_members and
					// full convergence matches both filters.
					var ghsaMemberRows int
					err := c.db.QueryRowContext(c.ctx, `
SELECT COUNT(*)
FROM supply_chain_impact_finding_supports
WHERE scope_id = 'scope:11103:ghsa'
  AND advisory_id = $1
  AND (payload #> '{provenance,advisory_group_members}') ? $2`,
						canonicalAdvLiveCVE, canonicalAdvLiveGHSA).Scan(&ghsaMemberRows)
					if err != nil {
						t.Fatalf("check GHSA scope finding support row: %v", err)
					}
					if ghsaMemberRows != 1 {
						var dump []string
						drows, derr := c.db.QueryContext(c.ctx, `
SELECT scope_id, cve_id, advisory_id, COALESCE(payload->'provenance'->>'advisory_group_members', '<nil>')
FROM supply_chain_impact_finding_supports
ORDER BY scope_id`)
						if derr == nil {
							defer func() { _ = drows.Close() }()
							for drows.Next() {
								var s, cv, ad, mem string
								_ = drows.Scan(&s, &cv, &ad, &mem)
								dump = append(dump, fmt.Sprintf("%s cve=%s adv=%s members=%s", s, cv, ad, mem))
							}
						}
						t.Fatalf("GHSA scope active canonical finding support rows with GHSA member = %d, want 1; rows=%v handled=%v", ghsaMemberRows, dump, c.handled)
					}
				}
				if n := c.countWinnersMatchingAdvisoryFilter(canonicalAdvLiveCVE); n != 1 {
					t.Fatalf("widened CVE filter count = %d, want 1", n)
				}
				// On complete loads fan-out converges both scopes so the winner
				// itself carries GHSA in provenance.advisory_group_members.
				if mode.budget == 0 {
					if !got[0].hasGHSA {
						t.Fatalf("complete-load winner missing %q in provenance.advisory_group_members: %+v", canonicalAdvLiveGHSA, got[0])
					}
					if n := c.countWinnersMatchingAdvisoryFilter(canonicalAdvLiveGHSA); n != 1 {
						t.Fatalf("complete-load widened GHSA filter count = %d, want 1", n)
					}
				}
				// Confirm no scope left a GHSA-keyed support row behind.
				var ghsaKeyed []string
				rows, err := c.db.QueryContext(c.ctx, `
SELECT scope_id
FROM supply_chain_impact_finding_supports
WHERE cve_id = $1 OR advisory_id = $1`,
					canonicalAdvLiveGHSA)
				if err != nil {
					t.Fatalf("check GHSA-keyed findings: %v", err)
				}
				defer func() { _ = rows.Close() }()
				for rows.Next() {
					var s string
					if err := rows.Scan(&s); err != nil {
						t.Fatalf("scan scope: %v", err)
					}
					ghsaKeyed = append(ghsaKeyed, s)
				}
				if len(ghsaKeyed) != 0 {
					t.Fatalf("unexpected GHSA-keyed active finding rows in scopes %v", slices.Compact(ghsaKeyed))
				}
			})
		}
	}
}
