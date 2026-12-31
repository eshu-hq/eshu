// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationship

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #10823 S3 retention contract proof on disposable PostgreSQL through the real backfill fingerprint SQL and RelationshipStore claim-fenced activation: the reopen fingerprint stays byte-equal across a Rule A eligible resolved delete (superseded or row-less generation, no scope_generations row, no active pointer, no active generation row) while active rows are present, moves when an active resolved row is deleted and when an active relationship_generations row is deactivated or deleted, and a Rule A eligible generation with no live deployment_mapping claim is rejected by ActivateResolutionGenerationForClaim while a live-claim generation activates; gated by ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_POSTGRES_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	pgshared "github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
)

// Live proof of the #10823 S3 fingerprint contract. The reopen fingerprint
// (backfill.ResolvedInputDigestSQL over backfill.ResolvedInputRowsSQL) reads
// only resolved rows joined to an active relationship_generations row, so
// deleting the resolved rows of a Rule A eligible generation — no
// scope_generations row, no scope's active_generation_id, no active
// generation row — cannot move it, while deleting an active row or taking a
// generation out of the active set must. Activation is proven through the
// production claim-fenced path (crossrepo.ResolveClaimed reaches
// ActivateResolutionGenerationForClaim): an eligible generation carries no
// live deployment_mapping claim, so the fence rejects it.

type s3RetentionFixture struct {
	ctx   context.Context
	db    *sql.DB
	store *RelationshipStore
	at    time.Time
}

func openS3RetentionFixture(t *testing.T) *s3RetentionFixture {
	t.Helper()
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #10823 S3 retention fingerprint proof")
	}
	ctx := context.Background()
	db, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)
	return &s3RetentionFixture{
		ctx:   ctx,
		db:    db,
		store: NewRelationshipStore(pgshared.SQLDB{DB: db}),
		at:    time.Now().UTC().Truncate(time.Microsecond),
	}
}

func (f *s3RetentionFixture) exec(t *testing.T, query string, args ...any) sql.Result {
	t.Helper()
	result, err := f.db.ExecContext(f.ctx, query, args...)
	if err != nil {
		t.Fatalf("exec %.80q: %v", query, err)
	}
	return result
}

// scope inserts an ingestion scope; activeGenerationID may be empty (NULL).
func (f *s3RetentionFixture) scope(t *testing.T, scopeID, activeGenerationID string) {
	t.Helper()
	var active any
	if activeGenerationID != "" {
		active = activeGenerationID
	}
	f.exec(t, `INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'repository', 'git', $1, 'git', $1, $2, $2, 'active', $3, '{}'::jsonb)`, scopeID, f.at, active)
}

func (f *s3RetentionFixture) scopeGeneration(t *testing.T, scopeID, generationID, status string) {
	t.Helper()
	f.exec(t, `INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, is_delta, observed_at, ingested_at, status)
VALUES ($1, $2, 'snapshot', FALSE, $3, $3, $4)`, generationID, scopeID, f.at, status)
}

func (f *s3RetentionFixture) relGeneration(t *testing.T, scopeID, generationID, status string) {
	t.Helper()
	f.exec(t, `INSERT INTO relationship_generations (generation_id, scope, status, created_at, activated_at)
VALUES ($1, $2, $3, $4, $4)`, generationID, scopeID, status, f.at)
}

func (f *s3RetentionFixture) resolved(t *testing.T, id, generationID, sourceRepo, targetRepo string) {
	t.Helper()
	f.exec(t, `INSERT INTO resolved_relationships
  (resolved_id, generation_id, source_repo_id, target_repo_id, relationship_type,
   confidence, evidence_count, rationale, resolution_source, details)
VALUES ($1, $2, $3, $4, 'DEPLOYS_FROM', 0.9, 1, 's3 retention proof', 'inferred', '{}'::jsonb)`,
		id, generationID, sourceRepo, targetRepo)
}

// fingerprint renders the production reopen fingerprint two ways over the
// same repository set — ResolvedInputDigestSQL over ResolvedInputRowsSQL and
// the composed ResolvedInputFingerprintSQL — and fails if they disagree.
func (f *s3RetentionFixture) fingerprint(t *testing.T, repoIDs ...string) string {
	t.Helper()
	digestQuery := "SELECT " + backfill.ResolvedInputDigestSQL("input_row.resolved_id") +
		backfill.ResolvedInputRowsSQL("$1::text[]")
	var digest string
	if err := f.db.QueryRowContext(f.ctx, digestQuery, array.StringArray(repoIDs)).Scan(&digest); err != nil {
		t.Fatalf("fingerprint digest for %v: %v", repoIDs, err)
	}
	var composed string
	if err := f.db.QueryRowContext(f.ctx,
		"SELECT "+backfill.ResolvedInputFingerprintSQL("$1::text[]"), array.StringArray(repoIDs)).Scan(&composed); err != nil {
		t.Fatalf("fingerprint scalar for %v: %v", repoIDs, err)
	}
	if digest != composed {
		t.Fatalf("fingerprint renderings disagree for %v: digest %q vs scalar %q", repoIDs, digest, composed)
	}
	return digest
}

// eligible reports Rule A for one generation with the exact three
// predicates the S2 retention SQL asserts.
func (f *s3RetentionFixture) eligible(t *testing.T, generationID string) bool {
	t.Helper()
	var ok bool
	if err := f.db.QueryRowContext(f.ctx, `SELECT
  NOT EXISTS (SELECT 1 FROM scope_generations sg WHERE sg.generation_id = $1)
  AND NOT EXISTS (SELECT 1 FROM ingestion_scopes s WHERE s.active_generation_id = $1)
  AND NOT EXISTS (SELECT 1 FROM relationship_generations rg WHERE rg.generation_id = $1 AND rg.status = 'active')`,
		generationID).Scan(&ok); err != nil {
		t.Fatalf("Rule A eligibility of %s: %v", generationID, err)
	}
	return ok
}

func (f *s3RetentionFixture) resolvedCount(t *testing.T, generationID string) int64 {
	t.Helper()
	var n int64
	if err := f.db.QueryRowContext(f.ctx,
		`SELECT count(*) FROM resolved_relationships WHERE generation_id = $1`, generationID).Scan(&n); err != nil {
		t.Fatalf("count resolved of %s: %v", generationID, err)
	}
	return n
}

// s3EligibleDeleteSQL is the proof's own eligible delete. It is checked by
// the Rule A predicate checker before it runs, so the statement the live
// proof executes is the statement shape the contract allows.
const s3EligibleDeleteSQL = `DELETE FROM resolved_relationships AS resolved
WHERE resolved.generation_id = $1
  AND NOT EXISTS (SELECT 1 FROM scope_generations sg WHERE sg.generation_id = resolved.generation_id)
  AND NOT EXISTS (SELECT 1 FROM ingestion_scopes s WHERE s.active_generation_id = resolved.generation_id)
  AND NOT EXISTS (SELECT 1 FROM relationship_generations rg WHERE rg.generation_id = resolved.generation_id AND rg.status = 'active')`

func TestResolvedRelationshipsRetentionFingerprintLive(t *testing.T) {
	f := openS3RetentionFixture(t)

	if missing := checkResolvedDeleterPredicates(s3EligibleDeleteSQL); len(missing) != 0 {
		t.Fatalf("proof delete fails the Rule A checker: missing %v", missing)
	}

	// Active world: repo-a rows under an active generation. The scope's
	// pointer and scope_generations row keep this generation ineligible.
	f.scope(t, "s3-scope-active", "s3-gen-active")
	f.scopeGeneration(t, "s3-scope-active", "s3-gen-active", "active")
	f.relGeneration(t, "s3-scope-active", "s3-gen-active", "active")
	f.resolved(t, "s3-row-active-1", "s3-gen-active", "repo-a", "repo-z")
	f.resolved(t, "s3-row-active-2", "s3-gen-active", "repo-z", "repo-a")

	// Eligible generation with a superseded generation row, its resolved
	// rows touching the same read set (repo-a): invisible to the fingerprint
	// only because no active generation row joins them.
	f.scope(t, "s3-scope-old", "")
	f.relGeneration(t, "s3-scope-old", "s3-gen-old", "superseded")
	f.resolved(t, "s3-row-old-1", "s3-gen-old", "repo-a", "repo-y")
	f.resolved(t, "s3-row-old-2", "s3-gen-old", "repo-y", "repo-a")

	// Eligible generation with no relationship_generations row at all.
	f.resolved(t, "s3-row-norg-1", "s3-gen-norg", "repo-a", "repo-x")

	if f.eligible(t, "s3-gen-active") {
		t.Fatal("s3-gen-active is Rule A eligible, want ineligible (active generation with pointer and scope row)")
	}
	for _, gen := range []string{"s3-gen-old", "s3-gen-norg"} {
		if !f.eligible(t, gen) {
			t.Fatalf("%s is not Rule A eligible, want eligible", gen)
		}
	}

	before := f.fingerprint(t, "repo-a")
	if before == "" || before == reducercontract.EmptyResolvedReadFingerprint {
		t.Fatalf("fingerprint before eligible delete = %q, want a non-empty active set digest", before)
	}

	// Deleting every eligible resolved row leaves the fingerprint byte-equal
	// while the active rows stay.
	for _, gen := range []string{"s3-gen-old", "s3-gen-norg"} {
		result := f.exec(t, s3EligibleDeleteSQL, gen)
		deleted, err := result.RowsAffected()
		if err != nil || deleted == 0 {
			t.Fatalf("eligible delete of %s: affected=%d err=%v, want rows deleted", gen, deleted, err)
		}
		if n := f.resolvedCount(t, gen); n != 0 {
			t.Fatalf("resolved rows of %s = %d after eligible delete, want 0", gen, n)
		}
	}
	if after := f.fingerprint(t, "repo-a"); after != before {
		t.Fatalf("fingerprint moved across eligible delete: before %q, after %q", before, after)
	}
	if n := f.resolvedCount(t, "s3-gen-active"); n != 2 {
		t.Fatalf("active resolved rows = %d after eligible delete, want 2 untouched", n)
	}
	// The production fenced read agrees through the store.
	if _, _, _, fp, err := f.store.GetFingerprintedResolvedRelationshipsForReposWithRestrictedFence(f.ctx, []string{"repo-a"}); err != nil {
		t.Fatalf("restricted fingerprinted read: %v", err)
	} else if fp.Value != before {
		t.Fatalf("restricted read fingerprint = %q, want %q", fp.Value, before)
	}

	// The same statement refuses the active generation: its own predicates
	// are the authority, not the $1 the caller passes.
	if result := f.exec(t, s3EligibleDeleteSQL, "s3-gen-active"); mustAffected(t, result) != 0 {
		t.Fatal("eligible delete removed rows of the active generation")
	}

	// Deleting an active resolved row moves the fingerprint.
	f.exec(t, `DELETE FROM resolved_relationships WHERE resolved_id = 's3-row-active-1'`)
	if moved := f.fingerprint(t, "repo-a"); moved == before {
		t.Fatal("fingerprint did not move after deleting an active resolved row")
	}

	// Deactivating the active generation row empties the read set.
	f.exec(t, `UPDATE relationship_generations SET status = 'superseded' WHERE generation_id = 's3-gen-active'`)
	if emptied := f.fingerprint(t, "repo-a"); emptied != reducercontract.EmptyResolvedReadFingerprint {
		t.Fatalf("fingerprint after deactivation = %q, want %q", emptied, reducercontract.EmptyResolvedReadFingerprint)
	}

	// Deleting an active generation row outright also moves the fingerprint.
	f.scope(t, "s3-scope-delrg", "s3-gen-delrg")
	f.relGeneration(t, "s3-scope-delrg", "s3-gen-delrg", "active")
	f.resolved(t, "s3-row-delrg-1", "s3-gen-delrg", "repo-d", "repo-z")
	delBefore := f.fingerprint(t, "repo-d")
	f.exec(t, `DELETE FROM relationship_generations WHERE generation_id = 's3-gen-delrg'`)
	if delAfter := f.fingerprint(t, "repo-d"); delAfter == delBefore {
		t.Fatal("fingerprint did not move after deleting the active generation row")
	} else if delAfter != reducercontract.EmptyResolvedReadFingerprint {
		t.Fatalf("fingerprint after generation-row delete = %q, want %q", delAfter, reducercontract.EmptyResolvedReadFingerprint)
	}

	f.proveEligibleGenerationCannotActivate(t)
}

// proveEligibleGenerationCannotActivate drives the production claim-fenced
// activation: an eligible generation is rejected both with no work item at
// all and under another generation's live claim, and stays inactive, while
// a generation holding its own live claim activates through the same call —
// so the rejection is the fence biting, not a broken activation path.
func (f *s3RetentionFixture) proveEligibleGenerationCannotActivate(t *testing.T) {
	t.Helper()

	f.scope(t, "s3-scope-elig-act", "")
	f.relGeneration(t, "s3-scope-elig-act", "s3-gen-elig-act", "superseded")
	f.resolved(t, "s3-row-elig-1", "s3-gen-elig-act", "repo-e", "repo-z")
	if !f.eligible(t, "s3-gen-elig-act") {
		t.Fatal("s3-gen-elig-act is not Rule A eligible, want eligible")
	}
	empty := f.fingerprint(t, "repo-e")
	if empty != reducercontract.EmptyResolvedReadFingerprint {
		t.Fatalf("fingerprint of eligible generation = %q, want empty before activation attempts", empty)
	}

	// No work item at all.
	err := f.store.ActivateResolutionGenerationForClaim(f.ctx, "s3-gen-elig-act", "s3-scope-elig-act", "s3-no-such-work", f.at)
	if !errors.Is(err, reducercontract.ErrExecutionClaimRejected) {
		t.Fatalf("activation without a claim: err = %v, want ErrExecutionClaimRejected", err)
	}

	// A live claim for a different generation does not activate it either:
	// the fence requires the exact claimed deployment_mapping row of this
	// scope generation. (A work item cannot be seeded for the eligible
	// generation itself — fact_work_items.generation_id references
	// scope_generations, the row Rule A requires absent.)
	f.scope(t, "s3-scope-other", "s3-gen-other")
	f.scopeGeneration(t, "s3-scope-other", "s3-gen-other", "active")
	otherClaim := claimFingerprintGateItem(t, f.ctx, f.db, "s3-dm-other", "s3-scope-other", "s3-gen-other",
		reducercontract.DomainDeploymentMapping, f.at)
	err = f.store.ActivateResolutionGenerationForClaim(f.ctx, "s3-gen-elig-act", "s3-scope-elig-act",
		otherClaim.workItemID, otherClaim.claimedAt)
	if !errors.Is(err, reducercontract.ErrExecutionClaimRejected) {
		t.Fatalf("activation under another generation's claim: err = %v, want ErrExecutionClaimRejected", err)
	}

	active, err := f.store.IsGenerationActive(f.ctx, "s3-gen-elig-act")
	if err != nil || active {
		t.Fatalf("eligible generation active = %v, err = %v, want inactive after rejected activations", active, err)
	}
	if after := f.fingerprint(t, "repo-e"); after != empty {
		t.Fatalf("fingerprint moved across rejected activations: %q vs %q", after, empty)
	}

	// GREEN contrast: a live claimed deployment_mapping item activates its
	// generation through the same production call.
	f.scope(t, "s3-scope-live", "s3-gen-live")
	f.scopeGeneration(t, "s3-scope-live", "s3-gen-live", "active")
	f.resolved(t, "s3-row-live-1", "s3-gen-live", "repo-f", "repo-z")
	claim := claimFingerprintGateItem(t, f.ctx, f.db, "s3-dm-live", "s3-scope-live", "s3-gen-live",
		reducercontract.DomainDeploymentMapping, f.at)
	if err := f.store.ActivateResolutionGenerationForClaim(f.ctx, "s3-gen-live", "s3-scope-live",
		claim.workItemID, claim.claimedAt); err != nil {
		t.Fatalf("activation under a live claim: %v", err)
	}
	active, err = f.store.IsGenerationActive(f.ctx, "s3-gen-live")
	if err != nil || !active {
		t.Fatalf("live-claim generation active = %v, err = %v, want active", active, err)
	}
	if live := f.fingerprint(t, "repo-f"); live == reducercontract.EmptyResolvedReadFingerprint || live == "" {
		t.Fatalf("fingerprint after live activation = %q, want the activated row's digest", live)
	}
}

func mustAffected(t *testing.T, result sql.Result) int64 {
	t.Helper()
	n, err := result.RowsAffected()
	if err != nil {
		t.Fatalf("rows affected: %v", err)
	}
	return n
}
