// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package active

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/facts"
	crossplanestore "github.com/eshu-hq/eshu/go/internal/storage/postgres/crossplane"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/overlay"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func factRowFor(factID, scopeID, genID, factKind, stableKey string, observedAt time.Time, payloadJSON string) []any {
	return []any{
		factID, scopeID, genID, factKind, stableKey,
		"1.0.0", "git", int64(1), "high", "git",
		"src-" + factID, "https://example.com/" + factID, "rec-" + factID,
		observedAt, false, []byte(payloadJSON),
	}
}

func TestCodeCallSymbolDefinitionLoader(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	ts := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)

	if _, err := LoadActiveCodeCallSymbolDefinitionFacts(ctx, Env{}, []string{"sym"}, CodeCallSymbolLoadHooks{}); err == nil {
		t.Fatal("expected nil DB error")
	}
	if rows, err := LoadActiveCodeCallSymbolDefinitionFacts(ctx, Env{DB: &fake.ExecQueryer{}}, []string{"  "}, CodeCallSymbolLoadHooks{}); err != nil || rows != nil {
		t.Fatalf("empty keys = (%v, %v), want (nil, nil)", rows, err)
	}

	// Nil LoadLegs fails closed and triggers OnSplit/OnDone.
	var splitPkg, splitGo, splitOther int
	var doneErr error
	_, err := LoadActiveCodeCallSymbolDefinitionFacts(ctx, Env{DB: &fake.ExecQueryer{}}, []string{"package:lodash#get", "scip-go gomod example.com/m Foo", "other:sym"}, CodeCallSymbolLoadHooks{
		OnSplit: func(p, g, o int) { splitPkg, splitGo, splitOther = p, g, o },
		OnDone:  func(_ context.Context, e error) { doneErr = e },
	})
	if err == nil || doneErr == nil || splitPkg != 1 || splitGo != 1 || splitOther != 1 {
		t.Fatalf("nil LoadLegs = (err=%v, doneErr=%v, split=%d/%d/%d)", err, doneErr, splitPkg, splitGo, splitOther)
	}

	// Happy path + DeltaTargets error + LoadLegs error.
	q := &fake.ExecQueryer{QueryResponses: []fake.Rows{{}}}
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := telemetry.NewInstruments(mp.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	got, err := LoadActiveCodeCallSymbolDefinitionFacts(ctx, Env{DB: q, Instruments: inst}, []string{"other:sym"}, CodeCallSymbolLoadHooks{
		LoadLegs: func(_ context.Context, _ *overlay.Snapshot, _, _, _ []string, unanchoredBase, anchoredBase string, sink overlay.Telemetry) ([]facts.Envelope, []facts.Envelope, error) {
			if !strings.Contains(unanchoredBase, "$5") || !strings.Contains(anchoredBase, "$6") || sink.Counter == nil {
				t.Fatalf("unexpected derived bases or sink: %q / %q / %+v", unanchoredBase, anchoredBase, sink)
			}
			return []facts.Envelope{{FactID: "f1", ScopeID: "s1", ObservedAt: ts}}, nil, nil
		},
	})
	if err != nil || len(got) != 1 || got[0].FactID != "f1" {
		t.Fatalf("LoadActiveCodeCallSymbolDefinitionFacts = (%+v, %v)", got, err)
	}

	sentinel := errors.New("legs boom")
	if _, err := LoadActiveCodeCallSymbolDefinitionFacts(ctx, Env{DB: &fake.ExecQueryer{}}, []string{"other:sym"}, CodeCallSymbolLoadHooks{
		LoadLegs: func(context.Context, *overlay.Snapshot, []string, []string, []string, string, string, overlay.Telemetry) ([]facts.Envelope, []facts.Envelope, error) {
			return nil, nil, sentinel
		},
	}); !errors.Is(err, sentinel) {
		t.Fatalf("legs err = %v, want %v", err, sentinel)
	}
	if _, err := LoadActiveCodeCallSymbolDefinitionFacts(ctx, Env{DB: &fake.ExecQueryer{QueryResponses: []fake.Rows{{FailWith: sentinel}}}}, []string{"other:sym"}, CodeCallSymbolLoadHooks{
		LoadLegs: func(context.Context, *overlay.Snapshot, []string, []string, []string, string, string, overlay.Telemetry) ([]facts.Envelope, []facts.Envelope, error) {
			return []facts.Envelope{{FactID: "f1", ScopeID: "s1"}}, nil, nil
		},
	}); !errors.Is(err, sentinel) {
		t.Fatalf("targets err = %v, want %v", err, sentinel)
	}

	// Paging with producerScopeIDs + baseGenerationIDs and cursor advance.
	fullPage := makeFactRows("cc", "file", pgshared.ListFactsByKindPageSize, ts)
	tailPage := [][]any{factRow("cc-last", "file", ts.Add(time.Hour), `{}`)}
	qPage := &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: fullPage}, {Data: tailPage}}}
	paged, err := LoadActiveCodeCallSymbolDefinitionFactsPages(ctx, qPage, ListAnchoredActiveCodeCallSymbolDefinitionFactsQuery, []string{"k1"}, []string{"scope-p"}, []string{"base-g"})
	if err != nil || len(paged) != pgshared.ListFactsByKindPageSize+1 {
		t.Fatalf("paged = (%d, %v)", len(paged), err)
	}
	if len(qPage.Queries) != 2 || len(qPage.Queries[0].Args) != 6 || qPage.Queries[1].Args[2] != paged[pgshared.ListFactsByKindPageSize-1].FactID {
		t.Fatalf("paging args = %+v", qPage.Queries)
	}

	// Query/scan/iter errors on paging.
	for _, r := range []fake.Rows{
		{FailWith: sentinel},
		{Data: [][]any{{"bad"}}},
		{Data: [][]any{factRow("f1", "file", ts, `{}`)}, IterErr: sentinel},
	} {
		if _, err := LoadActiveCodeCallSymbolDefinitionFactsPages(ctx, &fake.ExecQueryer{QueryResponses: []fake.Rows{r}}, ListActiveCodeCallSymbolDefinitionFactsQuery, []string{"k"}, nil, nil); err == nil {
			t.Fatal("expected paging error")
		}
	}

	// AppendUniqueFactEnvelopes dedupes and handles empty loaded.
	if res := AppendUniqueFactEnvelopes(nil, []facts.Envelope{{FactID: "a"}}); len(res) != 1 {
		t.Fatalf("empty loaded = %+v", res)
	}
	deduped := AppendUniqueFactEnvelopes([]facts.Envelope{{FactID: "a"}}, []facts.Envelope{{FactID: "a"}, {FactID: "b"}})
	if len(deduped) != 2 || deduped[1].FactID != "b" {
		t.Fatalf("deduped = %+v", deduped)
	}
}

func TestCrossplaneActiveLoaders(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	ts := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)

	if _, err := ListActiveCrossplaneXRDFacts(ctx, Env{}); err == nil {
		t.Fatal("expected nil DB error for XRD")
	}
	if _, err := ListActiveCrossplaneSatisfiedByFacts(ctx, Env{}, "s1", nil); err == nil {
		t.Fatal("expected nil DB error for SatisfiedBy")
	}
	if _, err := CrossplaneRedriveDeltaBaseGenerations(ctx, Env{}); err == nil {
		t.Fatal("expected nil DB error for redrive gens")
	}
	if _, err := ListCrossplaneRedriveDeltaBaseTargetScopes(ctx, Env{}, crossplanestore.CrossplaneRedriveTargetPage{}, []string{"b1"}); err == nil {
		t.Fatal("expected nil DB error for redrive target scopes")
	}
	if scopes, err := ListCrossplaneRedriveDeltaBaseTargetScopes(ctx, Env{DB: &fake.ExecQueryer{}}, crossplanestore.CrossplaneRedriveTargetPage{}, nil); err != nil || scopes != nil {
		t.Fatalf("empty baseGenerations = (%v, %v)", scopes, err)
	}

	// XRD happy path with delta base found.
	qXRD := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{factRowFor("xrd-d", "s1", "d1", "content_entity", "k-d", ts.Add(time.Second), `{"relative_path":"d.yaml"}`)}},
			{Data: [][]any{{"s1", "d1", "c1", "", `["b1"]`, false}}},
			{Data: [][]any{factRowFor("xrd-b", "s1", "b1", "content_entity", "k-b", ts, `{"relative_path":"b.yaml"}`)}},
			{Data: [][]any{{"s1", "b1", "active"}}},
			{Data: [][]any{factRowFor("repo-d", "s1", "d1", "repository", "repo:s1", ts, `{"delta_generation":true,"repo_path":"/r","delta_relative_paths":["d.yaml"]}`)}},
		},
	}
	xrds, err := ListActiveCrossplaneXRDFacts(ctx, Env{DB: qXRD})
	if err != nil || len(xrds) != 2 || xrds[0].FactID != "xrd-b" {
		t.Fatalf("ListActiveCrossplaneXRDFacts = (%+v, %v)", xrds, err)
	}

	// SatisfiedBy combines claims + compositions + XRDs sharing one targets query.
	qSat := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{factRowFor("claim-1", "s1", "g1", "content_entity", "kc", ts, `{}`)}},
			{}, // shared delta targets lookup (empty)
			{Data: [][]any{factRowFor("xrd-1", "s2", "g2", "content_entity", "kx", ts, `{}`)}},
		},
	}
	sat, err := ListActiveCrossplaneSatisfiedByFacts(ctx, Env{DB: qSat}, "s1", func(_ context.Context, _ *overlay.Snapshot, scopeID string) ([]facts.Envelope, error) {
		return []facts.Envelope{{FactID: "comp-1", ScopeID: scopeID}}, nil
	})
	if err != nil || len(sat) != 3 || sat[0].FactID != "claim-1" || sat[1].FactID != "comp-1" || sat[2].FactID != "xrd-1" {
		t.Fatalf("ListActiveCrossplaneSatisfiedByFacts = (%+v, %v)", sat, err)
	}
	if len(qSat.Queries) != 3 {
		t.Fatalf("expected 3 queries (claim, targets, xrd), got %d", len(qSat.Queries))
	}

	// Claim refusal fails before XRD leg runs.
	qRefuse := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{factRowFor("claim-d", "s1", "d1", "content_entity", "kc", ts, `{}`)}},
			{Data: [][]any{{"s1", "d1", "c1", "", `["b1"]`, false}}},
			{}, // base scan
			{}, // legacy base lookup -> missing -> CrossplaneDeltaBaseRefusedError
		},
	}
	_, err = ListActiveCrossplaneSatisfiedByFacts(ctx, Env{DB: qRefuse}, "s1", nil)
	var cRef *overlay.CrossplaneDeltaBaseRefusedError
	if !errors.As(err, &cRef) || cRef.Read != CrossplaneSatisfiedByReadClaim {
		t.Fatalf("claim refusal err = %v, want CrossplaneDeltaBaseRefusedError(claim)", err)
	}

	// Redrive base generations + target scopes.
	qRedrive := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{{"s1", "d1", "c1", "", `["b2","b1"]`, false}}},
			{Data: [][]any{{"s1", "d1"}}},
		},
	}
	gens, err := CrossplaneRedriveDeltaBaseGenerations(ctx, Env{DB: qRedrive})
	if err != nil || len(gens) != 2 || gens[0] != "b1" {
		t.Fatalf("CrossplaneRedriveDeltaBaseGenerations = (%v, %v)", gens, err)
	}
	targetScopes, err := ListCrossplaneRedriveDeltaBaseTargetScopes(ctx, Env{DB: qRedrive}, crossplanestore.CrossplaneRedriveTargetPage{Limit: 10}, gens)
	if err != nil || len(targetScopes) != 1 || targetScopes[0].ScopeID != "s1" {
		t.Fatalf("ListCrossplaneRedriveDeltaBaseTargetScopes = (%+v, %v)", targetScopes, err)
	}

	// Multi-page Crossplane paging + error paths.
	fullPage := makeFactRows("xp", "content_entity", pgshared.ListFactsByKindPageSize, ts)
	qPage := &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: fullPage}, {Data: [][]any{factRow("xp-last", "content_entity", ts.Add(time.Hour), `{}`)}}}}
	paged, err := ListCrossplaneFactPages(ctx, qPage, "test", ListActiveCrossplaneXRDFactsQuery, nil, nil)
	if err != nil || len(paged) != pgshared.ListFactsByKindPageSize+1 {
		t.Fatalf("ListCrossplaneFactPages = (%d, %v)", len(paged), err)
	}
	sentinel := errors.New("xp fail")
	for _, r := range []fake.Rows{
		{FailWith: sentinel},
		{Data: [][]any{{"bad"}}},
		{Data: [][]any{factRow("f1", "content_entity", ts, `{}`)}, IterErr: sentinel},
	} {
		if _, err := ListCrossplaneFactPages(ctx, &fake.ExecQueryer{QueryResponses: []fake.Rows{r}}, "test", ListActiveCrossplaneXRDFactsQuery, nil, nil); err == nil {
			t.Fatal("expected Crossplane paging error")
		}
	}
}

func TestJVMReachabilityAndPackageManifestDependencyLoaders(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	ts := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	sentinel := errors.New("boom")

	// JVM reachability: nil DB, empty filter, static snapshot + delta overlay, multi-page + errors.
	if _, err := ListActiveJVMReachabilityFacts(ctx, Env{}, contractsupply.JVMReachabilityFactFilter{RepositoryIDs: []string{"r1"}, APIPackages: []string{"org.a"}}); err == nil {
		t.Fatal("expected nil DB error for JVM")
	}
	if rows, err := ListActiveJVMReachabilityFacts(ctx, Env{DB: &fake.ExecQueryer{}}, contractsupply.JVMReachabilityFactFilter{RepositoryIDs: []string{"  "}, APIPackages: []string{"org.a"}}); err != nil || rows != nil {
		t.Fatalf("empty JVM filter = (%v, %v)", rows, err)
	}
	qJVM := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{factRowFor("jvm-d", "s1", "d1", "file", "k-d", ts.Add(time.Second), `{"relative_path":"D.java"}`)}},
			{Data: [][]any{{"s1", "d1", "c1", "", `["b1"]`, false}}},
			{Data: [][]any{factRowFor("jvm-b", "s1", "b1", "file", "k-b", ts, `{"relative_path":"B.java"}`)}},
			{Data: [][]any{{"s1", "b1", "active"}}},
			{Data: [][]any{factRowFor("repo-d", "s1", "d1", "repository", "repo:s1", ts, `{"delta_generation":true,"repo_path":"/r","delta_relative_paths":["D.java"]}`)}},
		},
	}
	jvmRows, err := ListActiveJVMReachabilityFacts(ctx, Env{DB: qJVM, StaticSnapshot: true}, contractsupply.JVMReachabilityFactFilter{
		RepositoryIDs: []string{"r1"},
		APIPackages:   []string{"org.apache"},
	})
	if err != nil || len(jvmRows) != 2 || jvmRows[0].FactID != "jvm-b" {
		t.Fatalf("ListActiveJVMReachabilityFacts = (%+v, %v)", jvmRows, err)
	}
	if !strings.Contains(qJVM.Queries[0].Query, "image://derived/%") {
		t.Fatalf("expected StaticSnapshot rewrite on JVM query")
	}
	if _, err := ListActiveJVMReachabilityFacts(ctx, Env{DB: &fake.ExecQueryer{QueryResponses: []fake.Rows{
		{}, {FailWith: sentinel},
	}}}, contractsupply.JVMReachabilityFactFilter{RepositoryIDs: []string{"r1"}, APIPackages: []string{"org.a"}}); !errors.Is(err, sentinel) {
		t.Fatalf("JVM targets err = %v, want %v", err, sentinel)
	}

	// Package manifest dependency: query selector, nil DB, empty selectors, refuse=false vs refuse=true + probe error.
	mgrs, qText := ActivePackageManifestDependencyQuery([]string{"npm"})
	if len(mgrs) == 0 || qText != overlay.ListActivePackageManifestDependencyFactsQuery {
		t.Fatalf("npm query = (%v, plain?=%v)", mgrs, qText == overlay.ListActivePackageManifestDependencyFactsQuery)
	}
	mgrsMvn, qMvn := ActivePackageManifestDependencyQuery([]string{"maven"})
	if len(mgrsMvn) < 2 || qMvn != overlay.ListActivePackageManifestDependencyFactsWithSBTQuery {
		t.Fatalf("maven query = (%v, sbt?=%v)", mgrsMvn, qMvn == overlay.ListActivePackageManifestDependencyFactsWithSBTQuery)
	}
	if _, err := ListActivePackageManifestDependencyFacts(ctx, Env{}, []string{"npm"}, []string{"pkg"}); err == nil {
		t.Fatal("expected nil DB error for manifest deps")
	}
	if _, _, err := ListActivePackageManifestDependencyFactsWithRefusals(ctx, Env{}, []string{"npm"}, []string{"pkg"}); err == nil {
		t.Fatal("expected nil DB error for manifest deps with refusals")
	}
	if rows, err := ListActivePackageManifestDependencyFacts(ctx, Env{DB: &fake.ExecQueryer{}}, nil, []string{"pkg"}); err != nil || rows != nil {
		t.Fatalf("empty ecosystems = (%v, %v)", rows, err)
	}
	if rows, refused, err := ListActivePackageManifestDependencyFactsWithRefusals(ctx, Env{DB: &fake.ExecQueryer{}}, []string{"npm"}, nil); err != nil || refused || rows != nil {
		t.Fatalf("empty packageNames = (%v, %v, %v)", rows, refused, err)
	}

	// Default read falls back to delta-only on missing base; refusing read fails with ManifestDeltaBaseRefusedError and refused=true.
	makeRefusalDB := func() *fake.ExecQueryer {
		return &fake.ExecQueryer{
			QueryResponses: []fake.Rows{
				{Data: [][]any{factRowFor("dep-d", "s1", "d1", "content_entity", "k-d", ts, `{}`)}},
				{Data: [][]any{{"s1", "d1", "c1", "", `["b1"]`, false}}},
				{}, // base scan
				{}, // legacy base lookup -> missing
			},
		}
	}
	gotFallback, err := ListActivePackageManifestDependencyFacts(ctx, Env{DB: makeRefusalDB(), StaticSnapshot: true}, []string{"npm"}, []string{"lodash"})
	if err != nil || len(gotFallback) != 1 || gotFallback[0].FactID != "dep-d" {
		t.Fatalf("default fallback = (%+v, %v)", gotFallback, err)
	}
	gotRef, refused, err := ListActivePackageManifestDependencyFactsWithRefusals(ctx, Env{DB: makeRefusalDB()}, []string{"npm"}, []string{"lodash"})
	var mRef *overlay.ManifestDeltaBaseRefusedError
	if !refused || gotRef != nil || !errors.As(err, &mRef) {
		t.Fatalf("refusing read = (%v, %v, %v), want refused=true + ManifestDeltaBaseRefusedError", gotRef, refused, err)
	}

	// Probe failure returns refused=false and retryable wrapped error.
	probeCause := errors.New("probe down")
	qProbe := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{factRowFor("dep-d", "s1", "d1", "content_entity", "k-d", ts, `{}`)}},
			{Data: [][]any{{"s1", "d1", "c1", "", `["b1"]`, false}}},
			{},
			{Data: [][]any{{"s1", "b1", "superseded"}}},
			{FailWith: probeCause},
		},
	}
	_, refused, err = ListActivePackageManifestDependencyFactsWithRefusals(ctx, Env{DB: qProbe}, []string{"maven"}, []string{"g:a"})
	if refused || !errors.Is(err, probeCause) {
		t.Fatalf("probe err = (refused=%v, err=%v), want (false, %v)", refused, err, probeCause)
	}

	// Invalid query shape fails closed before snapshot.
	if _, _, err := ListManifestDependencyFactsWithQuery(ctx, Env{DB: &fake.ExecQueryer{}}, ts, []string{"npm"}, "SELECT 1", []string{"p"}, false); err == nil {
		t.Fatal("expected invalid query shape error")
	}
}

func TestListCrossplaneFactsPageErrorWrapping(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	sentinel := errors.New("page boom")

	// Query error stays wrapped for errors.Is classification.
	qQuery := &fake.ExecQueryer{QueryResponses: []fake.Rows{{FailWith: sentinel}}}
	if _, err := listCrossplaneFactsPage(ctx, qQuery, "crossplane xrd page", "SELECT 1", nil, nil, "", nil); !errors.Is(err, sentinel) {
		t.Fatalf("query err = %v, want wrapped %v", err, sentinel)
	}

	// Scan error (invalid payload JSON) stays wrapped.
	qScan := &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{
		factRowFor("x1", "s1", "g1", "file", "k1", time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC), `{invalid-json`),
	}}}}
	if _, err := listCrossplaneFactsPage(ctx, qScan, "crossplane xrd page", "SELECT 1", nil, nil, "", nil); err == nil {
		t.Fatal("scan err = nil, want wrapped scan failure")
	} else if !strings.Contains(err.Error(), "crossplane xrd page") || errors.Unwrap(err) == nil {
		t.Fatalf("scan err = %v, want labelled wrap with cause", err)
	}

	// Iteration error stays wrapped.
	qIter := &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{
		factRowFor("x1", "s1", "g1", "file", "k1", time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC), `{}`),
	}, IterErr: sentinel}}}
	if _, err := listCrossplaneFactsPage(ctx, qIter, "crossplane xrd page", "SELECT 1", nil, nil, "", nil); !errors.Is(err, sentinel) {
		t.Fatalf("iter err = %v, want wrapped %v", err, sentinel)
	}
}

func TestListActiveCodeCallSymbolDefinitionFactsPageErrorWrapping(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	sentinel := errors.New("page boom")

	qQuery := &fake.ExecQueryer{QueryResponses: []fake.Rows{{FailWith: sentinel}}}
	if _, err := listActiveCodeCallSymbolDefinitionFactsPage(ctx, qQuery, "SELECT 1", []string{"k"}, nil, nil, nil, ""); !errors.Is(err, sentinel) {
		t.Fatalf("query err = %v, want wrapped %v", err, sentinel)
	}

	qScan := &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{
		factRowFor("x1", "s1", "g1", "file", "k1", time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC), `{invalid-json`),
	}}}}
	if _, err := listActiveCodeCallSymbolDefinitionFactsPage(ctx, qScan, "SELECT 1", []string{"k"}, nil, nil, nil, ""); err == nil || errors.Unwrap(err) == nil {
		t.Fatalf("scan err = %v, want labelled wrap with cause", err)
	}

	qIter := &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{
		factRowFor("x1", "s1", "g1", "file", "k1", time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC), `{}`),
	}, IterErr: sentinel}}}
	if _, err := listActiveCodeCallSymbolDefinitionFactsPage(ctx, qIter, "SELECT 1", []string{"k"}, nil, nil, nil, ""); !errors.Is(err, sentinel) {
		t.Fatalf("iter err = %v, want wrapped %v", err, sentinel)
	}

	// Empty loaded returns extra verbatim, duplicates included.
	dup := AppendUniqueFactEnvelopes(nil, []facts.Envelope{{FactID: "a"}, {FactID: "a"}})
	if len(dup) != 2 {
		t.Fatalf("empty-loaded append = %v, want extra verbatim (2 rows)", dup)
	}
}
