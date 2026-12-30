// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate_test

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	cyphercw "github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/writer"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/testkit"
	cyphertfstate "github.com/eshu-hq/eshu/go/internal/storage/cypher/tfstate"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend/canonicalwriter"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	coretfstate "github.com/eshu-hq/eshu/go/internal/tfstate"
)

type fakeBackendCanonicalQueryer struct {
	observedAt time.Time
	repoID     string
	scopeID    string
	genID      string
	localPath  string
	rawContext []byte
}

func (q fakeBackendCanonicalQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return &fakeBackendCanonicalRows{
		rows: [][]any{{
			q.repoID,
			q.scopeID,
			q.genID,
			q.observedAt,
			q.localPath,
			q.rawContext,
		}},
	}, nil
}

type fakeBackendCanonicalRows struct {
	rows  [][]any
	index int
}

func (r *fakeBackendCanonicalRows) Next() bool {
	return r.index < len(r.rows)
}

func (r *fakeBackendCanonicalRows) Scan(dest ...any) error {
	row := r.rows[r.index]
	r.index++
	for i := range dest {
		switch target := dest[i].(type) {
		case *string:
			*target = row[i].(string)
		case *time.Time:
			*target = row[i].(time.Time)
		case *[]byte:
			*target = row[i].([]byte)
		}
	}
	return nil
}

func (r *fakeBackendCanonicalRows) Err() error   { return nil }
func (r *fakeBackendCanonicalRows) Close() error { return nil }

type crossPackageOwnershipAdapter struct {
	resolver   *tfstatebackend.Resolver
	seenHashes []string
}

func (a *crossPackageOwnershipAdapter) ResolveOwningRepoID(
	ctx context.Context,
	backendKind string,
	locatorHash string,
) (string, canonical.TerraformStateOwnershipOutcome) {
	repoID, _, outcome := a.ResolveOwningBackend(ctx, backendKind, locatorHash)
	return repoID, outcome
}

func (a *crossPackageOwnershipAdapter) ResolveOwningBackend(
	ctx context.Context,
	backendKind string,
	locatorHash string,
) (string, string, canonical.TerraformStateOwnershipOutcome) {
	a.seenHashes = append(a.seenHashes, locatorHash)
	return canonicalwriter.ResolveBackendOwnershipOutcome(ctx, a.resolver, backendKind, locatorHash)
}

type noopConfigMatchResolver struct{}

func (noopConfigMatchResolver) CountConfigMatchCandidates(
	_ context.Context,
	queries []cyphertfstate.TerraformStateConfigMatchQuery,
) (map[string]int, error) {
	counts := make(map[string]int, len(queries))
	for _, query := range queries {
		counts[query.UID] = 1
	}
	return counts, nil
}

// TestRealTerraformStateParserSnapshotResolvesOwnershipAndWritesMatchesState
// proves end-to-end across scope.NewTerraformStateSnapshotScope ->
// canonical.BuildMaterialization -> ResolveTerraformStateOwnership ->
// PostgresTerraformBackendQuery -> MATCHES_STATE write that a satellite
// parser state snapshot, replayed from the committed testdata cassettes
// (captured from the production Terraform-state parser before it left
// core, #13256; payload locator_hash includes the VersionID separator),
// still matches backend_canonical.go's version-agnostic ScopeLocatorHash
// byte-for-byte.
func TestRealTerraformStateParserSnapshotResolvesOwnershipAndWritesMatchesState(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		versionID string
		cassette  string
	}{
		{name: "unversioned s3 state", versionID: "", cassette: "../testdata/tfstate_parser_matches_state_unversioned.json"},
		{name: "versioned s3 state", versionID: "ver-99", cassette: "../testdata/tfstate_parser_matches_state_versioned.json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			locator := "s3://prod-tfstate/app/terraform.tfstate"
			wantScopeHash := coretfstate.ScopeLocatorHash(coretfstate.BackendS3, locator)
			sc, err := scope.NewTerraformStateSnapshotScope("repo-app", "s3", locator, nil)
			if err != nil {
				t.Fatalf("NewTerraformStateSnapshotScope() error = %v", err)
			}
			observedAt := time.Date(2026, time.December, 6, 12, 0, 0, 0, time.UTC)
			gen, err := scope.NewTerraformStateSnapshotGeneration(sc.ScopeID, 3, "lin-real-1", observedAt)
			if err != nil {
				t.Fatalf("NewTerraformStateSnapshotGeneration() error = %v", err)
			}

			cassetteFacts := loadTfstateParserCassette(t, tc.cassette)

			mat, quarantined, err := canonical.BuildMaterialization(sc, gen, cassetteFacts)
			if err != nil {
				t.Fatalf("BuildMaterialization() error = %v", err)
			}
			if len(quarantined) != 0 {
				t.Fatalf("quarantined facts = %d, want 0", len(quarantined))
			}
			if len(mat.TerraformStateResources) != 1 {
				t.Fatalf("len(TerraformStateResources) = %d, want 1", len(mat.TerraformStateResources))
			}

			backendQuery := tfstate.PostgresTerraformBackendQuery{
				DB: fakeBackendCanonicalQueryer{
					repoID:     "repo-app",
					scopeID:    "git-repository-scope:repo-app",
					genID:      "gen-repo-app-1",
					observedAt: observedAt.Add(-time.Minute),
					rawContext: []byte(`{"terraform_backends":[{"backend_kind":"s3","bucket":"prod-tfstate","key":"app/terraform.tfstate","region":"us-east-1","bucket_is_literal":true,"key_is_literal":true,"region_is_literal":true}],"terraform_variables":[],"terraform_locals":[]}`),
				},
			}
			adapter := &crossPackageOwnershipAdapter{
				resolver: tfstatebackend.NewResolver(backendQuery),
			}
			exec := &testkit.RecordingExecutor{}
			writer := cyphercw.NewCanonicalNodeWriter(exec, 500, nil).
				WithTerraformStateOwnershipResolver(adapter).
				WithTerraformStateConfigMatchResolver(noopConfigMatchResolver{})

			if err := writer.Write(context.Background(), mat); err != nil {
				t.Fatalf("cyphercw.CanonicalNodeWriter.Write() error = %v", err)
			}

			if len(adapter.seenHashes) != 1 || adapter.seenHashes[0] != wantScopeHash {
				t.Fatalf("ResolveOwningRepoID saw locator hashes %v, want [%s]", adapter.seenHashes, wantScopeHash)
			}

			var sawMatchesState bool
			var sawOwningRepo bool
			for _, stmt := range exec.Calls {
				if strings.Contains(stmt.Cypher, "MATCHES_STATE") {
					sawMatchesState = true
					rows, _ := stmt.Parameters["rows"].([]map[string]any)
					for _, row := range rows {
						if row["owning_repo_id"] == "repo-app" && row["address"] == "aws_instance.web" {
							sawOwningRepo = true
						}
					}
				}
			}
			if !sawMatchesState || !sawOwningRepo {
				t.Fatalf("expected MATCHES_STATE edge for owning_repo_id=repo-app; sawMatchesState=%v sawOwningRepo=%v", sawMatchesState, sawOwningRepo)
			}
		})
	}
}

// loadTfstateParserCassette replays one committed parser-output cassette:
// the exact fact envelopes the production Terraform-state parser emitted
// for this test's state fixture, captured before the parser moved to the
// satellite collector (#13256).
func loadTfstateParserCassette(t *testing.T, path string) []facts.Envelope {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%q) error = %v", path, err)
	}
	var envelopes []facts.Envelope
	if err := json.Unmarshal(raw, &envelopes); err != nil {
		t.Fatalf("Unmarshal cassette %q error = %v", path, err)
	}
	if len(envelopes) == 0 {
		t.Fatalf("cassette %q contains no facts", path)
	}
	return envelopes
}
