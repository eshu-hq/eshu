// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/replay/cassette"
	faultscript "github.com/eshu-hq/eshu/go/internal/storage/cypher/fault/script"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
	"github.com/eshu-hq/eshu/go/tools/internal/conformance/stack"
	gcpsynth "github.com/eshu-hq/eshu/go/tools/internal/synth/gcp"
)

type leaseBarrierRecord struct {
	WorkItemID   string `json:"work_item_id"`
	ClaimedAt    string `json:"claimed_at"`
	AttemptCount int    `json:"attempt_count,omitempty"`
	Domain       string `json:"domain,omitempty"`
	State        string `json:"state,omitempty"`
}

func (e *faultRunEnv) runForcedLeaseExpiry(ctx context.Context) (string, error) {
	st, db, err := e.startStackAndDrive(ctx, "fi-lease", e.cassettePath)
	if err != nil {
		return "", err
	}
	defer func() { _ = db.Close(); _ = st.Close() }()

	logDir := filepath.Join(e.workDir, "logs", CellForcedLeaseExpiry)
	if err := os.MkdirAll(logDir, 0o750); err != nil {
		return "", fmt.Errorf("create log dir: %w", err)
	}
	barrierPath := filepath.Clean(filepath.Join(logDir, "lease-expiry-barrier"))

	envProj := st.Env("ESHU_REDUCER_WORKERS=4")
	envRed := st.Env("ESHU_REDUCER_WORKERS=4", "ESHU_IFA_LEASE_EXPIRY_BARRIER="+barrierPath)

	projector, err := stack.StartProcess("projector", e.bins.Ingester, []string{"--role=project"}, envProj, filepath.Join(logDir, "projector.log"))
	if err != nil {
		return "", fmt.Errorf("start projector: %w", err)
	}
	defer func() { _ = projector.Stop() }()

	reducerProc, err := stack.StartProcess("reducer", e.bins.ReducerFault, nil, envRed, filepath.Join(logDir, "reducer.log"))
	if err != nil {
		return "", fmt.Errorf("start fault-tagged reducer: %w", err)
	}
	defer func() { _ = reducerProc.Stop() }()

	held, err := waitForBarrierRecord(ctx, barrierPath+".held.json", reducerProc, 60*time.Second)
	if err != nil {
		return "", fmt.Errorf("lease expiry barrier never engaged: %w\n--- reducer tail ---\n%s", err, reducerProc.TailLog(25))
	}

	if err := expireHeldLease(ctx, db, held); err != nil {
		return "", err
	}
	if err := waitForReplacementClaim(ctx, db, held, barrierPath+".finished.json", 60*time.Second); err != nil {
		return "", err
	}
	if err := writeBarrierRelease(barrierPath, held); err != nil {
		return "", err
	}
	finished, err := waitForBarrierRecord(ctx, barrierPath+".finished.json", reducerProc, 30*time.Second)
	if err != nil {
		return "", fmt.Errorf("barrier never wrote finished.json: %w", err)
	}
	if finished.State != "released" {
		return "", fmt.Errorf("barrier finished with state=%q, want \"released\"", finished.State)
	}

	if _, err := stack.WaitForCleanDrain(ctx, db, e.opts.DrainTimeout, projector, reducerProc); err != nil {
		return "", fmt.Errorf("drain after forced lease expiry failed: %w\n--- reducer tail ---\n%s", err, reducerProc.TailLog(25))
	}
	if err := verifyHeldItemTerminal(ctx, db, held); err != nil {
		return "", err
	}
	_ = projector.Stop()
	_ = reducerProc.Stop()

	snap, err := st.SnapshotGraph(ctx)
	if err != nil {
		return "", fmt.Errorf("snapshot graph after forced lease expiry: %w", err)
	}
	if err := e.assertMatchesBaseline(CellForcedLeaseExpiry, snap); err != nil {
		return "", err
	}
	return fmt.Sprintf("expired held claim %s (attempt %d -> %d); converged to digest=%s",
		held.WorkItemID, held.AttemptCount, held.AttemptCount+1, snap.Digest), nil
}

func (e *faultRunEnv) runTransientGraphWriteFailure(ctx context.Context) (string, error) {
	st, db, err := e.startStackAndDrive(ctx, "fi-write", e.cassettePath)
	if err != nil {
		return "", err
	}
	defer func() { _ = db.Close(); _ = st.Close() }()

	scriptPath := filepath.Join(e.workDir, "fault-transient-write.json")
	opMatch := cloudResourceMergeOperationHint
	fs := faultscript.Script{
		Version: faultscript.CurrentVersion,
		Faults: []faultscript.FaultOp{{
			Kind:    faultscript.KindFailGraphWriteOnceThenSucceed,
			Trigger: faultscript.Trigger{OperationMatch: &opMatch},
			Target:  faultscript.Target{Lane: faultscript.LaneQueueRetry},
		}},
	}
	if err := writeValidatedFaultScript(scriptPath, fs); err != nil {
		return "", err
	}

	logDir := filepath.Join(e.workDir, "logs", CellTransientGraphWriteFailure)
	envProj := st.Env("ESHU_REDUCER_WORKERS=4")
	envRed := st.Env("ESHU_REDUCER_WORKERS=4", "ESHU_IFA_FAULT_SCRIPT="+scriptPath)

	projector, err := stack.StartProcess("projector", e.bins.Ingester, []string{"--role=project"}, envProj, filepath.Join(logDir, "projector.log"))
	if err != nil {
		return "", fmt.Errorf("start projector: %w", err)
	}
	defer func() { _ = projector.Stop() }()

	reducerProc, err := stack.StartProcess("reducer", e.bins.ReducerFault, nil, envRed, filepath.Join(logDir, "reducer.log"))
	if err != nil {
		return "", fmt.Errorf("start fault-tagged reducer: %w", err)
	}
	defer func() { _ = reducerProc.Stop() }()

	if _, err := stack.WaitForCleanDrain(ctx, db, e.opts.DrainTimeout, projector, reducerProc); err != nil {
		return "", fmt.Errorf("drain after transient write failure failed: %w\n--- reducer tail ---\n%s", err, reducerProc.TailLog(25))
	}

	markerPath := scriptPath + ".restart-sentinel.once-fired"
	// #nosec G304 -- markerPath is derived inside this run's temp directory.
	markerBytes, err := os.ReadFile(markerPath)
	if err != nil {
		return "", fmt.Errorf("once-fired marker missing at %s (fault never fired): %w", markerPath, err)
	}
	if !strings.Contains(string(markerBytes), opMatch) {
		return "", fmt.Errorf("once-fired marker does not match %q:\n%s", opMatch, string(markerBytes))
	}

	retried, err := stack.CountRetriedReducerRows(ctx, db, gcpMaterializationDomain)
	if err != nil {
		return "", fmt.Errorf("count retried rows after transient write failure: %w", err)
	}
	if retried <= e.baselineRetried {
		return "", fmt.Errorf("retried %s count (%d) did not exceed baseline (%d)", gcpMaterializationDomain, retried, e.baselineRetried)
	}
	_ = projector.Stop()
	_ = reducerProc.Stop()

	snap, err := st.SnapshotGraph(ctx)
	if err != nil {
		return "", fmt.Errorf("snapshot graph after transient write failure: %w", err)
	}
	if err := e.assertMatchesBaseline(CellTransientGraphWriteFailure, snap); err != nil {
		return "", err
	}
	return fmt.Sprintf("once-fired marker confirmed; retried rows %d -> %d; digest=%s", e.baselineRetried, retried, snap.Digest), nil
}

func (e *faultRunEnv) runBackendRestartMidDrain(ctx context.Context) (string, error) {
	if e.opts.NoDocker {
		return "", errors.New("backend-restart-mid-drain requires Docker container ownership (cannot run with -no-docker)")
	}
	st, db, err := e.startStackAndDrive(ctx, "fi-restart", e.cassettePath)
	if err != nil {
		return "", err
	}
	defer func() { _ = db.Close(); _ = st.Close() }()

	scriptPath := filepath.Join(e.workDir, "fault-restart-backend.json")
	afterGroups := 1
	fs := faultscript.Script{
		Version: faultscript.CurrentVersion,
		Faults: []faultscript.FaultOp{{
			Kind:    faultscript.KindRestartBackendBetweenPhaseGroups,
			Trigger: faultscript.Trigger{AfterPhaseGroups: &afterGroups},
		}},
	}
	if err := writeValidatedFaultScript(scriptPath, fs); err != nil {
		return "", err
	}
	sentinelPath := scriptPath + ".restart-sentinel"

	logDir := filepath.Join(e.workDir, "logs", CellBackendRestartMidDrain)
	envProj := st.Env("ESHU_REDUCER_WORKERS=4")
	envRed := st.Env("ESHU_REDUCER_WORKERS=4", "ESHU_IFA_FAULT_SCRIPT="+scriptPath)

	projector, err := stack.StartProcess("projector", e.bins.Ingester, []string{"--role=project"}, envProj, filepath.Join(logDir, "projector.log"))
	if err != nil {
		return "", fmt.Errorf("start projector: %w", err)
	}
	defer func() { _ = projector.Stop() }()

	reducerProc, err := stack.StartProcess("reducer", e.bins.ReducerFault, nil, envRed, filepath.Join(logDir, "reducer.log"))
	if err != nil {
		return "", fmt.Errorf("start fault-tagged reducer: %w", err)
	}
	defer func() { _ = reducerProc.Stop() }()

	watchDone := make(chan error, 1)
	go func() {
		watchDone <- watchAndRestartNeo4j(ctx, st, sentinelPath, 90*time.Second)
	}()

	if _, err := stack.WaitForCleanDrain(ctx, db, e.opts.DrainTimeout, projector, reducerProc); err != nil {
		return "", fmt.Errorf("drain after backend restart failed: %w\n--- reducer tail ---\n%s", err, reducerProc.TailLog(25))
	}
	if err := <-watchDone; err != nil {
		return "", fmt.Errorf("backend restart fault did not fire cleanly: %w", err)
	}
	_ = projector.Stop()
	_ = reducerProc.Stop()

	snap, err := st.SnapshotGraph(ctx)
	if err != nil {
		return "", fmt.Errorf("snapshot graph after backend restart: %w", err)
	}
	if err := e.assertMatchesBaseline(CellBackendRestartMidDrain, snap); err != nil {
		return "", err
	}
	return fmt.Sprintf("restarted %s on sentinel mid-drain; converged to digest=%s", st.Neo4jName, snap.Digest), nil
}

func (e *faultRunEnv) runDeltaRetraction(ctx context.Context) (string, error) {
	gen1Path, gen2Path, plan, err := buildDeltaRetractionCassettes(e.workDir, e.opts.Seed)
	if err != nil {
		return "", err
	}
	st, db, err := e.startStackAndDrive(ctx, "fi-retract", gen1Path)
	if err != nil {
		return "", err
	}
	defer func() { _ = db.Close(); _ = st.Close() }()

	env := st.Env("ESHU_REDUCER_WORKERS=4")
	logDir := filepath.Join(e.workDir, "logs", CellDeltaRetraction)
	projector, err := stack.StartProcess("projector", e.bins.Ingester, []string{"--role=project"}, env, filepath.Join(logDir, "projector.log"))
	if err != nil {
		return "", fmt.Errorf("start projector: %w", err)
	}
	defer func() { _ = projector.Stop() }()

	reducerProc, err := stack.StartProcess("reducer", e.bins.Reducer, nil, env, filepath.Join(logDir, "reducer.log"))
	if err != nil {
		return "", fmt.Errorf("start reducer: %w", err)
	}
	defer func() { _ = reducerProc.Stop() }()

	gen1Counts, err := stack.WaitForCleanDrain(ctx, db, e.opts.DrainTimeout, projector, reducerProc)
	if err != nil {
		return "", fmt.Errorf("generation 1 drain failed: %w", err)
	}
	beforeNames, err := st.QueryCloudResourceNames(ctx)
	if err != nil {
		return "", fmt.Errorf("query generation 1 cloud resources: %w", err)
	}
	for _, want := range append(append([]string(nil), plan.removed...), append(plan.survivingA, plan.survivingB...)...) {
		if _, ok := beforeNames[want]; !ok {
			return "", fmt.Errorf("generation 1 missing expected CloudResource %q", want)
		}
	}

	if err := driveCassetteFile(ctx, db, gen2Path, 2); err != nil {
		return "", fmt.Errorf("drive generation 2 delta cassette: %w", err)
	}
	if err := waitForTotalWorkItemsAbove(ctx, db, gen1Counts.FactWorkItemsTotal, 30*time.Second); err != nil {
		return "", err
	}
	// Run the production waiting-audit pass at a short cadence during gen 2
	// drain: eshu-reducer's built-in auditor ticks every 5m, which exceeds
	// typical test drain budgets when cloud_inventory_admission and
	// gcp_resource_materialization hit the check-then-park race window.
	auditCtx, cancelAudit := context.WithCancel(ctx)
	auditor := reducerqueue.ReducerWaitingAuditor{
		Queue:    reducerqueue.NewReducerQueue(postgres.SQLDB{DB: db}, "conformance-waiting-auditor", time.Minute),
		Interval: 2 * time.Second,
	}
	go func() { _ = auditor.Run(auditCtx) }()
	defer cancelAudit()

	if _, err := stack.WaitForCleanDrain(ctx, db, e.opts.DrainTimeout, projector, reducerProc); err != nil {
		return "", fmt.Errorf("generation 2 drain failed: %w\n--- reducer tail ---\n%s", err, reducerProc.TailLog(25))
	}
	cancelAudit()
	_ = projector.Stop()
	_ = reducerProc.Stop()

	afterNames, err := st.QueryCloudResourceNames(ctx)
	if err != nil {
		return "", fmt.Errorf("query generation 2 cloud resources: %w", err)
	}
	for _, gone := range plan.removed {
		if _, stillPresent := afterNames[gone]; stillPresent {
			return "", fmt.Errorf("retracted CloudResource %q still present in Neo4j after generation 2", gone)
		}
	}
	for _, keep := range append(append([]string(nil), plan.survivingA...), plan.survivingB...) {
		if _, ok := afterNames[keep]; !ok {
			return "", fmt.Errorf("surviving CloudResource %q was unexpectedly deleted after generation 2", keep)
		}
	}
	return fmt.Sprintf("retracted %d removed resource(s); preserved %d project-A + %d project-B surviving resources",
		len(plan.removed), len(plan.survivingA), len(plan.survivingB)), nil
}

type deltaRetractionPlan struct {
	removed    []string
	survivingA []string
	survivingB []string
}

func buildDeltaRetractionCassettes(workDir string, seed uint64) (string, string, deltaRetractionPlan, error) {
	rawA, err := gcpsynth.Generate(gcpsynth.Options{Seed: seed, ProjectID: "conformance-delta-a", ResourceCount: 6})
	if err != nil {
		return "", "", deltaRetractionPlan{}, fmt.Errorf("generate project-a cassette: %w", err)
	}
	rawB, err := gcpsynth.Generate(gcpsynth.Options{Seed: seed + 1, ProjectID: "conformance-delta-b", ResourceCount: 4})
	if err != nil {
		return "", "", deltaRetractionPlan{}, fmt.Errorf("generate project-b cassette: %w", err)
	}
	fileA, err := cassette.ParseAndValidate(rawA)
	if err != nil {
		return "", "", deltaRetractionPlan{}, fmt.Errorf("parse project-a cassette: %w", err)
	}
	fileB, err := cassette.ParseAndValidate(rawB)
	if err != nil {
		return "", "", deltaRetractionPlan{}, fmt.Errorf("parse project-b cassette: %w", err)
	}
	scopeA := fileA.Scopes[0]
	scopeB := fileB.Scopes[0]

	gen1 := cassette.File{
		Collector:     fileA.Collector,
		SchemaVersion: cassette.SchemaVersionV1,
		Scopes:        []cassette.Scope{scopeA, scopeB},
	}

	var plan deltaRetractionPlan
	var resourceFactsA []cassette.Fact
	for _, f := range scopeA.Facts {
		if f.FactKind == "gcp_cloud_resource" {
			resourceFactsA = append(resourceFactsA, f)
		}
	}
	if len(resourceFactsA) < 6 {
		return "", "", deltaRetractionPlan{}, fmt.Errorf("expected at least 6 project-a resource facts, got %d", len(resourceFactsA))
	}
	removedSet := map[string]bool{}
	for i, f := range resourceFactsA {
		name, _ := f.Payload["full_resource_name"].(string)
		if i < 2 {
			plan.removed = append(plan.removed, name)
			removedSet[name] = true
		} else {
			plan.survivingA = append(plan.survivingA, name)
		}
	}
	for _, f := range scopeB.Facts {
		if f.FactKind == "gcp_cloud_resource" {
			if name, _ := f.Payload["full_resource_name"].(string); name != "" {
				plan.survivingB = append(plan.survivingB, name)
			}
		}
	}

	gen2ScopeA := scopeA
	gen2ScopeA.GenerationID = scopeA.GenerationID + "-gen2"
	gen2ScopeA.ObservedAt = scopeA.ObservedAt.Add(time.Minute)
	gen2ScopeA.Facts = nil
	for _, f := range scopeA.Facts {
		if factReferencesRemoved(f, removedSet) {
			continue
		}
		gen2ScopeA.Facts = append(gen2ScopeA.Facts, f)
	}
	gen2 := cassette.File{
		Collector:     fileA.Collector,
		SchemaVersion: cassette.SchemaVersionV1,
		Scopes:        []cassette.Scope{gen2ScopeA},
	}

	gen1Path := filepath.Join(workDir, "delta-gen1.json")
	gen2Path := filepath.Join(workDir, "delta-gen2.json")
	if err := writeCassetteJSON(gen1Path, gen1); err != nil {
		return "", "", deltaRetractionPlan{}, err
	}
	if err := writeCassetteJSON(gen2Path, gen2); err != nil {
		return "", "", deltaRetractionPlan{}, err
	}
	return gen1Path, gen2Path, plan, nil
}

func factReferencesRemoved(f cassette.Fact, removed map[string]bool) bool {
	for _, key := range []string{"full_resource_name", "source_resource", "target_resource", "resource_name"} {
		if v, ok := f.Payload[key].(string); ok && removed[v] {
			return true
		}
	}
	return false
}

func writeCassetteJSON(path string, cf cassette.File) error {
	raw, err := json.MarshalIndent(cf, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal cassette %s: %w", path, err)
	}
	if _, err := cassette.ParseAndValidate(raw); err != nil {
		return fmt.Errorf("validate cassette %s: %w", path, err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return fmt.Errorf("write cassette %s: %w", path, err)
	}
	return nil
}

func writeValidatedFaultScript(path string, fs faultscript.Script) error {
	data, err := json.MarshalIndent(fs, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal fault script: %w", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("write fault script %s: %w", path, err)
	}
	if _, err := faultscript.Load(path); err != nil {
		return fmt.Errorf("validate written fault script: %w", err)
	}
	return nil
}

func waitForBarrierRecord(ctx context.Context, path string, proc *stack.Process, timeout time.Duration) (leaseBarrierRecord, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !proc.Alive() {
			return leaseBarrierRecord{}, fmt.Errorf("reducer exited before %s appeared", filepath.Base(path))
		}
		// #nosec G304 -- path is created inside this run's temp directory.
		raw, err := os.ReadFile(path)
		if err == nil {
			var rec leaseBarrierRecord
			if err := json.Unmarshal(raw, &rec); err != nil {
				return leaseBarrierRecord{}, fmt.Errorf("decode %s: %w", path, err)
			}
			if rec.WorkItemID == "" || rec.ClaimedAt == "" {
				return leaseBarrierRecord{}, fmt.Errorf("incomplete barrier record in %s: %+v", path, rec)
			}
			return rec, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return leaseBarrierRecord{}, fmt.Errorf("read %s: %w", path, err)
		}
		select {
		case <-ctx.Done():
			return leaseBarrierRecord{}, fmt.Errorf("wait for %s canceled: %w", filepath.Base(path), ctx.Err())
		case <-time.After(50 * time.Millisecond):
		}
	}
	return leaseBarrierRecord{}, fmt.Errorf("timed out after %s waiting for %s", timeout, filepath.Base(path))
}

func expireHeldLease(ctx context.Context, db *sql.DB, held leaseBarrierRecord) error {
	const sqlQuery = `
WITH expiring AS MATERIALIZED (
	SELECT work_item_id
	  FROM fact_work_items
	 WHERE work_item_id = $1
	   AND stage = 'reducer'
	   AND status IN ('claimed', 'running')
	   AND last_attempt_at = $2::timestamptz
	   AND attempt_count = $3
	   AND claim_until > clock_timestamp()
	 ORDER BY work_item_id COLLATE "C"
	 FOR NO KEY UPDATE
),
expired AS (
	UPDATE fact_work_items
	   SET claim_until = now() - interval '5 seconds'
	 WHERE work_item_id IN (SELECT work_item_id FROM expiring)
	RETURNING work_item_id
)
SELECT count(*) FROM expired`
	var updated int
	if err := db.QueryRowContext(ctx, sqlQuery, held.WorkItemID, held.ClaimedAt, held.AttemptCount).Scan(&updated); err != nil {
		return fmt.Errorf("expire held lease for %s: %w", held.WorkItemID, err)
	}
	if updated != 1 {
		return fmt.Errorf("expected to expire exactly 1 held row for %s, updated %d", held.WorkItemID, updated)
	}
	return nil
}

func waitForReplacementClaim(ctx context.Context, db *sql.DB, held leaseBarrierRecord, finishedPath string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(finishedPath); err == nil {
			return errors.New("held handler finished before replacement claim arrived")
		}
		var count int
		err := db.QueryRowContext(
			ctx,
			`SELECT count(*) FROM fact_work_items WHERE work_item_id = $1 AND stage = 'reducer' AND last_attempt_at <> $2::timestamptz AND attempt_count > $3`,
			held.WorkItemID, held.ClaimedAt, held.AttemptCount,
		).Scan(&count)
		if err != nil {
			return fmt.Errorf("poll replacement claim for %s: %w", held.WorkItemID, err)
		}
		if count > 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for replacement claim canceled: %w", ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
	return fmt.Errorf("timed out after %s waiting for replacement claim of %s", timeout, held.WorkItemID)
}

func writeBarrierRelease(barrierPath string, held leaseBarrierRecord) error {
	payload, err := json.Marshal(struct {
		WorkItemID string `json:"work_item_id"`
		ClaimedAt  string `json:"claimed_at"`
	}{
		WorkItemID: held.WorkItemID,
		ClaimedAt:  held.ClaimedAt,
	})
	if err != nil {
		return fmt.Errorf("marshal barrier release: %w", err)
	}
	tmpPath := barrierPath + ".release.tmp"
	if err := os.WriteFile(tmpPath, payload, 0o600); err != nil {
		return fmt.Errorf("write barrier release temp file: %w", err)
	}
	if err := os.Rename(tmpPath, barrierPath+".release"); err != nil {
		return fmt.Errorf("publish barrier release file: %w", err)
	}
	return nil
}

func verifyHeldItemTerminal(ctx context.Context, db *sql.DB, held leaseBarrierRecord) error {
	var count int
	err := db.QueryRowContext(
		ctx,
		`SELECT count(*) FROM fact_work_items
		  WHERE work_item_id = $1
		    AND stage = 'reducer'
		    AND status = 'succeeded'
		    AND attempt_count = $2
		    AND last_attempt_at <> $3::timestamptz
		    AND lease_owner IS NULL
		    AND claim_until IS NULL`,
		held.WorkItemID, held.AttemptCount+1, held.ClaimedAt,
	).Scan(&count)
	if err != nil {
		return fmt.Errorf("verify held item terminal row: %w", err)
	}
	if count != 1 {
		return fmt.Errorf("expected 1 terminal succeeded row at attempt %d for %s, got %d",
			held.AttemptCount+1, held.WorkItemID, count)
	}
	return nil
}

func watchAndRestartNeo4j(ctx context.Context, st *stack.Stack, sentinelPath string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(sentinelPath); err == nil {
			if err := st.RestartGraph(ctx); err != nil {
				_ = os.Remove(sentinelPath)
				return fmt.Errorf("restart graph backend on sentinel: %w", err)
			}
			if err := os.Remove(sentinelPath); err != nil {
				return fmt.Errorf("remove restart sentinel %s: %w", sentinelPath, err)
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("watch restart sentinel canceled: %w", ctx.Err())
		case <-time.After(150 * time.Millisecond):
		}
	}
	return fmt.Errorf("restart sentinel %s never appeared within %s", sentinelPath, timeout)
}

func waitForTotalWorkItemsAbove(ctx context.Context, db *sql.DB, previousTotal int64, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		counts, err := stack.QueryDrainCounts(ctx, db)
		if err != nil {
			return fmt.Errorf("query drain counts while waiting for generation 2: %w", err)
		}
		if counts.FactWorkItemsTotal > previousTotal {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for generation 2 work items canceled: %w", ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
	return fmt.Errorf("no new fact_work_items rows appeared above %d within %s", previousTotal, timeout)
}
