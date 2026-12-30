// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #8082/#11902 disposable PostgreSQL 18 differential proof that the repository-catalog loader's SQL key projection returns the same entries and observed_at freshness keys as the whole-payload statement and Go decode over git repository facts, excludes non-git repository facts without shadowing git rows, and ships no row over 4 KiB although two 1 MiB payloads are seeded; reuses the ESHU_TARGETED_MAINTENANCE_PROOF_DSN disposable server; enrolled in the live-postgres-readiness runner; wall time is logged, not gated
//eshu:readiness:env ESHU_AWS_DRIFT_ARN_PROOF_DISPOSABLE ESHU_AWS_DRIFT_ARN_PROOF_DSN ESHU_DEFERRED_PARTITION_PROOF_DISPOSABLE ESHU_DEFERRED_PARTITION_PROOF_DSN ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN ESHU_TARGETED_MAINTENANCE_PROOF_DISPOSABLE ESHU_TARGETED_MAINTENANCE_PROOF_DSN

// Live differential for the repository-catalog key projection (#8082).
//
// backfill.LoadRepositoryCatalog used to stream every repository fact payload
// (4.4 GB on the QA corpus) and decode each into a map to read six keys. It now
// projects those keys in SQL. This proof seeds the shapes where a projection
// can drift from a whole-payload decode and requires the shipped loader to
// return exactly what the old statement plus the same Go decode returned, and
// to ship only the projected object. It runs on the disposable PostgreSQL
// named by ESHU_TARGETED_MAINTENANCE_PROOF_DSN with
// ESHU_TARGETED_MAINTENANCE_PROOF_DISPOSABLE=1.

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/testfixtures"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func openCatalogBootstrapDB(t *testing.T, dsn, optIn string) *sql.DB {
	t.Helper()
	_, database := postgresproof.OpenDisposableBootstrapDatabase(t, dsn, optIn, 5*time.Minute, func(ctx context.Context, database *sql.DB) error {
		return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
	})
	return database
}

// repositoryCatalogOracleQuery is the whole-payload statement paired with the
// pre-#8082 Go decode, narrowed to source_system = 'git' alongside #11902. It
// stays here as the oracle the projected statement is compared with;
// production code must never use it.
const repositoryCatalogOracleQuery = `
SELECT payload, observed_at
FROM fact_records
WHERE fact_kind = 'repository'
  AND source_system = 'git'
ORDER BY observed_at DESC, fact_id DESC
`

// repositoryCatalogByteCountingQueryer wraps a Queryer and tracks the bytes
// every scanned []byte destination received, so the proof can show the loader
// no longer ships whole payloads.
type repositoryCatalogByteCountingQueryer struct {
	inner      db.Queryer
	queries    []string
	maxPayload int
	totalBytes int
}

func (q *repositoryCatalogByteCountingQueryer) QueryContext(
	ctx context.Context, query string, args ...any,
) (db.Rows, error) {
	q.queries = append(q.queries, query)
	rows, err := q.inner.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return &repositoryCatalogByteCountingRows{Rows: rows, owner: q}, nil
}

type repositoryCatalogByteCountingRows struct {
	db.Rows
	owner *repositoryCatalogByteCountingQueryer
}

func (r *repositoryCatalogByteCountingRows) Scan(dest ...any) error {
	if err := r.Rows.Scan(dest...); err != nil {
		return err
	}
	for _, d := range dest {
		raw, ok := d.(*[]byte)
		if !ok {
			continue
		}
		r.owner.totalBytes += len(*raw)
		if len(*raw) > r.owner.maxPayload {
			r.owner.maxPayload = len(*raw)
		}
	}
	return nil
}

// repositoryCatalogOracle runs the pre-#8082 statement and the pre-#8082 Go
// decode (whole payload into a map, then RepositoryCatalogEntryFromMap).
func repositoryCatalogOracle(
	ctx context.Context, t *testing.T, database *sql.DB,
) ([]relationships.CatalogEntry, map[string]time.Time) {
	t.Helper()
	rows, err := database.QueryContext(ctx, repositoryCatalogOracleQuery)
	if err != nil {
		t.Fatalf("oracle query: %v", err)
	}
	defer func() { _ = rows.Close() }()
	seen := map[string]struct{}{}
	catalog := make([]relationships.CatalogEntry, 0)
	observedAt := map[string]time.Time{}
	for rows.Next() {
		var raw []byte
		var at time.Time
		if err := rows.Scan(&raw, &at); err != nil {
			t.Fatalf("oracle scan: %v", err)
		}
		if len(raw) == 0 {
			continue
		}
		var payload map[string]any
		if err := json.Unmarshal(raw, &payload); err != nil {
			continue
		}
		entry, ok := backfill.RepositoryCatalogEntryFromMap(payload)
		if !ok {
			continue
		}
		if _, dup := seen[entry.RepoID]; dup {
			continue
		}
		seen[entry.RepoID] = struct{}{}
		catalog = append(catalog, entry)
		observedAt[entry.RepoID] = at
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("oracle rows: %v", err)
	}
	return catalog, observedAt
}

type repositoryCatalogSeedFact struct {
	factID       string
	repoKey      string
	at           time.Time
	payload      string
	sourceSystem string // defaults to "git" when empty
}

// seedRepositoryCatalogFacts inserts each fact under its own generation so
// one repository can carry several generations.
func seedRepositoryCatalogFacts(
	ctx context.Context, t *testing.T, database *sql.DB, facts []repositoryCatalogSeedFact,
) {
	t.Helper()
	for _, fact := range facts {
		sourceSystem := fact.sourceSystem
		if sourceSystem == "" {
			sourceSystem = "git"
		}
		scopeID := sourceSystem + ":" + fact.repoKey
		generationID := "gen-" + fact.factID
		if _, err := database.ExecContext(ctx,
			`INSERT INTO ingestion_scopes
  (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ($1, 'repository', $2, $1, $2, $1, $3, $3, 'active', NULL)
ON CONFLICT DO NOTHING`,
			scopeID, sourceSystem, fact.at); err != nil {
			t.Fatalf("seed scope %q: %v", scopeID, err)
		}
		if _, err := database.ExecContext(ctx,
			`INSERT INTO scope_generations
  (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
VALUES ($1, $2, 'poll', $3, $3, 'pending')`,
			generationID, scopeID, fact.at); err != nil {
			t.Fatalf("seed generation %q: %v", generationID, err)
		}
		if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records
  (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ($1, $2, $3, 'repository', $1, $4, $1, $5, $5, $6::jsonb, fact_domain_family('repository'))`,
			fact.factID, scopeID, generationID, sourceSystem, fact.at, fact.payload); err != nil {
			t.Fatalf("seed repository fact %q: %v", fact.factID, err)
		}
	}
}

// TestLoadRepositoryCatalogProjectionMatchesWholePayloadDecode proves the
// SQL key projection returns the same entries and freshness keys as the old
// whole-payload decode, over the payload shapes a projection could drift on,
// and that the loader ships only the projected object.
func TestLoadRepositoryCatalogProjectionMatchesWholePayloadDecode(t *testing.T) {
	dsn := testfixtures.TargetedMaintenanceProofDSN(t)
	database := openCatalogBootstrapDB(t, dsn, os.Getenv("ESHU_TARGETED_MAINTENANCE_PROOF_DISPOSABLE"))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)

	base := time.Date(2026, time.October, 1, 12, 0, 0, 0, time.UTC)
	bigBlob := strings.Repeat("x", 1<<20)
	facts := []repositoryCatalogSeedFact{
		// Two generations of one repository: the newer one must win, and
		// only the newer one's observed_at may reach the freshness map.
		{factID: "f-big-old", repoKey: "big", at: base, payload: fmt.Sprintf(
			`{"repo_id":"repo-big","name":"big-old","blob":%q,"remote_url":"https://github.com/Org/Big.git"}`, bigBlob)},
		{factID: "f-big-new", repoKey: "big", at: base.Add(time.Hour), payload: fmt.Sprintf(
			`{"repo_id":"repo-big","name":"big","repo_slug":"org/big","blob":%q,"remote_url":"https://github.com/Org/Big.git"}`, bigBlob)},
		// Same repository, identical observed_at: fact_id DESC decides.
		{factID: "f-tie-a", repoKey: "tie", at: base, payload: `{"repo_id":"repo-tie","name":"tie-a"}`},
		{factID: "f-tie-b", repoKey: "tie", at: base, payload: `{"repo_id":"repo-tie","name":"tie-b"}`},
		// A numeric repo_id is not a string: the entry falls back to name.
		{factID: "f-numeric", repoKey: "numeric", at: base, payload: `{"repo_id":42,"name":"numeric-id"}`},
		// name absent: repo_id and graph_id still identify the repository.
		{factID: "f-noname", repoKey: "noname", at: base, payload: `{"repo_id":"repo-noname","graph_id":"graph-noname"}`},
		{factID: "f-graph-only", repoKey: "graphonly", at: base, payload: `{"graph_id":"graph-only","repo_name":"graph-only-name"}`},
		// JSON null and a whitespace-only value read like an absent key.
		{factID: "f-null-slug", repoKey: "nullslug", at: base, payload: `{"repo_id":"repo-nullslug","name":"null-slug","repo_slug":null}`},
		{factID: "f-ws-url", repoKey: "wsurl", at: base, payload: `{"repo_id":"repo-ws","name":"ws","remote_url":"   "}`},
		// A non-string name is skipped; repo_name still aliases.
		{factID: "f-obj-name", repoKey: "objname", at: base, payload: `{"repo_id":"repo-objname","name":{"x":1},"repo_name":"fallback-name"}`},
		{factID: "f-unicode", repoKey: "unicode", at: base, payload: `{"repo_id":"repo-uni","name":"café \"q\"","repo_slug":"org/café"}`},
		// Nothing identifying: skipped by both.
		{factID: "f-empty", repoKey: "empty", at: base, payload: `{}`},
		// Non-object payloads: skipped by the old decode into a map.
		{factID: "f-array", repoKey: "array", at: base, payload: `[1,2,3]`},
		{factID: "f-string", repoKey: "string", at: base, payload: `"repo-from-string"`},
		{factID: "f-null", repoKey: "jsonnull", at: base, payload: `null`},
	}
	seedRepositoryCatalogFacts(ctx, t, database, facts)

	wantCatalog, wantObservedAt := repositoryCatalogOracle(ctx, t, database)
	if len(wantCatalog) < 9 {
		t.Fatalf("oracle returned %d entries, want at least 9 so the proof is not vacuous", len(wantCatalog))
	}

	counting := &repositoryCatalogByteCountingQueryer{inner: postgres.SQLDB{DB: database}}
	gotCatalog, gotObservedAt, err := backfill.LoadRepositoryCatalog(ctx, counting)
	if err != nil {
		t.Fatalf("LoadRepositoryCatalog() error = %v", err)
	}

	if !reflect.DeepEqual(gotCatalog, wantCatalog) {
		t.Fatalf("catalog differs from whole-payload oracle:\n got  %#v\n want %#v", gotCatalog, wantCatalog)
	}
	if len(gotObservedAt) != len(wantObservedAt) {
		t.Fatalf("observedAt size = %d, want %d", len(gotObservedAt), len(wantObservedAt))
	}
	for repoID, want := range wantObservedAt {
		got, ok := gotObservedAt[repoID]
		if !ok || !got.Equal(want) {
			t.Fatalf("observedAt[%q] = %v (present=%t), want %v", repoID, got, ok, want)
		}
	}
	if !gotObservedAt["repo-big"].Equal(base.Add(time.Hour)) {
		t.Fatalf("repo-big freshness key = %v, want the newer generation %v",
			gotObservedAt["repo-big"], base.Add(time.Hour))
	}
	for _, skipped := range []string{"repo-from-string", "42"} {
		if _, ok := gotObservedAt[skipped]; ok {
			t.Fatalf("entry %q must not exist: its payload carries no usable identity", skipped)
		}
	}

	// The loader must ship the projection, not the 2 MB of seeded blobs. Six
	// short keys stay far below 4 KiB per row.
	const maxProjectedRowBytes = 4 << 10
	if counting.maxPayload > maxProjectedRowBytes {
		t.Fatalf("largest shipped payload = %d bytes, want <= %d: the loader still ships whole payloads",
			counting.maxPayload, maxProjectedRowBytes)
	}
	if len(counting.queries) != 1 {
		t.Fatalf("loader ran %d statements, want 1", len(counting.queries))
	}
	for _, key := range relationships.RepositoryCatalogPayloadKeys() {
		for _, fragment := range []string{"'" + key + `', x."` + key + `"`, `"` + key + `" jsonb`} {
			if !strings.Contains(counting.queries[0], fragment) {
				t.Fatalf("shipped statement lacks %q for key %q", fragment, key)
			}
		}
	}
	t.Logf("projected catalog entries=%d shipped_bytes=%d max_row_bytes=%d",
		len(gotCatalog), counting.totalBytes, counting.maxPayload)
}

// TestLoadRepositoryCatalogExcludesNonGitRepositoryFacts proves #11902:
// LoadRepositoryCatalog filters to source_system = 'git' so non-git
// repository facts are excluded and cannot shadow git rows, while git rows
// keep exact newest-wins ordering and projected aliases.
func TestLoadRepositoryCatalogExcludesNonGitRepositoryFacts(t *testing.T) {
	dsn := testfixtures.TargetedMaintenanceProofDSN(t)
	database := openCatalogBootstrapDB(t, dsn, os.Getenv("ESHU_TARGETED_MAINTENANCE_PROOF_DISPOSABLE"))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)

	base := time.Date(2026, time.October, 1, 12, 0, 0, 0, time.UTC)
	gitNewAt := base.Add(time.Hour)
	nonGitShadowAt := base.Add(2 * time.Hour)
	gitOnlyAt := base.Add(-time.Hour)
	facts := []repositoryCatalogSeedFact{
		// Two git generations of one repository: newer git generation wins.
		{
			factID: "f-git-old", repoKey: "multi", at: base, sourceSystem: "git",
			payload: `{"repo_id":"repo-multi","name":"multi-old","remote_url":"https://github.com/Org/Multi.git"}`,
		},
		{
			factID: "f-git-new", repoKey: "multi", at: gitNewAt, sourceSystem: "git",
			payload: `{"repo_id":"repo-multi","name":"multi-new","repo_slug":"org/multi","remote_url":"https://github.com/Org/Multi.git"}`,
		},
		// Newer non-git repository fact for the same repo_id must be ignored
		// and must not shadow the git row's aliases or observed_at.
		{
			factID: "f-github-shadow", repoKey: "multi", at: nonGitShadowAt, sourceSystem: "github",
			payload: `{"repo_id":"repo-multi","name":"shadow-name","repo_slug":"org/shadow"}`,
		},
		// Same-timestamp git tie: fact_id DESC decides (f-git-tie-b wins).
		{
			factID: "f-git-tie-a", repoKey: "tie", at: base, sourceSystem: "git",
			payload: `{"repo_id":"repo-tie","name":"tie-a"}`,
		},
		{
			factID: "f-git-tie-b", repoKey: "tie", at: base, sourceSystem: "git",
			payload: `{"repo_id":"repo-tie","name":"tie-b"}`,
		},
		// Distinct non-git repository fact must be excluded entirely.
		{
			factID: "f-argocd-only", repoKey: "argocd-only", at: nonGitShadowAt, sourceSystem: "argocd",
			payload: `{"repo_id":"repo-argocd-only","name":"argocd-only","repo_slug":"org/argocd-only"}`,
		},
		// Older git-only repository fact remains present in newest-first order.
		{
			factID: "f-git-only", repoKey: "git-only", at: gitOnlyAt, sourceSystem: "git",
			payload: `{"repo_id":"repo-git-only","name":"git-only"}`,
		},
	}
	seedRepositoryCatalogFacts(ctx, t, database, facts)

	wantCatalog, wantObservedAt := repositoryCatalogOracle(ctx, t, database)
	gotCatalog, gotObservedAt, err := backfill.LoadRepositoryCatalog(ctx, postgres.SQLDB{DB: database})
	if err != nil {
		t.Fatalf("LoadRepositoryCatalog() error = %v", err)
	}

	if !reflect.DeepEqual(gotCatalog, wantCatalog) {
		t.Fatalf("catalog differs from git-only oracle:\n got  %#v\n want %#v", gotCatalog, wantCatalog)
	}
	if len(gotCatalog) != 3 {
		t.Fatalf("len(catalog) = %d, want 3 git repositories: %#v", len(gotCatalog), gotCatalog)
	}
	gotOrder := []string{gotCatalog[0].RepoID, gotCatalog[1].RepoID, gotCatalog[2].RepoID}
	wantOrder := []string{"repo-multi", "repo-tie", "repo-git-only"}
	if !reflect.DeepEqual(gotOrder, wantOrder) {
		t.Fatalf("catalog order = %v, want %v", gotOrder, wantOrder)
	}
	if _, exists := gotObservedAt["repo-argocd-only"]; exists {
		t.Fatalf("non-git repository repo-argocd-only leaked into catalog")
	}
	if !gotObservedAt["repo-multi"].Equal(gitNewAt) {
		t.Fatalf("repo-multi observed_at = %v, want git generation %v (shadowed by non-git %v?)",
			gotObservedAt["repo-multi"], gitNewAt, nonGitShadowAt)
	}
	for _, alias := range gotCatalog[0].Aliases {
		if alias == "shadow-name" || alias == "org/shadow" {
			t.Fatalf("repo-multi aliases = %v, leaked non-git alias %q", gotCatalog[0].Aliases, alias)
		}
	}
	if !reflect.DeepEqual(gotCatalog[1].Aliases, []string{"repo-tie", "tie-b"}) {
		t.Fatalf("repo-tie aliases = %v, want [repo-tie tie-b] from f-git-tie-b", gotCatalog[1].Aliases)
	}
	if len(gotObservedAt) != len(wantObservedAt) {
		t.Fatalf("observedAt size = %d, want %d", len(gotObservedAt), len(wantObservedAt))
	}
	for repoID, want := range wantObservedAt {
		got, ok := gotObservedAt[repoID]
		if !ok || !got.Equal(want) {
			t.Fatalf("observedAt[%q] = %v (present=%t), want %v", repoID, got, ok, want)
		}
	}
}
