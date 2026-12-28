// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	iacstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/iac"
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
			// 2. loadActiveIaCContentFiles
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
			// 3. loadActiveRepositoryMetadata (fact_records fact_kind = 'repository')
			{
				Data: [][]any{
					{"repository:r_control", "gitops-control", "org/gitops-control", "https://github.com/org/gitops-control.git"},
					{"repository:r_target", "cluster-addons", "org/cluster-addons", "https://github.com/org/cluster-addons.git"},
				},
			},
		},
	}

	store := postgres.NewIngestionStore(database)
	store.Now = func() time.Time { return now }

	if err := store.MaterializeIaCReachability(context.Background(), nil, nil); err != nil {
		t.Fatalf("MaterializeIaCReachability() error = %v", err)
	}

	if got, want := len(database.Queries), 3; got != want {
		t.Fatalf("query count = %d, want %d (active generations + content files + repo metadata)", got, want)
	}
	if !strings.Contains(database.Queries[2].Query, "fact_kind = 'repository'") {
		t.Fatalf("third query = %q, want fact_records repository metadata query", database.Queries[2].Query)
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
