// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package index

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/deltachain"
)

type assetDeltaChainFakeDB struct {
	queries []string
	// rowsByGen holds repository + dependency fact rows per generation.
	rowsByGen map[string][][]any
	// chainRows holds the deltachain.ChainQuery result rows.
	chainRows [][]any
	// targetRow holds the deltachain.TargetQuery row.
	targetRow []any
	// legacyBaseGenID is returned for loadDeltaBaseGenerationSQL.
	legacyBaseGenID string
	// prunedScopes are returned by deltachain.BasePrunedQuery.
	prunedScopes []string
}

func (f *assetDeltaChainFakeDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("unexpected exec")
}

func (f *assetDeltaChainFakeDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	f.queries = append(f.queries, query)
	switch query {
	case isActiveAssetScopeGenSQL:
		return &assetFakeRows{rows: [][]any{{true}}}, nil
	case loadAssetRepoFactsSQL:
		genID, _ := args[1].(string)
		return &assetFakeRows{rows: filterAssetRowsByKind(f.rowsByGen[genID], true)}, nil
	case loadAssetManifestDepsSQL:
		genID, _ := args[1].(string)
		return &assetFakeRows{rows: filterAssetRowsByKind(f.rowsByGen[genID], false)}, nil
	case loadDeltaBaseGenerationSQL:
		if f.legacyBaseGenID == "" {
			return &assetFakeRows{}, nil
		}
		return &assetFakeRows{rows: [][]any{{f.legacyBaseGenID}}}, nil
	case deltachain.TargetQuery:
		if len(f.targetRow) == 0 {
			return &assetFakeRows{}, nil
		}
		return &assetFakeRows{rows: [][]any{f.targetRow}}, nil
	case deltachain.ChainQuery:
		return &assetFakeRows{rows: f.chainRows}, nil
	case deltachain.BasePrunedQuery:
		out := make([][]any, 0, len(f.prunedScopes))
		for _, h := range f.prunedScopes {
			out = append(out, []any{h})
		}
		return &assetFakeRows{rows: out}, nil
	default:
		return nil, errors.New("unexpected query: " + query)
	}
}

func filterAssetRowsByKind(rows [][]any, repo bool) [][]any {
	var out [][]any
	for _, r := range rows {
		kind, _ := r[3].(string)
		isRepo := kind == "repository" || kind == "repositoryFact"
		if isRepo == repo {
			out = append(out, r)
		}
	}
	return out
}

type assetFakeRows struct {
	rows [][]any
	idx  int
}

func (r *assetFakeRows) Next() bool {
	if r.idx >= len(r.rows) {
		return false
	}
	r.idx++
	return true
}

func (r *assetFakeRows) Scan(dest ...any) error {
	row := r.rows[r.idx-1]
	for i := range dest {
		switch d := dest[i].(type) {
		case *string:
			*d, _ = row[i].(string)
		case *bool:
			*d, _ = row[i].(bool)
		case *int64:
			*d, _ = row[i].(int64)
		case *time.Time:
			*d, _ = row[i].(time.Time)
		case *[]byte:
			*d, _ = row[i].([]byte)
		default:
			return errors.New("unsupported scan dest")
		}
	}
	return nil
}

func (r *assetFakeRows) Err() error   { return nil }
func (r *assetFakeRows) Close() error { return nil }

func makeAssetFactRow(scopeID, genID, factID, kind, stableKey string, at time.Time, tombstone bool, payload map[string]any) []any {
	raw, _ := json.Marshal(payload)
	return []any{
		factID, scopeID, genID, kind, stableKey, "1.0.0", "git", int64(1),
		"high", "git", factID, "", "", at, tombstone, raw,
	}
}

// TestLoadEffectiveAssetManifestEnvelopesFoldsIncrementalDeltaChain proves
// M-4(a): for an incremental delta chain F -> D1 -> D2, a dependency upgraded
// in D1 and untouched in D2 is read at D1's version (not F's stale version),
// and a dependency deleted in D1 does not resurrect from F.
func TestLoadEffectiveAssetManifestEnvelopesFoldsIncrementalDeltaChain(t *testing.T) {
	t.Parallel()

	const (
		scopeID = "git://org/repo"
		repoID  = "repo-1"
	)
	t0 := time.Date(2026, time.May, 14, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Minute)
	t2 := t1.Add(time.Minute)

	fakeDB := &assetDeltaChainFakeDB{
		legacyBaseGenID: "gen-f",
		targetRow:       []any{true, "sha-d1", "sha-f", true, "active", "gen-d2"},
		chainRows: [][]any{
			{"gen-f", false, "superseded", "sha-f"},
			{"gen-d1", true, "superseded", "sha-d1"},
			{"gen-d2", true, "active", "sha-d2"},
		},
		rowsByGen: map[string][][]any{
			"gen-f": {
				makeAssetFactRow(scopeID, "gen-f", "f-repo", "repository", "repository:"+repoID, t0, false, map[string]any{
					"repo_id": repoID, "path": "/repo",
				}),
				makeAssetFactRow(scopeID, "gen-f", "f-lodash", "content_entity", "dep:lodash", t0, false, map[string]any{
					"repo_id": repoID, "relative_path": "package.json", "entity_type": "Variable",
					"entity_metadata": map[string]any{"config_kind": "dependency", "package_name": "lodash", "version": "4.17.20"},
				}),
				makeAssetFactRow(scopeID, "gen-f", "f-removed", "content_entity", "dep:removed-pkg", t0, false, map[string]any{
					"repo_id": repoID, "relative_path": "old/package.json", "entity_type": "Variable",
					"entity_metadata": map[string]any{"config_kind": "dependency", "package_name": "removed-pkg", "version": "1.0.0"},
				}),
				makeAssetFactRow(scopeID, "gen-f", "f-keep", "content_entity", "dep:keep-pkg", t0, false, map[string]any{
					"repo_id": repoID, "relative_path": "keep/package.json", "entity_type": "Variable",
					"entity_metadata": map[string]any{"config_kind": "dependency", "package_name": "keep-pkg", "version": "1.0.0"},
				}),
			},
			"gen-d1": {
				makeAssetFactRow(scopeID, "gen-d1", "d1-repo", "repository", "repository:"+repoID, t1, false, map[string]any{
					"repo_id":                      repoID,
					"path":                         "/repo",
					"delta_generation":             true,
					"delta_incremental":            true,
					"delta_relative_paths":         []any{"package.json"},
					"delta_deleted_relative_paths": []any{"old/package.json"},
				}),
				makeAssetFactRow(scopeID, "gen-d1", "d1-lodash", "content_entity", "dep:lodash", t1, false, map[string]any{
					"repo_id": repoID, "relative_path": "package.json", "entity_type": "Variable",
					"entity_metadata": map[string]any{"config_kind": "dependency", "package_name": "lodash", "version": "4.17.21"},
				}),
			},
			"gen-d2": {
				makeAssetFactRow(scopeID, "gen-d2", "d2-repo", "repository", "repository:"+repoID, t2, false, map[string]any{
					"repo_id":              repoID,
					"path":                 "/repo",
					"delta_generation":     true,
					"delta_incremental":    true,
					"delta_relative_paths": []any{"README.md"},
				}),
			},
		},
	}

	envs, refused, err := NewStore(fakeDB).LoadEffectiveAssetManifestEnvelopes(context.Background(), scopeID, "gen-d2")
	if err != nil || refused {
		t.Fatalf("LoadEffectiveAssetManifestEnvelopes(D2) = (refused=%v, err=%v), want loaded", refused, err)
	}
	versions := map[string]string{}
	for _, env := range envs {
		if env.FactKind != "content_entity" {
			continue
		}
		meta, _ := env.Payload["entity_metadata"].(map[string]any)
		pkg, _ := meta["package_name"].(string)
		ver, _ := meta["version"].(string)
		versions[pkg] = ver
	}
	if got := versions["lodash"]; got != "4.17.21" {
		t.Fatalf("lodash version = %q, want 4.17.21 from D1 (must not read F's stale 4.17.20)", got)
	}
	if _, resurrected := versions["removed-pkg"]; resurrected {
		t.Fatalf("removed-pkg resurrected from F despite deletion in D1: %v", versions)
	}
	if got := versions["keep-pkg"]; got != "1.0.0" {
		t.Fatalf("keep-pkg version = %q, want 1.0.0 from F", got)
	}
	// Verify pruned intermediate link D1 fails closed as refused.
	fakeDB.prunedScopes = []string{deltachain.RetentionHashID("scope", scopeID)}
	_, refused, err = NewStore(fakeDB).LoadEffectiveAssetManifestEnvelopes(context.Background(), scopeID, "gen-d2")
	if err != nil || !refused {
		t.Fatalf("LoadEffectiveAssetManifestEnvelopes(pruned D1) = (refused=%v, err=%v), want refused=true", refused, err)
	}
	if !strings.Contains(strings.Join(fakeDB.queries, "\n"), "WITH RECURSIVE") {
		t.Fatalf("expected incremental chain resolution query")
	}
}
