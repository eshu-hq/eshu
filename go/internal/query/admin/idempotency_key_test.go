// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/query/testutil"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestParseIdempotencyKey pins the optional Idempotency-Key header contract
// (#11759): absent means the keyless path, and a present header must be one
// value of 1 to 255 visible ASCII bytes after trimming. A present but blank
// header is invalid, never a silent fall back to the unprotected path.
func TestParseIdempotencyKey(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		values      []string
		wantKey     string
		wantPresent bool
		wantErr     bool
	}{
		{name: "absent"},
		{name: "valid", values: []string{"op-2026-11-29:a"}, wantKey: "op-2026-11-29:a", wantPresent: true},
		{name: "trimmed", values: []string{"  key-1  "}, wantKey: "key-1", wantPresent: true},
		{name: "comma is one visible value", values: []string{"a,b"}, wantKey: "a,b", wantPresent: true},
		{name: "255 bytes", values: []string{strings.Repeat("k", 255)}, wantKey: strings.Repeat("k", 255), wantPresent: true},
		{name: "blank", values: []string{""}, wantPresent: true, wantErr: true},
		{name: "spaces only", values: []string{"   "}, wantPresent: true, wantErr: true},
		{name: "two values", values: []string{"a", "b"}, wantPresent: true, wantErr: true},
		{name: "256 bytes", values: []string{strings.Repeat("k", 256)}, wantPresent: true, wantErr: true},
		{name: "inner space", values: []string{"a b"}, wantPresent: true, wantErr: true},
		{name: "control byte", values: []string{"a\x01b"}, wantPresent: true, wantErr: true},
		{name: "DEL byte", values: []string{"a\x7fb"}, wantPresent: true, wantErr: true},
		{name: "non-ASCII", values: []string{"clé"}, wantPresent: true, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			header := http.Header{}
			for _, value := range tc.values {
				header.Add(idempotencyKeyHeader, value)
			}
			key, present, err := parseIdempotencyKey(header)
			if present != tc.wantPresent {
				t.Fatalf("present = %v, want %v", present, tc.wantPresent)
			}
			if tc.wantErr {
				if !errors.Is(err, errInvalidIdempotencyKey) {
					t.Fatalf("err = %v, want errInvalidIdempotencyKey", err)
				}
				return
			}
			if err != nil || key != tc.wantKey {
				t.Fatalf("key = %q, err = %v; want %q, nil", key, err, tc.wantKey)
			}
		})
	}
}

// TestKeyedFingerprintsAreDistinct proves every input that changes the
// persisted effect changes the fingerprint, the four operations never share
// a fingerprint for look-alike inputs, and values containing the separators
// the replay fingerprint joins with (comma, newline) stay unambiguous.
func TestKeyedFingerprintsAreDistinct(t *testing.T) {
	t.Parallel()
	fingerprints := map[string]string{
		"backfill scope":           backfillFingerprint(BackfillInput{ScopeID: "s"}),
		"backfill generation":      backfillFingerprint(BackfillInput{GenerationID: "s"}),
		"backfill note":            backfillFingerprint(BackfillInput{ScopeID: "s", OperatorNote: "n"}),
		"dead-letter scope":        deadLetterFingerprint(DeadLetterFilter{ScopeID: "s", Limit: 100}),
		"dead-letter limit":        deadLetterFingerprint(DeadLetterFilter{ScopeID: "s", Limit: 50}),
		"dead-letter stage":        deadLetterFingerprint(DeadLetterFilter{Stage: "s", Limit: 100}),
		"dead-letter class":        deadLetterFingerprint(DeadLetterFilter{ScopeID: "s", FailureClass: "c", Limit: 100}),
		"dead-letter note":         deadLetterFingerprint(DeadLetterFilter{ScopeID: "s", OperatorNote: "n", Limit: 100}),
		"dead-letter ids a,b":      deadLetterFingerprint(DeadLetterFilter{WorkItemIDs: []string{"a,b"}, Limit: 100}),
		"dead-letter ids a b":      deadLetterFingerprint(DeadLetterFilter{WorkItemIDs: []string{"a", "b"}, Limit: 100}),
		"dead-letter ids newline":  deadLetterFingerprint(DeadLetterFilter{WorkItemIDs: []string{"a\nscope=b"}, Limit: 100}),
		"dead-letter ids space":    deadLetterFingerprint(DeadLetterFilter{WorkItemIDs: []string{" a"}, Limit: 100}),
		"skip repo":                skipFingerprint("s", ""),
		"skip note":                skipFingerprint("s", "n"),
		"workspace reindex":        reindexFingerprint(reindexRequest{Ingester: "repository", Scope: reindexScopeWorkspace}),
		"repository reindex s":     reindexFingerprint(reindexRequest{Ingester: "repository", Scope: reindexScopeRepository, Repositories: []string{"s"}}),
		"repository reindex s, t":  reindexFingerprint(reindexRequest{Ingester: "repository", Scope: reindexScopeRepository, Repositories: []string{"s", "t"}}),
		"repository reindex s,t":   reindexFingerprint(reindexRequest{Ingester: "repository", Scope: reindexScopeRepository, Repositories: []string{"s,t"}}),
		"replay fingerprint scope": replayRequestFingerprint(nil, "s", "", "", 100, false),
	}
	seen := map[string]string{}
	for name, fingerprint := range fingerprints {
		if len(fingerprint) != 64 {
			t.Fatalf("%s fingerprint %q is not a hex sha256", name, fingerprint)
		}
		if other, dup := seen[fingerprint]; dup {
			t.Fatalf("%s and %s share fingerprint %s", name, other, fingerprint)
		}
		seen[fingerprint] = name
	}
}

// TestKeyedFingerprintsIgnoreEffectFreeDifferences proves requests with the
// same persisted effect share a fingerprint, so a same-key retry that only
// reorders ids or selectors replays instead of answering key reuse.
func TestKeyedFingerprintsIgnoreEffectFreeDifferences(t *testing.T) {
	t.Parallel()
	if deadLetterFingerprint(DeadLetterFilter{WorkItemIDs: []string{"b", "a"}, Limit: 100}) !=
		deadLetterFingerprint(DeadLetterFilter{WorkItemIDs: []string{"a", "b"}, Limit: 100}) {
		t.Fatal("dead-letter fingerprint depends on work_item_ids order")
	}
	a := reindexRequest{Ingester: "repository", Scope: reindexScopeRepository, Repositories: []string{" orders", "payments", "orders "}}
	b := reindexRequest{Ingester: "repository", Scope: reindexScopeRepository, Repositories: []string{"payments", "orders"}}
	if reindexFingerprint(a) != reindexFingerprint(b) {
		t.Fatal("repository reindex fingerprint depends on selector order, padding, or repeats")
	}
	ids := []string{"b", "a"}
	_ = deadLetterFingerprint(DeadLetterFilter{WorkItemIDs: ids})
	if ids[0] != "b" {
		t.Fatal("dead-letter fingerprint sorted the caller's work_item_ids in place")
	}
}

func collectReplayLedgerCounts(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	counts := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_admin_replay_ledger_outcomes_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("metric %s data = %T, want Sum[int64]", m.Name, m.Data)
			}
			for _, dp := range sum.DataPoints {
				op, hasOp := dp.Attributes.Value(telemetry.MetricDimensionOperation)
				out, hasOut := dp.Attributes.Value(telemetry.MetricDimensionOutcome)
				if !hasOp || !hasOut || dp.Attributes.Len() != 2 {
					t.Fatalf("unexpected attributes on %s: %v", m.Name, dp.Attributes.ToSlice())
				}
				counts[op.AsString()+"/"+out.AsString()] += dp.Value
			}
		}
	}
	return counts
}

func newMeteredAdminTestSetup(t *testing.T) (*telemetry.Instruments, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	inst, err := telemetry.NewInstruments(provider.Meter("admin-ledger-test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	return inst, reader
}

func TestAdminReplayLedgerOutcomes_PerOutcomeAcrossHandlers(t *testing.T) {
	t.Parallel()

	type bodyOp struct {
		operation   string
		path        string
		claimedBody string
		reusedBody  string
		setup       func(inst *telemetry.Instruments, store Store) *Handler
	}
	bodyOps := []bodyOp{
		{
			operation:   telemetry.AdminReplayLedgerOperationReplay,
			path:        "/api/v0/admin/replay",
			claimedBody: `{"scope_id":"scope-a","stage":"reducer","reason":"retry","idempotency_key":"k-1"}`,
			reusedBody:  `{"scope_id":"scope-b","stage":"reducer","reason":"retry","idempotency_key":"k-1"}`,
			setup: func(inst *telemetry.Instruments, s Store) *Handler {
				return &Handler{Store: s, Instruments: inst}
			},
		},
		{
			operation:   telemetry.AdminReplayLedgerOperationReopen,
			path:        "/api/v0/admin/reopen",
			claimedBody: `{"domain":"workload_materialization","scope_id":"scope-a","reason":"reopen","idempotency_key":"k-1"}`,
			reusedBody:  `{"domain":"submodule_pin","scope_id":"scope-a","reason":"reopen","idempotency_key":"k-1"}`,
			setup: func(inst *telemetry.Instruments, s Store) *Handler {
				return &Handler{Store: s, Instruments: inst}
			},
		},
		{
			operation:   telemetry.AdminReplayLedgerOperationRecoverGenerations,
			path:        "/api/v0/admin/recover-generations",
			claimedBody: `{"scope_ids":["scope-a"],"reason":"rebuild","idempotency_key":"k-1"}`,
			reusedBody:  `{"scope_ids":["scope-b"],"reason":"rebuild","idempotency_key":"k-1"}`,
			setup: func(inst *telemetry.Instruments, s Store) *Handler {
				return &Handler{Store: s, Recovery: &stubRecoveryHandler{}, Instruments: inst}
			},
		},
	}

	for _, tc := range bodyOps {
		t.Run(tc.operation, func(t *testing.T) {
			t.Parallel()
			inst, reader := newMeteredAdminTestSetup(t)
			ledger := newFinalizeLedger()
			h := tc.setup(inst, ledger)
			mux := http.NewServeMux()
			h.Mount(mux)

			postBody := func(body string) *httptest.ResponseRecorder {
				req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, req)
				return rec
			}

			// 1. Claimed
			ledger.finalizeErr = errors.New("boom")
			if rec := postBody(tc.claimedBody); rec.Code != http.StatusInternalServerError {
				t.Fatalf("claimed->finalize fail status = %d, want 500: %s", rec.Code, rec.Body.String())
			}
			// 2. In progress
			if rec := postBody(tc.claimedBody); rec.Code != http.StatusConflict {
				t.Fatalf("in_progress status = %d, want 409: %s", rec.Code, rec.Body.String())
			}
			// 3. Key reuse
			if rec := postBody(tc.reusedBody); rec.Code != http.StatusConflict {
				t.Fatalf("key_reuse status = %d, want 409: %s", rec.Code, rec.Body.String())
			}
			// 4. Duplicate
			ledger.completed = true
			if rec := postBody(tc.claimedBody); rec.Code != http.StatusOK {
				t.Fatalf("duplicate status = %d, want 200: %s", rec.Code, rec.Body.String())
			}

			got := collectReplayLedgerCounts(t, reader)
			for _, outcome := range []string{
				telemetry.AdminReplayLedgerOutcomeClaimed,
				telemetry.AdminReplayLedgerOutcomeInProgress,
				telemetry.AdminReplayLedgerOutcomeKeyReuse,
				telemetry.AdminReplayLedgerOutcomeDuplicate,
			} {
				key := tc.operation + "/" + outcome
				if got[key] != 1 {
					t.Fatalf("counts[%q] = %d, want 1 (all=%v)", key, got[key], got)
				}
			}
		})
	}

	// D7 header-keyed routes: backfill (including atomic store), dead_letter, skip, reindex.
	t.Run("d7_header_keyed", func(t *testing.T) {
		t.Parallel()
		routes := keyedFinalizeRoutes()
		opByName := map[string]string{
			"keyed backfill":           telemetry.AdminReplayLedgerOperationBackfill,
			"keyed dead-letter":        telemetry.AdminReplayLedgerOperationDeadLetter,
			"keyed skip":               telemetry.AdminReplayLedgerOperationSkip,
			"keyed workspace reindex":  telemetry.AdminReplayLedgerOperationReindex,
			"keyed repository reindex": telemetry.AdminReplayLedgerOperationReindex,
		}
		for _, route := range routes {
			op := opByName[route.name]
			t.Run(route.name, func(t *testing.T) {
				t.Parallel()
				inst, reader := newMeteredAdminTestSetup(t)
				ledger := newFinalizeLedger()
				h := route.handler(ledger, &recordingAudit{})
				h.Instruments = inst

				// Negative: keyless request must record nothing.
				if rec := serveKeyed(t, h, route, route.body); rec.Code != route.status() {
					t.Fatalf("keyless status = %d, want %d", rec.Code, route.status())
				}
				// Negative: invalid header must record nothing.
				if rec := serveKeyed(t, h, route, route.body, " "); rec.Code != http.StatusBadRequest {
					t.Fatalf("invalid key status = %d, want 400", rec.Code)
				}
				if got := collectReplayLedgerCounts(t, reader); len(got) != 0 {
					t.Fatalf("keyless/invalid key recorded %v, want empty", got)
				}

				// 1. Claimed (fail finalize to hold in_progress)
				ledger.finalizeErr = errors.New("boom")
				if rec := serveKeyed(t, h, route, route.body, "k-d7"); rec.Code != http.StatusInternalServerError {
					t.Fatalf("claimed status = %d, want 500: %s", rec.Code, rec.Body.String())
				}
				// 2. In progress
				if rec := serveKeyed(t, h, route, route.body, "k-d7"); rec.Code != http.StatusConflict {
					t.Fatalf("in_progress status = %d, want 409: %s", rec.Code, rec.Body.String())
				}
				// 3. Key reuse
				ledger.fingerprint = "different-request"
				if rec := serveKeyed(t, h, route, route.body, "k-d7"); rec.Code != http.StatusConflict {
					t.Fatalf("key_reuse status = %d, want 409: %s", rec.Code, rec.Body.String())
				}
				// 4. Duplicate
				ledger.fingerprint = ""
				ledger.completed = true
				ledger.recordedCount, ledger.recordedIDs = recordedOutcomeForRoute(route.name)
				if rec := serveKeyed(t, h, route, route.body, "k-d7"); rec.Code != route.status() {
					t.Fatalf("duplicate status = %d, want %d: %s", rec.Code, route.status(), rec.Body.String())
				}

				got := collectReplayLedgerCounts(t, reader)
				for _, outcome := range []string{
					telemetry.AdminReplayLedgerOutcomeClaimed,
					telemetry.AdminReplayLedgerOutcomeInProgress,
					telemetry.AdminReplayLedgerOutcomeKeyReuse,
					telemetry.AdminReplayLedgerOutcomeDuplicate,
				} {
					key := op + "/" + outcome
					if got[key] != 1 {
						t.Fatalf("counts[%q] = %d, want 1 (all=%v)", key, got[key], got)
					}
				}
			})
		}
	})

	t.Run("atomic_backfill_rolled_back_not_claimed", func(t *testing.T) {
		t.Parallel()
		inst, reader := newMeteredAdminTestSetup(t)
		store := &atomicBackfillStore{
			stubAdminStore: &stubAdminStore{},
			failScopes:     map[string]error{"missing": ErrScopeSelectorNotFound},
		}
		h := &Handler{Store: store, Instruments: inst}

		if rec := serveKeyed(t, h, finalizeRoute{path: "/api/v0/admin/backfill"}, `{"scope_id":"missing"}`, "k-bf"); rec.Code != http.StatusNotFound {
			t.Fatalf("unknown scope status = %d, want 404", rec.Code)
		}
		if got := collectReplayLedgerCounts(t, reader); len(got) != 0 {
			t.Fatalf("rolled-back 404 recorded %v, want zero", got)
		}
		if rec := serveKeyed(t, h, finalizeRoute{path: "/api/v0/admin/backfill"}, `{"scope_id":"valid"}`, "k-bf"); rec.Code != http.StatusOK {
			t.Fatalf("valid claim status = %d, want 200", rec.Code)
		}
		if rec := serveKeyed(t, h, finalizeRoute{path: "/api/v0/admin/backfill"}, `{"scope_id":"valid"}`, "k-bf"); rec.Code != http.StatusOK {
			t.Fatalf("duplicate status = %d, want 200", rec.Code)
		}
		if rec := serveKeyed(t, h, finalizeRoute{path: "/api/v0/admin/backfill"}, `{"scope_id":"other"}`, "k-bf"); rec.Code != http.StatusConflict {
			t.Fatalf("reuse status = %d, want 409", rec.Code)
		}
		got := collectReplayLedgerCounts(t, reader)
		for _, outcome := range []string{
			telemetry.AdminReplayLedgerOutcomeClaimed,
			telemetry.AdminReplayLedgerOutcomeDuplicate,
			telemetry.AdminReplayLedgerOutcomeKeyReuse,
		} {
			key := telemetry.AdminReplayLedgerOperationBackfill + "/" + outcome
			if got[key] != 1 {
				t.Fatalf("counts[%q] = %d, want 1 (all=%v)", key, got[key], got)
			}
		}
	})
}

func recordedOutcomeForRoute(name string) (int, []string) {
	ts := keylessFixtureTime.UTC().Format("2006-01-02T15:04:05.999999999Z07:00")
	switch name {
	case "keyed backfill":
		return 1, []string{"bf-1", ts}
	case "keyed workspace reindex":
		return 1, []string{ts}
	case "keyed repository reindex":
		return 2, []string{
			"repository:r_orders", "git-repository-scope:repository:r_orders", ts,
			"repository:r_payments", "git-repository-scope:repository:r_payments", ts,
		}
	default:
		return 1, []string{"wi-1"}
	}
}

func TestAdminReplayLedgerReclaimOutcomeAuditFenceAndBackfillExclusion(t *testing.T) {
	t.Parallel()

	claimedAt := keylessFixtureTime.UTC()
	inst, reader := newMeteredAdminTestSetup(t)
	auditSpy := &testutil.FakeGovernanceAuditAppender{}
	store := &stubAdminStore{
		claim:       ReplayIdempotencyClaim{Claimed: true, Reclaimed: true, ClaimedAt: claimedAt},
		backfillRow: &BackfillRequest{BackfillRequestID: "bf-1", CreatedAt: claimedAt},
	}
	h := &Handler{
		Store:            store,
		Audit:            auditSpy,
		Instruments:      inst,
		InProgressExpiry: 15 * time.Minute,
	}
	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(http.MethodPost, "/api/v0/admin/replay", strings.NewReader(`{"scope_id":"scope-a","stage":"reducer","reason":"reclaim","idempotency_key":"k-rec"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("reclaimed replay status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if store.claimExpiry != 15*time.Minute {
		t.Fatalf("replay claim expiry = %v, want 15m", store.claimExpiry)
	}
	if !store.completedClaimAt.Equal(claimedAt) {
		t.Fatalf("CompleteReplayIdempotency claimedAt = %v, want %v", store.completedClaimAt, claimedAt)
	}
	got := collectReplayLedgerCounts(t, reader)
	if got["replay/expired_reclaimed"] != 1 || got["replay/claimed"] != 0 {
		t.Fatalf("replay ledger counts = %v, want replay/expired_reclaimed=1 and replay/claimed=0", got)
	}
	reclaimedAudited := false
	for _, ev := range auditSpy.Events {
		if ev.ReasonCode == "replay_idempotency_claim_reclaimed" {
			reclaimedAudited = true
			break
		}
	}
	if !reclaimedAudited {
		t.Fatalf("audit events = %+v, want replay_idempotency_claim_reclaimed", auditSpy.Events)
	}

	// Backfill must pass expiry == 0 (reclaim disabled) even when Handler.InProgressExpiry is set.
	store.claim = ReplayIdempotencyClaim{Claimed: true, ClaimedAt: claimedAt}
	bfRec := serveKeyed(t, h, finalizeRoute{path: "/api/v0/admin/backfill"}, `{"scope_id":"scope-a"}`, "k-bf-no-reclaim")
	if bfRec.Code != http.StatusOK {
		t.Fatalf("backfill status = %d, want 200: %s", bfRec.Code, bfRec.Body.String())
	}
	if store.claimExpiry != 0 {
		t.Fatalf("backfill claim expiry = %v, want 0 (reclaim excluded)", store.claimExpiry)
	}
}
