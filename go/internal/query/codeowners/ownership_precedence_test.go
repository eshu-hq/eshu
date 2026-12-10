// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codeowners

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// fakeCodeownersCorrelationStore is a test double for
// querycontract.ServiceCatalogCorrelationStore that returns a fixed slice of
// rows and records the filter the resolver passed.
type fakeCodeownersCorrelationStore struct {
	rows   []querycontract.ServiceCatalogCorrelationRow
	filter querycontract.ServiceCatalogCorrelationFilter
	err    error
}

func (f *fakeCodeownersCorrelationStore) ListServiceCatalogCorrelations(
	_ context.Context,
	filter querycontract.ServiceCatalogCorrelationFilter,
) ([]querycontract.ServiceCatalogCorrelationRow, error) {
	f.filter = filter
	if f.err != nil {
		return nil, f.err
	}
	return f.rows, nil
}

// recordingCodeownersLastMatchGraphReader is a GraphQuery test double that
// returns a fixed RunSingle row and records the last cypher/params it saw.
type recordingCodeownersLastMatchGraphReader struct {
	row        map[string]any
	err        error
	lastCypher string
	lastParams map[string]any
	called     bool
}

func (r *recordingCodeownersLastMatchGraphReader) Run(
	context.Context,
	string,
	map[string]any,
) ([]map[string]any, error) {
	return nil, nil
}

func (r *recordingCodeownersLastMatchGraphReader) RunSingle(
	_ context.Context,
	cypher string,
	params map[string]any,
) (map[string]any, error) {
	r.called = true
	r.lastCypher = cypher
	r.lastParams = params
	if r.err != nil {
		return nil, r.err
	}
	return r.row, nil
}

func TestResolveEffectiveRepositoryOwnerPrefersManifestOwner(t *testing.T) {
	t.Parallel()

	correlations := &fakeCodeownersCorrelationStore{
		rows: []querycontract.ServiceCatalogCorrelationRow{
			{RepositoryID: "repo-1", OwnerRef: "", Outcome: "exact"},
			{RepositoryID: "repo-1", OwnerRef: "team-manifest", Outcome: "exact"},
		},
	}
	graph := &recordingCodeownersLastMatchGraphReader{row: map[string]any{"owner_ref": "team-codeowners"}}

	got, defaultOwners, err := resolveEffectiveRepositoryOwner(context.Background(), graph, correlations, "repo-1")
	if err != nil {
		t.Fatalf("resolveEffectiveRepositoryOwner() error = %v, want nil", err)
	}
	if want := (EffectiveRepositoryOwner{OwnerRef: "team-manifest", Source: EffectiveOwnerSourceServiceCatalog}); got != want {
		t.Fatalf("resolveEffectiveRepositoryOwner() = %+v, want %+v", got, want)
	}
	if want := []string{"team-manifest"}; !reflect.DeepEqual(defaultOwners, want) {
		t.Fatalf("defaultOwners = %#v, want %#v", defaultOwners, want)
	}
	if graph.called {
		t.Fatal("graph.RunSingle was called; manifest owner should short-circuit the codeowners fallback")
	}
	if got, want := correlations.filter.RepositoryID, "repo-1"; got != want {
		t.Fatalf("filter.RepositoryID = %q, want %q", got, want)
	}
}

func TestResolveEffectiveRepositoryOwnerIgnoresAmbiguousOutcomeAndFallsBackToCodeowners(t *testing.T) {
	t.Parallel()

	correlations := &fakeCodeownersCorrelationStore{
		rows: []querycontract.ServiceCatalogCorrelationRow{
			// Non-empty owner_ref but an "ambiguous" outcome must not win: only
			// exact/derived outcomes count as a resolved manifest declaration.
			{RepositoryID: "repo-1", OwnerRef: "team-ambiguous", Outcome: "ambiguous"},
		},
	}
	graph := &recordingCodeownersLastMatchGraphReader{row: map[string]any{"owner_ref": "team-codeowners"}}

	got, defaultOwners, err := resolveEffectiveRepositoryOwner(context.Background(), graph, correlations, "repo-1")
	if err != nil {
		t.Fatalf("resolveEffectiveRepositoryOwner() error = %v, want nil", err)
	}
	if want := (EffectiveRepositoryOwner{OwnerRef: "team-codeowners", Source: EffectiveOwnerSourceCodeowners}); got != want {
		t.Fatalf("resolveEffectiveRepositoryOwner() = %+v, want %+v", got, want)
	}
	if want := []string{"team-codeowners"}; !reflect.DeepEqual(defaultOwners, want) {
		t.Fatalf("defaultOwners = %#v, want %#v", defaultOwners, want)
	}
	if !graph.called {
		t.Fatal("graph.RunSingle was not called; expected the codeowners last-match fallback to run")
	}
	if got, want := graph.lastParams["repo_id"], "repo-1"; got != want {
		t.Fatalf("graph params[repo_id] = %#v, want %#v", got, want)
	}
}

func TestResolveEffectiveRepositoryOwnerReturnsSortedCoOwnersFromCatchAll(t *testing.T) {
	t.Parallel()

	correlations := &fakeCodeownersCorrelationStore{}
	graph := &recordingCodeownersLastMatchGraphReader{
		row: map[string]any{
			"is_catch_all": int64(1),
			"order_index":  int64(0),
			"pattern":      "*",
			"owner_refs":   []any{"@acme/team-z", "@acme/team-a", "@acme/team-z", "  @acme/team-m  "},
		},
	}

	got, defaultOwners, err := resolveEffectiveRepositoryOwner(context.Background(), graph, correlations, "repo-1")
	if err != nil {
		t.Fatalf("resolveEffectiveRepositoryOwner() error = %v, want nil", err)
	}
	if want := (EffectiveRepositoryOwner{OwnerRef: "@acme/team-a", Source: EffectiveOwnerSourceCodeowners}); got != want {
		t.Fatalf("effective_owner = %+v, want %+v", got, want)
	}
	if want := []string{"@acme/team-a", "@acme/team-m", "@acme/team-z"}; !reflect.DeepEqual(defaultOwners, want) {
		t.Fatalf("defaultOwners = %#v, want %#v", defaultOwners, want)
	}
}

func TestResolveEffectiveRepositoryOwnerEmptyWhenNeitherSourceResolves(t *testing.T) {
	t.Parallel()

	correlations := &fakeCodeownersCorrelationStore{}
	graph := &recordingCodeownersLastMatchGraphReader{row: nil}

	got, defaultOwners, err := resolveEffectiveRepositoryOwner(context.Background(), graph, correlations, "repo-1")
	if err != nil {
		t.Fatalf("resolveEffectiveRepositoryOwner() error = %v, want nil", err)
	}
	if want := (EffectiveRepositoryOwner{}); got != want {
		t.Fatalf("resolveEffectiveRepositoryOwner() = %+v, want zero value %+v", got, want)
	}
	if len(defaultOwners) != 0 {
		t.Fatalf("defaultOwners = %#v, want empty", defaultOwners)
	}
}

func TestResolveEffectiveRepositoryOwnerPropagatesCorrelationStoreError(t *testing.T) {
	t.Parallel()

	correlations := &fakeCodeownersCorrelationStore{err: errors.New("boom")}
	graph := &recordingCodeownersLastMatchGraphReader{}

	_, _, err := resolveEffectiveRepositoryOwner(context.Background(), graph, correlations, "repo-1")
	if err == nil {
		t.Fatal("resolveEffectiveRepositoryOwner() error = nil, want non-nil on correlation store failure")
	}
}

func TestResolveEffectiveRepositoryOwnerPropagatesGraphError(t *testing.T) {
	t.Parallel()

	correlations := &fakeCodeownersCorrelationStore{}
	graph := &recordingCodeownersLastMatchGraphReader{err: errors.New("boom")}

	_, _, err := resolveEffectiveRepositoryOwner(context.Background(), graph, correlations, "repo-1")
	if err == nil {
		t.Fatal("resolveEffectiveRepositoryOwner() error = nil, want non-nil on graph read failure")
	}
}

func TestSummarizeRulesCatchAllPrecedenceAndCoOwners(t *testing.T) {
	t.Parallel()

	t.Run("star catch-all beats later path overrides", func(t *testing.T) {
		t.Parallel()
		summary := SummarizeRules([]OwnershipRow{
			{Pattern: "*", SourcePath: ".github/CODEOWNERS", OrderIndex: 0, OwnerRef: "@acme/default-team"},
			{Pattern: "/docs/", SourcePath: ".github/CODEOWNERS", OrderIndex: 1, OwnerRef: "@acme/docs-team"},
			{Pattern: "/infra/terraform/", SourcePath: ".github/CODEOWNERS", OrderIndex: 2, OwnerRef: "@acme/infra-team"},
		})
		if !summary.HasCodeowners {
			t.Fatal("HasCodeowners = false, want true")
		}
		if want := []string{"@acme/default-team"}; !reflect.DeepEqual(summary.DefaultCodeowners, want) {
			t.Fatalf("DefaultCodeowners = %#v, want %#v", summary.DefaultCodeowners, want)
		}
		if len(summary.FallbackOwners) != 0 {
			t.Fatalf("FallbackOwners = %#v, want empty when catch-all exists", summary.FallbackOwners)
		}
		if want := []string{"@acme/default-team"}; !reflect.DeepEqual(summary.EffectiveDefaultOwners(), want) {
			t.Fatalf("EffectiveDefaultOwners() = %#v, want %#v", summary.EffectiveDefaultOwners(), want)
		}
		wantOverrides := []PathOverrideRow{
			{Pattern: "/docs/", SourcePath: ".github/CODEOWNERS", OrderIndex: 1, Owners: []string{"@acme/docs-team"}},
			{Pattern: "/infra/terraform/", SourcePath: ".github/CODEOWNERS", OrderIndex: 2, Owners: []string{"@acme/infra-team"}},
		}
		if !reflect.DeepEqual(summary.PathOverrideOwners, wantOverrides) {
			t.Fatalf("PathOverrideOwners = %#v, want %#v", summary.PathOverrideOwners, wantOverrides)
		}
	})

	t.Run("slash-star catch-all beats later path overrides", func(t *testing.T) {
		t.Parallel()
		summary := SummarizeRules([]OwnershipRow{
			{Pattern: "/*", SourcePath: "CODEOWNERS", OrderIndex: 0, OwnerRef: "@acme/root-team"},
			{Pattern: "*.go", SourcePath: "CODEOWNERS", OrderIndex: 1, OwnerRef: "@acme/go-team"},
		})
		if want := []string{"@acme/root-team"}; !reflect.DeepEqual(summary.DefaultCodeowners, want) {
			t.Fatalf("DefaultCodeowners = %#v, want %#v", summary.DefaultCodeowners, want)
		}
		if got, want := len(summary.PathOverrideOwners), 1; got != want {
			t.Fatalf("len(PathOverrideOwners) = %d, want %d", got, want)
		}
	})

	t.Run("multiple co-owners on catch-all are sorted and deduplicated", func(t *testing.T) {
		t.Parallel()
		summary := SummarizeRules([]OwnershipRow{
			{Pattern: "*", SourcePath: ".github/CODEOWNERS", OrderIndex: 0, OwnerRef: "@acme/zebra"},
			{Pattern: "*", SourcePath: ".github/CODEOWNERS", OrderIndex: 0, OwnerRef: "@acme/alpha"},
			{Pattern: "*", SourcePath: ".github/CODEOWNERS", OrderIndex: 0, OwnerRef: "@acme/alpha"},
			{Pattern: "/api/", SourcePath: ".github/CODEOWNERS", OrderIndex: 1, OwnerRef: "@acme/api"},
		})
		if want := []string{"@acme/alpha", "@acme/zebra"}; !reflect.DeepEqual(summary.DefaultCodeowners, want) {
			t.Fatalf("DefaultCodeowners = %#v, want %#v", summary.DefaultCodeowners, want)
		}
	})

	t.Run("multiple catch-all lines last catch-all wins", func(t *testing.T) {
		t.Parallel()
		summary := SummarizeRules([]OwnershipRow{
			{Pattern: "*", SourcePath: ".github/CODEOWNERS", OrderIndex: 0, OwnerRef: "@acme/early-default"},
			{Pattern: "/docs/", SourcePath: ".github/CODEOWNERS", OrderIndex: 1, OwnerRef: "@acme/docs"},
			{Pattern: "/*", SourcePath: ".github/CODEOWNERS", OrderIndex: 2, OwnerRef: "@acme/late-b"},
			{Pattern: "/*", SourcePath: ".github/CODEOWNERS", OrderIndex: 2, OwnerRef: "@acme/late-a"},
			{Pattern: "/scripts/", SourcePath: ".github/CODEOWNERS", OrderIndex: 3, OwnerRef: "@acme/scripts"},
		})
		if want := []string{"@acme/late-a", "@acme/late-b"}; !reflect.DeepEqual(summary.DefaultCodeowners, want) {
			t.Fatalf("DefaultCodeowners = %#v, want %#v", summary.DefaultCodeowners, want)
		}
	})

	t.Run("only path-specific rules yields empty DefaultCodeowners and populates FallbackOwners", func(t *testing.T) {
		t.Parallel()
		summary := SummarizeRules([]OwnershipRow{
			{Pattern: "*.go", SourcePath: ".github/CODEOWNERS", OrderIndex: 0, OwnerRef: "@acme/go-team"},
			{Pattern: "/docs/", SourcePath: ".github/CODEOWNERS", OrderIndex: 1, OwnerRef: "@acme/docs-b"},
			{Pattern: "/docs/", SourcePath: ".github/CODEOWNERS", OrderIndex: 1, OwnerRef: "@acme/docs-a"},
		})
		if !summary.HasCodeowners {
			t.Fatal("HasCodeowners = false, want true")
		}
		if len(summary.DefaultCodeowners) != 0 {
			t.Fatalf("DefaultCodeowners = %#v, want empty when no catch-all rule exists", summary.DefaultCodeowners)
		}
		if want := []string{"@acme/docs-a", "@acme/docs-b"}; !reflect.DeepEqual(summary.FallbackOwners, want) {
			t.Fatalf("FallbackOwners = %#v, want %#v", summary.FallbackOwners, want)
		}
		if want := []string{"@acme/docs-a", "@acme/docs-b"}; !reflect.DeepEqual(summary.EffectiveDefaultOwners(), want) {
			t.Fatalf("EffectiveDefaultOwners() = %#v, want %#v", summary.EffectiveDefaultOwners(), want)
		}
		if got, want := len(summary.PathOverrideOwners), 2; got != want {
			t.Fatalf("len(PathOverrideOwners) = %d, want %d", got, want)
		}
	})

	t.Run("catch-all tie between star and slash-star at same order_index picks pattern ASC", func(t *testing.T) {
		t.Parallel()
		// ASCII '*' (0x2A) < '/*' (0x2F), matching LastMatchOwnerCypher's
		// ORDER BY is_catch_all DESC, order_index DESC, pattern ASC LIMIT 1.
		summary := SummarizeRules([]OwnershipRow{
			{Pattern: "/*", SourcePath: ".github/CODEOWNERS", OrderIndex: 2, OwnerRef: "@acme/slash-star"},
			{Pattern: "*", SourcePath: "CODEOWNERS", OrderIndex: 2, OwnerRef: "@acme/star-b"},
			{Pattern: "*", SourcePath: ".github/CODEOWNERS", OrderIndex: 2, OwnerRef: "@acme/star-a"},
		})
		if want := []string{"@acme/star-a", "@acme/star-b"}; !reflect.DeepEqual(summary.DefaultCodeowners, want) {
			t.Fatalf("DefaultCodeowners = %#v, want %#v", summary.DefaultCodeowners, want)
		}
	})

	t.Run("multi-source_path fallback tie merges co-owners matching LastMatchOwnerCypher", func(t *testing.T) {
		t.Parallel()
		summary := SummarizeRules([]OwnershipRow{
			{Pattern: "/api/", SourcePath: ".github/CODEOWNERS", OrderIndex: 1, OwnerRef: "@acme/api-a"},
			{Pattern: "/api/", SourcePath: "CODEOWNERS", OrderIndex: 1, OwnerRef: "@acme/api-b"},
			{Pattern: "/docs/", SourcePath: ".github/CODEOWNERS", OrderIndex: 1, OwnerRef: "@acme/docs"},
		})
		if len(summary.DefaultCodeowners) != 0 {
			t.Fatalf("DefaultCodeowners = %#v, want empty", summary.DefaultCodeowners)
		}
		if want := []string{"@acme/api-a", "@acme/api-b"}; !reflect.DeepEqual(summary.FallbackOwners, want) {
			t.Fatalf("FallbackOwners = %#v, want %#v", summary.FallbackOwners, want)
		}
		if got, want := len(summary.PathOverrideOwners), 3; got != want {
			t.Fatalf("len(PathOverrideOwners) = %d, want %d", got, want)
		}
	})

	t.Run("empty or whitespace pattern, source_path, or owner_ref rows are ignored", func(t *testing.T) {
		t.Parallel()
		summary := SummarizeRules([]OwnershipRow{
			{Pattern: "", SourcePath: ".github/CODEOWNERS", OrderIndex: 0, OwnerRef: "@acme/a"},
			{Pattern: "   ", SourcePath: ".github/CODEOWNERS", OrderIndex: 1, OwnerRef: "@acme/a"},
			{Pattern: "*", SourcePath: "", OrderIndex: 2, OwnerRef: "@acme/a"},
			{Pattern: "*", SourcePath: "  ", OrderIndex: 3, OwnerRef: "@acme/a"},
			{Pattern: "*", SourcePath: ".github/CODEOWNERS", OrderIndex: 4, OwnerRef: "   "},
		})
		if summary.HasCodeowners {
			t.Fatal("HasCodeowners = true, want false when all rows have empty pattern/source_path/owner_ref")
		}
		if len(summary.DefaultCodeowners) != 0 || len(summary.FallbackOwners) != 0 || len(summary.PathOverrideOwners) != 0 {
			t.Fatalf("unexpected non-empty summary for invalid rows: %+v", summary)
		}
	})

	t.Run("empty input yields zero non-nil summary", func(t *testing.T) {
		t.Parallel()
		summary := SummarizeRules(nil)
		if summary.HasCodeowners {
			t.Fatal("HasCodeowners = true, want false")
		}
		if summary.DefaultCodeowners == nil || len(summary.DefaultCodeowners) != 0 {
			t.Fatalf("DefaultCodeowners = %#v, want non-nil empty slice", summary.DefaultCodeowners)
		}
		if summary.PathOverrideOwners == nil || len(summary.PathOverrideOwners) != 0 {
			t.Fatalf("PathOverrideOwners = %#v, want non-nil empty slice", summary.PathOverrideOwners)
		}
	})
}
