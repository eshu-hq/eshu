// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_nornicdb_answer_truth

package finding

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/graph"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

type retryableError interface{ Retryable() bool }

func retryIfRetryable(ctx context.Context, retries *atomic.Int64, op func() error) error {
	for attempt := 1; attempt <= 5; attempt++ {
		err := op()
		if err == nil {
			return nil
		}
		var r retryableError
		if !errors.As(err, &r) || !r.Retryable() || attempt == 5 {
			return err
		}
		retries.Add(1)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
	return nil
}

func profileMemoryBytes(plan neo4jdriver.ProfiledPlan) int64 {
	if plan == nil {
		return 0
	}
	asInt64 := func(key string) (int64, bool) {
		switch n := plan.Arguments()[key].(type) {
		case int64:
			return n, true
		case int:
			return int64(n), true
		case float64:
			return int64(n), true
		}
		return 0, false
	}
	if globalMem, ok := asInt64("GlobalMemory"); ok {
		return globalMem
	}
	total, _ := asInt64("Memory")
	for _, c := range plan.Children() {
		total += profileMemoryBytes(c)
	}
	return total
}

func collectProfileOperators(plan neo4jdriver.ProfiledPlan) []string {
	if plan == nil {
		return nil
	}
	name, _, _ := strings.Cut(plan.Operator(), "@")
	ops := []string{name}
	for _, c := range plan.Children() {
		ops = append(ops, collectProfileOperators(c)...)
	}
	return ops
}

type probeProfileResult struct {
	name             string
	rows             []map[string]any
	uids, operators  []string
	plan             neo4jdriver.ProfiledPlan
	dbHits, memBytes int64
}

func runProbeProfile(ctx context.Context, t *testing.T, runner *findingBoltRunner, name, cypher string, params map[string]any) probeProfileResult {
	t.Helper()
	rows, plan, err := runner.profileQuery(ctx, cypher, params)
	if err != nil || plan == nil {
		t.Fatalf("PROFILE %s: plan=%v err=%v", name, plan != nil, err)
	}
	uids := make([]string, 0, len(rows))
	for _, row := range rows {
		if uid, ok := row["uid"].(string); ok && uid != "" {
			uids = append(uids, uid)
		}
	}
	slices.Sort(uids)
	return probeProfileResult{name, rows, uids, collectProfileOperators(plan), plan, sumProfileDBHits(plan), profileMemoryBytes(plan)}
}

func unionSortedUIDs(sets ...[]string) []string {
	out := slices.Concat(sets...)
	slices.Sort(out)
	return slices.Compact(out)
}

func openSchemaRunner(t *testing.T) (context.Context, *findingBoltRunner) {
	t.Helper()
	runner := openFindingBoltRunner(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	if err := graph.EnsureSchema(ctx, runner, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("graph.EnsureSchema: %v", err)
	}
	return ctx, runner
}

func registerDelegatedCleanup(t *testing.T, runner *findingBoltRunner, findingUIDs []string, resourceUID string) {
	t.Helper()
	t.Cleanup(func() {
		cleanCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = runner.Execute(cleanCtx, sourcecypher.Statement{
			Operation: sourcecypher.OperationCanonicalRetract,
			Cypher:    `MATCH (f:CloudSecurityFinding) WHERE f.uid IN $uids DETACH DELETE f`, Parameters: map[string]any{"uids": findingUIDs},
		})
		if resourceUID != "" {
			_ = runner.Execute(cleanCtx, sourcecypher.Statement{
				Operation: sourcecypher.OperationCanonicalRetract,
				Cypher:    `MATCH (r:CloudResource {uid: $uid}) DETACH DELETE r`, Parameters: map[string]any{"uid": resourceUID},
			})
		}
	})
}

func assertFindingContributions(
	ctx context.Context, t *testing.T, runner *findingBoltRunner,
	uid, wantAccountID, wantPrimaryScope string, wantScopes, wantTargetUIDs []string,
) {
	t.Helper()
	assertFindingScopesAndAccount(ctx, t, runner, uid, wantAccountID, wantScopes, wantTargetUIDs)
	rows, err := runner.Run(ctx, `MATCH (f:CloudSecurityFinding {uid: $uid})
RETURN coalesce(f.scope_id, '') AS scope_id, coalesce(f.source_contributions_json, '') AS contribs_json`,
		map[string]any{"uid": uid})
	if err != nil || len(rows) != 1 {
		t.Fatalf("readback contributions %s: rows=%d err=%v", uid, len(rows), err)
	}
	if gotScope, _ := rows[0]["scope_id"].(string); wantPrimaryScope != "" && gotScope != wantPrimaryScope {
		t.Fatalf("finding %s primary scope_id = %q, want %q", uid, gotScope, wantPrimaryScope)
	}
	raw, _ := rows[0]["contribs_json"].(string)
	contribs := make(map[string]Contribution)
	if err := json.Unmarshal([]byte(raw), &contribs); err != nil {
		t.Fatalf("unmarshal contributions %s: %v", uid, err)
	}
	gotKeys := slices.Sorted(maps.Keys(contribs))
	wantKeys := make([]string, 0, len(wantScopes))
	for _, s := range wantScopes {
		wantKeys = append(wantKeys, ContributionKey(s, "guardduty"))
	}
	slices.Sort(wantKeys)
	if !slices.Equal(gotKeys, wantKeys) {
		t.Fatalf("finding %s contribution keys = %v, want %v", uid, gotKeys, wantKeys)
	}
}

func buildDelegatedRow(uid, memberAcct, scopeID, genID, lastSeen string, edge *ResourceEdge) Row {
	r := Row{
		UID: uid, Provider: "aws", SourceService: "guardduty", AccountID: memberAcct, Region: "us-east-1",
		FindingID: "gd-" + uid[len(uid)-12:], DedupKey: "dk-" + uid,
		FindingType: "Recon:EC2/Portscan", SeverityLabel: "HIGH", RecordState: "ACTIVE",
		LastSeenAt: strPtrLive(lastSeen), ScopeID: scopeID, GenerationID: genID,
	}
	if edge != nil {
		r.AffectedResourceEdges = []ResourceEdge{*edge}
	}
	return r
}

func buildContentionBatch(memberAcct, scopeID, genID, lastSeen string, edge *ResourceEdge, sharedUIDs, exclusiveUIDs []string, oddRound bool, skipStart, skipEnd int) ([]Row, []string) {
	rows := make([]Row, 0, len(sharedUIDs)+len(exclusiveUIDs))
	active := make([]string, 0, len(sharedUIDs)+len(exclusiveUIDs))
	for i, uid := range sharedUIDs {
		if !oddRound || i < skipStart || i >= skipEnd {
			rows = append(rows, buildDelegatedRow(uid, memberAcct, scopeID, genID, lastSeen, edge))
			active = append(active, uid)
		}
	}
	for i, uid := range exclusiveUIDs {
		if !oddRound || i < 2 {
			rows = append(rows, buildDelegatedRow(uid, memberAcct, scopeID, genID, lastSeen, nil))
			active = append(active, uid)
		}
	}
	return rows, active
}

type scopeActor struct {
	label, scope, acct, seen string
	exclusive                []string
	skipStart, skipEnd       int
}

// TestCloudSecurityFindingWriterLiveDelegatedAdminContention proves concurrent
// delegated-admin and member-account WriteCloudSecurityFindings,
// RetractSourceRecords (exercising the f.scope_ids contributing-scope probe),
// and concurrent ListScopeSourceServices readers against pinned Neo4j converge
// without deadlocks, races, or cross-scope contribution loss.
func TestCloudSecurityFindingWriterLiveDelegatedAdminContention(t *testing.T) {
	ctx, runner := openSchemaRunner(t)

	const (
		adminAcct, memberAcct       = "111111111111", "222222222222"
		sharedCount, exclusiveCount = 12, 4
		concurrentRounds            = 6
		// Newer member LastSeenAt gives coalesced shared findings memberScope as
		// primary f.scope_id, forcing admin RetractSourceRecords (adminAcct only)
		// to discover them through the f.scope_ids contributing-scope probe.
		adminSeen, memberSeen = "2026-12-08T10:00:00Z", "2026-12-08T10:05:00Z"
	)
	suffix := fmt.Sprintf("deleg-conc-%d", time.Now().UnixNano())
	adminScope := fmt.Sprintf("aws:%s:us-east-1:guardduty:%s", adminAcct, suffix)
	memberScope := fmt.Sprintf("aws:%s:us-east-1:guardduty:%s", memberAcct, suffix)
	memberResUID := fmt.Sprintf("aws:%s:us-east-1:aws_ec2_instance:i-conc-%s", memberAcct, suffix)

	sharedUIDs := make([]string, sharedCount)
	for i := range sharedCount {
		sharedUIDs[i] = fmt.Sprintf("cloud_security_finding:aws:%s:us-east-1:shared-%02d-%s", memberAcct, i, suffix)
	}
	adminOnlyUIDs, memberOnlyUIDs := make([]string, exclusiveCount), make([]string, exclusiveCount)
	for i := range exclusiveCount {
		adminOnlyUIDs[i] = fmt.Sprintf("cloud_security_finding:aws:%s:us-east-1:admin-only-%02d-%s", memberAcct, i, suffix)
		memberOnlyUIDs[i] = fmt.Sprintf("cloud_security_finding:aws:%s:us-east-1:member-only-%02d-%s", memberAcct, i, suffix)
	}
	registerDelegatedCleanup(t, runner, slices.Concat(sharedUIDs, adminOnlyUIDs, memberOnlyUIDs), memberResUID)

	if err := runner.Execute(ctx, sourcecypher.Statement{
		Operation: sourcecypher.OperationCanonicalUpsert,
		Cypher: `MERGE (r:CloudResource {uid: $uid})
SET r.account_id = $account_id, r.region = 'us-east-1', r.resource_type = 'aws_ec2_instance',
    r.arn = $arn, r.resource_id = $rid, r.scope_id = $scope_id`,
		Parameters: map[string]any{
			"uid": memberResUID, "account_id": memberAcct, "rid": "i-conc-" + suffix,
			"arn":      fmt.Sprintf("arn:aws:ec2:us-east-1:%s:instance/i-conc-%s", memberAcct, suffix),
			"scope_id": fmt.Sprintf("aws:%s:us-east-1", memberAcct),
		},
	}); err != nil {
		t.Fatalf("seed member CloudResource: %v", err)
	}

	edge := &ResourceEdge{ResourceUID: memberResUID, ResourceType: "aws_ec2_instance", ResourceID: "i-conc-" + suffix}
	writer, concurrentReader := NewGraphWriter(runner, runner, 25), NewGraphWriter(nil, runner, 25)
	actors := []scopeActor{
		{"admin", adminScope, adminAcct, adminSeen, adminOnlyUIDs, 6, 9},
		{"member", memberScope, memberAcct, memberSeen, memberOnlyUIDs, 9, 12},
	}
	for _, a := range actors {
		rows, _ := buildContentionBatch(memberAcct, a.scope, "gen-"+a.label+"-0", a.seen, edge, sharedUIDs, a.exclusive, false, 0, 0)
		if err := writer.WriteCloudSecurityFindings(ctx, rows, a.scope, "gen-"+a.label+"-0"); err != nil {
			t.Fatalf("seed %s findings: %v", a.label, err)
		}
	}
	for _, uid := range sharedUIDs {
		assertFindingContributions(ctx, t, runner, uid, memberAcct, memberScope, []string{adminScope, memberScope}, []string{memberResUID})
	}

	var (
		writersWG, readerWG   sync.WaitGroup
		writersDone           atomic.Bool
		readerOps, retryCount atomic.Int64
		start                 = make(chan struct{})
		errCh                 = make(chan error, 8)
	)
	for _, actor := range actors {
		writersWG.Add(1)
		go func(a scopeActor) {
			defer writersWG.Done()
			<-start
			for round := 1; round <= concurrentRounds; round++ {
				gen := fmt.Sprintf("gen-%s-%d", a.label, round)
				rows, active := buildContentionBatch(memberAcct, a.scope, gen, a.seen, edge, sharedUIDs, a.exclusive, round%2 == 1, a.skipStart, a.skipEnd)
				if err := retryIfRetryable(ctx, &retryCount, func() error {
					return writer.WriteCloudSecurityFindings(ctx, rows, a.scope, gen)
				}); err != nil {
					errCh <- fmt.Errorf("%s write round %d: %w", a.label, round, err)
					return
				}
				if err := retryIfRetryable(ctx, &retryCount, func() error {
					return writer.RetractSourceRecords(ctx, []string{a.scope}, []string{a.acct}, "guardduty", gen, active)
				}); err != nil {
					errCh <- fmt.Errorf("%s retract round %d: %w", a.label, round, err)
					return
				}
			}
		}(actor)
	}

	readerWG.Add(1)
	go func() {
		defer readerWG.Done()
		<-start
		for i := 0; !writersDone.Load() || i < 4; i++ {
			target := concurrentReader
			if i%2 == 1 {
				target = writer
			}
			for _, a := range actors {
				var svcs []string
				if err := retryIfRetryable(ctx, &retryCount, func() error {
					var readErr error
					svcs, readErr = target.ListScopeSourceServices(ctx, []string{a.scope}, []string{a.acct})
					return readErr
				}); err != nil {
					errCh <- fmt.Errorf("reader %s iter %d: %w", a.label, i, err)
					return
				}
				if !slices.Equal(svcs, []string{"guardduty"}) {
					errCh <- fmt.Errorf("reader %s iter %d = %v, want [guardduty]", a.label, i, svcs)
					return
				}
				readerOps.Add(1)
			}
		}
	}()

	close(start)
	writersWG.Wait()
	writersDone.Store(true)
	readerWG.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent delegated-admin contention error: %v", err)
	}

	// Deterministic settling pass replayed twice, asserting full postconditions
	// after each pass so replay 1 and replay 2 both independently prove idempotence:
	// keep all 12 shared + first 2 exclusive per scope; retract last 2 exclusive.
	retractedUIDs := slices.Concat(adminOnlyUIDs[2:], memberOnlyUIDs[2:])
	for range 2 {
		for _, a := range actors {
			gen := "gen-" + a.label + "-final"
			rows, active := buildContentionBatch(memberAcct, a.scope, gen, a.seen, edge, sharedUIDs, a.exclusive[:2], false, 0, 0)
			if err := writer.WriteCloudSecurityFindings(ctx, rows, a.scope, gen); err != nil {
				t.Fatalf("settling %s write: %v", a.label, err)
			}
			if err := writer.RetractSourceRecords(ctx, []string{a.scope}, []string{a.acct}, "guardduty", gen, active); err != nil {
				t.Fatalf("settling %s retract: %v", a.label, err)
			}
		}
		for _, uid := range sharedUIDs {
			assertFindingContributions(ctx, t, runner, uid, memberAcct, memberScope, []string{adminScope, memberScope}, []string{memberResUID})
		}
		for _, uid := range adminOnlyUIDs[:2] {
			assertFindingContributions(ctx, t, runner, uid, memberAcct, adminScope, []string{adminScope}, nil)
		}
		for _, uid := range memberOnlyUIDs[:2] {
			assertFindingContributions(ctx, t, runner, uid, memberAcct, memberScope, []string{memberScope}, nil)
		}
		retractedRows, err := runner.Run(ctx, `MATCH (f:CloudSecurityFinding) WHERE f.uid IN $uids RETURN f.uid AS uid`,
			map[string]any{"uids": retractedUIDs})
		if err != nil || len(retractedRows) != 0 {
			t.Fatalf("retracted exclusive UIDs check: rows=%+v err=%v, want 0", retractedRows, err)
		}
	}
	resRows, err := runner.Run(ctx, `MATCH (r:CloudResource {uid: $uid}) RETURN count(r) AS cnt`, map[string]any{"uid": memberResUID})
	if err != nil || resRows[0]["cnt"] != int64(1) {
		t.Fatalf("member CloudResource survivor check: rows=%+v err=%v", resRows, err)
	}
	t.Logf("CONTENTION SUMMARY: rounds=%d shared_verified=%d admin_only_kept=2 member_only_kept=2 retracted_deleted=%d reader_list_calls=%d transient_retries=%d",
		concurrentRounds, sharedCount, len(retractedUIDs), readerOps.Load(), retryCount.Load())
}

// TestCloudSecurityFindingWriterLiveContributingScopeProfileBeforeAfter seeds
// >=1000 :CloudSecurityFinding nodes in pinned Neo4j and profiles the exact
// 2-probe baseline (scope_id + account_id) vs 3-probe path (+ f.scope_ids) on
// identical cardinality, asserting discovery delta, DB-hit budgets, and memory ceilings.
func TestCloudSecurityFindingWriterLiveContributingScopeProfileBeforeAfter(t *testing.T) {
	ctx, runner := openSchemaRunner(t)

	const (
		noiseCount, maxProbeMemBytes   = 1000, int64(64 * 1024)
		adminAcct, memberAcct, otherAc = "111111111111", "222222222222", "333333333333"
	)
	suffix := fmt.Sprintf("profile-ba-%d", time.Now().UnixNano())
	adminScope := fmt.Sprintf("aws:%s:us-east-1:guardduty:%s", adminAcct, suffix)
	memberScope := fmt.Sprintf("aws:%s:us-east-1:guardduty:%s", memberAcct, suffix)
	otherScope := fmt.Sprintf("aws:%s:us-east-1:guardduty:%s", otherAc, suffix)
	sharedUID := fmt.Sprintf("cloud_security_finding:aws:%s:us-east-1:shared-%s", memberAcct, suffix)
	adminOnlyUID := fmt.Sprintf("cloud_security_finding:aws:%s:us-east-1:admin-only-%s", memberAcct, suffix)

	allUIDs := append(make([]string, 0, noiseCount+2), sharedUID, adminOnlyUID)
	noiseRows := make([]Row, 0, noiseCount)
	for i := range noiseCount {
		uid := fmt.Sprintf("cloud_security_finding:aws:%s:us-east-1:noise-%04d-%s", otherAc, i, suffix)
		allUIDs = append(allUIDs, uid)
		noiseRows = append(noiseRows, Row{
			UID: uid, Provider: "aws", SourceService: "guardduty", AccountID: otherAc, Region: "us-east-1",
			FindingID: fmt.Sprintf("gd-noise-%04d", i), DedupKey: fmt.Sprintf("dk-noise-%04d-%s", i, suffix),
			FindingType: "Recon:EC2/Portscan", SeverityLabel: "LOW", RecordState: "ACTIVE",
			ScopeID: otherScope, GenerationID: "gen-noise-1",
		})
	}
	registerDelegatedCleanup(t, runner, allUIDs, "")

	writer := NewGraphWriter(runner, runner, 250)
	if err := writer.WriteCloudSecurityFindings(ctx, noiseRows, otherScope, "gen-noise-1"); err != nil {
		t.Fatalf("seed noise findings: %v", err)
	}
	adminRows := []Row{
		buildDelegatedRow(sharedUID, memberAcct, adminScope, "gen-admin-1", "2026-12-08T10:00:00Z", nil),
		buildDelegatedRow(adminOnlyUID, memberAcct, adminScope, "gen-admin-1", "2026-12-08T10:00:00Z", nil),
	}
	if err := writer.WriteCloudSecurityFindings(ctx, adminRows, adminScope, "gen-admin-1"); err != nil {
		t.Fatalf("seed admin findings: %v", err)
	}
	if err := writer.WriteCloudSecurityFindings(ctx, []Row{buildDelegatedRow(sharedUID, memberAcct, memberScope, "gen-member-1", "2026-12-08T10:05:00Z", nil)}, memberScope, "gen-member-1"); err != nil {
		t.Fatalf("seed member shared finding: %v", err)
	}

	sharedCheck, err := runner.Run(ctx, `MATCH (f:CloudSecurityFinding {uid: $uid}) RETURN f.scope_id AS scope_id, f.account_id AS account_id`, map[string]any{"uid": sharedUID})
	if err != nil || len(sharedCheck) != 1 || sharedCheck[0]["scope_id"] != memberScope || sharedCheck[0]["account_id"] != memberAcct {
		t.Fatalf("sharedUID precondition mismatch: rows=%+v err=%v", sharedCheck, err)
	}
	countRows, err := runner.Run(ctx, `MATCH (f:CloudSecurityFinding) RETURN count(f) AS cnt`, nil)
	totalSeeded, _ := int64(0), error(nil)
	if len(countRows) == 1 {
		totalSeeded, _ = countRows[0]["cnt"].(int64)
	}
	if err != nil || totalSeeded < int64(noiseCount+2) {
		t.Fatalf("total seeded CloudSecurityFinding nodes = %d (err=%v), want >= %d", totalSeeded, err, noiseCount+2)
	}

	pScope := runProbeProfile(ctx, t, runner, "lookupFindingsByScopeIDsCypher", lookupFindingsByScopeIDsCypher, map[string]any{"scope_ids": []string{adminScope}})
	pAccount := runProbeProfile(ctx, t, runner, "lookupFindingsByAccountIDsCypher", lookupFindingsByAccountIDsCypher, map[string]any{"account_ids": []string{adminAcct}})
	pContrib := runProbeProfile(ctx, t, runner, "lookupFindingsByContributingScopeIDsCypher", lookupFindingsByContributingScopeIDsCypher, map[string]any{"scope_ids": []string{adminScope}})

	beforeUIDs := unionSortedUIDs(pScope.uids, pAccount.uids)
	afterUIDs := unionSortedUIDs(pScope.uids, pAccount.uids, pContrib.uids)
	wantAfter := unionSortedUIDs([]string{adminOnlyUID, sharedUID})
	if !slices.Equal(beforeUIDs, []string{adminOnlyUID}) {
		t.Fatalf("2-probe baseline matched %v, want [%s] (must miss sharedUID)", beforeUIDs, adminOnlyUID)
	}
	if len(pContrib.rows) != 2 || pContrib.plan.Records() != 2 || !slices.Equal(afterUIDs, wantAfter) {
		t.Fatalf("3-probe mismatch: rows=%d records=%d afterUIDs=%v want=%v", len(pContrib.rows), pContrib.plan.Records(), afterUIDs, wantAfter)
	}

	total2ProbeHits, total3ProbeHits := pScope.dbHits+pAccount.dbHits, pScope.dbHits+pAccount.dbHits+pContrib.dbHits
	deltaHits := total3ProbeHits - total2ProbeHits
	total2ProbeMem, total3ProbeMem := pScope.memBytes+pAccount.memBytes, pScope.memBytes+pAccount.memBytes+pContrib.memBytes
	deltaMem, maxProbeHits := total3ProbeMem-total2ProbeMem, 3*totalSeeded+50
	if pContrib.dbHits <= 0 || pContrib.dbHits > maxProbeHits {
		t.Fatalf("dbHits budget failed: probe=%d max=%d totalSeeded=%d\n%s", pContrib.dbHits, maxProbeHits, totalSeeded, formatProfilePlan(pContrib.plan, 0))
	}
	if pContrib.memBytes <= 0 || pContrib.memBytes > maxProbeMemBytes || total3ProbeMem > maxProbeMemBytes {
		t.Fatalf("memory ceiling check failed (must be >0 and <=ceiling): probe=%d total3=%d ceiling=%d", pContrib.memBytes, total3ProbeMem, maxProbeMemBytes)
	}

	t.Logf("\nPROFILE BEFORE/AFTER SUMMARY (seeded_total=%d, noise=%d, admin_matches=2)\n"+
		"%-44s | %4s | %7s | %8s | %s\n"+
		"%-44s | %4d | %7d | %8d | %s\n"+
		"%-44s | %4d | %7d | %8d | %s\n"+
		"%-44s | %4d | %7d | %8d | %s\n"+
		"---------------------------------------------+------+---------+----------+----------------------------------\n"+
		"%-44s | %4d | %7d | %8d | misses_shared=%v\n"+
		"%-44s | %4d | %7d | %8d | misses_shared=%v\n"+
		"%-44s | %+4d | %+7d | %+8d | dbHits_per_node=%.2f (budget<=%d)\n",
		totalSeeded, noiseCount,
		"Probe / Path", "Rows", "DB Hits", "Mem(B)", "Operators",
		pScope.name, len(pScope.rows), pScope.dbHits, pScope.memBytes, strings.Join(pScope.operators, " -> "),
		pAccount.name, len(pAccount.rows), pAccount.dbHits, pAccount.memBytes, strings.Join(pAccount.operators, " -> "),
		pContrib.name, len(pContrib.rows), pContrib.dbHits, pContrib.memBytes, strings.Join(pContrib.operators, " -> "),
		"BEFORE (2-probe: scope_id + account_id)", len(beforeUIDs), total2ProbeHits, total2ProbeMem, !slices.Contains(beforeUIDs, sharedUID),
		"AFTER  (3-probe: + contributing scope_ids)", len(afterUIDs), total3ProbeHits, total3ProbeMem, !slices.Contains(afterUIDs, sharedUID),
		"DELTA  (3-probe - 2-probe)", len(afterUIDs)-len(beforeUIDs), deltaHits, deltaMem, float64(pContrib.dbHits)/float64(totalSeeded), maxProbeHits)

	for _, res := range []probeProfileResult{pScope, pAccount, pContrib} {
		t.Logf("FULL PLAN %s (rows=%d dbHits=%d memBytes=%d):\n%s",
			res.name, len(res.rows), res.dbHits, res.memBytes, formatProfilePlan(res.plan, 0))
	}
}
