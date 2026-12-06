// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11759 keyed admin backfill, dead-letter, skip and reindex on the shared admin_replay_requests ledger, driven through the production handlers from two replica pools of 4 connections overlapping keyed and keyless requests with the admin replay over failed rows behind a 1 ms per-row trigger sleep: each same-key group executes exactly once per round, losers answer 409 in progress or the recorded outcome, a sequential retry replays it, one backfill row per key, the fleet watermark never lowers, zero 5xx (so zero 40P01) and zero stranded keys; every answered request has its audit row or an append dropped at its 500 ms bound under that saturation, and an unsaturated phase gives N audit rows for N distinct correlation ids; isolated schema, wall time is logged, not gated
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	auditstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/governance/audit"
)

// keyedLiveJob is one request of a round.
type keyedLiveJob struct {
	group, path, body, key string
}

// keyedLiveRounds is how many overlapping rounds the proof runs.
const keyedLiveRounds = 30

// keyedLiveSameKeyGroups are the groups whose requests share one key per
// round: each must execute exactly once.
var keyedLiveSameKeyGroups = []string{
	"dead-letter same key", "skip same key", "backfill same key",
	"workspace reindex same key", "repository reindex same key",
}

// keyedLiveRepositories lists the reindex selectors; reversed is false for
// the keyed group and true for the keyless overlap, which walks the list
// backwards from offset.
func keyedLiveRepositories(reversed bool, offset, n int) string {
	names := make([]string, 0, keyedLiveRepos)
	for i := 0; i < keyedLiveRepos; i++ {
		names = append(names, fmt.Sprintf(`"km-repo-%02d"`, i))
	}
	if reversed {
		slices.Reverse(names)
		names = names[offset : offset+n]
	}
	return `{"scope":"repository","repositories":[` + strings.Join(names, ",") + `]}`
}

// keyedLiveRoundJobs builds one round: four same-key requests per keyed
// group, distinct-key dead-letters, keyless dead-letter, skip, backfill and
// both reindex scopes (the repository list reversed and overlapping), and
// two admin replays over the same rows.
func keyedLiveRoundJobs(round int) []keyedLiveJob {
	key := func(group string) string { return fmt.Sprintf("km-%s-%02d", group, round) }
	deadLetter := `{"scope_id":"km","operator_note":"km proof"}`
	skip := `{"repository_id":"km","operator_note":"km proof"}`
	backfill := fmt.Sprintf(`{"scope_id":"km","operator_note":%q}`, key("bf"))
	var jobs []keyedLiveJob
	for i := 0; i < 4; i++ {
		jobs = append(jobs,
			keyedLiveJob{"dead-letter same key", "/api/v0/admin/dead-letter", deadLetter, key("dl")},
			keyedLiveJob{"skip same key", "/api/v0/admin/skip", skip, key("sk")},
			keyedLiveJob{"backfill same key", "/api/v0/admin/backfill", backfill, key("bf")},
			keyedLiveJob{"workspace reindex same key", "/api/v0/admin/reindex", `{"ingester":"repository"}`, key("ws")},
			keyedLiveJob{"repository reindex same key", "/api/v0/admin/reindex", keyedLiveRepositories(false, 0, 0), key("rp")},
		)
	}
	for i := 0; i < 2; i++ {
		jobs = append(jobs,
			keyedLiveJob{"dead-letter distinct key", "/api/v0/admin/dead-letter", deadLetter, fmt.Sprintf("%s-%d", key("dl"), i)},
			keyedLiveJob{"dead-letter keyless", "/api/v0/admin/dead-letter", deadLetter, ""},
			keyedLiveJob{"skip keyless", "/api/v0/admin/skip", skip, ""},
			keyedLiveJob{"workspace reindex keyless", "/api/v0/admin/reindex", `{"ingester":"repository"}`, ""},
			keyedLiveJob{"repository reindex keyless reversed", "/api/v0/admin/reindex", keyedLiveRepositories(true, i*4, 16), ""},
			keyedLiveJob{"admin replay", "/api/v0/admin/replay", fmt.Sprintf(
				`{"scope_id":"km","stage":"reducer","reason":"km proof","idempotency_key":"%s-%d"}`, key("rpl"), i), ""},
		)
	}
	jobs = append(jobs, keyedLiveJob{
		"backfill keyless", "/api/v0/admin/backfill",
		fmt.Sprintf(`{"scope_id":"km","operator_note":%q}`, key("bfk")), "",
	})
	return jobs
}

// TestKeyedAdminMutationsContentionLive drives the production backfill,
// dead-letter, skip, and reindex handlers with and without an
// Idempotency-Key from two replica pools at once (#11759). The conflict
// domains are the ledger row per key (primary key), the scope's
// fact_work_items rows, the repository_reindex_requests rows, the one
// runtime_ingester_control row, and insert-only fact_backfill_requests. Except
// for keyed backfill — where RequestBackfillKeyed wraps the ledger claim and
// insert in one transaction (#11778) — no transaction spans the claim and the
// mutation, so the proof must show exactly one execution per key, no 5xx (a
// 40P01 answers 500), no stranded key, and one audit row per answered request.
func TestKeyedAdminMutationsContentionLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #11759 keyed admin mutation contention proof")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	schema := fmt.Sprintf("keyed_mutation_%d", time.Now().UnixNano())
	base := interleaveConn(t, ctx, dsn, schema, true)
	if err := postgres.ApplyBootstrapWithoutContentSearchIndexes(ctx, postgres.SQLDB{DB: base}); err != nil {
		t.Fatalf("bootstrap schema: %v", err)
	}
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	seedKeyedLive(t, ctx, base, at)
	pools := []*sql.DB{
		keyedLivePool(t, dsn, schema, keyedLivePoolConns),
		keyedLivePool(t, dsn, schema, keyedLivePoolConns),
	}
	audits := []*keyedLiveAudit{
		{inner: auditstore.NewGovernanceAuditStore(postgres.SQLDB{DB: pools[0]})},
		{inner: auditstore.NewGovernanceAuditStore(postgres.SQLDB{DB: pools[1]})},
	}
	replicas := []*http.ServeMux{keyedLiveReplica(pools[0], audits[0]), keyedLiveReplica(pools[1], audits[1])}
	deadlocksBefore := keyedLiveScalar(t, ctx, base, `SELECT deadlocks FROM pg_stat_database WHERE datname = current_database()`)
	before := keyedLiveCounts(t, ctx, base)

	outcomes := map[string]map[string]int{}
	var failures, droppedAudits int
	started := time.Now()
	for round := 0; round < keyedLiveRounds; round++ {
		resetKeyedLive(t, ctx, base, at)
		jobs := keyedLiveRoundJobs(round)
		results := make([]keyedLiveResult, len(jobs))
		watermarkBefore := keyedLiveFleetWatermark(t, ctx, base)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i, job := range jobs {
			wg.Add(1)
			go func(i int, job keyedLiveJob) {
				defer wg.Done()
				<-start
				results[i] = postKeyedLive(t, replicas[i%2], job.group, job.path, job.body, job.key,
					fmt.Sprintf("km-r%02d-j%02d", round, i))
			}(i, job)
		}
		close(start)
		wg.Wait()
		if keyedLiveFleetWatermark(t, ctx, base).Before(watermarkBefore) {
			t.Errorf("round %d: the fleet reindex watermark moved backward", round)
		}

		answered := 0
		executed := map[string][]keyedLiveResult{}
		for _, result := range results {
			kind := keyedLiveKind(result)
			if outcomes[result.group] == nil {
				outcomes[result.group] = map[string]int{}
			}
			outcomes[result.group][kind]++
			switch kind {
			case "executed", "duplicate":
				answered++
			case "in_progress":
			default:
				failures++
				t.Errorf("round %d: %s answered %d %v", round, result.group, result.status, result.body)
			}
			if kind == "executed" {
				executed[result.group] = append(executed[result.group], result)
			}
		}
		lateJobs := map[string]keyedLiveJob{}
		for _, job := range jobs {
			lateJobs[job.group] = job
		}
		for i, group := range keyedLiveSameKeyGroups {
			if len(executed[group]) != 1 {
				t.Errorf("round %d: %s executed %d times, want exactly 1", round, group, len(executed[group]))
				continue
			}
			want := executed[group][0].outcome()
			for _, result := range results {
				if result.group == group && keyedLiveKind(result) == "duplicate" && result.outcome() != want {
					t.Errorf("round %d: %s duplicate %q differs from the recorded %q", round, group, result.outcome(), want)
				}
			}
			job := lateJobs[group]
			late := postKeyedLive(t, replicas[(round+i)%2], group, job.path, job.body, job.key, fmt.Sprintf("km-r%02d-late%d", round, i))
			if keyedLiveKind(late) != "duplicate" || late.outcome() != want {
				t.Errorf("round %d: late %s = %d %v, want the recorded outcome %q", round, group, late.status, late.body, want)
			}
			answered++
		}
		for _, note := range []string{fmt.Sprintf("km-bf-%02d", round), fmt.Sprintf("km-bfk-%02d", round)} {
			if rows := keyedLiveScalar(t, ctx, base, `SELECT count(*) FROM fact_backfill_requests WHERE operator_note = $1`, note); rows != 1 {
				t.Errorf("round %d: backfill rows for %s = %d, want 1", round, note, rows)
			}
		}
		// Under this saturation an accepted-audit append can wait for a pool
		// connection past audit.AppendTimeout; the handler drops it by
		// design (an audit write never fails the action). Every answered
		// request must have either its row or a recorded deadline.
		auditRows := keyedLiveScalar(t, ctx, base, `SELECT count(*) FROM governance_audit_events WHERE correlation_id LIKE $1`,
			fmt.Sprintf("km-r%02d-%%", round))
		appendErrs := append(audits[0].appendErrors(), audits[1].appendErrors()...)
		for _, appendErr := range appendErrs {
			if !strings.Contains(appendErr, context.DeadlineExceeded.Error()) {
				t.Errorf("round %d: audit append failed for a reason other than its bound: %s", round, appendErr)
			}
		}
		droppedAudits += len(appendErrs)
		if auditRows+len(appendErrs) != answered {
			t.Errorf("round %d: audit rows %d + bounded drops %d, want one per answered request (%d)",
				round, auditRows, len(appendErrs), answered)
		}
	}
	contention := time.Since(started).Round(time.Millisecond)
	unsaturatedRows := keyedLiveUnsaturatedAudit(t, ctx, base, replicas, audits)

	stranded := keyedLiveScalar(t, ctx, base, `SELECT count(*) FROM admin_replay_requests WHERE status <> 'completed'`)
	deadlocks := keyedLiveScalar(t, ctx, base, `SELECT deadlocks FROM pg_stat_database WHERE datname = current_database()`) - deadlocksBefore
	t.Logf("%d rounds x %d concurrent requests over %d rows on 2 pools x %d conns in %s; outcomes %v; 5xx/unexpected %d; stranded keys %d; pg_stat_database deadlocks delta %d; accepted-audit appends dropped at their 500ms bound %d",
		keyedLiveRounds, len(keyedLiveRoundJobs(0)), keyedLiveRows, keyedLivePoolConns, contention,
		outcomes, failures, stranded, deadlocks, droppedAudits)
	t.Logf("unsaturated audit phase: %d concurrent requests with distinct correlation ids -> %d audit rows, 0 append errors",
		keyedLiveUnsaturatedRequests, unsaturatedRows)
	t.Logf("row counts before: %s", before)
	t.Logf("row counts after:  %s", keyedLiveCounts(t, ctx, base))
	if stranded != 0 {
		t.Errorf("stranded in_progress keys = %d, want 0", stranded)
	}
	if deadlocks != 0 {
		t.Errorf("deadlocks = %d, want 0", deadlocks)
	}
}

// keyedLiveKind classifies one answer.
func keyedLiveKind(r keyedLiveResult) string {
	switch {
	case r.status/100 == 2 && r.body["duplicate"] == true:
		return "duplicate"
	case r.status/100 == 2:
		return "executed"
	case r.status == http.StatusConflict && r.keyed &&
		r.body["detail"] == "a request for this Idempotency-Key is already in progress":
		return "in_progress"
	default:
		return fmt.Sprintf("unexpected_%d", r.status)
	}
}

// keyedLiveFleetWatermark reads the stored fleet reindex watermark.
func keyedLiveFleetWatermark(t *testing.T, ctx context.Context, base *sql.DB) time.Time {
	t.Helper()
	var at time.Time
	if err := base.QueryRowContext(ctx, `SELECT COALESCE(max(reindex_request_requested_at), 'epoch'::timestamptz)
FROM runtime_ingester_control WHERE ingester = 'repository'`).Scan(&at); err != nil {
		t.Fatalf("read fleet watermark: %v", err)
	}
	return at
}

// keyedLiveUnsaturatedRequests is the request count of the unsaturated
// audit phase.
const keyedLiveUnsaturatedRequests = 60

// keyedLiveUnsaturatedAudit sends fast keyed and keyless backfills and
// keyless workspace reindexes over both replicas at once, below the point
// where a request waits on its pool past the audit bound, and requires
// exactly one audit row per request: N distinct correlation ids give N
// rows. It returns the row count.
func keyedLiveUnsaturatedAudit(t *testing.T, ctx context.Context, base *sql.DB, replicas []*http.ServeMux, audits []*keyedLiveAudit) int {
	t.Helper()
	var wg sync.WaitGroup
	for i := 0; i < keyedLiveUnsaturatedRequests; i++ {
		job := keyedLiveJob{"unsaturated backfill keyless", "/api/v0/admin/backfill", `{"scope_id":"km","operator_note":"km-unsaturated"}`, ""}
		switch i % 3 {
		case 1:
			job = keyedLiveJob{"unsaturated backfill keyed", "/api/v0/admin/backfill", `{"scope_id":"km","operator_note":"km-unsaturated"}`, fmt.Sprintf("km-un-%02d", i)}
		case 2:
			job = keyedLiveJob{"unsaturated workspace reindex keyless", "/api/v0/admin/reindex", `{"ingester":"repository"}`, ""}
		}
		wg.Add(1)
		go func(i int, job keyedLiveJob) {
			defer wg.Done()
			result := postKeyedLive(t, replicas[i%2], job.group, job.path, job.body, job.key, fmt.Sprintf("km-un-c%02d", i))
			if keyedLiveKind(result) != "executed" {
				t.Errorf("%s answered %d %v", job.group, result.status, result.body)
			}
		}(i, job)
	}
	wg.Wait()
	if errs := append(audits[0].appendErrors(), audits[1].appendErrors()...); len(errs) != 0 {
		t.Errorf("unsaturated audit appends failed: %v", errs)
	}
	rows := keyedLiveScalar(t, ctx, base, `SELECT count(*) FROM governance_audit_events WHERE correlation_id LIKE 'km-un-c%'`)
	if rows != keyedLiveUnsaturatedRequests {
		t.Errorf("unsaturated audit rows = %d, want %d", rows, keyedLiveUnsaturatedRequests)
	}
	return rows
}
