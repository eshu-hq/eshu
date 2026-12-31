// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package trustchain

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// Full-mode budgets and explicit timing plan_cache_mode for the scaled
// #12614 proof. Each new-statement median and max trial is bounded over
// the alternating A/B trials on the same rows under an explicitly set
// and logged plan_cache_mode.
const (
	secretsIAMScaleStatementBudget     = 12 * time.Second
	secretsIAMScaleS3Budget            = 360 * time.Second
	secretsIAMScaleMaxLoad1            = 8.0
	secretsIAMScaleTimingPlanCacheMode = "force_generic_plan"
	secretsIAMScaleFirstParamTypes     = "text[], text[], text[], text[], text[], text[], text[], text[], text, text, int"
	secretsIAMScaleCursorParamTypes    = "text[], text[], text[], text[], text[], text[], text[], text[], text, text, timestamptz, text, int"
)

// TestSecretsIAMTrustChainExpansionScaledBeforeAfterLive is the scaled
// before/after live Postgres proof for the #12614 secrets/IAM
// trust-chain expansion read. The planner proof in
// TestSecretsIAMTrustChainExpansionUsesPartialIndexLive pins predicate
// provability at small density; this test seeds at or above density
// measured on a QA replica (operator-local record): six retained
// generations of one kubernetes_live-style scope, four other active
// kubernetes_live scopes carrying non-matching trust rows, and every
// bound anchor array non-empty (secretsIAMScaleAnchors), so all 14
// OR arms are evaluated on each non-matching active index row; seven of those
// arms also have matching fixture rows, and the rest match none. A
// decoy population spans 9,500 active scopes. It runs the pre-fix
// statement frozen at commit 75d6074b4b and the new partial-index
// statements on the same rows, and requires identical fact sets (0/0),
// a rows-examined bound of the partial index size (exact full-index
// traversal for S1), and the pinned plan under generic plans.
//
// Full mode (ESHU_TEST_SECRETS_IAM_SCALE_FULL=1) scales only the decoy
// count (10M instead of 1M rows) and the trial count (5 instead of 1),
// and adds latency budgets (median and max <= 12s per statement, S3 <=
// 360s, host load1 < 8.0). Full-mode on-disk size estimate: 10M decoy
// rows at about 320 bytes per tuple is about 3.2 GB of heap, plus about
// 2.5 GB across the primary key and the three wide fact_records
// indexes, so roughly 6 GB total, well under 30 GB.
//
// Full mode exceeds the default 10m go test timeout (10M-row seed,
// unbounded before-statement equality drain, 5 A/B trials with 120s
// before caps, and S3); pass an explicit -timeout (for example
// `go test -v -count=1 -timeout=120m -run '^TestSecretsIAMTrustChainExpansionScaledBeforeAfterLive$' ./internal/storage/postgres/`).
func TestSecretsIAMTrustChainExpansionScaledBeforeAfterLive(t *testing.T) {
	// The postgres-scheduled disposable_storage job sets this pair with
	// its DISPOSABLE opt-in instead of ESHU_POSTGRES_TEST_DSN, so bridge
	// it onto the local-run variable like the planner proof does.
	if bridged := strings.TrimSpace(os.Getenv("ESHU_TEST_SECRETS_IAM_EXPANSION_POSTGRES_DSN")); bridged != "" {
		if os.Getenv("ESHU_TEST_SECRETS_IAM_EXPANSION_POSTGRES_DISPOSABLE") != "1" {
			t.Fatal("ESHU_TEST_SECRETS_IAM_EXPANSION_POSTGRES_DSN is set without ESHU_TEST_SECRETS_IAM_EXPANSION_POSTGRES_DISPOSABLE=1")
		}
		t.Setenv("ESHU_POSTGRES_TEST_DSN", bridged)
	}
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to run the live #12614 scaled secrets/IAM expansion proof")
	}

	fullMode := os.Getenv("ESHU_TEST_SECRETS_IAM_SCALE_FULL") == "1"
	decoyRows := secretsIAMScaleCIDecoyRows
	trials := 1
	if fullMode {
		decoyRows = secretsIAMScaleFullDecoyRows
		trials = 5
	}
	// One generous ceiling for both modes; the go test -timeout of the
	// invoking lane is the operative bound in CI and full runs.
	ctxTimeout := 120 * time.Minute
	load := &secretsIAMScaleLoadWatch{enabled: fullMode}
	load.sample(t, "start")

	const schema = "eshu_12614_secrets_iam_scale_live"
	adminDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open Postgres: %v", err)
	}
	adminDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = adminDB.Close() })

	ctx, cancel := context.WithTimeout(t.Context(), ctxTimeout)
	defer cancel()
	// The full bootstrap runs an unqualified CREATE EXTENSION pg_trgm. Pin
	// the extension to public first (#9572) and keep public on the
	// search_path, so the trigram opclasses resolve even when an earlier test
	// in the same scheduled group already installed the extension.
	postgresproof.InstallTrigramExtension(ctx, t, adminDB)
	// CREATE EXTENSION IF NOT EXISTS is a no-op when a leaked schema
	// already owns pg_trgm; fail loudly rather than lose gin_trgm_ops.
	var trgmSchema string
	if err := adminDB.QueryRowContext(ctx, `
SELECT n.nspname FROM pg_extension AS e
JOIN pg_namespace AS n ON n.oid = e.extnamespace WHERE e.extname = 'pg_trgm'`).Scan(&trgmSchema); err != nil {
		t.Fatalf("read pg_trgm extension schema: %v", err)
	}
	if trgmSchema != "public" {
		t.Fatalf("pg_trgm is installed in schema %q, want public; a leaked schema owns the extension, rerun on a clean server", trgmSchema)
	}
	if _, err := adminDB.ExecContext(ctx, "DROP SCHEMA IF EXISTS "+schema+" CASCADE; CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create isolated proof schema: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cleanupCancel()
		if _, err := adminDB.ExecContext(cleanupCtx, "DROP SCHEMA IF EXISTS "+schema+" CASCADE"); err != nil {
			t.Errorf("drop isolated proof schema: %v", err)
		}
	})

	parsedDSN, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse Postgres DSN: %v", err)
	}
	query := parsedDSN.Query()
	query.Set("search_path", schema+",public")
	parsedDSN.RawQuery = query.Encode()
	db, err := sql.Open("pgx", parsedDSN.String())
	if err != nil {
		t.Fatalf("open isolated Postgres schema: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })

	seedStarted := time.Now()
	stats := seedSecretsIAMScaleFixture(ctx, t, db, decoyRows)
	t.Logf("scale seed: full=%v decoys=%d seed_trust_rows=%d other_active_trust_rows=%d n_idx=%d elapsed=%s",
		fullMode, decoyRows, stats.TrustRows, stats.OtherActiveTrustRows, stats.IndexRows, time.Since(seedStarted))
	load.sample(t, "after seed")

	store := NewEvidenceLoader(postgres.SQLDB{DB: db}, factstore.NewFactStore(postgres.SQLDB{DB: db}))
	anchors := secretsIAMScaleAnchors()
	t.Logf("anchor arrays: service_account=%d role_arn=%d subject=%d policy=%d kv=%d gcp_principal=%d gcp_email=%d",
		len(anchors.serviceAccountJoinKeys), len(anchors.roleARNs),
		len(anchors.webIdentitySubjectFingerprints), len(anchors.vaultPolicyJoinKeys),
		len(anchors.vaultKVPathFingerprints), len(anchors.gcpPrincipalFingerprints),
		len(anchors.gcpServiceAccountEmailDigests))

	// Accuracy first: drain the frozen pre-fix statement once with no
	// statement_timeout on the immutable seeded fixture. Because the
	// pre-fix statement takes only anchors (no seed-scope exclusion),
	// both shapes compare against this exact before-set minus their own
	// seed generation, and set equality is never skipped.
	beforeDrainStarted := time.Now()
	beforeIDs, beforeErr := drainSecretsIAMScaleBefore(ctx, db, anchors)
	if beforeErr != nil {
		t.Fatalf("drain before statement for set equality: %v", beforeErr)
	}
	t.Logf("before equality drain: ids=%d elapsed=%s", len(beforeIDs), time.Since(beforeDrainStarted))
	load.sample(t, "after before equality drain")

	// S1 sparse: the seed generation is the active kubernetes
	// generation, so the full anchor arrays traverse the whole partial
	// index (including 4,800 non-matching active rows in other scopes)
	// and only the vault auth roles, their ACL policies, and the KV
	// metadata match (policy and KV anchors are the seeded join keys).
	// S2 paged: the vault generation is the excluded seed, so every
	// active kubernetes seed row matches and the read must page.
	shapes := []secretsIAMScaleShape{
		{
			name:                   "S1 sparse",
			seedScope:              secretsIAMScaleSeedScope,
			seedGen:                secretsIAMScaleActiveGen,
			wantIDs:                stats.SparseWantIDs + stats.VaultPolicyRows + stats.VaultKVRows,
			wantCursor:             false,
			wantFullIndexTraversal: true,
		},
		{
			name:                   "S2 paged",
			seedScope:              secretsIAMScaleVaultScope,
			seedGen:                secretsIAMScaleVaultGen,
			wantIDs:                stats.PagedWantIDs,
			wantCursor:             true,
			wantFullIndexTraversal: false,
		},
	}
	for _, shape := range shapes {
		runSecretsIAMScaleShape(ctx, t, db, store, shape, anchors, beforeIDs, stats, trials, fullMode, load)
	}

	// S3: the full loader from the kubernetes seed generation. Pass 1
	// finds the vault auth roles, pass 2 their ACL policies, pass 3
	// the KV metadata, so expansion takes at least two passes.
	resetS3Mode := setSecretsIAMScalePlanCacheMode(ctx, t, db, "S3 full load", secretsIAMScaleTimingPlanCacheMode)
	defer resetS3Mode()
	loadStarted := time.Now()
	envelopes, loadStats, err := store.LoadSecretsIAMTrustChainEvidence(ctx, reducercontract.Intent{
		ScopeID:      secretsIAMScaleSeedScope,
		GenerationID: secretsIAMScaleActiveGen,
		Domain:       reducer.DomainSecretsIAMTrustChain,
	})
	loadElapsed := time.Since(loadStarted)
	if err != nil {
		t.Fatalf("S3 LoadSecretsIAMTrustChainEvidence() error = %v, want nil", err)
	}
	if got, want := loadStats.SeedFactCount, secretsIAMScaleRowsPerGen; got != want {
		t.Fatalf("S3 SeedFactCount = %d, want %d", got, want)
	}
	wantLoaded := secretsIAMScaleRowsPerGen + stats.SparseWantIDs + stats.VaultPolicyRows + stats.VaultKVRows
	if got := loadStats.LoadedFactCount; got != wantLoaded {
		t.Fatalf("S3 LoadedFactCount = %d, want %d", got, wantLoaded)
	}
	if got := len(envelopes); got != wantLoaded {
		t.Fatalf("S3 len(envelopes) = %d, want %d", got, wantLoaded)
	}
	if loadStats.ExpansionPasses < 2 {
		t.Fatalf("S3 ExpansionPasses = %d, want >= 2", loadStats.ExpansionPasses)
	}
	seenIDs := make(map[string]struct{}, len(envelopes))
	for _, envelope := range envelopes {
		if _, dup := seenIDs[envelope.FactID]; dup {
			t.Fatalf("S3 returned fact %q more than once", envelope.FactID)
		}
		seenIDs[envelope.FactID] = struct{}{}
	}
	t.Logf("S3 full load: seed=%d loaded=%d passes=%d truncated=%v elapsed=%s",
		loadStats.SeedFactCount, loadStats.LoadedFactCount,
		loadStats.ExpansionPasses, loadStats.Truncated, loadElapsed)
	if loadStats.Truncated {
		t.Fatalf("S3 full load reported Truncated=true after %d passes, want a full expansion", loadStats.ExpansionPasses)
	}
	if fullMode && loadElapsed > secretsIAMScaleS3Budget {
		t.Fatalf("S3 full load took %s, want <= %s", loadElapsed, secretsIAMScaleS3Budget)
	}
	load.sample(t, "end")
	load.assertWithin(t)
}

type secretsIAMScaleShape struct {
	name                   string
	seedScope              string
	seedGen                string
	wantIDs                int
	wantCursor             bool
	wantFullIndexTraversal bool
}

func runSecretsIAMScaleShape(
	ctx context.Context,
	t *testing.T,
	db *sql.DB,
	store EvidenceLoader,
	shape secretsIAMScaleShape,
	anchors secretsIAMTrustChainAnchors,
	beforeIDs []string,
	stats secretsIAMScaleStats,
	trials int,
	fullMode bool,
	load *secretsIAMScaleLoadWatch,
) {
	t.Helper()

	shapeKey := strings.ToLower(shape.name[:2])
	afterIDs, err := drainSecretsIAMScaleAfter(ctx, store, anchors, shape.seedScope, shape.seedGen)
	if err != nil {
		t.Fatalf("%s: drain new statement: %v", shape.name, err)
	}
	if got, want := len(afterIDs), shape.wantIDs; got != want {
		t.Fatalf("%s: new statement returned %d facts, want %d", shape.name, got, want)
	}
	seedGenIDs := secretsIAMScaleSeedGenerationIDs(ctx, t, db, shape.seedScope, shape.seedGen)
	assertSecretsIAMScaleIDsEqual(t, shape.name, beforeIDs, seedGenIDs, afterIDs)
	load.sample(t, shape.name+" equality")

	var cursorObservedAt *time.Time
	var cursorFactID string
	var cursorArgs string
	if shape.wantCursor {
		page1, pageErr := store.listActiveSecretsIAMTrustChainFactsPage(
			ctx, anchors, shape.seedScope, shape.seedGen, nil, "")
		if pageErr != nil {
			t.Fatalf("%s: load page 1 for cursor proof: %v", shape.name, pageErr)
		}
		if len(page1) != pgshared.ListFactsByKindPageSize {
			t.Fatalf("%s: page 1 returned %d facts, want %d", shape.name, len(page1), pgshared.ListFactsByKindPageSize)
		}
		last := page1[len(page1)-1]
		ts := last.ObservedAt.UTC()
		cursorObservedAt = &ts
		cursorFactID = last.FactID
		cursorPrefix := fmt.Sprintf("TIMESTAMPTZ '%s', '%s', ",
			ts.Format(time.RFC3339Nano), strings.ReplaceAll(cursorFactID, "'", "''"))
		cursorArgs = secretsIAMScaleExecuteArgs(anchors, shape.seedScope, shape.seedGen, cursorPrefix)
	}

	// Plan shape under both plan cache modes, after six executions of a
	// prepared statement, reusing the planner proof's helper.
	firstArgs := secretsIAMScaleExecuteArgs(anchors, shape.seedScope, shape.seedGen, "")
	for _, mode := range []string{"auto", "force_generic_plan"} {
		assertSecretsIAMExpansionPlan(ctx, t, db, mode,
			"scale_"+shapeKey+"_first", listActiveSecretsIAMTrustChainFactsQuery,
			secretsIAMScaleFirstParamTypes, firstArgs)
	}
	if shape.wantCursor {
		for _, mode := range []string{"auto", "force_generic_plan"} {
			assertSecretsIAMExpansionPlan(ctx, t, db, mode,
				"scale_"+shapeKey+"_cursor", listActiveSecretsIAMTrustChainFactsCursorQuery,
				secretsIAMScaleCursorParamTypes, cursorArgs)
		}
	}

	// Generic-plan EXPLAIN (ANALYZE, BUFFERS) metrics after six
	// executions under force_generic_plan.
	plan := explainSecretsIAMScaleGenericPlan(ctx, t, db,
		"scale_"+shapeKey+"_first_explain", listActiveSecretsIAMTrustChainFactsQuery,
		secretsIAMScaleFirstParamTypes, firstArgs)
	examined := secretsIAMScaleRowsExamined(t, plan)
	t.Logf("%s: generic first-page rows examined=%d n_idx=%d shared_buffers(hit+read)=%d limiting_node=%s",
		shape.name, examined, stats.IndexRows, plan.SharedBuffers, plan.LimitingNode)
	t.Logf("%s: generic first-page EXPLAIN (ANALYZE, BUFFERS):\n%s", shape.name, plan.Text)
	if examined > stats.IndexRows {
		t.Fatalf("%s: rows examined %d exceeds partial index rows %d\n%s",
			shape.name, examined, stats.IndexRows, plan.Text)
	}
	if shape.wantFullIndexTraversal && examined != stats.IndexRows {
		t.Fatalf("%s: expected full index traversal examined=%d to equal partial index rows %d\n%s",
			shape.name, examined, stats.IndexRows, plan.Text)
	}
	if shape.wantCursor {
		cursorPlan := explainSecretsIAMScaleGenericPlan(ctx, t, db,
			"scale_"+shapeKey+"_cursor_explain", listActiveSecretsIAMTrustChainFactsCursorQuery,
			secretsIAMScaleCursorParamTypes, cursorArgs)
		cursorExamined := secretsIAMScaleRowsExamined(t, cursorPlan)
		t.Logf("%s: generic cursor-page rows examined=%d n_idx=%d shared_buffers(hit+read)=%d limiting_node=%s",
			shape.name, cursorExamined, stats.IndexRows, cursorPlan.SharedBuffers, cursorPlan.LimitingNode)
		t.Logf("%s: generic cursor-page EXPLAIN (ANALYZE, BUFFERS):\n%s", shape.name, cursorPlan.Text)
		if cursorExamined > stats.IndexRows {
			t.Fatalf("%s: cursor rows examined %d exceeds partial index rows %d\n%s",
				shape.name, cursorExamined, stats.IndexRows, cursorPlan.Text)
		}
		explainSecretsIAMScaleBefore(ctx, t, db, shape.name+" cursor",
			"scale_"+shapeKey+"_before_cursor_explain", anchors, cursorObservedAt, cursorFactID)
	} else {
		explainSecretsIAMScaleBefore(ctx, t, db, shape.name+" first",
			"scale_"+shapeKey+"_before_first_explain", anchors, nil, "")
	}

	// Alternating A/B timing of the first page (and cursor page for S2)
	// under an explicitly set and logged plan_cache_mode.
	var afterFirst, beforeFirst, afterCursor, beforeCursor []time.Duration
	var beforeFirstTimeouts, beforeCursorTimeouts, beforeCursorSkipped int
	func() {
		resetMode := setSecretsIAMScalePlanCacheMode(ctx, t, db, shape.name+" A/B timing", secretsIAMScaleTimingPlanCacheMode)
		defer resetMode()
		for trial := range trials {
			runAfter := func() {
				elapsed, ids, cursorElapsed := timeSecretsIAMScaleAfterPages(
					ctx, t, store, anchors, shape.seedScope, shape.seedGen, shape.wantCursor)
				if shape.wantCursor && len(ids) != pgshared.ListFactsByKindPageSize {
					t.Fatalf("%s: first page returned %d facts, want full page %d",
						shape.name, len(ids), pgshared.ListFactsByKindPageSize)
				}
				afterFirst = append(afterFirst, elapsed)
				if shape.wantCursor {
					afterCursor = append(afterCursor, cursorElapsed)
				}
			}
			runBefore := func() {
				elapsed, cursorElapsed, cursorFailed, beforeErr := timeSecretsIAMScaleBeforePages(
					ctx, db, anchors, shape.wantCursor)
				if beforeErr != nil {
					if isSecretsIAMScaleStatementTimeout(beforeErr) {
						if cursorFailed {
							beforeFirst = append(beforeFirst, elapsed)
							beforeCursorTimeouts++
						} else {
							// First page timed out; cursor page never ran.
							beforeFirstTimeouts++
							if shape.wantCursor {
								beforeCursorSkipped++
							}
						}
						return
					}
					t.Fatalf("%s: time before statement: %v", shape.name, beforeErr)
				}
				beforeFirst = append(beforeFirst, elapsed)
				if shape.wantCursor {
					beforeCursor = append(beforeCursor, cursorElapsed)
				}
			}
			if trial%2 == 0 {
				runAfter()
				runBefore()
			} else {
				runBefore()
				runAfter()
			}
			load.sample(t, fmt.Sprintf("%s trial %d", shape.name, trial))
		}
	}()

	afterMedian := medianDuration(afterFirst)
	afterMax := maxDuration(afterFirst)
	beforeMedian, beforeSpread := formatSecretsIAMScaleBeforeSummary(beforeFirst, beforeFirstTimeouts)
	t.Logf("%s: first page over %d trials: after_median=%s after_spread=%s..%s before_median=%s before_spread=%s",
		shape.name, trials, afterMedian, minDuration(afterFirst), afterMax, beforeMedian, beforeSpread)
	if fullMode && afterMedian > secretsIAMScaleStatementBudget {
		t.Fatalf("%s: new first-page median %s exceeds budget %s",
			shape.name, afterMedian, secretsIAMScaleStatementBudget)
	}
	if fullMode && afterMax > secretsIAMScaleStatementBudget {
		t.Fatalf("%s: new first-page max trial %s exceeds budget %s",
			shape.name, afterMax, secretsIAMScaleStatementBudget)
	}
	if shape.wantCursor {
		cursorMedian := medianDuration(afterCursor)
		cursorMax := maxDuration(afterCursor)
		beforeCursorMedian, beforeCursorSpread := formatSecretsIAMScaleBeforeSummary(beforeCursor, beforeCursorTimeouts)
		t.Logf("%s: cursor page over %d trials: after_median=%s after_spread=%s..%s before_median=%s before_spread=%s before_cursor_timeouts=%d before_cursor_skipped=%d",
			shape.name, trials, cursorMedian, minDuration(afterCursor), cursorMax, beforeCursorMedian, beforeCursorSpread,
			beforeCursorTimeouts, beforeCursorSkipped)
		if fullMode && cursorMedian > secretsIAMScaleStatementBudget {
			t.Fatalf("%s: new cursor-page median %s exceeds budget %s",
				shape.name, cursorMedian, secretsIAMScaleStatementBudget)
		}
		if fullMode && cursorMax > secretsIAMScaleStatementBudget {
			t.Fatalf("%s: new cursor-page max trial %s exceeds budget %s",
				shape.name, cursorMax, secretsIAMScaleStatementBudget)
		}
	}
}

func minDuration(samples []time.Duration) time.Duration {
	out := samples[0]
	for _, sample := range samples[1:] {
		if sample < out {
			out = sample
		}
	}
	return out
}

func maxDuration(samples []time.Duration) time.Duration {
	out := samples[0]
	for _, sample := range samples[1:] {
		if sample > out {
			out = sample
		}
	}
	return out
}

// secretsIAMScaleExecuteArgs renders the EXECUTE argument list the
// planner proof's helper consumes. cursorPrefix is empty for the
// first-page statement and carries the two cursor values plus a
// trailing comma for the cursor statement.
func secretsIAMScaleExecuteArgs(
	anchors secretsIAMTrustChainAnchors,
	seedScope string,
	seedGen string,
	cursorPrefix string,
) string {
	return strings.Join([]string{
		secretsIAMScaleTextArrayLiteral(anchors.serviceAccountJoinKeys.values()),
		secretsIAMScaleTextArrayLiteral(anchors.roleARNs.values()),
		secretsIAMScaleTextArrayLiteral(anchors.webIdentitySubjectFingerprints.values()),
		secretsIAMScaleTextArrayLiteral(anchors.vaultPolicyJoinKeys.values()),
		secretsIAMScaleTextArrayLiteral(anchors.vaultKVPathFingerprints.values()),
		secretsIAMScaleTextArrayLiteral(anchors.gcpPrincipalFingerprints.values()),
		secretsIAMScaleTextArrayLiteral(anchors.gcpServiceAccountEmailDigests.values()),
		secretsIAMScaleTextArrayLiteral(anchors.vaultKVClusterMounts.values()),
		"'" + seedScope + "'",
		"'" + seedGen + "'",
	}, ", ") + ", " + cursorPrefix + strconv.Itoa(pgshared.ListFactsByKindPageSize)
}

func secretsIAMScaleTextArrayLiteral(values []string) string {
	if len(values) == 0 {
		return "ARRAY[]::text[]"
	}
	quoted := make([]string, len(values))
	for i, value := range values {
		quoted[i] = "'" + strings.ReplaceAll(value, "'", "''") + "'"
	}
	return "ARRAY[" + strings.Join(quoted, ",") + "]::text[]"
}
