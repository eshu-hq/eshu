// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package trustchain

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factsidentity "github.com/eshu-hq/eshu/go/internal/facts/identity"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// secretsIAMScaleBeforeStatement is the pre-fix expansion statement
// frozen verbatim from commit 75d6074b4b
// (go/internal/storage/postgres/secret/trustchain/evidence_loader.go,
// listActiveSecretsIAMTrustChainFactsQuery at that commit), following
// the derived-legacy-statement pattern of the deferred-trigger and
// stamped-summary scale proofs: the before and after statements run
// on the same seeded rows in the same test. The pre-fix loader had
// no seed-generation exclusion, so set equality subtracts the seed
// generation's fact ids from the before result.
const secretsIAMScaleBeforeStatement = `
SELECT
    fact.fact_id,
    fact.scope_id,
    fact.generation_id,
    fact.fact_kind,
    fact.stable_fact_key,
    fact.schema_version,
    fact.collector_kind,
    fact.fencing_token,
    fact.source_confidence,
    fact.source_system,
    fact.source_fact_key,
    COALESCE(fact.source_uri, ''),
    COALESCE(fact.source_record_id, ''),
    fact.observed_at,
    fact.is_tombstone,
    fact.payload
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
WHERE fact.fact_kind = ANY($1::text[])
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'
  AND (
      fact.payload->>'service_account_join_key' = ANY($2::text[])
      OR fact.payload->'bound_service_account_join_keys' ?| $2::text[]
      OR fact.payload->>'role_arn' = ANY($3::text[])
      OR fact.payload->>'principal_arn' = ANY($3::text[])
      OR fact.payload->>'web_identity_subject_fingerprint' = ANY($4::text[])
      OR fact.payload->'web_identity_subject_fingerprints' ?| $4::text[]
      OR fact.payload->>'policy_join_key' = ANY($5::text[])
      OR fact.payload->'token_policy_join_keys' ?| $5::text[]
      OR fact.payload->>'kv_path_fingerprint' = ANY($6::text[])
      OR fact.payload->>'principal_fingerprint' = ANY($7::text[])
      OR fact.payload->>'target_principal_fingerprint' = ANY($7::text[])
      OR fact.payload->>'gcp_service_account_email_digest' = ANY($8::text[])
      OR fact.payload->>'target_service_account_email_digest' = ANY($8::text[])
      OR fact.payload->>'gcp_workload_identity_subject_fingerprint' = ANY($4::text[])
  )
  AND (
    $9::timestamptz IS NULL
    OR (fact.observed_at, fact.fact_id) > ($9::timestamptz, $10::text)
  )
ORDER BY fact.observed_at ASC, fact.fact_id ASC
LIMIT $11
`

func drainSecretsIAMScaleAfter(
	ctx context.Context,
	store EvidenceLoader,
	anchors secretsIAMTrustChainAnchors,
	seedScope string,
	seedGen string,
) ([]string, error) {
	loaded, err := store.listActiveSecretsIAMTrustChainFacts(ctx, anchors, seedScope, seedGen)
	if err != nil {
		return nil, fmt.Errorf("list active secrets/IAM trust-chain facts: %w", err)
	}
	ids := make([]string, 0, len(loaded))
	for _, envelope := range loaded {
		ids = append(ids, envelope.FactID)
	}
	return ids, nil
}

// drainSecretsIAMScaleBefore pages the frozen pre-fix statement with
// a large page limit so set equality pays one full scan instead of
// one scan per production page. It runs with statement_timeout = 0
// (bounded only by ctx) so set equality is never silently skipped on
// a 120s timeout; the 120s cap applies to timing trials and EXPLAIN
// ANALYZE only.
func drainSecretsIAMScaleBefore(
	ctx context.Context,
	db *sql.DB,
	anchors secretsIAMTrustChainAnchors,
) (ids []string, err error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, fmt.Errorf("acquire before-statement connection: %w", err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, "SET statement_timeout = 0"); err != nil {
		return nil, fmt.Errorf("disable statement_timeout for equality drain: %w", err)
	}
	defer func() {
		resetCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, resetErr := conn.ExecContext(resetCtx, "RESET statement_timeout"); resetErr != nil && err == nil {
			ids, err = nil, fmt.Errorf("reset statement_timeout after equality drain: %w", resetErr)
		}
	}()
	var cursorObservedAt *time.Time
	var cursorFactID string
	for {
		page, err := querySecretsIAMScaleBeforePage(ctx, conn, anchors, cursorObservedAt, cursorFactID, 100000)
		if err != nil {
			return nil, err
		}
		for _, envelope := range page {
			ids = append(ids, envelope.FactID)
		}
		if len(page) < 100000 {
			return ids, nil
		}
		last := page[len(page)-1]
		observedAt := last.ObservedAt.UTC()
		cursorObservedAt = &observedAt
		cursorFactID = last.FactID
	}
}

func querySecretsIAMScaleBeforePage(
	ctx context.Context,
	conn *sql.Conn,
	anchors secretsIAMTrustChainAnchors,
	cursorObservedAt *time.Time,
	cursorFactID string,
	limit int,
) ([]facts.Envelope, error) {
	var cursor any
	if cursorObservedAt != nil {
		cursor = cursorObservedAt.UTC()
	}
	rows, err := conn.QueryContext(ctx, secretsIAMScaleBeforeStatement,
		factsidentity.SecretsIAMFactKinds(),
		anchors.serviceAccountJoinKeys.values(),
		anchors.roleARNs.values(),
		anchors.webIdentitySubjectFingerprints.values(),
		anchors.vaultPolicyJoinKeys.values(),
		anchors.vaultKVPathFingerprints.values(),
		anchors.gcpPrincipalFingerprints.values(),
		anchors.gcpServiceAccountEmailDigests.values(),
		cursor,
		cursorFactID,
		limit,
	)
	if err != nil {
		return nil, fmt.Errorf("run before statement: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var loaded []facts.Envelope
	for rows.Next() {
		envelope, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("run before statement: %w", scanErr)
		}
		loaded = append(loaded, envelope)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("run before statement: %w", err)
	}
	return loaded, nil
}

// timeSecretsIAMScaleAfterPages times one first-page execution of the
// new statement and, when wantCursor is set, the cursor page that
// follows it. It returns the first page's fact ids for count checks.
func timeSecretsIAMScaleAfterPages(
	ctx context.Context,
	t *testing.T,
	store EvidenceLoader,
	anchors secretsIAMTrustChainAnchors,
	seedScope string,
	seedGen string,
	wantCursor bool,
) (time.Duration, []string, time.Duration) {
	t.Helper()
	started := time.Now()
	page, err := store.listActiveSecretsIAMTrustChainFactsPage(
		ctx, anchors, seedScope, seedGen, nil, "")
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("new first page: %v", err)
	}
	ids := make([]string, 0, len(page))
	for _, envelope := range page {
		ids = append(ids, envelope.FactID)
	}
	if !wantCursor {
		return elapsed, ids, 0
	}
	if len(page) == 0 {
		t.Fatal("new first page returned no rows, cannot time cursor page")
	}
	last := page[len(page)-1]
	cursorObservedAt := last.ObservedAt.UTC()
	started = time.Now()
	cursorPage, err := store.listActiveSecretsIAMTrustChainFactsPage(
		ctx, anchors, seedScope, seedGen, &cursorObservedAt, last.FactID)
	cursorElapsed := time.Since(started)
	if err != nil {
		t.Fatalf("new cursor page: %v", err)
	}
	if len(cursorPage) != pgshared.ListFactsByKindPageSize {
		t.Fatalf("new cursor page returned %d facts, want full page %d",
			len(cursorPage), pgshared.ListFactsByKindPageSize)
	}
	return elapsed, ids, cursorElapsed
}

// timeSecretsIAMScaleBeforePages times one first-page execution of
// the frozen pre-fix statement at the production page size, plus its
// cursor page when wantCursor is set, under statement_timeout =
// 120s. A timeout error is returned wrapped so errors.As still sees
// the *pgconn.PgError and the caller records ">120s" instead of
// failing. cursorFailed is true only when the first page completed
// and the cursor page failed.
func timeSecretsIAMScaleBeforePages(
	ctx context.Context,
	db *sql.DB,
	anchors secretsIAMTrustChainAnchors,
	wantCursor bool,
) (firstElapsed time.Duration, cursorElapsed time.Duration, cursorFailed bool, err error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return 0, 0, false, fmt.Errorf("acquire before-statement connection: %w", err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, "SET statement_timeout = '120s'"); err != nil {
		return 0, 0, false, fmt.Errorf("set statement_timeout: %w", err)
	}
	defer func() {
		resetCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, resetErr := conn.ExecContext(resetCtx, "RESET statement_timeout"); resetErr != nil && err == nil {
			err = fmt.Errorf("reset statement_timeout after before timing: %w", resetErr)
		}
	}()

	started := time.Now()
	page, err := querySecretsIAMScaleBeforePage(
		ctx, conn, anchors, nil, "", pgshared.ListFactsByKindPageSize)
	elapsed := time.Since(started)
	if err != nil {
		return 0, 0, false, err
	}
	if !wantCursor {
		return elapsed, 0, false, nil
	}
	if len(page) == 0 {
		return elapsed, 0, true, fmt.Errorf("before first page returned no rows, cannot time cursor page")
	}
	last := page[len(page)-1]
	cursorObservedAt := last.ObservedAt.UTC()
	started = time.Now()
	if _, err := querySecretsIAMScaleBeforePage(
		ctx, conn, anchors, &cursorObservedAt, last.FactID, pgshared.ListFactsByKindPageSize); err != nil {
		return elapsed, 0, true, err
	}
	return elapsed, time.Since(started), false, nil
}

// isSecretsIAMScaleStatementTimeout reports whether err wraps a
// PostgreSQL server-side statement_timeout (SQLSTATE 57014 with a
// statement-timeout message, distinguishing it from user/context
// cancellation).
func isSecretsIAMScaleStatementTimeout(err error) bool {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return false
	}
	return pgErr.Code == "57014" &&
		strings.Contains(strings.ToLower(pgErr.Message), "statement timeout")
}

// formatSecretsIAMScaleBeforeSummary formats median and min..max
// spread for the before statement trials, treating timed-out trials
// as ">120s" rather than dropping them.
func formatSecretsIAMScaleBeforeSummary(
	samples []time.Duration,
	timedOutCount int,
) (string, string) {
	if len(samples) == 0 {
		if timedOutCount > 0 {
			return ">120s", ">120s..>120s"
		}
		return "n/a", "n/a"
	}
	ordered := append([]time.Duration(nil), samples...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i] < ordered[j] })
	minLabel := ordered[0].String()
	maxLabel := ordered[len(ordered)-1].String()
	if timedOutCount > 0 {
		maxLabel = ">120s"
	}
	total := len(ordered) + timedOutCount
	mid := total / 2
	medianLabel := ">120s"
	if mid < len(ordered) {
		medianLabel = ordered[mid].String()
	}
	return medianLabel, minLabel + ".." + maxLabel
}

func secretsIAMScaleSeedGenerationIDs(
	ctx context.Context,
	t *testing.T,
	db *sql.DB,
	seedScope string,
	seedGen string,
) map[string]struct{} {
	t.Helper()
	rows, err := db.QueryContext(ctx, `
SELECT fact_id FROM fact_records WHERE scope_id = $1 AND generation_id = $2`,
		seedScope, seedGen)
	if err != nil {
		t.Fatalf("list seed generation fact ids: %v", err)
	}
	defer func() { _ = rows.Close() }()
	ids := map[string]struct{}{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan seed generation fact id: %v", err)
		}
		ids[id] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read seed generation fact ids: %v", err)
	}
	return ids
}

// assertSecretsIAMScaleIDsEqual requires a 0/0 set difference both
// ways between (before ids minus seed-generation ids) and after ids.
func assertSecretsIAMScaleIDsEqual(
	t *testing.T,
	shapeName string,
	beforeIDs []string,
	seedGenIDs map[string]struct{},
	afterIDs []string,
) {
	t.Helper()
	beforeMinusSeed := map[string]struct{}{}
	for _, id := range beforeIDs {
		if _, isSeed := seedGenIDs[id]; !isSeed {
			beforeMinusSeed[id] = struct{}{}
		}
	}
	afterSet := map[string]struct{}{}
	for _, id := range afterIDs {
		if _, dup := afterSet[id]; dup {
			t.Fatalf("%s: new statement returned fact %q more than once", shapeName, id)
		}
		afterSet[id] = struct{}{}
	}
	var onlyBefore, onlyAfter []string
	for id := range beforeMinusSeed {
		if _, ok := afterSet[id]; !ok {
			onlyBefore = append(onlyBefore, id)
		}
	}
	for id := range afterSet {
		if _, ok := beforeMinusSeed[id]; !ok {
			onlyAfter = append(onlyAfter, id)
		}
	}
	sort.Strings(onlyBefore)
	sort.Strings(onlyAfter)
	if len(onlyBefore) != 0 || len(onlyAfter) != 0 {
		t.Fatalf("%s: before-minus-seed vs after set difference is %d/%d, want 0/0 (only-before sample %v, only-after sample %v)",
			shapeName, len(onlyBefore), len(onlyAfter),
			sampleStrings(onlyBefore), sampleStrings(onlyAfter))
	}
	t.Logf("%s: before ids=%d, before minus seed generation=%d, after=%d, difference 0/0",
		shapeName, len(beforeIDs), len(beforeMinusSeed), len(afterSet))
}

func sampleStrings(values []string) []string {
	if len(values) > 5 {
		return values[:5]
	}
	return values
}

// secretsIAMScaleAnchors builds the full-size query anchor arrays
// so every array the statement binds ($1-$7) is non-empty and all
// 14 OR arms are evaluated on each non-matching active index row. The matching values are the
// same strings the server-side seed generates: service-account keys
// sha256:sa-0..255, role ARNs
// arn:aws:iam::123456789012:role/scale-0..39, web-identity subjects
// sha256:sub-0..71, vault policy join keys sha256:pol-0..3 (one per
// seeded vault auth role), and KV path fingerprints sha256:kv-0..1.
// No fixture row carries a GCP anchor field, so the two GCP arrays
// hold deterministic non-matching sentinels: arms 10-13 (and arm 14,
// whose subject array matches only through its AWS field) are
// evaluated against non-empty arrays but match no seeded row. The
// same is true of the principal_arn and subject-array arms (4 and
// 6), whose payload fields no fixture row carries; the seven arms
// with matching fixture rows are 1, 2, 3, 5, 7, 8, and 9.
func secretsIAMScaleAnchors() secretsIAMTrustChainAnchors {
	anchors := emptySecretsIAMTrustChainAnchors()
	for i := range secretsIAMScaleSAKeys {
		anchors.serviceAccountJoinKeys.add("sha256:sa-" + strconv.Itoa(i))
	}
	for i := range secretsIAMScaleRoleARNs {
		anchors.roleARNs.add("arn:aws:iam::123456789012:role/scale-" + strconv.Itoa(i))
	}
	for i := range secretsIAMScaleSubjects {
		anchors.webIdentitySubjectFingerprints.add("sha256:sub-" + strconv.Itoa(i))
	}
	for i := range secretsIAMScaleVaultRoles {
		anchors.vaultPolicyJoinKeys.add("sha256:pol-" + strconv.Itoa(i))
	}
	for i := range 2 {
		anchors.vaultKVPathFingerprints.add("sha256:kv-" + strconv.Itoa(i))
	}
	for i := range 4 {
		anchors.gcpPrincipalFingerprints.add("sha256:scale-nomatch-gcp-principal-" + strconv.Itoa(i))
		anchors.gcpServiceAccountEmailDigests.add("sha256:scale-nomatch-gcp-email-" + strconv.Itoa(i))
	}
	return anchors
}
