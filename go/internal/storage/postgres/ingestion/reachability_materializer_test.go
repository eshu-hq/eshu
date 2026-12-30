// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	iacstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/iac"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
)

func TestIngestionStoreMaterializeIaCReachabilityResolvesCrossRepoArgoCDApplicationSet(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.May, 2, 10, 0, 0, 0, time.UTC)
	database := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			// 1. LoadActiveRepositoryGenerations
			{
				Data: [][]any{
					{"repository:r_control", "scope-control", "gen-control"},
					{"repository:r_target", "scope-target", "gen-target"},
				},
			},
			// 2. Pass 1: path-only discovery (listActiveIaCContentPathsSQL)
			{
				Data: [][]any{
					{"repository:r_control", "appsets/addons.yaml"},
					{"repository:r_target", "addons/prod/ingress/kustomization.yaml"},
					{"repository:r_target", "addons/staging/orphan/kustomization.yaml"},
				},
			},
			// 3. Pass 2: streaming content (listActiveIaCContentFilesSQL)
			{
				Data: [][]any{
					{
						"repository:r_control",
						"appsets/addons.yaml",
						`apiVersion: argoproj.io/v1alpha1
kind: ApplicationSet
metadata:
  name: cluster-addons
spec:
  generators:
    - git:
        repoURL: https://github.com/org/cluster-addons.git
        directories:
          - path: addons/prod/*
  template:
    spec:
      source:
        repoURL: https://github.com/org/cluster-addons.git
        path: '{{path}}'
`,
					},
					{
						"repository:r_target",
						"addons/prod/ingress/kustomization.yaml",
						"resources:\n  - deployment.yaml\n",
					},
					{
						"repository:r_target",
						"addons/staging/orphan/kustomization.yaml",
						"resources:\n  - deployment.yaml\n",
					},
				},
			},
			// 4. loadActiveRepositoryMetadata (fact_records fact_kind = 'repository')
			{
				Data: [][]any{
					{"repository:r_control", "gitops-control", "org/gitops-control", "https://github.com/org/gitops-control.git"},
					{"repository:r_target", "cluster-addons", "org/cluster-addons", "https://github.com/org/cluster-addons.git"},
				},
			},
		},
	}

	store := pgingestion.NewIngestionStore(database)
	store.Now = func() time.Time { return now }

	if err := store.MaterializeIaCReachability(context.Background(), nil, nil); err != nil {
		t.Fatalf("MaterializeIaCReachability() error = %v", err)
	}

	if got, want := len(database.Queries), 4; got != want {
		t.Fatalf("query count = %d, want %d (active generations + content paths + content files + repo metadata)", got, want)
	}
	if strings.Contains(database.Queries[1].Query, "content") && strings.Contains(database.Queries[1].Query, "relative_path, content") {
		t.Fatalf("second query = %q, want path-only discovery query without file bodies", database.Queries[1].Query)
	}
	if !strings.Contains(database.Queries[3].Query, "fact_kind = 'repository'") {
		t.Fatalf("fourth query = %q, want fact_records repository metadata query", database.Queries[3].Query)
	}

	type storedRow struct {
		repoID       string
		artifactPath string
		reachability string
		finding      string
		evidence     []string
	}
	byPath := map[string]storedRow{}
	for _, execCall := range database.Execs {
		if !strings.Contains(execCall.Query, "INSERT INTO iac_reachability_rows") {
			continue
		}
		const columnsPerRow = 13
		for i := 0; i < len(execCall.Args); i += columnsPerRow {
			var ev []string
			if raw, ok := execCall.Args[i+9].([]byte); ok {
				_ = json.Unmarshal(raw, &ev)
			}
			row := storedRow{
				repoID:       execCall.Args[i+2].(string),
				artifactPath: execCall.Args[i+4].(string),
				reachability: execCall.Args[i+6].(string),
				finding:      execCall.Args[i+7].(string),
				evidence:     ev,
			}
			byPath[row.repoID+":"+row.artifactPath] = row
		}
	}

	live, ok := byPath["repository:r_target:addons/prod/ingress"]
	if !ok {
		t.Fatalf("missing live overlay row in %#v", byPath)
	}
	if live.reachability != string(iacstore.IaCReachabilityUsed) || live.finding != string(iacstore.IaCFindingInUse) {
		t.Fatalf("live overlay = %+v, want used/in_use", live)
	}

	orphan, ok := byPath["repository:r_target:addons/staging/orphan"]
	if !ok {
		t.Fatalf("missing orphan overlay row in %#v", byPath)
	}
	if orphan.reachability != string(iacstore.IaCReachabilityUnused) || orphan.finding != string(iacstore.IaCFindingCandidateDead) {
		t.Fatalf("orphan overlay = %+v, want unused/candidate_dead_iac", orphan)
	}
}

func TestIngestionStoreMaterializeIaCReachabilitySkipsRepoMetadataForLocalCorpus(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.May, 2, 10, 0, 0, 0, time.UTC)
	database := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{
				Data: [][]any{
					{"repository:r_local", "scope-local", "gen-local"},
				},
			},
			{
				Data: [][]any{
					{"repository:r_local", "modules/vpc/main.tf"},
				},
			},
			{
				Data: [][]any{
					{"repository:r_local", "modules/vpc/main.tf", "resource \"null_resource\" \"vpc\" {}\n"},
				},
			},
		},
	}

	store := pgingestion.NewIngestionStore(database)
	store.Now = func() time.Time { return now }

	if err := store.MaterializeIaCReachability(context.Background(), nil, nil); err != nil {
		t.Fatalf("MaterializeIaCReachability() error = %v", err)
	}
	if got, want := len(database.Queries), 3; got != want {
		t.Fatalf("query count = %d, want %d (repo metadata query must be skipped for non-cross-repo corpora)", got, want)
	}
	for _, q := range database.Queries {
		if strings.Contains(q.Query, "fact_kind = 'repository'") && strings.Contains(q.Query, "repo_slug") {
			t.Fatalf("repo metadata query ran for local corpus: %q", q.Query)
		}
	}
}

func TestIngestionStoreMaterializeIaCReachabilityMaterializesAmbiguousRows(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.May, 2, 10, 0, 0, 0, time.UTC)
	database := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{
				Data: [][]any{
					{"repository:r_control", "scope-control", "gen-control"},
					{"repository:r_target", "scope-target", "gen-target"},
				},
			},
			{
				Data: [][]any{
					{"repository:r_control", "appsets/dynamic.yaml"},
					{"repository:r_target", "addons/prod/kustomization.yaml"},
				},
			},
			{
				Data: [][]any{
					{
						"repository:r_control",
						"appsets/dynamic.yaml",
						`apiVersion: argoproj.io/v1alpha1
kind: ApplicationSet
metadata:
  name: dynamic-addons
spec:
  generators:
    - clusters: {}
  template:
    spec:
      source:
        repoURL: https://github.com/org/cluster-addons.git
        path: 'addons/{{metadata.labels.env}}'
`,
					},
					{
						"repository:r_target",
						"addons/prod/kustomization.yaml",
						"resources:\n  - deployment.yaml\n",
					},
				},
			},
			{
				Data: [][]any{
					{"repository:r_control", "gitops-control", "org/gitops-control", "https://github.com/org/gitops-control.git"},
					{"repository:r_target", "cluster-addons", "org/cluster-addons", "https://github.com/org/cluster-addons.git"},
				},
			},
		},
	}

	store := pgingestion.NewIngestionStore(database)
	store.Now = func() time.Time { return now }

	if err := store.MaterializeIaCReachability(context.Background(), nil, nil); err != nil {
		t.Fatalf("MaterializeIaCReachability() error = %v", err)
	}

	foundAmbiguous := false
	for _, execCall := range database.Execs {
		if !strings.Contains(execCall.Query, "INSERT INTO iac_reachability_rows") {
			continue
		}
		const columnsPerRow = 13
		for i := 0; i < len(execCall.Args); i += columnsPerRow {
			if execCall.Args[i+2].(string) == "repository:r_target" &&
				execCall.Args[i+4].(string) == "addons/prod" &&
				execCall.Args[i+6].(string) == string(iacstore.IaCReachabilityAmbiguous) &&
				execCall.Args[i+7].(string) == string(iacstore.IaCFindingAmbiguousDynamic) {
				foundAmbiguous = true
			}
		}
	}
	if !foundAmbiguous {
		t.Fatalf("expected ambiguous_dynamic_reference row for repository:r_target:addons/prod")
	}
}

func TestIngestionStoreMaterializeIaCReachabilityWrapsRepoMetadataError(t *testing.T) {
	t.Parallel()

	sentinelErr := errors.New("repo metadata query failed")
	database := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{
				Data: [][]any{
					{"repository:r_control", "scope-control", "gen-control"},
				},
			},
			{
				Data: [][]any{
					{"repository:r_control", "appsets/addons.yaml"},
				},
			},
			{
				Data: [][]any{
					{
						"repository:r_control",
						"appsets/addons.yaml",
						`apiVersion: argoproj.io/v1alpha1
kind: ApplicationSet
metadata:
  name: addons
spec:
  generators:
    - clusters: {}
  template:
    spec:
      source:
        repoURL: https://github.com/org/cluster-addons.git
        path: 'addons/prod'
`,
					},
				},
			},
			{
				FailWith: sentinelErr,
			},
		},
	}

	store := pgingestion.NewIngestionStore(database)
	err := store.MaterializeIaCReachability(context.Background(), nil, nil)
	if !errors.Is(err, sentinelErr) {
		t.Fatalf("MaterializeIaCReachability() error = %v, want wrapped %v", err, sentinelErr)
	}
}
