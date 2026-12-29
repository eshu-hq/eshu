// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package membershipstore_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #7625 disposable PostgreSQL 18 proof of repository selection observations: the org partition read excludes other orgs, repository_ref scopes, and other collectors; over three cycles the stored rows equal repomembership.Evaluate's projection (a repeated state keeps state_since and adds a cycle, a changed state restarts both); a replayed or older batch changes nothing; explicit selected rows sit beside org rows; and eight writers released by a start barrier (four on one selector, four on a second) neither deadlock nor double-count. Enrolled in the live-postgres-readiness runner; 1.47-1.57s of test time on postgres:18.6 on 2026-10-08; wall time is logged, not gated
//eshu:readiness:env ESHU_GENERATION_RETENTION_PROOF_DISPOSABLE ESHU_GENERATION_RETENTION_PROOF_DSN

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	repomembership "github.com/eshu-hq/eshu/go/internal/scope/membership"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	membershipstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/membership"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// TestObservationStoreLive proves the repository selection observation
// contract (#7625) against real Postgres:
//
//  1. KnownScopes reads only the org's git repository scopes, matching the
//     org case-insensitively and excluding other orgs, repository_ref scopes,
//     and other collectors.
//  2. Over three cycles (first miss, repeated miss, relist) the stored rows
//     equal the projection repomembership.Evaluate computed: a repeated state
//     keeps state_since and adds a cycle, a changed state restarts both. So
//     project() equals the upsert SQL and the gauge needs no read back.
//  3. Replaying a batch, or writing an older one, changes nothing.
//  4. An explicit selector's selected rows pass the selector_kind CHECK and
//     sit beside the org selector's rows.
//  5. Two selectors on one org keep separate rows, and eight replicas
//     released together by a start barrier neither deadlock nor double-count:
//     four write the same selector A evaluation, four write selector B at
//     distinct times. validateBatch sorts every batch by scope_id, so all
//     replicas lock rows in one order; the barrier makes them contend.
//
// It runs in the live-postgres-readiness runner. Run locally with a disposable
// PostgreSQL 18 administrative database:
//
//	ESHU_GENERATION_RETENTION_PROOF_DSN=postgresql://postgres:postgres@localhost:<port>/postgres?sslmode=disable \
//	ESHU_GENERATION_RETENTION_PROOF_DISPOSABLE=1 \
//	  go test ./internal/storage/postgres/membership -run 'ObservationStoreLive|LiveFilterParity' -count=1
func TestObservationStoreLive(t *testing.T) {
	ctx, sqlDB, store := openLiveStore(t)

	for i := range 20 {
		org := "acme"
		if i%2 == 1 {
			org = "Acme"
		}
		seedScope(ctx, t, sqlDB, fmt.Sprintf("scope:acme-%02d", i), "repository", "git", fmt.Sprintf("%s/repo-%02d", org, i))
	}
	seedScope(ctx, t, sqlDB, "scope:other", "repository", "git", "other/repo")
	seedScope(ctx, t, sqlDB, "scope:acme-ref", "repository_ref", "git", "acme/repo-00")
	seedScope(ctx, t, sqlDB, "scope:acme-webhook", "repository", "github_webhook", "acme/repo-00")

	known, err := store.KnownScopes(ctx, repomembership.Partition{Owner: "ACME", Host: repomembership.KnownScopeHost(repomembership.KindGitHubOrg)})
	if err != nil {
		t.Fatalf("KnownScopes() error = %v", err)
	}
	if len(known) != 20 {
		t.Fatalf("KnownScopes() = %d scopes, want the 20 acme git repository scopes: %+v", len(known), known)
	}

	selectorA := repomembership.NewGitHubOrgSelector("githubOrg", "acme", nil, false, repomembership.GitHubAppPrincipal("1", "2"))
	start := time.Date(2026, 10, 8, 6, 0, 0, 0, time.UTC)
	listing := func(missing ...int) repomembership.Listing {
		out := repomembership.Listing{Complete: true}
		for i := range 20 {
			if slices.Contains(missing, i) {
				continue
			}
			out.Repositories = append(out.Repositories, repomembership.ListedRepository{
				ScopeID: fmt.Sprintf("scope:acme-%02d", i), Slug: fmt.Sprintf("acme/repo-%02d", i),
				GitHubID: int64(100 + i), State: repomembership.StateSelected,
			})
		}
		return out
	}
	var last repomembership.Result
	for cycle, missing := range [][]int{{3, 7}, {3, 7}, {7}} {
		prior, err := store.Observations(ctx, selectorA.ID)
		if err != nil {
			t.Fatalf("cycle %d Observations() error = %v", cycle, err)
		}
		last = repomembership.Evaluate(repomembership.Input{
			Selector: selectorA, Now: start.Add(time.Duration(cycle) * 10 * time.Minute), LivenessWindow: testWindow,
			Listing: listing(missing...), Known: known, Prior: prior,
		})
		if last.Outcome != repomembership.OutcomeEvaluated {
			t.Fatalf("cycle %d outcome = %q", cycle, last.Outcome)
		}
		if err := store.UpsertObservations(ctx, last.Batch); err != nil {
			t.Fatalf("cycle %d UpsertObservations() error = %v", cycle, err)
		}
		assertStoredEqualsProjection(ctx, t, store, selectorA.ID, last.Projected)
	}
	stored := readByScope(ctx, t, store, selectorA.ID)
	if got := stored["scope:acme-07"]; !repomembership.Confirmed(got) || !got.LastListedAt.IsZero() ||
		got.StateCycleCount != 3 || !got.StateSince.Equal(start) {
		t.Fatalf("scope:acme-07 after three misses = %+v, want confirmed not_listed for 3 cycles since %v", got, start)
	}
	relistedAt := start.Add(20 * time.Minute)
	if got := stored["scope:acme-03"]; got.State != repomembership.StateSelected || got.StateCycleCount != 1 ||
		!got.StateSince.Equal(relistedAt) || got.GitHubRepoID != 103 {
		t.Fatalf("relisted scope:acme-03 = %+v, want selected for 1 cycle since %v with id 103", got, relistedAt)
	}
	if got := stored["scope:acme-00"]; got.StateCycleCount != 3 || !got.StateSince.Equal(start) {
		t.Fatalf("always-listed scope:acme-00 = %+v, want 3 cycles since %v", got, start)
	}

	if err := store.UpsertObservations(ctx, last.Batch); err != nil {
		t.Fatalf("replay UpsertObservations() error = %v", err)
	}
	stale := last.Batch
	stale.EvaluatedAt = start
	if err := store.UpsertObservations(ctx, stale); err != nil {
		t.Fatalf("stale UpsertObservations() error = %v", err)
	}
	assertStoredEqualsProjection(ctx, t, store, selectorA.ID, last.Projected)

	explicit := repomembership.NewExplicitSelector("explicit", "acme", nil, repomembership.TokenPrincipal("token"))
	explicitResult := repomembership.Evaluate(repomembership.Input{
		Selector: explicit, Now: start, LivenessWindow: time.Hour, Known: known,
		Listing: repomembership.Listing{Complete: true, Repositories: listing().Repositories[:2]},
	})
	if err := store.UpsertObservations(ctx, explicitResult.Batch); err != nil {
		t.Fatalf("explicit UpsertObservations() error = %v", err)
	}
	assertStoredEqualsProjection(ctx, t, store, explicit.ID, explicitResult.Projected)

	selectorB := repomembership.NewGitHubOrgSelector("githubOrg", "acme", []repomembership.Rule{{Kind: "regex", Value: "^acme/repo-0"}}, false, repomembership.GitHubAppPrincipal("1", "2"))
	upsertReplicasConcurrently(ctx, t, store, selectorA, selectorB, known, start.Add(time.Hour))
	if got := len(readByScope(ctx, t, store, selectorB.ID)); got != 20 {
		t.Fatalf("selector B rows = %d, want 20", got)
	}
	for scopeID, observation := range readByScope(ctx, t, store, selectorA.ID) {
		if observation.State == repomembership.StateNotListed && observation.StateCycleCount != 4 {
			t.Fatalf("selector A %s = %+v, want exactly one more cycle from four concurrent replicas", scopeID, observation)
		}
	}
}

// openLiveStore opens a disposable bootstrapped database, or skips the test
// when the DSN gate is unset.
func openLiveStore(t *testing.T) (context.Context, *sql.DB, membershipstore.ObservationStore) {
	t.Helper()
	dsn := os.Getenv("ESHU_GENERATION_RETENTION_PROOF_DSN")
	optIn := os.Getenv("ESHU_GENERATION_RETENTION_PROOF_DISPOSABLE")
	ctx, sqlDB := postgresproof.OpenDisposableDatabase(t, dsn, optIn, 2*time.Minute)
	if err := postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: sqlDB}); err != nil {
		t.Fatalf("apply bootstrap schema: %v", err)
	}
	return ctx, sqlDB, membershipstore.NewObservationStore(postgres.SQLDB{DB: sqlDB})
}

// upsertReplicasConcurrently releases eight goroutines at once through a
// start barrier: four write one identical selectorA evaluation, four write
// selectorB at distinct evaluated_at times.
func upsertReplicasConcurrently(
	ctx context.Context,
	t *testing.T,
	store membershipstore.ObservationStore,
	selectorA, selectorB repomembership.Selector,
	known []repomembership.KnownScope,
	at time.Time,
) {
	t.Helper()
	rows := make([]repomembership.Row, 0, len(known))
	for _, scope := range known {
		state := repomembership.StateSelected
		if scope.ScopeID == "scope:acme-07" {
			state = repomembership.StateNotListed
		}
		rows = append(rows, repomembership.Row{ScopeID: scope.ScopeID, State: state})
	}

	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range 8 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			batch := repomembership.Batch{Selector: selectorA, EvaluatedAt: at, LivenessWindow: testWindow, Rows: rows}
			if i >= 4 {
				batch = repomembership.Batch{Selector: selectorB, EvaluatedAt: at.Add(time.Duration(i) * time.Second), LivenessWindow: testWindow, Rows: rows}
			}
			<-start
			errs[i] = store.UpsertObservations(ctx, batch)
		}(i)
	}
	close(start)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent UpsertObservations()[%d] error = %v", i, err)
		}
	}
}

// seedScope seeds a github.com repository scope with the remote_url
// repositoryidentity.MetadataFor stores.
func seedScope(ctx context.Context, t *testing.T, sqlDB *sql.DB, scopeID, kind, collectorKind, slug string) {
	t.Helper()
	seedScopeRemote(ctx, t, sqlDB, scopeID, kind, collectorKind, slug, "https://github.com/"+strings.ToLower(slug))
}

// seedScopeRemote seeds a scope with an explicit remote_url; an empty
// remoteURL stores no remote_url key.
func seedScopeRemote(ctx context.Context, t *testing.T, sqlDB *sql.DB, scopeID, kind, collectorKind, slug, remoteURL string) {
	t.Helper()
	if _, err := sqlDB.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, payload)
VALUES ($1, $2, 'git', $1, $3, $1, now(), now(), 'active',
    jsonb_strip_nulls(jsonb_build_object('repo_slug', $4::text, 'remote_url', NULLIF($5::text, ''))))`,
		scopeID, kind, collectorKind, slug, remoteURL); err != nil {
		t.Fatalf("seed scope %s: %v", scopeID, err)
	}
}

func readByScope(ctx context.Context, t *testing.T, store membershipstore.ObservationStore, selectorID string) map[string]repomembership.Observation {
	t.Helper()
	observations, err := store.Observations(ctx, selectorID)
	if err != nil {
		t.Fatalf("Observations() error = %v", err)
	}
	byScope := make(map[string]repomembership.Observation, len(observations))
	for _, observation := range observations {
		byScope[observation.ScopeID] = observation
	}
	return byScope
}

// assertStoredEqualsProjection fails unless the stored rows equal want field
// by field, comparing times with Equal.
func assertStoredEqualsProjection(ctx context.Context, t *testing.T, store membershipstore.ObservationStore, selectorID string, want []repomembership.Observation) {
	t.Helper()
	stored, err := store.Observations(ctx, selectorID)
	if err != nil {
		t.Fatalf("Observations() error = %v", err)
	}
	byScopeID := func(a, b repomembership.Observation) int { return cmp.Compare(a.ScopeID, b.ScopeID) }
	slices.SortFunc(stored, byScopeID)
	want = slices.Clone(want)
	slices.SortFunc(want, byScopeID)
	if len(stored) != len(want) {
		t.Fatalf("stored %d rows, projected %d", len(stored), len(want))
	}
	for i := range want {
		got, exp := stored[i], want[i]
		if got.ScopeID != exp.ScopeID || got.State != exp.State || got.GitHubRepoID != exp.GitHubRepoID ||
			got.StateCycleCount != exp.StateCycleCount || got.LivenessWindow != exp.LivenessWindow ||
			!got.LastListedAt.Equal(exp.LastListedAt) || !got.StateSince.Equal(exp.StateSince) ||
			!got.EvaluatedAt.Equal(exp.EvaluatedAt) {
			t.Fatalf("stored %+v, projected %+v", got, exp)
		}
	}
}
