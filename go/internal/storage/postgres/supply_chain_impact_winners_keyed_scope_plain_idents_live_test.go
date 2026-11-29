// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// TestSupplyChainImpactWinnersResweepScopePlainIdentsMatchPayloadLive is T4
// (#11836): the budgeted scope expansion reads the five identifiers from the
// supports plain columns instead of the payload. It is correct only if, for
// every supports row, the plain columns give exactly the identifiers the
// payload lateral gave. This proof plants every payload shape the writer can
// store (a missing key, a JSON null, an empty string, cve-only, advisory-only,
// both empty, and non-string values) through the writer's own supports sync,
// then compares the shipped per-pair SELECT with the payload oracle, EXCEPT
// ALL both ways, over every pair. It is an equivalence proof of the ruling's
// premise, so it passes before and after the change; a mismatch is the stop
// condition, not a regression.
func TestSupplyChainImpactWinnersResweepScopePlainIdentsMatchPayloadLive(t *testing.T) {
	h := newKeyedHarness(t, "#11836 plain vs payload identifiers proof")
	const scope = "vuln-intel://11836-plain/s"
	h.seedScope(scope, scope+"/g1")
	both := keyedFinding("CVE-2026-11836", "pkg:npm/11836-plain", 40)
	both.AdvisoryID = "GHSA-11836-both"
	h.write(scope, scope+"/g1",
		keyedFinding("CVE-2026-11836", "pkg:npm/11836-plain", 30),
		keyedAdvisoryFinding("GHSA-11836-only", "pkg:npm/11836-adv", 20),
		both,
	)
	seed := top1FactID(t, h, scope, "CVE-2026-11836", 40)
	for name, payload := range map[string]string{
		"missing-pkg":       `s.payload - 'package_id'`,
		"null-repo":         `jsonb_set(s.payload, '{repository_id}', 'null')`,
		"empty-digest":      `jsonb_set(s.payload, '{subject_digest}', '""')`,
		"missing-digest":    `s.payload - 'subject_digest'`,
		"null-digest":       `jsonb_set(s.payload, '{subject_digest}', 'null')`,
		"cve-only":          `s.payload - 'advisory_id'`,
		"advisory-only":     `s.payload - 'cve_id'`,
		"empty-cve":         `jsonb_set(s.payload, '{cve_id}', '""')`,
		"null-cve":          `jsonb_set(s.payload, '{cve_id}', 'null')`,
		"both-empty":        `jsonb_set(jsonb_set(s.payload, '{cve_id}', '""'), '{advisory_id}', '""')`,
		"both-missing":      `s.payload - 'cve_id' - 'advisory_id'`,
		"null-advisory":     `jsonb_set(s.payload - 'cve_id', '{advisory_id}', 'null')`,
		"numeric-pkg":       `jsonb_set(s.payload, '{package_id}', '11836')`,
		"bool-repo":         `jsonb_set(s.payload, '{repository_id}', 'true')`,
		"object-digest":     `jsonb_set(s.payload, '{subject_digest}', '{"a": 1}')`,
		"array-advisory":    `jsonb_set(s.payload, '{advisory_id}', '["GHSA-a", 2]')`,
		"numeric-cve":       `jsonb_set(s.payload, '{cve_id}', '2026.5')`,
		"unicode-pkg":       `jsonb_set(s.payload, '{package_id}', '"pkg:npm/ünï"')`,
		"whitespace-repo":   `jsonb_set(s.payload, '{repository_id}', '" "')`,
		"numeric-advisory":  `jsonb_set(s.payload - 'cve_id', '{advisory_id}', '7')`,
		"empty-object-repo": `jsonb_set(s.payload, '{repository_id}', '{}')`,
	} {
		top1InsertRawCopy(t, h, scope, scope+"/g1", seed, "plain-"+name, payload)
	}

	rows, err := h.db.QueryContext(h.ctx, `SELECT DISTINCT scope_id, generation_id FROM supply_chain_impact_finding_supports`)
	if err != nil {
		t.Fatalf("list pairs: %v", err)
	}
	type pair struct{ scope, generation string }
	var pairs []pair
	for rows.Next() {
		var p pair
		if err := rows.Scan(&p.scope, &p.generation); err != nil {
			t.Fatalf("scan pair: %v", err)
		}
		pairs = append(pairs, p)
	}
	if err := rows.Close(); err != nil {
		t.Fatalf("close pairs: %v", err)
	}
	plain := postgres.WinnersKeyedScopePlainIdentsSQLForTest
	payload := postgres.WinnersKeyedScopePayloadIdentsSQLForTest
	total := 0
	for _, p := range pairs {
		forward := h.count(`SELECT count(*) FROM ((`+plain+`) EXCEPT ALL (`+payload+`)) AS d`, p.scope, p.generation)
		reverse := h.count(`SELECT count(*) FROM ((`+payload+`) EXCEPT ALL (`+plain+`)) AS d`, p.scope, p.generation)
		if forward != 0 || reverse != 0 {
			t.Fatalf("pair %s/%s: plain-minus-payload=%d payload-minus-plain=%d, want 0/0 (STOP: keep the payload lateral)",
				p.scope, p.generation, forward, reverse)
		}
		n := h.count(`SELECT count(*) FROM (`+plain+`) AS d`, p.scope, p.generation)
		if m := h.count(`SELECT count(*) FROM (`+payload+`) AS d`, p.scope, p.generation); n != m {
			t.Fatalf("pair %s/%s: plain rows %d, payload rows %d", p.scope, p.generation, n, m)
		}
		total += n
	}
	if total < 24 {
		t.Fatalf("compared %d supports rows, want every planted shape (at least 24)", total)
	}
}
