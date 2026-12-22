// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package index_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	supplychainindex "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/chain/index"
)

type invalidateFakeDB struct {
	winnersResp  legacyRetractQueryResp
	supportsResp legacyRetractQueryResp
	coalesceResp legacyRetractQueryResp
	queries      []string
	coalesceArgs []any
}

func (f *invalidateFakeDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return legacyRetractFakeResult{n: 0}, nil
}

func (f *invalidateFakeDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	f.queries = append(f.queries, query)
	switch {
	case strings.Contains(query, "FROM supply_chain_impact_canonical_winners"):
		if f.winnersResp.err != nil {
			return nil, f.winnersResp.err
		}
		return &legacyRetractFakeRows{rows: f.winnersResp.rows}, nil
	case strings.Contains(query, "FROM supply_chain_impact_finding_supports"):
		if f.supportsResp.err != nil {
			return nil, f.supportsResp.err
		}
		return &legacyRetractFakeRows{rows: f.supportsResp.rows}, nil
	case strings.Contains(query, "INSERT INTO supply_chain_impact_asset_dirty_triggers"):
		f.coalesceArgs = args
		if f.coalesceResp.err != nil {
			return nil, f.coalesceResp.err
		}
		return &legacyRetractFakeRows{rows: f.coalesceResp.rows}, nil
	default:
		return &legacyRetractFakeRows{}, nil
	}
}

func (f *invalidateFakeDB) Begin(context.Context) (db.Transaction, error) {
	return nil, errors.New("unexpected Begin")
}

// TestInvalidateImpactedAssetsByCVEUnionsSupportsAndDeduplicates proves that
// CVE-keyed invalidation queries both canonical winners and active finding
// supports, deduplicates shared scopes, filters non-asset scopes, and wraps
// supports query errors (#11103).
func TestInvalidateImpactedAssetsByCVEUnionsSupportsAndDeduplicates(t *testing.T) {
	t.Parallel()

	t.Run("unions winning and losing supporting scopes with deduplication", func(t *testing.T) {
		t.Parallel()
		fake := &invalidateFakeDB{
			winnersResp: legacyRetractQueryResp{
				rows: [][]any{
					{"security_alert:acme/repo-a"},
					{"sbom://acme/web"},
					{"image://derived/skip-me"},
				},
			},
			supportsResp: legacyRetractQueryResp{
				rows: [][]any{
					{"security_alert:acme/repo-a"},
					{"git-repository-scope:repository:repo-a"},
					{"vuln-intel://osv/skip-me"},
				},
			},
			coalesceResp: legacyRetractQueryResp{
				rows: [][]any{
					{"git-repository-scope:repository:repo-a", true},
					{"sbom://acme/web", true},
					{"security_alert:acme/repo-a", false},
				},
			},
		}
		store := supplychainindex.NewStore(fake)
		res, err := store.InvalidateImpactedAssets(
			context.Background(),
			"vuln-intel://first/epss",
			"gen-epss-2",
			"other",
			[]string{"CVE-2026-1001"},
			nil,
			nil,
		)
		if err != nil {
			t.Fatalf("InvalidateImpactedAssets: %v", err)
		}
		if res.WinnersTargets != 3 || res.TotalTargets != 3 {
			t.Fatalf("targets = (winners=%d, total=%d), want (3, 3)", res.WinnersTargets, res.TotalTargets)
		}
		if res.Inserted != 2 || res.Coalesced != 1 {
			t.Fatalf("coalesce = (inserted=%d, coalesced=%d), want (2, 1)", res.Inserted, res.Coalesced)
		}
	})

	t.Run("wraps supports query error", func(t *testing.T) {
		t.Parallel()
		sentinel := errors.New("supports query boom")
		fake := &invalidateFakeDB{
			winnersResp:  legacyRetractQueryResp{rows: [][]any{{"sbom://acme/web"}}},
			supportsResp: legacyRetractQueryResp{err: sentinel},
		}
		store := supplychainindex.NewStore(fake)
		_, err := store.InvalidateImpactedAssets(
			context.Background(),
			"vuln-intel://first/epss",
			"gen-epss-2",
			"other",
			[]string{"CVE-2026-1001"},
			nil,
			nil,
		)
		if !errors.Is(err, sentinel) {
			t.Fatalf("err = %v, want wrapped %v", err, sentinel)
		}
		if !strings.Contains(err.Error(), "cve_scope_gen_idx") {
			t.Fatalf("err = %v, want cve_scope_gen_idx context", err)
		}
	})

	t.Run("suppression cause admits non-asset support scope while non-suppression excludes it", func(t *testing.T) {
		t.Parallel()
		demoScope := "vulnerability_intelligence:supply-chain-demo:debian-image"
		makeFake := func() *invalidateFakeDB {
			return &invalidateFakeDB{
				supportsResp: legacyRetractQueryResp{
					rows: [][]any{
						{demoScope},
						{"vuln-intel://osv/skip-me"},
						{"operator:vulnerability_suppressions"},
						{"image://derived/skip-me"},
					},
				},
				coalesceResp: legacyRetractQueryResp{
					rows: [][]any{{demoScope, true}},
				},
			}
		}
		supFake := makeFake()
		res, err := supplychainindex.NewStore(supFake).InvalidateImpactedAssets(
			context.Background(),
			"operator:vulnerability_suppressions",
			"gen-sup-1",
			supplychaincore.TriggerReasonSuppression,
			[]string{"CVE-2026-00010"},
			nil,
			nil,
		)
		if err != nil {
			t.Fatalf("suppression InvalidateImpactedAssets: %v", err)
		}
		if res.WinnersTargets != 1 || res.TotalTargets != 1 || res.Inserted != 1 {
			t.Fatalf("suppression targets = %+v, want WinnersTargets=1 TotalTargets=1 Inserted=1", res)
		}

		otherFake := makeFake()
		resOther, err := supplychainindex.NewStore(otherFake).InvalidateImpactedAssets(
			context.Background(),
			"vuln-intel://osv/debian",
			"gen-osv-1",
			"advisory",
			[]string{"CVE-2026-00010"},
			nil,
			nil,
		)
		if err != nil {
			t.Fatalf("non-suppression InvalidateImpactedAssets: %v", err)
		}
		if resOther.TotalTargets != 0 {
			t.Fatalf("non-suppression TotalTargets = %d, want 0", resOther.TotalTargets)
		}
	})
}
