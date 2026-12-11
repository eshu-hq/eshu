// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"reflect"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
	testlogging "github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

// fencedTable models cloudposture's production scope-generation fencing rules:
// an active generation supersedes writes for any other generation, and within
// the active generation a row upsert only applies when (fencing_token,
// observed_at) is >= the stored row's monotonic fence.
type fencedTable[R any] struct {
	activeGen string
	rows      map[string]R
	results   []cloudposture.WriteResult
	keyOf     func(R) string
	fenceOf   func(R) (int64, time.Time)
}

func newFencedTable[R any](keyOf func(R) string, fenceOf func(R) (int64, time.Time)) *fencedTable[R] {
	return &fencedTable[R]{
		rows:    make(map[string]R),
		keyOf:   keyOf,
		fenceOf: fenceOf,
	}
}

func (t *fencedTable[R]) apply(genID string, complete bool, incoming []R) cloudposture.WriteResult {
	if t.activeGen != "" && t.activeGen != genID {
		res := cloudposture.WriteResult{
			Superseded:   true,
			StaleSkipped: int64(len(incoming)),
			PruneStatus:  cloudposture.PruneStatusSuperseded,
		}
		t.results = append(t.results, res)
		return res
	}
	if t.activeGen == "" {
		t.activeGen = genID
	}

	var upserted, staleSkipped int64
	for _, row := range incoming {
		k := t.keyOf(row)
		candToken, candObs := t.fenceOf(row)
		cur, exists := t.rows[k]
		if !exists {
			t.rows[k] = row
			upserted++
			continue
		}
		curToken, curObs := t.fenceOf(cur)
		if candToken > curToken || (candToken == curToken && !candObs.Before(curObs)) {
			t.rows[k] = row
			upserted++
		} else {
			staleSkipped++
		}
	}

	pruneStatus := cloudposture.PruneStatusNotComplete
	pruneSource := ""
	if complete {
		pruneStatus = cloudposture.PruneStatusApplied
		pruneSource = cloudposture.PruneFenceSourceBatch
	}
	res := cloudposture.WriteResult{
		Upserted:         upserted,
		StaleSkipped:     staleSkipped,
		PruneStatus:      pruneStatus,
		PruneFenceSource: pruneSource,
	}
	t.results = append(t.results, res)
	return res
}

type fencedPostureStore struct {
	table *fencedTable[cloudposture.PostureRow]
}

func (s *fencedPostureStore) ReplaceScopeGeneration(_ context.Context, w cloudposture.PostureGenerationWrite) (cloudposture.WriteResult, error) {
	return s.table.apply(w.GenerationID, w.Complete, w.Rows), nil
}

type fencedFindingStore struct {
	table *fencedTable[cloudposture.FindingRow]
}

func (s *fencedFindingStore) ReplaceScopeGeneration(_ context.Context, w cloudposture.FindingGenerationWrite) (cloudposture.WriteResult, error) {
	return s.table.apply(w.GenerationID, w.Complete, w.Rows), nil
}

type fencedTAChecksStore struct {
	table *fencedTable[cloudposture.TrustedAdvisorCheckRow]
}

func (s *fencedTAChecksStore) ReplaceChecksScopeGeneration(_ context.Context, w cloudposture.TrustedAdvisorCheckGenerationWrite) (cloudposture.WriteResult, error) {
	return s.table.apply(w.GenerationID, w.Complete, w.Rows), nil
}

type fencedTAResourcesStore struct {
	table *fencedTable[cloudposture.TrustedAdvisorResourceRow]
}

func (s *fencedTAResourcesStore) ReplaceResourcesScopeGeneration(_ context.Context, w cloudposture.TrustedAdvisorResourceGenerationWrite) (cloudposture.WriteResult, error) {
	return s.table.apply(w.GenerationID, w.Complete, w.Rows), nil
}

type fencedAccountMetadataStore struct {
	table *fencedTable[cloudposture.AccountMetadataRow]
}

func (s *fencedAccountMetadataStore) ReplaceScopeGeneration(_ context.Context, w cloudposture.AccountMetadataGenerationWrite) (cloudposture.WriteResult, error) {
	return s.table.apply(w.GenerationID, w.Complete, w.Rows), nil
}

// fencedSnapshotStore models cloud_vulnerability_snapshots ON CONFLICT DO NOTHING
// immutability keyed on the natural daily snapshot key.
type fencedSnapshotStore struct {
	rows          map[string]cloudposture.SnapshotRow
	insertedCalls []int64
}

func (s *fencedSnapshotStore) InsertSnapshots(_ context.Context, rows []cloudposture.SnapshotRow) (int64, error) {
	var inserted int64
	for _, r := range rows {
		k := fmt.Sprintf("%s|%s|%s|%s|%s|%s|%s|%s|%s|%s|%s",
			r.ScopeID, r.SnapshotDate.UTC().Format("2006-01-02"), r.Provider, r.SourceService,
			r.AccountID, r.Region, r.ResourceType, r.ResourceID, r.CVEID, r.PackageName, r.FindingKey)
		if _, exists := s.rows[k]; exists {
			continue
		}
		s.rows[k] = r
		inserted++
	}
	s.insertedCalls = append(s.insertedCalls, inserted)
	return inserted, nil
}

func makeAllStoresReplayEnvelopes(
	scopeID, genID string,
	fencingToken int64,
	observedAt time.Time,
	severity string,
	taResStatus string,
	critCount int64,
	alias string,
) []facts.Envelope {
	findingPayload := baseFindingPayload("insp-replay-1", "dk-replay-1", "inspector2", severity, "ACTIVE", []map[string]any{
		{"resource_type": "aws_ec2_instance", "resource_id": "i-replay-1"},
	})
	findingPayload["finding_type"] = "PACKAGE_VULNERABILITY"
	findingPayload["cve_id"] = "CVE-2026-4242"
	findingPayload["package_name"] = "openssl"

	return []facts.Envelope{
		{
			FactID: "f-replay", FactKind: cloud.SecurityFindingFactKind, SchemaVersion: "1.0.0",
			ScopeID: scopeID, GenerationID: genID, FencingToken: fencingToken, ObservedAt: observedAt,
			Payload: findingPayload,
		},
		{
			FactID: "p-replay", FactKind: cloud.ResourceVulnerabilityPostureFactKind, SchemaVersion: "1.0.0",
			ScopeID: scopeID, GenerationID: genID, FencingToken: fencingToken, ObservedAt: observedAt,
			Payload: map[string]any{
				"provider": "aws", "source_service": "inspector2", "account_id": "123456789012",
				"region": "us-east-1", "resource_type": "aws_ec2_instance", "resource_id": "i-replay-1",
				"scan_status": "ACTIVE", "critical_count": critCount, "high_count": int64(1),
				"medium_count": int64(0), "low_count": int64(0), "informational_count": int64(0),
				"total_findings_count": critCount + 1, "public_exploit_count": int64(0),
				"critical_with_exploit_and_fix_count": int64(0), "fix_os_update": int64(0),
				"fix_kernel_reboot": int64(0), "fix_app_dep": int64(0), "no_fix_yet": critCount + 1,
			},
		},
		{
			FactID: "ta-chk-replay", FactKind: cloud.TrustedAdvisorCheckFactKind, SchemaVersion: "1.0.0",
			ScopeID: scopeID, GenerationID: genID, FencingToken: fencingToken, ObservedAt: observedAt,
			Payload: map[string]any{
				"provider": "aws", "account_id": "123456789012", "check_id": "chk-replay",
				"dedup_key": "dk-ta-chk-replay", "name": "Replay Check", "status": "WARNING", "source": "ta_check",
				"error_count": critCount, "warning_count": int64(1), "ok_count": int64(0), "suppressed_count": int64(0),
			},
		},
		{
			FactID: "ta-res-replay", FactKind: cloud.TrustedAdvisorResourceFactKind, SchemaVersion: "1.0.0",
			ScopeID: scopeID, GenerationID: genID, FencingToken: fencingToken, ObservedAt: observedAt,
			Payload: map[string]any{
				"provider": "aws", "account_id": "123456789012", "check_id": "chk-replay",
				"resource_id": "res-replay-1", "dedup_key": "dk-ta-res-replay", "status": taResStatus,
			},
		},
		{
			FactID: "org-replay", FactKind: cloud.AWSResourceFactKind, SchemaVersion: "1.0.0",
			ScopeID: scopeID, GenerationID: genID, FencingToken: fencingToken, ObservedAt: observedAt,
			Payload: map[string]any{
				"account_id": "123456789012", "region": "us-east-1",
				"resource_type": "aws_organizations_account", "resource_id": "123456789012",
				"name": alias,
			},
		},
	}
}

func TestPersistPostgresStoresIdempotentReplayAndRegressedFencingToken(t *testing.T) {
	capHandler := &captureLogHandler{}
	_ = testlogging.CaptureSlogDefault(t, func(_ io.Writer) slog.Handler { return capHandler })

	const scopeID = "aws:123456789012:us-east-1:inspector2"
	t2 := time.Date(2026, 12, 10, 15, 0, 0, 0, time.UTC)
	t1 := t2.Add(-1 * time.Hour)

	postureStore := &fencedPostureStore{
		table: newFencedTable(
			func(r cloudposture.PostureRow) string {
				return fmt.Sprintf("%s|%s|%s|%s|%s|%s|%s", r.ScopeID, r.Provider, r.SourceService, r.AccountID, r.Region, r.ResourceType, r.ResourceID)
			},
			func(r cloudposture.PostureRow) (int64, time.Time) { return r.FencingToken, r.ObservedAt },
		),
	}
	findingStore := &fencedFindingStore{
		table: newFencedTable(
			func(r cloudposture.FindingRow) string {
				return fmt.Sprintf("%s|%s|%s|%s", r.ScopeID, r.Provider, r.SourceService, r.DedupKey)
			},
			func(r cloudposture.FindingRow) (int64, time.Time) { return r.FencingToken, r.ObservedAt },
		),
	}
	taChecksStore := &fencedTAChecksStore{
		table: newFencedTable(
			func(r cloudposture.TrustedAdvisorCheckRow) string {
				return fmt.Sprintf("%s|%s|%s", r.ScopeID, r.Provider, r.DedupKey)
			},
			func(r cloudposture.TrustedAdvisorCheckRow) (int64, time.Time) { return r.FencingToken, r.ObservedAt },
		),
	}
	taResourcesStore := &fencedTAResourcesStore{
		table: newFencedTable(
			func(r cloudposture.TrustedAdvisorResourceRow) string {
				return fmt.Sprintf("%s|%s|%s", r.ScopeID, r.Provider, r.DedupKey)
			},
			func(r cloudposture.TrustedAdvisorResourceRow) (int64, time.Time) { return r.FencingToken, r.ObservedAt },
		),
	}
	acctStore := &fencedAccountMetadataStore{
		table: newFencedTable(
			func(r cloudposture.AccountMetadataRow) string {
				return fmt.Sprintf("%s|%s|%s", r.ScopeID, r.Provider, r.AccountID)
			},
			func(r cloudposture.AccountMetadataRow) (int64, time.Time) { return r.FencingToken, r.ObservedAt },
		),
	}
	snapshotStore := &fencedSnapshotStore{rows: make(map[string]cloudposture.SnapshotRow)}

	type allStoreState struct {
		postures    map[string]cloudposture.PostureRow
		findings    map[string]cloudposture.FindingRow
		taChecks    map[string]cloudposture.TrustedAdvisorCheckRow
		taResources map[string]cloudposture.TrustedAdvisorResourceRow
		accounts    map[string]cloudposture.AccountMetadataRow
		snapshots   map[string]cloudposture.SnapshotRow
	}
	captureState := func() allStoreState {
		return allStoreState{
			postures:    maps.Clone(postureStore.table.rows),
			findings:    maps.Clone(findingStore.table.rows),
			taChecks:    maps.Clone(taChecksStore.table.rows),
			taResources: maps.Clone(taResourcesStore.table.rows),
			accounts:    maps.Clone(acctStore.table.rows),
			snapshots:   maps.Clone(snapshotStore.rows),
		}
	}
	drainLogs := func() []captureLogRecord {
		capHandler.mu.Lock()
		defer capHandler.mu.Unlock()
		recs := append([]captureLogRecord(nil), capHandler.records...)
		capHandler.records = nil
		return recs
	}

	runHandler := func(genID string, attempt int, envs []facts.Envelope) {
		t.Helper()
		h := Handler{
			FactLoader:                   stubFactLoader{envelopes: envs},
			GraphWriter:                  &extendedRecordingGraphWriter{},
			PostureStore:                 postureStore,
			SnapshotStore:                snapshotStore,
			FindingStore:                 findingStore,
			TrustedAdvisorChecksStore:    taChecksStore,
			TrustedAdvisorResourcesStore: taResourcesStore,
			AccountMetadataStore:         acctStore,
		}
		if _, err := h.Handle(context.Background(), reducercontract.Intent{
			IntentID:     fmt.Sprintf("intent-%s-%d", genID, attempt),
			Domain:       reducercontract.DomainCloudSecurityFindingMaterialization,
			ScopeID:      scopeID,
			GenerationID: genID,
			AttemptCount: attempt,
		}); err != nil {
			t.Fatalf("Handle(%s, attempt=%d) error = %v", genID, attempt, err)
		}
	}

	fencedStoreNames := []string{
		"posture",
		"finding",
		"trusted_advisor_checks",
		"trusted_advisor_resources",
		"account_metadata",
	}

	// 1. Initial write for gen-2 at FencingToken=20 populates all 6 cloudposture stores cleanly.
	gen2Envs := makeAllStoresReplayEnvelopes(scopeID, "gen-2", 20, t2, "CRITICAL", "ERROR", 5, "payments-prod")
	runHandler("gen-2", 1, gen2Envs)
	initialState := captureState()
	if len(initialState.postures) != 1 || len(initialState.findings) != 1 ||
		len(initialState.taChecks) != 1 || len(initialState.taResources) != 1 ||
		len(initialState.accounts) != 1 || len(initialState.snapshots) != 2 {
		t.Fatalf("expected all 6 stores populated after initial write, got counts: posture=%d finding=%d taCheck=%d taRes=%d acct=%d snap=%d",
			len(initialState.postures), len(initialState.findings), len(initialState.taChecks),
			len(initialState.taResources), len(initialState.accounts), len(initialState.snapshots))
	}
	if len(snapshotStore.insertedCalls) != 1 || snapshotStore.insertedCalls[0] != 2 {
		t.Fatalf("initial snapshot inserts = %v, want [2]", snapshotStore.insertedCalls)
	}
	initialLogs := drainLogs()
	for _, rec := range initialLogs {
		if rec.level >= slog.LevelWarn {
			t.Fatalf("unexpected warn log on initial write: %+v", rec)
		}
	}

	// 2. Duplicate-generation replay with identical generation & fencing token converges identically.
	runHandler("gen-2", 2, gen2Envs)
	replayedState := captureState()
	if !reflect.DeepEqual(replayedState, initialState) {
		t.Fatalf("duplicate-generation replay diverged across stores:\ngot:  %+v\nwant: %+v", replayedState, initialState)
	}
	if len(snapshotStore.insertedCalls) != 2 || snapshotStore.insertedCalls[1] != 0 {
		t.Fatalf("replay snapshot inserts = %v, want [2 0]", snapshotStore.insertedCalls)
	}
	replayLogs := drainLogs()
	replayInfoStores := make(map[string]bool, len(fencedStoreNames))
	for _, rec := range replayLogs {
		if rec.level >= slog.LevelWarn {
			t.Fatalf("unexpected warn log on idempotent replay: %+v", rec)
		}
		if storeName, ok := rec.attrs["store"].(string); ok && rec.level == slog.LevelInfo {
			if rec.attrs["stale_skipped"] != int64(0) || rec.attrs["superseded"] != false {
				t.Fatalf("replay log for %s had unexpected stale/superseded attrs: %+v", storeName, rec.attrs)
			}
			replayInfoStores[storeName] = true
		}
	}
	for _, name := range fencedStoreNames {
		if !replayInfoStores[name] {
			t.Fatalf("missing INFO completion log on replay for store %q (logs=%+v)", name, replayLogs)
		}
	}

	// 3. Lower/regressed fencing token (10 < 20) within the active generation must NOT overwrite
	//    newer state and must emit WARN observability with stale_skipped=1 for every fenced store.
	regressedTokenEnvs := makeAllStoresReplayEnvelopes(scopeID, "gen-2", 10, t2.Add(time.Hour), "LOW", "WARNING", 1, "stale-alias")
	runHandler("gen-2", 3, regressedTokenEnvs)
	afterRegressedToken := captureState()
	if !reflect.DeepEqual(afterRegressedToken, initialState) {
		t.Fatalf("regressed fencing token overwrote newer state:\ngot:  %+v\nwant: %+v", afterRegressedToken, initialState)
	}
	regressedLogs := drainLogs()
	staleWarnStores := make(map[string]bool, len(fencedStoreNames))
	for _, rec := range regressedLogs {
		if storeName, ok := rec.attrs["store"].(string); ok {
			if rec.level != slog.LevelWarn || rec.attrs["stale_skipped"] != int64(1) || rec.attrs["superseded"] != false {
				t.Fatalf("expected WARN with stale_skipped=1 superseded=false for store %q, got %+v", storeName, rec)
			}
			staleWarnStores[storeName] = true
		}
	}
	for _, name := range fencedStoreNames {
		if !staleWarnStores[name] {
			t.Fatalf("missing StaleSkipped WARN log for store %q (logs=%+v)", name, regressedLogs)
		}
	}

	// 4. Lower/regressed fencing token from a superseded older generation (gen-1, token 5 < 20)
	//    must NOT overwrite newer state and must emit WARN observability with superseded=true.
	supersededGenEnvs := makeAllStoresReplayEnvelopes(scopeID, "gen-1", 5, t1, "LOW", "WARNING", 0, "old-gen-alias")
	runHandler("gen-1", 1, supersededGenEnvs)
	afterSuperseded := captureState()
	if !reflect.DeepEqual(afterSuperseded, initialState) {
		t.Fatalf("superseded generation overwrote newer state:\ngot:  %+v\nwant: %+v", afterSuperseded, initialState)
	}
	supersededLogs := drainLogs()
	supersededWarnStores := make(map[string]bool, len(fencedStoreNames))
	for _, rec := range supersededLogs {
		if storeName, ok := rec.attrs["store"].(string); ok {
			if rec.level != slog.LevelWarn || rec.attrs["superseded"] != true ||
				rec.attrs["stale_skipped"] != int64(1) || rec.attrs["prune_status"] != cloudposture.PruneStatusSuperseded {
				t.Fatalf("expected WARN with superseded=true stale_skipped=1 prune_status=superseded for store %q, got %+v", storeName, rec)
			}
			supersededWarnStores[storeName] = true
		}
	}
	for _, name := range fencedStoreNames {
		if !supersededWarnStores[name] {
			t.Fatalf("missing Superseded WARN log for store %q (logs=%+v)", name, supersededLogs)
		}
	}
}
