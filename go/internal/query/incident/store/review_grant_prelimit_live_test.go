// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq
//
// Grant-before-LIMIT proof for the incident review stage (#11871): a scoped
// caller whose grant names the incident's repository must read the
// pull-request and work-item evidence tied to that repository, while
// out-of-grant rows stay invisible and unscoped callers read unchanged rows.
//
// RED-first: on the pre-fix tree the review read returns nil for every
// scoped caller, so the scoped positive tests below fail while the unscoped
// and negative tests pin the behavior the fix must preserve.

package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/incident/model"
	"github.com/eshu-hq/eshu/go/internal/repositoryidentity"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// Review-grant corpus layout. Every case owns its commit SHA or issue key so
// cases never observe each other:
//
//   - shaPOS: 26 out-of-grant billing PRs (received earliest, so they fill
//     the LIMIT window ahead of everything else) plus one in-grant payments
//     PR plus one blank-name PR.
//   - shaCASE: one mixed-case in-grant PR, proving case-insensitive matching.
//   - shaAMBG / shaTOMB / shaOLD: ambiguity, tombstoned-repo-fact, and
//     inactive-generation PRs that must stay invisible to scoped callers.
//   - key PAY-1: 26 out-of-grant same-key records ahead plus one in-grant
//     record, each live-linked to its own repository.
//   - keys PAY-2..PAY-7: tombstoned-link, inactive-generation, cross-scope,
//     key-only-mismatch, blank-identity, and link-less records.
const (
	reviewGrantScopeA      = "scope:review-grant-a"
	reviewGrantGenA        = "gen:review-grant-a1"
	reviewGrantScopeB      = "scope:review-grant-b"
	reviewGrantGenB        = "gen:review-grant-b1"
	reviewGrantScopeNoRepo = "scope:review-grant-norepo"
	reviewGrantGenNoRepo   = "gen:review-grant-norepo1"
	reviewGrantScopeAmbA   = "scope:review-grant-amb-a"
	reviewGrantGenAmbA     = "gen:review-grant-amb-a1"
	reviewGrantScopeAmbB   = "scope:review-grant-amb-b"
	reviewGrantGenAmbB     = "gen:review-grant-amb-b1"
	reviewGrantScopeTomb   = "scope:review-grant-tomb"
	reviewGrantGenTomb     = "gen:review-grant-tomb1"
	reviewGrantScopeOld    = "scope:review-grant-old"
	reviewGrantGenOldLive  = "gen:review-grant-old-live"
	reviewGrantGenOldDead  = "gen:review-grant-old-dead"

	reviewGrantSlugPayments = "acme/payments"
	reviewGrantSlugBilling  = "acme/billing"
	reviewGrantSlugAmbig    = "acme/ambig"
	reviewGrantSlugTomb     = "acme/tomb"
	reviewGrantSlugOld      = "acme/old"

	reviewGrantSHAPos  = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	reviewGrantSHACase = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	reviewGrantSHAAmbg = "cccccccccccccccccccccccccccccccccccccccc"
	reviewGrantSHATomb = "dddddddddddddddddddddddddddddddddddddddd"
	reviewGrantSHAOld  = "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
)

// reviewGrantIDs carries the canonical repository ids the corpus seeds and
// the grants name. Grants always come from CanonicalRepositoryID: a slug or
// any other hand-typed string is never a grant.
type reviewGrantIDs struct {
	payments string
	billing  string
	ambigA   string
	ambigB   string
	tomb     string
	old      string
}

func openReviewGrantProofDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	ctx, db := postgresproof.OpenDisposableDatabase(
		t,
		os.Getenv("ESHU_TEST_INCIDENT_REVIEW_GRANT_POSTGRES_DSN"),
		os.Getenv("ESHU_TEST_INCIDENT_REVIEW_GRANT_POSTGRES_DISPOSABLE"),
		4*time.Minute,
	)
	if err := storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("apply bootstrap: %v", err)
	}
	return ctx, db
}

func canonicalReviewGrantIDs(t *testing.T) reviewGrantIDs {
	t.Helper()
	canonical := func(remoteURL string) string {
		id, err := repositoryidentity.CanonicalRepositoryID(remoteURL, "")
		if err != nil {
			t.Fatalf("canonical id for %q: %v", remoteURL, err)
		}
		if id == "" {
			t.Fatalf("canonical id for %q is empty", remoteURL)
		}
		return id
	}
	return reviewGrantIDs{
		payments: canonical("https://github.com/" + reviewGrantSlugPayments),
		billing:  canonical("https://github.com/" + reviewGrantSlugBilling),
		ambigA:   canonical("https://github.com/" + reviewGrantSlugAmbig + "-a"),
		ambigB:   canonical("https://github.com/" + reviewGrantSlugAmbig + "-b"),
		tomb:     canonical("https://github.com/" + reviewGrantSlugTomb),
		old:      canonical("https://github.com/" + reviewGrantSlugOld),
	}
}

// seedReviewGrantCorpus writes every scope, generation, repository fact,
// work-item fact, and PR trigger the #11871 matrix needs. Repository facts
// always pair a canonical repo_id with their slug; the payments repo_id is
// the only in-grant identity except where a case names its own.
func seedReviewGrantCorpus(t *testing.T, ctx context.Context, db *sql.DB, ids reviewGrantIDs) {
	t.Helper()
	now := time.Date(2026, time.November, 20, 12, 0, 0, 0, time.UTC)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	seedScope := func(scopeID, kind, genID, genStatus string) {
		exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
			VALUES ($1, $2, 'git', $1, 'git', $1, $3, $3, 'active', $4, '{}'::jsonb)`, scopeID, kind, now, genID)
		exec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
			VALUES ($1, $2, 'scheduled', $3, $3, $4)`, genID, scopeID, now, genStatus)
	}
	seedScope(reviewGrantScopeA, "git", reviewGrantGenA, "active")
	seedScope(reviewGrantScopeB, "git", reviewGrantGenB, "active")
	seedScope(reviewGrantScopeNoRepo, "pagerduty", reviewGrantGenNoRepo, "active")
	seedScope(reviewGrantScopeAmbA, "git", reviewGrantGenAmbA, "active")
	seedScope(reviewGrantScopeAmbB, "git", reviewGrantGenAmbB, "active")
	seedScope(reviewGrantScopeTomb, "git", reviewGrantGenTomb, "active")
	// The old scope's live generation carries no repository fact; the dead
	// generation holds the superseded one.
	exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
		VALUES ($1, 'git', 'git', $1, 'git', $1, $2, $2, 'active', $3, '{}'::jsonb)`,
		reviewGrantScopeOld, now, reviewGrantGenOldLive)
	exec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
		VALUES ($1, $2, 'scheduled', $3, $3, 'active'), ($4, $2, 'scheduled', $3, $3, 'superseded')`,
		reviewGrantGenOldLive, reviewGrantScopeOld, now, reviewGrantGenOldDead)

	seedRepoFact := func(factID, scopeID, genID, repoID, slug string, tombstone bool) {
		exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
			VALUES ($1, $2, $3, 'repository', $1, '1.0.0', 'git', $1, $4, $4, $5,
				jsonb_build_object('repo_id', $6::text, 'repo_slug', $7::text, 'name', $7::text, 'remote_url', 'https://github.com/' || $7::text), fact_domain_family('repository'))`,
			factID, scopeID, genID, now, tombstone, repoID, slug)
	}
	seedRepoFact("fact-repo-a", reviewGrantScopeA, reviewGrantGenA, ids.payments, reviewGrantSlugPayments, false)
	seedRepoFact("fact-repo-b", reviewGrantScopeB, reviewGrantGenB, ids.billing, reviewGrantSlugBilling, false)
	seedRepoFact("fact-repo-amb-a", reviewGrantScopeAmbA, reviewGrantGenAmbA, ids.ambigA, reviewGrantSlugAmbig, false)
	seedRepoFact("fact-repo-amb-b", reviewGrantScopeAmbB, reviewGrantGenAmbB, ids.ambigB, reviewGrantSlugAmbig, false)
	seedRepoFact("fact-repo-tomb", reviewGrantScopeTomb, reviewGrantGenTomb, ids.tomb, reviewGrantSlugTomb, true)
	seedRepoFact("fact-repo-old", reviewGrantScopeOld, reviewGrantGenOldDead, ids.old, reviewGrantSlugOld, false)

	seedTrigger := func(triggerID, sha, fullName, number, title string, receivedAt time.Time) {
		exec(`INSERT INTO webhook_refresh_triggers (trigger_id, delivery_key, refresh_key, provider, event_kind, decision,
				delivery_id, repository_external_id, repository_full_name, default_branch, ref, target_sha,
				pull_request_number, pull_request_url, pull_request_title, status, received_at, updated_at)
			VALUES ($1, $2, $3, 'github', 'pull_request_merged', 'accepted',
				$2, 'ext-' || $1, $4, 'main', 'refs/heads/main', $5,
				$6, 'https://github.com/' || $4 || '/pull/' || $6, $7, 'queued', $8, $8)`,
			triggerID, "delivery-"+triggerID, "refresh-"+triggerID, fullName, sha, number, title, receivedAt)
	}
	base := time.Date(2026, time.November, 21, 12, 0, 0, 0, time.UTC)
	// LIMIT pressure: 26 out-of-grant billing rows sort ahead of the one
	// in-grant payments row (incidentRuntimeEvidenceLimit+1 is 26).
	for i := range 26 {
		seedTrigger(fmt.Sprintf("trigger-billing-%02d", i), reviewGrantSHAPos, reviewGrantSlugBilling,
			fmt.Sprintf("%d", 1001+i), fmt.Sprintf("Billing refactor part %d", i), base.Add(time.Duration(i)*time.Second))
	}
	seedTrigger("trigger-payments", reviewGrantSHAPos, reviewGrantSlugPayments, "42",
		"Fix PAY-1 checkout deploy", base.Add(time.Hour))
	seedTrigger("trigger-blank-name", reviewGrantSHAPos, "", "43",
		"Nameless merge", base.Add(30*time.Minute))
	seedTrigger("trigger-case", reviewGrantSHACase, "ACME/Payments", "44",
		"Fix PAY-1 follow-up", base)
	seedTrigger("trigger-ambig-1", reviewGrantSHAAmbg, reviewGrantSlugAmbig, "45", "Ambiguous one", base)
	seedTrigger("trigger-ambig-2", reviewGrantSHAAmbg, reviewGrantSlugAmbig, "46", "Ambiguous two", base.Add(time.Minute))
	seedTrigger("trigger-tomb", reviewGrantSHATomb, reviewGrantSlugTomb, "47", "Tombstoned repo", base)
	seedTrigger("trigger-old", reviewGrantSHAOld, reviewGrantSlugOld, "48", "Superseded generation", base)

	seedRecord := func(factID, scopeID, genID, providerID, key string) {
		exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
			VALUES ($1, $2, $3, 'work_item.record', $1, '1.0.0', 'jira', $1, $4, $4, FALSE,
				jsonb_build_object('provider', 'jira_cloud', 'provider_work_item_id', $5::text, 'work_item_key', $6::text,
					'project_id', 'p1', 'status_id', 's1', 'summary', 'seeded'), fact_domain_family('work_item.record'))`,
			factID, scopeID, genID, now, providerID, key)
	}
	seedLink := func(factID, scopeID, genID, providerID, key, repoID string, tombstone bool) {
		exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
			VALUES ($1, $2, $3, 'work_item.external_link', $1, '1.0.0', 'jira', $1, $4, $4, $5,
				jsonb_build_object('provider', 'jira_cloud', 'provider_work_item_id', $6::text, 'work_item_key', $7::text,
					'linked_repository_id', $8::text, 'url', 'https://example.atlassian.net/browse/' || $7::text), fact_domain_family('work_item.external_link'))`,
			factID, scopeID, genID, now, tombstone, providerID, key, repoID)
	}
	// LIMIT pressure on the work-item read: 26 out-of-grant same-key rows
	// sort by fact_id ahead of the in-grant record.
	for i := range 26 {
		providerID := fmt.Sprintf("%d", 90001+i)
		seedRecord(fmt.Sprintf("fact-wi-b-%03d", i), reviewGrantScopeB, reviewGrantGenB, providerID, "PAY-1")
		seedLink(fmt.Sprintf("fact-link-b-%03d", i), reviewGrantScopeB, reviewGrantGenB, providerID, "PAY-1", ids.billing, false)
	}
	seedRecord("fact-wi-a-100", reviewGrantScopeA, reviewGrantGenA, "10001", "PAY-1")
	seedLink("fact-link-a-100", reviewGrantScopeA, reviewGrantGenA, "10001", "PAY-1", ids.payments, false)

	seedRecord("fact-wi-tomb", reviewGrantScopeA, reviewGrantGenA, "20001", "PAY-2")
	seedLink("fact-link-tomb", reviewGrantScopeA, reviewGrantGenA, "20001", "PAY-2", ids.payments, true)
	seedRecord("fact-wi-old", reviewGrantScopeOld, reviewGrantGenOldDead, "30001", "PAY-3")
	seedLink("fact-link-old", reviewGrantScopeOld, reviewGrantGenOldDead, "30001", "PAY-3", ids.old, false)
	seedRecord("fact-wi-xscope", reviewGrantScopeA, reviewGrantGenA, "40001", "PAY-4")
	seedLink("fact-link-xscope", reviewGrantScopeB, reviewGrantGenB, "40001", "PAY-4", ids.billing, false)
	seedRecord("fact-wi-mismatch", reviewGrantScopeA, reviewGrantGenA, "50001", "PAY-5")
	seedLink("fact-link-mismatch", reviewGrantScopeA, reviewGrantGenA, "59999", "PAY-5", ids.payments, false)
	seedRecord("fact-wi-blank", reviewGrantScopeA, reviewGrantGenA, "", "PAY-6")
	seedLink("fact-link-blank", reviewGrantScopeA, reviewGrantGenA, "", "PAY-6", ids.payments, false)
	seedRecord("fact-wi-nolink", reviewGrantScopeA, reviewGrantGenA, "70001", "PAY-7")
}

// commitEdges builds the commit-slot evidence edge the review read needs.
func commitEdges(sha string) []model.IncidentContextEvidenceEdge {
	return []model.IncidentContextEvidenceEdge{{
		Slot: model.IncidentSlotCommit, TruthLabel: model.IncidentTruthExact,
		Value: map[string]string{"commit_sha": sha},
	}}
}

// TestReviewGrantPrelimitScopedReadsOnlyInGrantRows is the #11871
// acceptance test: one in-grant and many out-of-grant rows share the commit,
// and the scoped caller sees only the in-grant pull request and work item.
func TestReviewGrantPrelimitScopedReadsOnlyInGrantRows(t *testing.T) {
	ctx, db := openReviewGrantProofDB(t)
	ids := canonicalReviewGrantIDs(t)
	seedReviewGrantCorpus(t, ctx, db, ids)
	store := NewStore(db)
	scoped := scopedRuntimeContext([]string{ids.payments}, nil)

	pullRequests, err := store.readIncidentPullRequestsByCommit(scoped, reviewGrantSHAPos)
	if err != nil {
		t.Fatalf("scoped pull requests: %v", err)
	}
	if len(pullRequests) != 1 {
		t.Fatalf("scoped pull requests = %d rows, want 1 (the in-grant %s row)", len(pullRequests), reviewGrantSlugPayments)
	}
	if pullRequests[0].RepositoryFullName != reviewGrantSlugPayments {
		t.Fatalf("scoped pull request repository = %q, want %q", pullRequests[0].RepositoryFullName, reviewGrantSlugPayments)
	}

	workItems, err := store.readIncidentWorkItemsByKeys(scoped, []string{"PAY-1"})
	if err != nil {
		t.Fatalf("scoped work items: %v", err)
	}
	if len(workItems) != 1 {
		t.Fatalf("scoped work items = %d rows, want 1 (provider id 10001)", len(workItems))
	}
	if workItems[0].WorkItemID != "10001" {
		t.Fatalf("scoped work item id = %q, want 10001", workItems[0].WorkItemID)
	}

	edges, err := store.readIncidentReviewWorkItemEvidence(scoped, commitEdges(reviewGrantSHAPos))
	if err != nil {
		t.Fatalf("scoped review evidence: %v", err)
	}
	if len(edges) != 2 {
		t.Fatalf("scoped review edges = %d, want the pull-request edge plus the work-item edge", len(edges))
	}
	if edges[0].Slot != model.IncidentSlotPullRequest || edges[0].TruthLabel != model.IncidentTruthExact {
		t.Fatalf("first edge = %s/%s, want pull_request/exact", edges[0].Slot, edges[0].TruthLabel)
	}
	if got := edges[0].Value["repository_full_name"]; got != reviewGrantSlugPayments {
		t.Fatalf("pull-request edge repository = %q, want %q", got, reviewGrantSlugPayments)
	}
	if edges[1].Slot != model.IncidentSlotWorkItem || edges[1].TruthLabel != model.IncidentTruthDerived {
		t.Fatalf("second edge = %s/%s, want work_item/derived", edges[1].Slot, edges[1].TruthLabel)
	}
}

// TestReviewGrantPrelimitScopedMatchesSlugCaseInsensitively proves the
// LOWER(repo_slug) = LOWER(repository_full_name) bridge: the mixed-case PR
// authorizes through the lowercase repository fact.
func TestReviewGrantPrelimitScopedMatchesSlugCaseInsensitively(t *testing.T) {
	ctx, db := openReviewGrantProofDB(t)
	ids := canonicalReviewGrantIDs(t)
	seedReviewGrantCorpus(t, ctx, db, ids)
	store := NewStore(db)

	pullRequests, err := store.readIncidentPullRequestsByCommit(
		scopedRuntimeContext([]string{ids.payments}, nil), reviewGrantSHACase)
	if err != nil {
		t.Fatalf("scoped pull requests: %v", err)
	}
	if len(pullRequests) != 1 || !strings.EqualFold(pullRequests[0].RepositoryFullName, reviewGrantSlugPayments) {
		t.Fatalf("scoped pull requests = %+v, want the one mixed-case %s row", pullRequests, reviewGrantSlugPayments)
	}
}

// TestReviewGrantPrelimitUnscopedReadsStayComplete pins the unscoped
// behavior the fix must not change: no grant predicate applies, so the
// bounded page holds the earliest rows in existing order.
func TestReviewGrantPrelimitUnscopedReadsStayComplete(t *testing.T) {
	ctx, db := openReviewGrantProofDB(t)
	ids := canonicalReviewGrantIDs(t)
	seedReviewGrantCorpus(t, ctx, db, ids)
	store := NewStore(db)
	unscoped := context.Background()

	pullRequests, err := store.readIncidentPullRequestsByCommit(unscoped, reviewGrantSHAPos)
	if err != nil {
		t.Fatalf("unscoped pull requests: %v", err)
	}
	if len(pullRequests) != incidentRuntimeEvidenceLimit+1 {
		t.Fatalf("unscoped pull requests = %d rows, want the %d-row bounded page", len(pullRequests), incidentRuntimeEvidenceLimit+1)
	}
	for _, pr := range pullRequests {
		if pr.RepositoryFullName != reviewGrantSlugBilling {
			t.Fatalf("unscoped pull request repository = %q, want the earliest %q rows", pr.RepositoryFullName, reviewGrantSlugBilling)
		}
	}

	workItems, err := store.readIncidentWorkItemsByKeys(unscoped, []string{"PAY-1"})
	if err != nil {
		t.Fatalf("unscoped work items: %v", err)
	}
	if len(workItems) != incidentRuntimeEvidenceLimit+1 {
		t.Fatalf("unscoped work items = %d rows, want the %d-row bounded page", len(workItems), incidentRuntimeEvidenceLimit+1)
	}
}
