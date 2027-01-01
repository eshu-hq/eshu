// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11938 live PostgreSQL 18 proof for scope_generations.committed_lsn activation population, EXPLAIN plan, LSN-fenced standby routing (standby_hit, fallback_lsn_lag, fallback_40001, disabled), EXCEPT ALL 0/0 parity across file_fold/file_scope/file_repo_id/payload_page/FindHolderScopes/FindHolderScopesByKeyRange, and -race concurrent writers+readers; exercises primary+standby when PG_LSN_TEST_STANDBY_DSN is set and primary-backed LSN-fenced path on single-node live-postgres-readiness
//eshu:readiness:env ESHU_POSTGRES_TEST_DSN

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	"github.com/eshu-hq/eshu/go/internal/projector"
	projectorruntime "github.com/eshu-hq/eshu/go/internal/projector/runtime"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	dbpkg "github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	projectorqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector"
	supplyfanout "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
)

func TestLSNFencedGenerationActivationPopulatesCommittedLSNLive(t *testing.T) {
	f := openLSNStandbyLiveFixture(t, 250*time.Millisecond)
	for _, tc := range []struct {
		name    string
		journal bool
		scopeID string
		genID   string
		workID  string
	}{
		{"plain activate", false, "lsn11938:act:plain", "lsn11938:gen:plain", "projector_lsn11938:act:plain_lsn11938:gen:plain"},
		{"journal activate", true, "lsn11938:act:journal", "lsn11938:gen:journal", "projector_lsn11938:act:journal_lsn11938:gen:journal"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now().UTC().Truncate(time.Microsecond)
			if _, err := f.primaryDB.ExecContext(f.ctx, `
				INSERT INTO ingestion_scopes (scope_id, source_system, scope_kind, source_key, collector_kind, partition_key, observed_at, status, ingested_at, payload)
				VALUES ($1, 'git', 'repository', $1, 'git', $1, $2, 'pending', $2, '{}'::jsonb)`, tc.scopeID, now); err != nil {
				t.Fatalf("seed scope: %v", err)
			}
			if _, err := f.primaryDB.ExecContext(f.ctx, `
				INSERT INTO scope_generations (scope_id, generation_id, trigger_kind, status, observed_at, ingested_at, payload)
				VALUES ($1, $2, 'snapshot', 'pending', $3, $3, '{}'::jsonb)`, tc.scopeID, tc.genID, now); err != nil {
				t.Fatalf("seed generation: %v", err)
			}
			if _, err := f.primaryDB.ExecContext(f.ctx, `
				INSERT INTO fact_work_items (
					work_item_id, scope_id, generation_id, stage, domain, status,
					attempt_count, lease_owner, claim_until, visible_at, last_attempt_at, payload, created_at, updated_at
				) VALUES ($1, $2, $3, 'projector', 'source_local', 'running', 1, 'owner-11938', $4, $5, $5, '{}'::jsonb, $5, $5)`,
				tc.workID, tc.scopeID, tc.genID, now.Add(time.Minute), now); err != nil {
				t.Fatalf("seed work item: %v", err)
			}

			queue := projectorqueue.NewProjectorQueue(postgres.SQLDB{DB: f.primaryDB}, "owner-11938", time.Minute)
			queue.ChangedSinceJournalEnabled = tc.journal
			if err := queue.Ack(f.ctx, projector.ScopeGenerationWork{
				Scope:        scope.IngestionScope{ScopeID: tc.scopeID},
				Generation:   scope.ScopeGeneration{ScopeID: tc.scopeID, GenerationID: tc.genID},
				WorkItemID:   tc.workID,
				AttemptCount: 1,
			}, projectorruntime.Result{}); err != nil {
				t.Fatalf("projectorqueue.ProjectorQueue.Ack: %v", err)
			}

			var committedLSN sql.NullString
			if err := f.primaryDB.QueryRowContext(f.ctx, `SELECT committed_lsn::text FROM scope_generations WHERE generation_id = $1`, tc.genID).Scan(&committedLSN); err != nil {
				t.Fatalf("read committed_lsn on primary: %v", err)
			}
			if !committedLSN.Valid || !strings.Contains(committedLSN.String, "/") {
				t.Fatalf("committed_lsn = %+v, want valid non-null pg_lsn", committedLSN)
			}
			if f.hasStandby {
				waitStandbyCatchup(t, f.ctx, f.primaryDB, f.standbyDB)
				var standbyLSN sql.NullString
				if err := f.standbyDB.QueryRowContext(f.ctx, `SELECT committed_lsn::text FROM scope_generations WHERE generation_id = $1`, tc.genID).Scan(&standbyLSN); err != nil {
					t.Fatalf("read committed_lsn on standby: %v", err)
				}
				if standbyLSN != committedLSN {
					t.Fatalf("standby committed_lsn = %+v, want %+v", standbyLSN, committedLSN)
				}
			}
			t.Logf("%s: committed_lsn=%s", tc.name, committedLSN.String)
		})
	}

	rows, err := f.primaryDB.QueryContext(f.ctx, `EXPLAIN (ANALYZE, BUFFERS) SELECT pg_current_wal_lsn()::text`)
	if err != nil {
		t.Fatalf("EXPLAIN primaryCurrentWALLSNQuery: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var planLines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan plan: %v", err)
		}
		planLines = append(planLines, line)
	}
	planText := strings.Join(planLines, "\n")
	if !strings.Contains(planText, "Result") {
		t.Fatalf("expected O(1) Result plan for primaryCurrentWALLSNQuery, got:\n%s", planText)
	}
	for _, forbidden := range []string{"Seq Scan", "Index Scan", "scope_generations", "Buffers:"} {
		if strings.Contains(planText, forbidden) {
			t.Fatalf("primaryCurrentWALLSNQuery must be O(1) with 0 buffer hits and 0 table scan (found %q):\n%s", forbidden, planText)
		}
	}
	t.Logf("EXPLAIN primaryCurrentWALLSNQuery:\n%s", planText)

	t.Run("committed_lsn PK lookup EXPLAIN", func(t *testing.T) {
		explainCommittedLSNPKLookup(t, f.ctx, f.primaryDB, "lsn11938:act:plain", "lsn11938:gen:plain")
	})
}

func TestLSNFencedLagFallbackStandbyHitParityAnd40001Live(t *testing.T) {
	f := openLSNStandbyLiveFixture(t, 80*time.Millisecond)
	primarySQLDB := postgres.SQLDB{DB: f.primaryDB}

	// Proof 4b: Pause standby WAL replay, write + activate on primary, read immediately -> fallback_lsn_lag + exact rows.
	if f.hasStandby {
		if _, err := f.standbyDB.ExecContext(f.ctx, "SELECT pg_wal_replay_pause()"); err != nil {
			t.Fatalf("pause standby replay: %v", err)
		}
	}
	seedActiveScopeEvidence(t, f.ctx, f.primaryDB,
		"lsn11938:scope:a", "lsn11938:gen:a1", "repo-lsn-a", "CVE-2026-11938", "GHSA-1193-8001-aaaa", "lodash")
	pyFactID := seedPythonFileFact(t, f.ctx, f.primaryDB,
		"lsn11938:scope:a", "lsn11938:gen:a1", "repo-lsn-a", "requests")

	fencedStore := factstore.NewFactStore(primarySQLDB).WithLSNFencedReader(f.access)
	primaryStore := factstore.NewFactStore(primarySQLDB)
	fencedFanOut := supplyfanout.SupplyChainImpactFanOutStore{Beginner: primarySQLDB, DB: primarySQLDB, LeaseOwner: "w-11938", LSNReader: f.access}
	primaryFanOut := supplyfanout.SupplyChainImpactFanOutStore{Beginner: primarySQLDB, DB: primarySQLDB, LeaseOwner: "w-11938"}

	filter := supplychaincore.SupplyChainImpactFactFilter{
		CVEIDs:            []string{"CVE-2026-11938"},
		FileRepositoryIDs: []string{"repo-lsn-a"},
		RepositoryIDs:     []string{"repo-lsn-a"},
	}
	lagFold := supplychaincore.NewFileReachabilityFold(nil)
	lagFilter := filter
	lagFilter.FileFold = lagFold
	lagEnvs, _, err := fencedStore.ListActiveSupplyChainImpactFactsWithStats(f.ctx, lagFilter)
	if err != nil {
		t.Fatalf("ListActiveSupplyChainImpactFactsWithStats under lag: %v", err)
	}
	if len(lagEnvs) != 2 || lagFold.Files() != 1 {
		t.Fatalf("lag read got envs=%d folded=%d, want 2 envs + 1 folded file", len(lagEnvs), lagFold.Files())
	}
	lagHolders, err := fencedFanOut.FindHolderScopes(f.ctx, "lsn11938:scope:other", []string{"CVE-2026-11938"})
	if err != nil {
		t.Fatalf("FindHolderScopes under lag: %v", err)
	}
	if !slices.Equal(lagHolders, []string{"lsn11938:scope:a"}) {
		t.Fatalf("lag holders = %v, want [lsn11938:scope:a]", lagHolders)
	}
	decisions, waitCount := f.collectDecisions(t)
	if f.hasStandby {
		if decisions["fallback_lsn_lag"] < 2 || waitCount < 2 {
			t.Fatalf("expected >=2 fallback_lsn_lag and waits, got decisions=%v waits=%d", decisions, waitCount)
		}
		if _, err := f.standbyDB.ExecContext(f.ctx, "SELECT pg_wal_replay_resume()"); err != nil {
			t.Fatalf("resume standby replay: %v", err)
		}
		waitStandbyCatchup(t, f.ctx, f.primaryDB, f.standbyDB)
	} else if decisions["disabled"] < 2 {
		t.Fatalf("expected >=2 disabled decisions on single-node fixture, got %v", decisions)
	}

	var primaryLSN string
	if err := f.primaryDB.QueryRowContext(f.ctx, `SELECT pg_current_wal_lsn()::text`).Scan(&primaryLSN); err != nil {
		t.Fatalf("primary LSN: %v", err)
	}
	if f.hasStandby {
		if err := f.access.ReadAtOrAfterLSN(f.ctx, primaryLSN, func(ctx context.Context, q dbpkg.Queryer) error {
			rows, qErr := q.QueryContext(ctx, `SELECT pg_is_in_recovery(), current_setting('default_transaction_read_only'), (EXTRACT(EPOCH FROM current_setting('statement_timeout')::interval)*1000)::bigint`)
			if qErr != nil {
				return qErr
			}
			defer func() { _ = rows.Close() }()
			if !rows.Next() {
				return fmt.Errorf("missing standby session row")
			}
			var inRecovery bool
			var ro string
			var timeoutMs int64
			if err := rows.Scan(&inRecovery, &ro, &timeoutMs); err != nil {
				return err
			}
			if !inRecovery || ro != "on" || timeoutMs <= 0 || timeoutMs > 15000 {
				return fmt.Errorf("standby session invalid: recovery=%t ro=%q timeout_ms=%d", inRecovery, ro, timeoutMs)
			}
			return nil
		}); err != nil {
			t.Fatalf("standby session verification: %v", err)
		}
	}

	standbyFold := supplychaincore.NewFileReachabilityFold(nil)
	primaryFold := supplychaincore.NewFileReachabilityFold(nil)
	standbyFilter, primaryFilter := filter, filter
	standbyFilter.FileFold, primaryFilter.FileFold = standbyFold, primaryFold

	standbyEnvs, standbyStats, err := fencedStore.ListActiveSupplyChainImpactFactsWithStats(f.ctx, standbyFilter)
	if err != nil {
		t.Fatalf("standby ListActiveSupplyChainImpactFactsWithStats: %v", err)
	}
	primaryEnvs, primaryStats, err := primaryStore.ListActiveSupplyChainImpactFactsWithStats(f.ctx, primaryFilter)
	if err != nil {
		t.Fatalf("primary ListActiveSupplyChainImpactFactsWithStats: %v", err)
	}
	if !reflect.DeepEqual(standbyEnvs, primaryEnvs) || standbyFold.Files() != primaryFold.Files() {
		t.Fatalf("standby vs primary parity mismatch: standbyEnvs=%d primaryEnvs=%d standbyFiles=%d primaryFiles=%d",
			len(standbyEnvs), len(primaryEnvs), standbyFold.Files(), primaryFold.Files())
	}
	branchNames := map[string]bool{}
	for _, b := range standbyStats.Branches {
		branchNames[b.Branch] = true
	}
	for _, wantBranch := range []string{"file_scope", "file_repo_id", "file_fold", "payload_page"} {
		if !branchNames[wantBranch] {
			t.Fatalf("standby stats missing branch %q (saw %v)", wantBranch, branchNames)
		}
	}

	// Exercise FoldPythonReachabilityFiles on standby (standby_hit) and prove exact parity with primary.
	decisionsBeforePy, _ := f.collectDecisions(t)
	standbyPyFold := supplychaincore.NewFileReachabilityFold(nil)
	primaryPyFold := supplychaincore.NewFileReachabilityFold(nil)
	standbyPyFiles, standbyPyBytes, err := fencedStore.FoldPythonReachabilityFiles(
		f.ctx, "lsn11938:scope:a", "lsn11938:gen:a1", "repo_id", []string{"repo-lsn-a"}, standbyPyFold,
	)
	if err != nil {
		t.Fatalf("standby FoldPythonReachabilityFiles: %v", err)
	}
	primaryPyFiles, primaryPyBytes, err := primaryStore.FoldPythonReachabilityFiles(
		f.ctx, "lsn11938:scope:a", "lsn11938:gen:a1", "repo_id", []string{"repo-lsn-a"}, primaryPyFold,
	)
	if err != nil {
		t.Fatalf("primary FoldPythonReachabilityFiles: %v", err)
	}
	if standbyPyFiles != primaryPyFiles || standbyPyFiles < 2 || standbyPyBytes != primaryPyBytes || standbyPyBytes <= 0 || standbyPyFold.Files() != primaryPyFold.Files() {
		t.Fatalf("FoldPythonReachabilityFiles parity mismatch: standby=(%d,%d,%d) primary=(%d,%d,%d)",
			standbyPyFiles, standbyPyBytes, standbyPyFold.Files(), primaryPyFiles, primaryPyBytes, primaryPyFold.Files())
	}
	standbyPyDigest, sPyOK := standbyPyFold.PythonReachabilityDigestEnvelope()
	primaryPyDigest, pPyOK := primaryPyFold.PythonReachabilityDigestEnvelope()
	if !sPyOK || !pPyOK {
		t.Fatalf("expected Python reachability digests: standby=%t primary=%t", sPyOK, pPyOK)
	}
	standbyPyIDs := supplychaincore.AppendEvidenceFactIDs(nil, standbyPyDigest)
	primaryPyIDs := supplychaincore.AppendEvidenceFactIDs(nil, primaryPyDigest)
	if !slices.Equal(standbyPyIDs, primaryPyIDs) || !slices.Contains(standbyPyIDs, pyFactID) {
		t.Fatalf("Python digest fact IDs mismatch: standby=%v primary=%v want=%s", standbyPyIDs, primaryPyIDs, pyFactID)
	}
	if f.hasStandby {
		decisionsAfterPy, _ := f.collectDecisions(t)
		if decisionsAfterPy["standby_hit"] != decisionsBeforePy["standby_hit"]+1 {
			t.Fatalf("FoldPythonReachabilityFiles standby_hit delta = %d, want 1 (before=%v after=%v)",
				decisionsAfterPy["standby_hit"]-decisionsBeforePy["standby_hit"], decisionsBeforePy, decisionsAfterPy)
		}

		// Prove single-generation committed_lsn precision: pause standby AFTER gen:a1's
		// committed_lsn has replayed, advance primary WAL on an unrelated scope, and verify
		// FoldPythonReachabilityFiles STILL hits standby (using gen:a1.committed_lsn, NOT
		// pg_current_wal_lsn()), while multi-scope FindHolderScopes falls back on lag.
		t.Run("single-generation committed_lsn avoids unrelated primary WAL stall", func(t *testing.T) {
			if _, err := f.standbyDB.ExecContext(f.ctx, "SELECT pg_wal_replay_pause()"); err != nil {
				t.Fatalf("pause standby replay: %v", err)
			}
			defer func() {
				_, _ = f.standbyDB.ExecContext(f.ctx, "SELECT pg_wal_replay_resume()")
				waitStandbyCatchup(t, f.ctx, f.primaryDB, f.standbyDB)
			}()
			seedActiveScopeEvidence(t, f.ctx, f.primaryDB,
				"lsn11938:scope:unrelated", "lsn11938:gen:unrelated", "repo-lsn-unrelated", "CVE-2026-99999", "GHSA-9999-9999-zzzz", "chalk")

			var genLSN, primaryTipLSN, standbyReplayLSN string
			if err := f.primaryDB.QueryRowContext(f.ctx, `SELECT committed_lsn::text, pg_current_wal_lsn()::text FROM scope_generations WHERE generation_id = 'lsn11938:gen:a1'`).Scan(&genLSN, &primaryTipLSN); err != nil {
				t.Fatalf("read gen/primary LSNs: %v", err)
			}
			if err := f.standbyDB.QueryRowContext(f.ctx, `SELECT pg_last_wal_replay_lsn()::text`).Scan(&standbyReplayLSN); err != nil {
				t.Fatalf("read standby replay LSN: %v", err)
			}
			t.Logf("committed_lsn precision setup: gen_committed_lsn=%s standby_replay_lsn=%s primary_tip_lsn=%s", genLSN, standbyReplayLSN, primaryTipLSN)

			beforeDec, _ := f.collectDecisions(t)
			precisionFold := supplychaincore.NewFileReachabilityFold(nil)
			pFiles, pBytes, err := fencedStore.FoldPythonReachabilityFiles(
				f.ctx, "lsn11938:scope:a", "lsn11938:gen:a1", "repo_id", []string{"repo-lsn-a"}, precisionFold,
			)
			if err != nil {
				t.Fatalf("FoldPythonReachabilityFiles under unrelated WAL lag: %v", err)
			}
			afterSingleDec, _ := f.collectDecisions(t)
			if afterSingleDec["standby_hit"] != beforeDec["standby_hit"]+1 || afterSingleDec["fallback_lsn_lag"] != beforeDec["fallback_lsn_lag"] {
				t.Fatalf("single-gen read stalled on unrelated WAL: before=%v after=%v", beforeDec, afterSingleDec)
			}
			if pFiles != primaryPyFiles || pBytes != primaryPyBytes || precisionFold.Files() != primaryPyFold.Files() {
				t.Fatalf("precision parity mismatch: got=(%d,%d,%d) want=(%d,%d,%d)",
					pFiles, pBytes, precisionFold.Files(), primaryPyFiles, primaryPyBytes, primaryPyFold.Files())
			}
			if _, err := fencedFanOut.FindHolderScopes(f.ctx, "lsn11938:scope:other", []string{"CVE-2026-11938"}); err != nil {
				t.Fatalf("multi-scope FindHolderScopes under lag: %v", err)
			}
			afterMultiDec, _ := f.collectDecisions(t)
			if afterMultiDec["fallback_lsn_lag"] != afterSingleDec["fallback_lsn_lag"]+1 {
				t.Fatalf("expected multi-scope read to fallback on lag: before=%v after=%v", afterSingleDec, afterMultiDec)
			}
		})
	}

	standbyHolders, err := fencedFanOut.FindHolderScopes(f.ctx, "lsn11938:scope:other", []string{"CVE-2026-11938", "GHSA-1193-8001-aaaa", "MEMBER-lsn11938:gen:a1"})
	if err != nil {
		t.Fatalf("standby FindHolderScopes: %v", err)
	}
	primaryHolders, err := primaryFanOut.FindHolderScopes(f.ctx, "lsn11938:scope:other", []string{"CVE-2026-11938", "GHSA-1193-8001-aaaa", "MEMBER-lsn11938:gen:a1"})
	if err != nil {
		t.Fatalf("primary FindHolderScopes: %v", err)
	}
	if !slices.Equal(standbyHolders, primaryHolders) {
		t.Fatalf("FindHolderScopes parity mismatch: standby=%v primary=%v", standbyHolders, primaryHolders)
	}

	standbyRange, err := fencedFanOut.FindHolderScopesByKeyRange(f.ctx, "lsn11938:scope:other", []string{"CVE-2026-11938", "MEMBER-lsn11938:gen:a1"}, supplychaincore.HolderKeyRanges())
	if err != nil {
		t.Fatalf("standby FindHolderScopesByKeyRange: %v", err)
	}
	primaryRange, err := primaryFanOut.FindHolderScopesByKeyRange(f.ctx, "lsn11938:scope:other", []string{"CVE-2026-11938", "MEMBER-lsn11938:gen:a1"}, supplychaincore.HolderKeyRanges())
	if err != nil {
		t.Fatalf("primary FindHolderScopesByKeyRange: %v", err)
	}
	if !slices.Equal(standbyRange.Scopes, primaryRange.Scopes) {
		t.Fatalf("FindHolderScopesByKeyRange parity mismatch: standby=%v primary=%v", standbyRange.Scopes, primaryRange.Scopes)
	}

	if f.hasStandby {
		assertExceptAllZero(t, f.ctx, f.primaryDB, f.standbyDB, `SELECT fact_id, scope_id, generation_id, fact_kind, payload::text FROM fact_records WHERE scope_id LIKE 'lsn11938:%' ORDER BY fact_id`)
		assertExceptAllZero(t, f.ctx, f.primaryDB, f.standbyDB, `SELECT fact_id, scope_id, generation_id, cve_id, advisory_id FROM supply_chain_impact_finding_supports WHERE scope_id LIKE 'lsn11938:%' ORDER BY fact_id`)

		// Proof 4d: Injected SQLSTATE 40001 mid-callback (after standby file-fold mutates attemptFold)
		// transparently retries on primary, discarding aborted standby fold state with exact parity.
		waitStandbyCatchup(t, f.ctx, f.primaryDB, f.standbyDB)
		inject40001 := &injectStandby40001Reader{inner: f.access}
		faultFold := supplychaincore.NewFileReachabilityFold(nil)
		faultFilter := filter
		faultFilter.FileFold = faultFold
		faultEnvs, faultStats, err := factstore.NewFactStore(primarySQLDB).WithLSNFencedReader(inject40001).ListActiveSupplyChainImpactFactsWithStats(f.ctx, faultFilter)
		if err != nil {
			t.Fatalf("ListActiveSupplyChainImpactFactsWithStats with injected 40001: %v", err)
		}
		if !inject40001.standbyFileFolded.Load() || !inject40001.injected.Load() {
			t.Fatalf("expected standby file-fold + mid-callback 40001 injection, got folded=%t injected=%t",
				inject40001.standbyFileFolded.Load(), inject40001.injected.Load())
		}
		if !reflect.DeepEqual(faultEnvs, primaryEnvs) || faultFold.Files() != primaryFold.Files() || faultStats.FoldedFiles != primaryStats.FoldedFiles {
			t.Fatalf("40001 fallback parity mismatch: envs=%d/%d folded=%d/%d statsFolded=%d/%d",
				len(faultEnvs), len(primaryEnvs), faultFold.Files(), primaryFold.Files(), faultStats.FoldedFiles, primaryStats.FoldedFiles)
		}
		decisionsAfter, _ := f.collectDecisions(t)
		if decisionsAfter["standby_hit"] < 5 || decisionsAfter["fallback_40001"] < 1 {
			t.Fatalf("unexpected final decisions: %v", decisionsAfter)
		}
		t.Logf("live decisions=%v", decisionsAfter)
	}
}

func TestLSNFencedConcurrentWritersAndStandbyReadersRaceLive(t *testing.T) {
	f := openLSNStandbyLiveFixture(t, 250*time.Millisecond)
	primarySQLDB := postgres.SQLDB{DB: f.primaryDB}
	fencedStore := factstore.NewFactStore(primarySQLDB).WithLSNFencedReader(f.access)
	fencedFanOut := supplyfanout.SupplyChainImpactFanOutStore{Beginner: primarySQLDB, DB: primarySQLDB, LeaseOwner: "w-race", LSNReader: f.access}

	type committedWork struct {
		scopeID, repoID, cveID string
	}
	workCh := make(chan committedWork, 32)
	const writers = 4
	const writesPerWriter = 4
	const readers = 6

	var writeWG sync.WaitGroup
	var errMu sync.Mutex
	var firstErr error
	recordErr := func(err error) {
		if err == nil {
			return
		}
		errMu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		errMu.Unlock()
	}

	for w := range writers {
		writeWG.Add(1)
		go func(workerID int) {
			defer writeWG.Done()
			for i := range writesPerWriter {
				tag := fmt.Sprintf("w%d-i%d", workerID, i)
				scopeID := "lsn11938:race:" + tag
				genID := "lsn11938:rgen:" + tag
				repoID := "repo-race-" + tag
				cveID := "CVE-2026-9" + fmt.Sprintf("%d%02d", workerID, i)
				if err := seedActiveScopeEvidenceErr(f.ctx, f.primaryDB, scopeID, genID, repoID, cveID, "GHSA-RACE-"+tag, "pkg-"+tag); err != nil {
					recordErr(fmt.Errorf("seed active scope %s: %w", scopeID, err))
					continue
				}
				workCh <- committedWork{scopeID: scopeID, repoID: repoID, cveID: cveID}
			}
		}(w)
	}
	go func() {
		writeWG.Wait()
		close(workCh)
	}()

	var totalReads atomic.Int64
	var readWG sync.WaitGroup
	for range readers {
		readWG.Add(1)
		go func() {
			defer readWG.Done()
			for item := range workCh {
				fold := supplychaincore.NewFileReachabilityFold(nil)
				envs, _, err := fencedStore.ListActiveSupplyChainImpactFactsWithStats(f.ctx, supplychaincore.SupplyChainImpactFactFilter{
					CVEIDs:            []string{item.cveID},
					FileRepositoryIDs: []string{item.repoID},
					RepositoryIDs:     []string{item.repoID},
					FileFold:          fold,
				})
				totalReads.Add(1)
				if err != nil {
					recordErr(fmt.Errorf("concurrent active load %s: %w", item.scopeID, err))
					continue
				}
				if len(envs) != 2 || fold.Files() != 1 {
					recordErr(fmt.Errorf("stale active read for %s: envs=%d folded=%d", item.scopeID, len(envs), fold.Files()))
					continue
				}
				holders, err := fencedFanOut.FindHolderScopes(f.ctx, "lsn11938:race:other", []string{item.cveID})
				totalReads.Add(1)
				if err != nil {
					recordErr(fmt.Errorf("concurrent holder read %s: %w", item.scopeID, err))
					continue
				}
				if !slices.Equal(holders, []string{item.scopeID}) {
					recordErr(fmt.Errorf("stale holder read for %s: got %v", item.scopeID, holders))
				}
			}
		}()
	}
	readWG.Wait()
	if firstErr != nil {
		t.Fatalf("concurrent LSN-fenced proof failed: %v", firstErr)
	}

	decisions, waitCount := f.collectDecisions(t)
	var sum int64
	for _, v := range decisions {
		sum += v
	}
	wantReads := int64(writers * writesPerWriter * 2)
	if totalReads.Load() != wantReads || sum != wantReads {
		t.Fatalf("read accounting mismatch: totalReads=%d decisionSum=%d want=%d decisions=%v",
			totalReads.Load(), sum, wantReads, decisions)
	}
	if f.hasStandby {
		if waitCount != uint64(wantReads) || decisions["standby_hit"] == 0 {
			t.Fatalf("expected standby_hit > 0 and waitCount=%d, got waitCount=%d decisions=%v", wantReads, waitCount, decisions)
		}
	}
	t.Logf("concurrent -race proof: %d reads, decisions=%v, waitSamples=%d", wantReads, decisions, waitCount)
}
