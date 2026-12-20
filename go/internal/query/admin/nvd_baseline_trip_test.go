// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	coordvuln "github.com/eshu-hq/eshu/go/internal/coordinator/vulnerability"
	"github.com/eshu-hq/eshu/go/internal/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/query/admin/audit"
	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/testutil"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

const closeNVDBaselineTripPath = "/api/v0/admin/nvd-baseline-trip/close"

type fakeNVDBaselineTripLatchStore struct {
	rows          map[string]coordvuln.NVDBaselineTripLatch
	readErr       error
	writeErr      error
	forceConflict bool
}

func newFakeNVDBaselineTripLatchStore() *fakeNVDBaselineTripLatchStore {
	return &fakeNVDBaselineTripLatchStore{rows: map[string]coordvuln.NVDBaselineTripLatch{}}
}

func (f *fakeNVDBaselineTripLatchStore) ReadNVDBaselineTripLatch(_ context.Context, runID string) (coordvuln.NVDBaselineTripLatch, bool, error) {
	if f.readErr != nil {
		return coordvuln.NVDBaselineTripLatch{}, false, f.readErr
	}
	row, ok := f.rows[runID]
	return row, ok, nil
}

func (f *fakeNVDBaselineTripLatchStore) WriteNVDBaselineTripLatch(
	_ context.Context,
	runID string,
	next coordvuln.NVDBaselineTripLatch,
	expectedRevision int64,
) (bool, error) {
	if f.writeErr != nil {
		return false, f.writeErr
	}
	if f.forceConflict {
		return false, nil
	}
	cur, ok := f.rows[runID]
	if expectedRevision == 0 {
		if ok {
			return false, nil
		}
		next.Revision = 1
		f.rows[runID] = next
		return true, nil
	}
	if !ok || cur.Revision != expectedRevision || next.SampledAt.Before(cur.SampledAt) {
		return false, nil
	}
	next.Revision = cur.Revision + 1
	f.rows[runID] = next
	return true, nil
}

type tripAdminStore struct {
	*stubAdminStore
	latch coordvuln.NVDBaselineTripLatchStore
}

func (s *tripAdminStore) NVDBaselineTripLatchStore() coordvuln.NVDBaselineTripLatchStore {
	return s.latch
}

func collectNVDBaselineTripTransitions(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	got := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_nvd_baseline_trip_transitions_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("unexpected metric data type %T", m.Data)
			}
			for _, dp := range sum.DataPoints {
				val, ok := dp.Attributes.Value("transition")
				if ok {
					got[val.AsString()] += dp.Value
				}
			}
		}
	}
	return got
}

func newTripTestInstruments(t *testing.T) (*telemetry.Instruments, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	inst, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	return inst, reader
}

func postJSONWithAuth(mux *http.ServeMux, path string, authCtx auth.AuthContext, body any) *httptest.ResponseRecorder {
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Correlation-ID", "corr-trip-close-1")
	if authCtx.Mode != "" {
		req = req.WithContext(auth.ContextWithAuthContext(req.Context(), authCtx))
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	return w
}

// TestAdminHandler_CloseNVDBaselineTrip_RefusedThenCleared proves the end-to-end
// #11135 contract: two hot samples open the trip, closing before six quiet
// hourly samples is refused (422, close_refused metric, denied audit, WARN log,
// latch stays open), and once six quiet hourly samples accrue, closing clears
// the latch (200, closed metric, allowed audit with operator identity, INFO
// log, zeroed durable state).
func TestAdminHandler_CloseNVDBaselineTrip_RefusedThenCleared(t *testing.T) {
	latchStore := newFakeNVDBaselineTripLatchStore()
	ctx := context.Background()
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 2; i++ {
		obs, err := coordvuln.ObserveNVDBaselineTrip(ctx, latchStore, "run-2026", coordvuln.NVDBaselineTripSample{
			At:                    at,
			DirtyProxyRowsPerHour: 16000,
			OldestDirtyAge:        60 * time.Hour,
		}, false, at)
		if err != nil || obs.Outcome != coordvuln.NVDBaselineTripLatchApplied {
			t.Fatalf("seed hot sample %d = (%+v, %v), want applied", i, obs, err)
		}
		at = at.Add(time.Hour)
	}

	inst, reader := newTripTestInstruments(t)
	auditAppender := &testutil.FakeGovernanceAuditAppender{}
	logs := logging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return slog.NewJSONHandler(w, &slog.HandlerOptions{Level: slog.LevelInfo})
	})

	h := &Handler{
		Store:       &tripAdminStore{stubAdminStore: &stubAdminStore{}, latch: latchStore},
		Audit:       auditAppender,
		Instruments: inst,
		Clock:       func() time.Time { return time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC) },
	}
	mux := http.NewServeMux()
	h.MountCloseNVDBaselineTrip(mux)

	shared := auth.AuthContext{Mode: auth.AuthModeShared, SubjectClass: "shared_token", AllScopes: true}

	// Refused before six quiet hours.
	refused := postJSONWithAuth(mux, closeNVDBaselineTripPath, shared, map[string]any{
		"baseline_run_id": "run-2026",
		"reason":          "attempting early re-enable",
		"actor":           "alice@example.com",
	})
	if refused.Code != http.StatusUnprocessableEntity {
		t.Fatalf("early close status = %d, want 422; body: %s", refused.Code, refused.Body.String())
	}
	refusedBody := decodeBody(t, refused)
	if refusedBody["status"] != "refused" || refusedBody["outcome"] != "refused" ||
		refusedBody["baseline_run_id"] != "run-2026" || refusedBody["actor"] != "alice@example.com" {
		t.Fatalf("early close body = %v, want refused contract", refusedBody)
	}
	if !latchStore.rows["run-2026"].State.Open {
		t.Fatal("latch closed early despite missing quiet hours")
	}
	if got := collectNVDBaselineTripTransitions(t, reader); got[telemetry.NVDBaselineTripCloseRefused] != 1 || got[telemetry.NVDBaselineTripClosed] != 0 {
		t.Fatalf("transitions after refusal = %v, want close_refused=1", got)
	}
	if len(auditAppender.Events) != 1 ||
		auditAppender.Events[0].Decision != governanceaudit.DecisionDenied ||
		auditAppender.Events[0].ReasonCode != "nvd_baseline_trip_close_refused_not_eligible" ||
		auditAppender.Events[0].ActorIDHash != audit.IdentityHash("operator:alice@example.com") {
		t.Fatalf("refusal audit events = %+v", auditAppender.Events)
	}
	if _, err := governanceaudit.NormalizeEvent(auditAppender.Events[0]); err != nil {
		t.Fatalf("refusal audit event failed NormalizeEvent: %v", err)
	}

	// Accrue six quiet hourly samples (< 48h oldest dirty age).
	for i := 0; i < coordvuln.NVDBaselineTripReEnableSamples; i++ {
		obs, err := coordvuln.ObserveNVDBaselineTrip(ctx, latchStore, "run-2026", coordvuln.NVDBaselineTripSample{
			At:                    at,
			DirtyProxyRowsPerHour: 100,
			OldestDirtyAge:        2 * time.Hour,
		}, false, at)
		if err != nil || obs.Outcome != coordvuln.NVDBaselineTripLatchApplied {
			t.Fatalf("seed quiet sample %d = (%+v, %v), want applied", i, obs, err)
		}
		at = at.Add(time.Hour)
	}

	// Close now succeeds cleanly.
	closed := postJSONWithAuth(mux, closeNVDBaselineTripPath, shared, map[string]any{
		"baseline_run_id": "run-2026",
		"reason":          "six quiet hours observed; safe to re-enable",
		"actor":           "alice@example.com",
	})
	if closed.Code != http.StatusOK {
		t.Fatalf("eligible close status = %d, want 200; body: %s", closed.Code, closed.Body.String())
	}
	closedBody := decodeBody(t, closed)
	if closedBody["status"] != "closed" || closedBody["outcome"] != "cleared" ||
		closedBody["baseline_run_id"] != "run-2026" || closedBody["actor"] != "alice@example.com" {
		t.Fatalf("closed body = %v, want closed contract", closedBody)
	}
	row := latchStore.rows["run-2026"]
	if row.State != (coordvuln.NVDBaselineTripState{}) {
		t.Fatalf("cleared latch state = %+v, want zero state", row.State)
	}
	if got := collectNVDBaselineTripTransitions(t, reader); got[telemetry.NVDBaselineTripClosed] != 1 || got[telemetry.NVDBaselineTripCloseRefused] != 1 {
		t.Fatalf("transitions after close = %v, want closed=1 close_refused=1", got)
	}
	if len(auditAppender.Events) != 2 ||
		auditAppender.Events[1].Decision != governanceaudit.DecisionAllowed ||
		auditAppender.Events[1].ReasonCode != "nvd_baseline_trip_close_cleared" ||
		auditAppender.Events[1].ActorClass != governanceaudit.ActorClassSharedToken ||
		auditAppender.Events[1].ActorIDHash != audit.IdentityHash("operator:alice@example.com") ||
		auditAppender.Events[1].ScopeIDHash != audit.IdentityHash("nvd_baseline_trip:run-2026") {
		t.Fatalf("cleared audit event = %+v", auditAppender.Events[1])
	}
	if _, err := governanceaudit.NormalizeEvent(auditAppender.Events[1]); err != nil {
		t.Fatalf("cleared audit event failed NormalizeEvent: %v", err)
	}
	logOutput := logs.String()
	if !strings.Contains(logOutput, `"outcome":"refused"`) || !strings.Contains(logOutput, `"outcome":"cleared"`) {
		t.Fatalf("expected structured slog records for refused and cleared, got: %s", logOutput)
	}
}

// TestAdminHandler_CloseNVDBaselineTrip_NothingToClose proves closing an absent
// or already-shut latch answers 200 nothing_to_close without emitting a trip
// transition counter.
func TestAdminHandler_CloseNVDBaselineTrip_NothingToClose(t *testing.T) {
	latchStore := newFakeNVDBaselineTripLatchStore()
	latchStore.rows["shut-run"] = coordvuln.NVDBaselineTripLatch{
		State:     coordvuln.NVDBaselineTripState{Open: false, SoftQuietStreak: 3},
		SampledAt: time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC),
		Revision:  4,
	}
	inst, reader := newTripTestInstruments(t)
	auditAppender := &testutil.FakeGovernanceAuditAppender{}
	h := &Handler{
		Store:       &tripAdminStore{stubAdminStore: &stubAdminStore{}, latch: latchStore},
		Audit:       auditAppender,
		Instruments: inst,
	}
	mux := newAdminMux(h)

	for _, runID := range []string{"absent-run", "shut-run"} {
		w := postJSONWithAuth(mux, closeNVDBaselineTripPath, auth.AuthContext{
			Mode: auth.AuthModeBrowserSession, SubjectIDHash: audit.IdentityHash("user:bob"), AllScopes: true,
		}, map[string]any{
			"baseline_run_id": runID,
			"reason":          "operator verification",
			"actor":           "bob@example.com",
		})
		if w.Code != http.StatusOK {
			t.Fatalf("%s status = %d, want 200; body: %s", runID, w.Code, w.Body.String())
		}
		got := decodeBody(t, w)
		if got["status"] != "nothing_to_close" || got["outcome"] != "nothing" {
			t.Fatalf("%s body = %v, want nothing_to_close", runID, got)
		}
	}
	if latchStore.rows["shut-run"].Revision != 4 || latchStore.rows["shut-run"].State.SoftQuietStreak != 3 {
		t.Fatalf("shut latch mutated by nothing-to-close: %+v", latchStore.rows["shut-run"])
	}
	if transitions := collectNVDBaselineTripTransitions(t, reader); len(transitions) != 0 {
		t.Fatalf("nothing_to_close emitted transitions %v, want none", transitions)
	}
	if len(auditAppender.Events) != 2 ||
		auditAppender.Events[0].ActorClass != governanceaudit.ActorClassBrowserSession ||
		auditAppender.Events[0].ActorIDHash != audit.IdentityHash("user:bob") ||
		auditAppender.Events[0].ReasonCode != "nvd_baseline_trip_close_nothing" {
		t.Fatalf("audit events = %+v", auditAppender.Events)
	}
}

// TestAdminHandler_CloseNVDBaselineTrip_ConflictAndStoreFailure covers CAS
// conflict (409) and unexpected store failure (500 with fixed message).
func TestAdminHandler_CloseNVDBaselineTrip_ConflictAndStoreFailure(t *testing.T) {
	eligible := coordvuln.NVDBaselineTripLatch{
		State:     coordvuln.NVDBaselineTripState{Open: true, ReEnableEligible: true, ReEnableSamples: 6},
		SampledAt: time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC),
		Revision:  9,
	}

	t.Run("cas conflict returns 409", func(t *testing.T) {
		latchStore := newFakeNVDBaselineTripLatchStore()
		latchStore.rows["run-cas"] = eligible
		latchStore.forceConflict = true
		inst, reader := newTripTestInstruments(t)
		auditAppender := &testutil.FakeGovernanceAuditAppender{}
		h := &Handler{
			Store:       &tripAdminStore{stubAdminStore: &stubAdminStore{}, latch: latchStore},
			Audit:       auditAppender,
			Instruments: inst,
		}
		w := postJSON(newAdminMux(h), closeNVDBaselineTripPath, map[string]any{
			"baseline_run_id": "run-cas",
			"reason":          "retryable race",
			"actor":           "alice",
		})
		if w.Code != http.StatusConflict {
			t.Fatalf("conflict status = %d, want 409; body: %s", w.Code, w.Body.String())
		}
		if transitions := collectNVDBaselineTripTransitions(t, reader); len(transitions) != 0 {
			t.Fatalf("conflict emitted transitions %v, want none", transitions)
		}
		if len(auditAppender.Events) != 1 ||
			auditAppender.Events[0].Decision != governanceaudit.DecisionDenied ||
			auditAppender.Events[0].ReasonCode != "nvd_baseline_trip_close_refused_conflict" {
			t.Fatalf("conflict audit = %+v", auditAppender.Events)
		}
	})

	t.Run("store error returns fixed 500 without leaking cause", func(t *testing.T) {
		latchStore := newFakeNVDBaselineTripLatchStore()
		latchStore.readErr = errors.New("dial tcp 10.0.0.5:5432: connection refused")
		h := &Handler{Store: &tripAdminStore{stubAdminStore: &stubAdminStore{}, latch: latchStore}}
		w := postJSON(newAdminMux(h), closeNVDBaselineTripPath, map[string]any{
			"baseline_run_id": "run-err",
			"reason":          "check error hygiene",
			"actor":           "alice",
		})
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("store error status = %d, want 500; body: %s", w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "10.0.0.5") {
			t.Fatalf("500 leaked backend error text: %s", w.Body.String())
		}
		if got := decodeBody(t, w); got["detail"] != closeNVDBaselineTripFailedMessage {
			t.Fatalf("500 detail = %q, want %q", got["detail"], closeNVDBaselineTripFailedMessage)
		}
	})
}

// TestAdminHandler_CloseNVDBaselineTrip_ValidationAndAuth covers missing
// required fields, malformed JSON, unauthorized principal, and unconfigured
// store responses.
func TestAdminHandler_CloseNVDBaselineTrip_ValidationAndAuth(t *testing.T) {
	t.Run("unconfigured store returns 503", func(t *testing.T) {
		for name, h := range map[string]*Handler{
			"nil store":          {},
			"non-provider store": {Store: &stubAdminStore{}},
			"nil latch store":    {Store: &tripAdminStore{stubAdminStore: &stubAdminStore{}, latch: nil}},
		} {
			w := postJSON(newAdminMux(h), closeNVDBaselineTripPath, map[string]any{
				"baseline_run_id": "run-1", "reason": "ok", "actor": "alice",
			})
			if w.Code != http.StatusServiceUnavailable {
				t.Fatalf("%s: status = %d, want 503; body: %s", name, w.Code, w.Body.String())
			}
		}
	})

	t.Run("validation failures return 400 with deny audit", func(t *testing.T) {
		cases := []struct {
			name       string
			body       map[string]any
			wantReason string
		}{
			{"missing run id", map[string]any{"reason": "safe", "actor": "alice"}, "nvd_baseline_trip_close_refused_missing_run_id"},
			{"missing reason", map[string]any{"baseline_run_id": "run-1", "actor": "alice"}, "nvd_baseline_trip_close_refused_missing_reason"},
			{"missing actor", map[string]any{"baseline_run_id": "run-1", "reason": "safe"}, "nvd_baseline_trip_close_refused_missing_actor"},
		}
		for _, tc := range cases {
			auditAppender := &testutil.FakeGovernanceAuditAppender{}
			h := &Handler{
				Store: &tripAdminStore{stubAdminStore: &stubAdminStore{}, latch: newFakeNVDBaselineTripLatchStore()},
				Audit: auditAppender,
			}
			w := postJSON(newAdminMux(h), closeNVDBaselineTripPath, tc.body)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("%s: status = %d, want 400; body: %s", tc.name, w.Code, w.Body.String())
			}
			if len(auditAppender.Events) != 1 ||
				auditAppender.Events[0].Decision != governanceaudit.DecisionDenied ||
				auditAppender.Events[0].ReasonCode != tc.wantReason {
				t.Fatalf("%s: audit = %+v, want %s", tc.name, auditAppender.Events, tc.wantReason)
			}
		}
	})

	t.Run("unauthorized scoped principal returns 403", func(t *testing.T) {
		auditAppender := &testutil.FakeGovernanceAuditAppender{}
		latchStore := newFakeNVDBaselineTripLatchStore()
		latchStore.rows["run-1"] = coordvuln.NVDBaselineTripLatch{
			State:     coordvuln.NVDBaselineTripState{Open: true, ReEnableEligible: true, ReEnableSamples: 6},
			SampledAt: time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC),
			Revision:  2,
		}
		h := &Handler{
			Store: &tripAdminStore{stubAdminStore: &stubAdminStore{}, latch: latchStore},
			Audit: auditAppender,
		}
		w := postJSONWithAuth(newAdminMux(h), closeNVDBaselineTripPath, auth.AuthContext{
			Mode: auth.AuthModeScoped, SubjectIDHash: audit.IdentityHash("scoped:1"), AllScopes: false,
		}, map[string]any{
			"baseline_run_id": "run-1",
			"reason":          "safe",
			"actor":           "bob",
		})
		if w.Code != http.StatusForbidden {
			t.Fatalf("scoped principal status = %d, want 403; body: %s", w.Code, w.Body.String())
		}
		if !latchStore.rows["run-1"].State.Open {
			t.Fatal("unauthorized principal closed the latch")
		}
		if len(auditAppender.Events) != 1 ||
			auditAppender.Events[0].Decision != governanceaudit.DecisionDenied ||
			auditAppender.Events[0].ReasonCode != "nvd_baseline_trip_close_refused_unauthorized" {
			t.Fatalf("unauthorized audit = %+v", auditAppender.Events)
		}
	})
}
