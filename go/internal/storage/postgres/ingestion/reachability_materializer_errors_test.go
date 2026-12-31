// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
)

var errIaCMaterializerSentinel = errors.New("iac materializer sentinel")

func iacMaterializerGenRows() fake.Rows {
	return fake.Rows{Data: [][]any{{"repository:r_local", "scope-local", "gen-local"}}}
}

func TestIaCMaterializeReachabilityWrapsPassOneError(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			iacMaterializerGenRows(),
			{FailWith: errIaCMaterializerSentinel},
		},
	}
	store := pgingestion.NewIngestionStore(database)

	err := store.MaterializeIaCReachability(context.Background(), nil, nil)
	if !errors.Is(err, errIaCMaterializerSentinel) {
		t.Fatalf("MaterializeIaCReachability() error = %v, want wrapped %v", err, errIaCMaterializerSentinel)
	}
	if !strings.Contains(err.Error(), "discover active IaC content paths") {
		t.Fatalf("MaterializeIaCReachability() error = %q, want pass 1 context", err)
	}
}

func TestIaCMaterializeReachabilityWrapsPassTwoError(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			iacMaterializerGenRows(),
			{Data: [][]any{{"repository:r_local", "modules/vpc/main.tf"}}},
			{FailWith: errIaCMaterializerSentinel},
		},
	}
	store := pgingestion.NewIngestionStore(database)

	err := store.MaterializeIaCReachability(context.Background(), nil, nil)
	if !errors.Is(err, errIaCMaterializerSentinel) {
		t.Fatalf("MaterializeIaCReachability() error = %v, want wrapped %v", err, errIaCMaterializerSentinel)
	}
	if !strings.Contains(err.Error(), "load active IaC content files") {
		t.Fatalf("MaterializeIaCReachability() error = %q, want pass 2 context", err)
	}
}

func TestIaCMaterializeReachabilityWrapsUpsertError(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.May, 2, 10, 0, 0, 0, time.UTC)
	database := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			iacMaterializerGenRows(),
			{Data: [][]any{{"repository:r_local", "modules/vpc/main.tf"}}},
			{Data: [][]any{{"repository:r_local", "modules/vpc/main.tf", "resource \"null_resource\" \"vpc\" {}\n"}}},
		},
		ExecErrors: []error{errIaCMaterializerSentinel},
	}
	store := pgingestion.NewIngestionStore(database)
	store.Now = func() time.Time { return now }

	err := store.MaterializeIaCReachability(context.Background(), nil, nil)
	if !errors.Is(err, errIaCMaterializerSentinel) {
		t.Fatalf("MaterializeIaCReachability() error = %v, want wrapped %v", err, errIaCMaterializerSentinel)
	}
	if !strings.Contains(err.Error(), "upsert IaC reachability rows") {
		t.Fatalf("MaterializeIaCReachability() error = %q, want upsert context", err)
	}
}

func TestIaCMaterializeReachabilityWrapsLoadGenerationsError(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{{FailWith: errIaCMaterializerSentinel}},
	}
	store := pgingestion.NewIngestionStore(database)

	err := store.MaterializeIaCReachability(context.Background(), nil, nil)
	if !errors.Is(err, errIaCMaterializerSentinel) {
		t.Fatalf("MaterializeIaCReachability() error = %v, want wrapped %v", err, errIaCMaterializerSentinel)
	}
	if !strings.Contains(err.Error(), "load active repository generations") {
		t.Fatalf("MaterializeIaCReachability() error = %q, want generation load context", err)
	}
}

// TestIaCMaterializeReachabilityWrapsAnalyzeError expires the context while
// repo metadata loads, so Finalize observes the deadline and its error must
// stay wrapped.
func TestIaCMaterializeReachabilityWrapsAnalyzeError(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{
				Data: [][]any{{"repository:r_control", "scope-control", "gen-control"}},
			},
			{
				Data: [][]any{{"repository:r_control", "appsets/addons.yaml"}},
			},
			{
				Data: [][]any{{
					"repository:r_control",
					"appsets/addons.yaml",
					"apiVersion: argoproj.io/v1alpha1\nkind: ApplicationSet\nmetadata:\n  name: addons\nspec:\n  generators:\n    - clusters: {}\n  template:\n    spec:\n      source:\n        repoURL: https://github.com/org/cluster-addons.git\n        path: 'addons/prod'\n",
				}},
			},
		},
		Routes: []fake.Route{
			func(query string, _ []any) (*fake.Rows, bool) {
				if !strings.Contains(query, "fact_kind = 'repository'") || !strings.Contains(query, "repo_slug") {
					return nil, false
				}
				time.Sleep(250 * time.Millisecond)
				return &fake.Rows{Data: [][]any{
					{"repository:r_control", "gitops-control", "org/gitops-control", "https://github.com/org/gitops-control.git"},
				}}, true
			},
		},
	}
	store := pgingestion.NewIngestionStore(database)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	err := store.MaterializeIaCReachability(ctx, nil, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("MaterializeIaCReachability() error = %v, want wrapped %v", err, context.DeadlineExceeded)
	}
	if !strings.Contains(err.Error(), "analyze IaC reachability") {
		t.Fatalf("MaterializeIaCReachability() error = %q, want analyze context", err)
	}
}

// TestIaCMaterializeReachabilityNoReposSkipsMetadata pins the
// needsRepoMetadata=false default: with zero relevant repositories, pass 2
// and the repo metadata query must not run at all.
func TestIaCMaterializeReachabilityNoReposSkipsMetadata(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			iacMaterializerGenRows(),
			{Data: [][]any{}},
		},
	}
	store := pgingestion.NewIngestionStore(database)

	if err := store.MaterializeIaCReachability(context.Background(), nil, nil); err != nil {
		t.Fatalf("MaterializeIaCReachability() error = %v, want nil", err)
	}
	if got, want := len(database.Queries), 2; got != want {
		t.Fatalf("query count = %d, want %d (generations + pass 1 only)", got, want)
	}
	if got := len(database.Execs); got != 0 {
		t.Fatalf("exec count = %d, want 0", got)
	}
}
