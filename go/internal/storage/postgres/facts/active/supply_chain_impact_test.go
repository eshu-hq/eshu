// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package active

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"

	factload "github.com/eshu-hq/eshu/go/internal/contract/fact/load"
	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	factimpact "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/impact"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

type fakeFileFold struct {
	ids          []string
	cloned       int
	replacedFrom int
}

func (f *fakeFileFold) Clone() contractsupply.FileFoldSnapshot {
	f.cloned++
	return &fakeFileFold{ids: slices.Clone(f.ids)}
}

func (f *fakeFileFold) ReplaceFrom(other contractsupply.FileFoldSnapshot) {
	if src, ok := other.(*fakeFileFold); ok {
		f.replacedFrom++
		f.ids = slices.Clone(src.ids)
	}
}

func TestSupplyChainImpactFilterAndHelpers(t *testing.T) {
	t.Parallel()

	lowered := LowerCleanedStringFilterValues([]string{" CVE-2 ", "cve-1", "CVE-1", ""})
	if !slices.Equal(lowered, []string{"cve-1", "cve-2"}) {
		t.Fatalf("LowerCleanedStringFilterValues = %v", lowered)
	}

	if !SupplyChainImpactFactFilterEmpty(contractsupply.SupplyChainImpactFactFilter{}) {
		t.Fatal("empty filter should report true")
	}
	nonEmptyCases := []contractsupply.SupplyChainImpactFactFilter{
		{PackageIDs: []string{"p"}},
		{SeedPackageIDs: []string{"p"}},
		{PURLs: []string{"p"}},
		{SeedPURLs: []string{"p"}},
		{CVEIDs: []string{"c"}},
		{UpstreamCVEIDs: []string{"c"}},
		{AliasIDs: []string{"a"}},
		{AdvisoryIDs: []string{"a"}},
		{SubjectDigests: []string{"d"}},
		{DocumentIDs: []string{"doc"}},
		{ProductCriteria: []string{"pc"}},
		{SeedProductCriteria: []string{"pc"}},
		{RepositoryIDs: []string{"r"}},
		{FileRepositoryIDs: []string{"r"}},
		{ImageRefs: []string{"i"}},
	}
	for i, filter := range nonEmptyCases {
		if SupplyChainImpactFactFilterEmpty(filter) {
			t.Fatalf("case %d: expected non-empty", i)
		}
	}

	f := contractsupply.SupplyChainImpactFactFilter{
		PackageIDs: []string{" b ", "a"}, SeedPackageIDs: []string{" sb ", "sa"},
		PURLs: []string{" pb ", "pa"}, SeedPURLs: []string{" spb ", "spa"},
		CVEIDs: []string{" c2 ", "c1"}, UpstreamCVEIDs: []string{" u2 ", "u1"},
		AliasIDs: []string{" a2 ", "a1"}, AdvisoryIDs: []string{" adv2 ", "adv1"},
		SubjectDigests: []string{" d2 ", "d1"}, DocumentIDs: []string{" doc2 ", "doc1"},
		ProductCriteria: []string{" pc2 ", "pc1"}, SeedProductCriteria: []string{" spc2 ", "spc1"},
		RepositoryIDs: []string{" r2 ", "r1"}, FileRepositoryIDs: []string{" fr2 ", "fr1"},
		ImageRefs: []string{" i2 ", "i1"},
	}
	NormalizeSupplyChainImpactFactFilter(&f)
	if f.PackageIDs[0] != "a" || f.SeedPackageIDs[0] != "sa" || f.PURLs[0] != "pa" ||
		f.SeedPURLs[0] != "spa" || f.CVEIDs[0] != "c1" || f.UpstreamCVEIDs[0] != "u1" ||
		f.AliasIDs[0] != "a1" || f.AdvisoryIDs[0] != "adv1" || f.SubjectDigests[0] != "d1" ||
		f.DocumentIDs[0] != "doc1" || f.ProductCriteria[0] != "pc1" || f.SeedProductCriteria[0] != "spc1" ||
		f.RepositoryIDs[0] != "r1" || f.FileRepositoryIDs[0] != "fr1" || f.ImageRefs[0] != "i1" {
		t.Fatalf("NormalizeSupplyChainImpactFactFilter() did not sort/trim all fields: %+v", f)
	}

	params := SupplyChainImpactParamValues(f)
	if params[factimpact.SuppressionLimit] != DefaultMaxSupplyChainImpactActiveEvidenceRowsPerCall+1 {
		t.Fatalf("SuppressionLimit = %v", params[factimpact.SuppressionLimit])
	}
	if !slices.Equal(params[factimpact.PackageIDs].([]string), []string{"a", "b", "sa", "sb"}) {
		t.Fatalf("union PackageIDs = %v", params[factimpact.PackageIDs])
	}

	// SupplyChainImpactBranchValues rebinds criteria, packages, both, or neither.
	otherBranch := factimpact.Branch{Name: "other"}
	if got := SupplyChainImpactBranchValues(otherBranch, params, f); len(got[factimpact.PackageIDs].([]string)) != 4 {
		t.Fatalf("non-rebound branch should keep union list")
	}
	criteriaBranch := factimpact.Branch{Name: factimpact.BranchAffectedProductCriteria}
	gotCriteria := SupplyChainImpactBranchValues(criteriaBranch, params, f)
	if !slices.Equal(gotCriteria[factimpact.ProductCriteria].([]string), []string{"pc1", "pc2"}) {
		t.Fatalf("rebound ProductCriteria = %v", gotCriteria[factimpact.ProductCriteria])
	}
	pkgBranch := factimpact.Branch{Name: factimpact.BranchAffectedPackagePackageID}
	gotPkg := SupplyChainImpactBranchValues(pkgBranch, params, f)
	if !slices.Equal(gotPkg[factimpact.PackageIDs].([]string), []string{"a", "b"}) ||
		!slices.Equal(gotPkg[factimpact.LowerPackageIDs].([]string), []string{"a", "b"}) ||
		!slices.Equal(gotPkg[factimpact.PURLs].([]string), []string{"pa", "pb"}) ||
		!slices.Equal(gotPkg[factimpact.LowerPURLs].([]string), []string{"pa", "pb"}) {
		t.Fatalf("rebound packages = %+v", gotPkg)
	}
	guardBranch := factimpact.Branch{Name: factimpact.BranchForeignKeyGuard}
	gotGuard := SupplyChainImpactBranchValues(guardBranch, params, f)
	if !slices.Equal(gotGuard[factimpact.ProductCriteria].([]string), []string{"pc1", "pc2"}) ||
		!slices.Equal(gotGuard[factimpact.PackageIDs].([]string), []string{"a", "b"}) {
		t.Fatalf("rebound guard = %+v", gotGuard)
	}

	// SupplyChainImpactBranchRuns
	if SupplyChainImpactBranchRuns(factimpact.Branch{RunWhen: []factimpact.Param{factimpact.CVEIDs}}, map[factimpact.Param]any{}) {
		t.Fatal("expected branch not to run when gating param missing")
	}
	if !SupplyChainImpactBranchRuns(factimpact.Branch{RunWhen: []factimpact.Param{factimpact.CVEIDs}}, map[factimpact.Param]any{factimpact.CVEIDs: []string{"CVE-1"}}) {
		t.Fatal("expected branch to run when gating param non-empty")
	}
}

func TestSupplyChainImpactBranchStatements(t *testing.T) {
	t.Parallel()

	// Chunked branch splits into 2 queries.
	branch := factimpact.Branch{
		Name:          "chunked",
		SQL:           "SELECT id, kind",
		Params:        []factimpact.Param{factimpact.CVEIDs},
		MaxListLength: 2,
	}
	q := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{{"f-1", "vulnerability.cve"}, {"f-2", "vulnerability.cve"}}},
			{Data: [][]any{{"f-3", "vulnerability.cve"}}},
		},
	}
	var stats contractsupply.SupplyChainImpactActiveEvidenceLoadStats
	rows, err := SupplyChainImpactBranchStatements(context.Background(), q, branch, map[factimpact.Param]any{
		factimpact.CVEIDs: []string{"c1", "c2", "c3"},
	}, &stats)
	if err != nil || len(rows) != 3 || len(stats.Branches) != 2 || len(q.Queries) != 2 {
		t.Fatalf("chunked = (%v, %v, stats=%d, queries=%d)", rows, err, len(stats.Branches), len(q.Queries))
	}

	// Non-list param fails closed.
	if _, err := SupplyChainImpactBranchStatements(context.Background(), q, branch, map[factimpact.Param]any{
		factimpact.CVEIDs: 42,
	}, &stats); err == nil {
		t.Fatal("expected non-list param error")
	}

	// Empty fact ID, query error, scan error, and rows error fail closed.
	unchunked := factimpact.Branch{Name: "plain", SQL: "SELECT id, kind"}
	for name, resp := range map[string]fake.Rows{
		"empty id":  {Data: [][]any{{"", "vulnerability.cve"}}},
		"query err": {FailWith: errors.New("qfail")},
		"scan err":  {Data: [][]any{{"only-one"}}},
		"rows err":  {Data: [][]any{{"f-1", "vulnerability.cve"}}, IterErr: errors.New("ifail")},
	} {
		fq := &fake.ExecQueryer{QueryResponses: []fake.Rows{resp}}
		if _, err := SupplyChainImpactBranchStatements(context.Background(), fq, unchunked, map[factimpact.Param]any{}, &stats); err == nil {
			t.Fatalf("%s: expected error", name)
		}
	}
}

func TestListActiveSupplyChainImpactFactsWithStatsEndToEnd(t *testing.T) {
	t.Parallel()

	if _, _, err := ListActiveSupplyChainImpactFactsWithStats(context.Background(), Env{}, contractsupply.SupplyChainImpactFactFilter{CVEIDs: []string{"CVE-1"}}, SupplyChainImpactHooks{}); err == nil {
		t.Fatal("expected nil DB error")
	}
	qEmpty := &fake.ExecQueryer{}
	got, stats, err := ListActiveSupplyChainImpactFactsWithStats(context.Background(), Env{DB: qEmpty}, contractsupply.SupplyChainImpactFactFilter{}, SupplyChainImpactHooks{})
	if err != nil || got != nil || len(qEmpty.Queries) != 0 || stats.ResolvedFactIDs != 0 {
		t.Fatalf("empty filter = (%v, %+v, %v)", got, stats, err)
	}

	// Build a route-driven fake that answers scope resolution, core/file/suppression/guard branches.
	var sawStaticBranch bool
	makeRouter := func(guardRows [][]any, suppRows [][]any, coreRows [][]any) fake.Route {
		return func(query string, _ []any) (*fake.Rows, bool) {
			if query == factimpact.ScopeResolutionSQL {
				return &fake.Rows{Data: [][]any{{"scope-r1", "gen-r1"}}}, true
			}
			if strings.Contains(query, "image://derived/%") {
				sawStaticBranch = true
			}
			for _, b := range append(slices.Clone(factimpact.Branches()), factimpact.ProtectedStaticBranches()...) {
				sqlText := b.SQL
				if b.Name == factimpact.BranchForeignKeyGuard {
					if query == sqlText || query == factimpact.AssetOwnedGuardSQL(b) {
						return &fake.Rows{Data: guardRows}, true
					}
					continue
				}
				if query != sqlText {
					continue
				}
				if b.ReturnsSuppressions {
					return &fake.Rows{Data: suppRows}, true
				}
				if b.Name == "vulnerability_cve_id" {
					return &fake.Rows{Data: coreRows}, true
				}
				return &fake.Rows{}, true
			}
			return &fake.Rows{}, true
		}
	}

	// Primary happy path with FileFold + LSN cloning/ReplaceFrom + suppression truncation + guard kinds + dedup + byte order.
	fold := &fakeFileFold{}
	qPrimary := &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{{sql.NullString{String: "0/555", Valid: true}}}}}}
	qStandby := &fake.ExecQueryer{
		Routes: []fake.Route{
			makeRouter(
				[][]any{{"f-file-b", factload.FactKindFile}, {"f-file-a", factload.FactKindFile}, {"f-file-a", factload.FactKindFile}},
				[][]any{{"sup-2", chain.VulnerabilitySuppressionFactKind}, {"sup-1", chain.VulnerabilitySuppressionFactKind}},
				[][]any{{"core-b", "vulnerability.cve"}, {"core-a", "vulnerability.cve"}, {"core-a", "vulnerability.cve"}},
			),
		},
	}
	lsn := &fakeLSNReader{queryer: qStandby}
	var recordedStats *contractsupply.SupplyChainImpactActiveEvidenceLoadStats
	var gotCoreIDs, gotFileIDs, gotSuppIDs []string
	hooks := SupplyChainImpactHooks{
		MaxSuppressionRows: 1,
		LoadPayloadPages: func(_ context.Context, _ db.Queryer, ids []SupplyChainImpactResolvedID, _ *contractsupply.SupplyChainImpactActiveEvidenceLoadStats, _ int64) ([]facts.Envelope, error) {
			out := make([]facts.Envelope, 0, len(ids))
			for _, id := range ids {
				if strings.HasPrefix(id.ID, "sup-") {
					gotSuppIDs = append(gotSuppIDs, id.ID)
				} else {
					gotCoreIDs = append(gotCoreIDs, id.ID)
				}
				out = append(out, facts.Envelope{FactID: id.ID})
			}
			return out, nil
		},
		FoldFilePages: func(_ context.Context, _ db.Queryer, ids []string, target contractsupply.FileFoldSnapshot, _ *contractsupply.SupplyChainImpactActiveEvidenceLoadStats) error {
			gotFileIDs = slices.Clone(ids)
			target.(*fakeFileFold).ids = slices.Clone(ids)
			return nil
		},
		LoadIdentityStream: func(_ context.Context, _ db.Queryer, _ contractsupply.SupplyChainImpactFactFilter, _ *contractsupply.SupplyChainImpactActiveEvidenceLoadStats) ([]facts.Envelope, error) {
			return []facts.Envelope{{FactID: "ident-1"}}, nil
		},
		RecordLoad: func(_ context.Context, _ contractsupply.SupplyChainImpactFactFilter, s contractsupply.SupplyChainImpactActiveEvidenceLoadStats) {
			cp := s
			recordedStats = &cp
		},
	}

	got, stats, err = ListActiveSupplyChainImpactFactsWithStats(
		context.Background(),
		Env{DB: qPrimary, LSN: lsn},
		contractsupply.SupplyChainImpactFactFilter{
			CVEIDs:            []string{"CVE-1"},
			RepositoryIDs:     []string{"repo-1"},
			FileRepositoryIDs: []string{"repo-1"},
			FileFold:          fold,
		},
		hooks,
	)
	if err != nil {
		t.Fatalf("happy path error = %v", err)
	}
	if !slices.Equal(gotCoreIDs, []string{"core-a", "core-b"}) {
		t.Fatalf("gotCoreIDs = %v, want [core-a core-b]", gotCoreIDs)
	}
	if !slices.Equal(gotFileIDs, []string{"f-file-a", "f-file-b"}) {
		t.Fatalf("gotFileIDs = %v, want [f-file-a f-file-b]", gotFileIDs)
	}
	if !slices.Equal(gotSuppIDs, []string{"sup-1"}) || !stats.SuppressionTruncated {
		t.Fatalf("suppressions = (%v, truncated=%v), want ([sup-1], true)", gotSuppIDs, stats.SuppressionTruncated)
	}
	if stats.GuardRows != 3 || !slices.Equal(stats.GuardKinds, []string{factload.FactKindFile}) {
		t.Fatalf("guard stats = (%d, %v)", stats.GuardRows, stats.GuardKinds)
	}
	if stats.ResolvedFactIDs != 5 || len(got) != 4 || recordedStats == nil {
		t.Fatalf("resolved=%d len(got)=%d recorded=%v", stats.ResolvedFactIDs, len(got), recordedStats)
	}
	if fold.cloned != 1 || fold.replacedFrom != 1 || !slices.Equal(fold.ids, []string{"f-file-a", "f-file-b"}) {
		t.Fatalf("fold state = %+v", fold)
	}

	// StaticSnapshot + AssetOwnedOnly skips fleet consumer branches and uses static branches.
	qStatic := &fake.ExecQueryer{Routes: []fake.Route{makeRouter(nil, nil, [][]any{{"core-1", "vulnerability.cve"}})}}
	directFold := &fakeFileFold{}
	_, _, err = ListActiveSupplyChainImpactFactsWithStats(
		context.Background(),
		Env{DB: qStatic, StaticSnapshot: true},
		contractsupply.SupplyChainImpactFactFilter{
			CVEIDs:         []string{"CVE-1"},
			AssetOwnedOnly: true,
			FileFold:       directFold,
		},
		SupplyChainImpactHooks{
			LoadPayloadPages:   hooks.LoadPayloadPages,
			FoldFilePages:      hooks.FoldFilePages,
			LoadIdentityStream: hooks.LoadIdentityStream,
		},
	)
	if err != nil || !sawStaticBranch || directFold.cloned != 0 || directFold.replacedFrom != 0 {
		t.Fatalf("static/assetOwned: err=%v sawStatic=%v fold=%+v", err, sawStaticBranch, directFold)
	}

	// Fail-closed validation errors on bad branch kinds, identity kind, unmapped kind, scope resolution, and hook failures.
	noopHooks := SupplyChainImpactHooks{
		LoadPayloadPages: func(_ context.Context, _ db.Queryer, _ []SupplyChainImpactResolvedID, _ *contractsupply.SupplyChainImpactActiveEvidenceLoadStats, _ int64) ([]facts.Envelope, error) {
			return nil, nil
		},
		FoldFilePages: func(_ context.Context, _ db.Queryer, _ []string, _ contractsupply.FileFoldSnapshot, _ *contractsupply.SupplyChainImpactActiveEvidenceLoadStats) error {
			return nil
		},
		LoadIdentityStream: func(_ context.Context, _ db.Queryer, _ contractsupply.SupplyChainImpactFactFilter, _ *contractsupply.SupplyChainImpactActiveEvidenceLoadStats) ([]facts.Envelope, error) {
			return nil, nil
		},
	}
	for name, coreRows := range map[string][][]any{
		"suppression on core branch": {{"s-1", chain.VulnerabilitySuppressionFactKind}},
		"identity on branch":         {{"id-1", supplyChainImpactContainerImageIdentityFactKind}},
		"unmapped kind":              {{"u-1", "unknown.never_mapped_kind"}},
	} {
		fq := &fake.ExecQueryer{Routes: []fake.Route{makeRouter(nil, nil, coreRows)}}
		if _, _, err := ListActiveSupplyChainImpactFactsWithStats(context.Background(), Env{DB: fq}, contractsupply.SupplyChainImpactFactFilter{CVEIDs: []string{"CVE-1"}}, noopHooks); err == nil {
			t.Fatalf("%s: expected fail-closed error", name)
		}
	}

	// Scope resolution errors.
	for name, resp := range map[string]fake.Rows{
		"scope query err": {FailWith: errors.New("scope fail")},
		"scope scan err":  {Data: [][]any{{"only-one"}}},
		"scope rows err":  {Data: [][]any{{"s1", "g1"}}, IterErr: errors.New("scope iter")},
	} {
		fq := &fake.ExecQueryer{QueryResponses: []fake.Rows{resp}}
		if _, _, err := ListActiveSupplyChainImpactFactsWithStats(context.Background(), Env{DB: fq}, contractsupply.SupplyChainImpactFactFilter{RepositoryIDs: []string{"r1"}}, noopHooks); err == nil {
			t.Fatalf("%s: expected error", name)
		}
	}

	// Hook error propagation (core load, fold, identity, suppression load).
	boom := errors.New("hook boom")
	for name, h := range map[string]SupplyChainImpactHooks{
		"core payload err": {
			LoadPayloadPages: func(_ context.Context, _ db.Queryer, _ []SupplyChainImpactResolvedID, _ *contractsupply.SupplyChainImpactActiveEvidenceLoadStats, _ int64) ([]facts.Envelope, error) {
				return nil, boom
			},
			FoldFilePages:      noopHooks.FoldFilePages,
			LoadIdentityStream: noopHooks.LoadIdentityStream,
		},
		"fold err": {
			LoadPayloadPages: noopHooks.LoadPayloadPages,
			FoldFilePages: func(_ context.Context, _ db.Queryer, _ []string, _ contractsupply.FileFoldSnapshot, _ *contractsupply.SupplyChainImpactActiveEvidenceLoadStats) error {
				return boom
			},
			LoadIdentityStream: noopHooks.LoadIdentityStream,
		},
		"identity err": {
			LoadPayloadPages: noopHooks.LoadPayloadPages,
			FoldFilePages:    noopHooks.FoldFilePages,
			LoadIdentityStream: func(_ context.Context, _ db.Queryer, _ contractsupply.SupplyChainImpactFactFilter, _ *contractsupply.SupplyChainImpactActiveEvidenceLoadStats) ([]facts.Envelope, error) {
				return nil, boom
			},
		},
		"suppression payload err": {
			LoadPayloadPages: func() func(context.Context, db.Queryer, []SupplyChainImpactResolvedID, *contractsupply.SupplyChainImpactActiveEvidenceLoadStats, int64) ([]facts.Envelope, error) {
				calls := 0
				return func(_ context.Context, _ db.Queryer, _ []SupplyChainImpactResolvedID, _ *contractsupply.SupplyChainImpactActiveEvidenceLoadStats, _ int64) ([]facts.Envelope, error) {
					calls++
					if calls == 2 {
						return nil, boom
					}
					return nil, nil
				}
			}(),
			FoldFilePages:      noopHooks.FoldFilePages,
			LoadIdentityStream: noopHooks.LoadIdentityStream,
		},
	} {
		fq := &fake.ExecQueryer{Routes: []fake.Route{makeRouter(nil, nil, nil)}}
		if _, _, err := ListActiveSupplyChainImpactFactsWithStats(context.Background(), Env{DB: fq}, contractsupply.SupplyChainImpactFactFilter{CVEIDs: []string{"CVE-1"}}, h); !errors.Is(err, boom) {
			t.Fatalf("%s: err = %v, want boom", name, err)
		}
	}
}
