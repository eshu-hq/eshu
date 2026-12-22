// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/query/admin/audit"
	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/telemetry"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

const (
	pauseNVDBaselinePath  = "/api/v0/admin/nvd-baseline/pause"
	resumeNVDBaselinePath = "/api/v0/admin/nvd-baseline/resume"
	statusNVDBaselinePath = "/api/v0/admin/nvd-baseline/status"
)

type fakeNVDBaselineControlStore struct {
	rows      map[string]NVDBaselineControlRow
	readErr   error
	pauseErr  error
	resumeErr error
	now       func() time.Time
}

func newFakeNVDBaselineControlStore() *fakeNVDBaselineControlStore {
	base := time.Date(2026, 12, 22, 14, 0, 0, 0, time.UTC)
	return &fakeNVDBaselineControlStore{
		rows: map[string]NVDBaselineControlRow{},
		now:  func() time.Time { return base },
	}
}

func (f *fakeNVDBaselineControlStore) ReadNVDBaselineControl(_ context.Context, runID string) (NVDBaselineControlRow, bool, error) {
	if f.readErr != nil {
		return NVDBaselineControlRow{}, false, f.readErr
	}
	row, ok := f.rows[runID]
	return row, ok, nil
}

func (f *fakeNVDBaselineControlStore) PauseNVDBaseline(_ context.Context, runID, reason, actor string) (NVDBaselineControlRow, bool, error) {
	if f.pauseErr != nil {
		return NVDBaselineControlRow{}, false, f.pauseErr
	}
	now := f.now()
	if cur, ok := f.rows[runID]; ok {
		if cur.Paused {
			return cur, false, nil
		}
		cur.Paused = true
		cur.PausedAt = &now
		cur.Reason = reason
		cur.Actor = actor
		cur.Revision++
		cur.UpdatedAt = now
		f.rows[runID] = cur
		return cur, true, nil
	}
	row := NVDBaselineControlRow{
		BaselineRunID: runID,
		Paused:        true,
		PausedAt:      &now,
		Reason:        reason,
		Actor:         actor,
		Revision:      1,
		UpdatedAt:     now,
	}
	f.rows[runID] = row
	return row, true, nil
}

func (f *fakeNVDBaselineControlStore) ResumeNVDBaseline(_ context.Context, runID, reason, actor string) (NVDBaselineControlRow, bool, error) {
	if f.resumeErr != nil {
		return NVDBaselineControlRow{}, false, f.resumeErr
	}
	cur, ok := f.rows[runID]
	if !ok {
		return NVDBaselineControlRow{BaselineRunID: runID}, false, nil
	}
	if !cur.Paused {
		return cur, false, nil
	}
	now := f.now()
	cur.Paused = false
	cur.ResumedAt = &now
	cur.Reason = reason
	cur.Actor = actor
	cur.Revision++
	cur.UpdatedAt = now
	f.rows[runID] = cur
	return cur, true, nil
}

type controlAndTripAdminStore struct {
	*tripAdminStore
	controls NVDBaselineControlStore
}

func (s *controlAndTripAdminStore) NVDBaselineControlStore() NVDBaselineControlStore {
	return s.controls
}

type recordingControlAudit struct {
	events []governanceaudit.Event
}

func (a *recordingControlAudit) Append(_ context.Context, events []governanceaudit.Event) error {
	a.events = append(a.events, events...)
	return nil
}

func collectControlMetrics(t *testing.T, reader *sdkmetric.ManualReader) (pausedGauge int64, hasGauge bool, transitions map[string]int64) {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	transitions = map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			switch m.Name {
			case "eshu_dp_nvd_baseline_paused":
				if g, ok := m.Data.(metricdata.Gauge[int64]); ok && len(g.DataPoints) > 0 {
					pausedGauge = g.DataPoints[0].Value
					hasGauge = true
				}
			case "eshu_dp_nvd_baseline_control_transitions_total":
				if sum, ok := m.Data.(metricdata.Sum[int64]); ok {
					for _, dp := range sum.DataPoints {
						if v, ok := dp.Attributes.Value("action"); ok {
							transitions[v.AsString()] += dp.Value
						}
					}
				}
			}
		}
	}
	return pausedGauge, hasGauge, transitions
}

func TestAdminHandler_NVDBaselinePauseResumeStatusLifecycle(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	controls := newFakeNVDBaselineControlStore()
	aud := &recordingControlAudit{}
	h := &Handler{
		Store: &controlAndTripAdminStore{
			tripAdminStore: &tripAdminStore{stubAdminStore: &stubAdminStore{}, latch: newFakeNVDBaselineTripLatchStore()},
			controls:       controls,
		},
		Audit:       aud,
		Instruments: inst,
	}
	mux := newAdminMux(h)

	// 1. Initial status is running, revision 0.
	statusReq := httptest.NewRequest(http.MethodGet, statusNVDBaselinePath+"?baseline_run_id=run-1", nil)
	statusRec := httptest.NewRecorder()
	mux.ServeHTTP(statusRec, statusReq)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("initial status code = %d, want 200; body=%s", statusRec.Code, statusRec.Body.String())
	}
	var statusBody map[string]any
	if err := json.Unmarshal(statusRec.Body.Bytes(), &statusBody); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if statusBody["state"] != "running" || statusBody["paused"] != false || statusBody["hold_reason"] != "" {
		t.Fatalf("initial status body = %v, want running/false/empty", statusBody)
	}

	// 2. Pause transitions to paused (changed=true, hold_reason=baseline_paused, transition metric + audit).
	pauseRec := postJSON(mux, pauseNVDBaselinePath, map[string]any{
		"baseline_run_id": "run-1",
		"reason":          "keyed winners p95 elevated",
		"actor":           "oncall-alice",
	})
	if pauseRec.Code != http.StatusOK {
		t.Fatalf("pause code = %d, want 200; body=%s", pauseRec.Code, pauseRec.Body.String())
	}
	var pauseBody map[string]any
	_ = json.Unmarshal(pauseRec.Body.Bytes(), &pauseBody)
	if pauseBody["status"] != "paused" || pauseBody["changed"] != true || pauseBody["paused"] != true || pauseBody["hold_reason"] != "baseline_paused" {
		t.Fatalf("pause body = %v, want paused/true/baseline_paused", pauseBody)
	}
	g, ok, tr := collectControlMetrics(t, reader)
	if !ok || g != 1 || tr["paused"] != 1 || tr["resumed"] != 0 {
		t.Fatalf("metrics after pause = (gauge=%d/%v, transitions=%v), want 1 and paused=1", g, ok, tr)
	}

	// 3. Repeat pause is idempotent (already_paused, changed=false, no second transition metric).
	pause2Rec := postJSON(mux, pauseNVDBaselinePath, map[string]any{
		"baseline_run_id": "run-1",
		"reason":          "duplicate pause",
		"actor":           "oncall-bob",
	})
	if pause2Rec.Code != http.StatusOK {
		t.Fatalf("repeat pause code = %d, want 200", pause2Rec.Code)
	}
	var pause2Body map[string]any
	_ = json.Unmarshal(pause2Rec.Body.Bytes(), &pause2Body)
	if pause2Body["status"] != "already_paused" || pause2Body["changed"] != false || pause2Body["actor"] != "oncall-alice" {
		t.Fatalf("repeat pause body = %v, want already_paused/false preserving alice", pause2Body)
	}
	_, _, tr = collectControlMetrics(t, reader)
	if tr["paused"] != 1 {
		t.Fatalf("repeat pause incremented transition counter: %v", tr)
	}

	// 4. Status reflects paused state and baseline_paused hold_reason.
	statusReq2 := httptest.NewRequest(http.MethodGet, statusNVDBaselinePath+"?baseline_run_id=run-1", nil)
	statusRec2 := httptest.NewRecorder()
	mux.ServeHTTP(statusRec2, statusReq2)
	var statusBody2 map[string]any
	_ = json.Unmarshal(statusRec2.Body.Bytes(), &statusBody2)
	if statusBody2["state"] != "paused" || statusBody2["paused"] != true || statusBody2["hold_reason"] != "baseline_paused" {
		t.Fatalf("paused status body = %v, want paused/true/baseline_paused", statusBody2)
	}

	// 5. Resume transitions to running (changed=true, gauge=0, resumed transition=1).
	resumeRec := postJSON(mux, resumeNVDBaselinePath, map[string]any{
		"baseline_run_id": "run-1",
		"reason":          "latency recovered",
		"actor":           "oncall-bob",
	})
	if resumeRec.Code != http.StatusOK {
		t.Fatalf("resume code = %d, want 200; body=%s", resumeRec.Code, resumeRec.Body.String())
	}
	var resumeBody map[string]any
	_ = json.Unmarshal(resumeRec.Body.Bytes(), &resumeBody)
	if resumeBody["status"] != "resumed" || resumeBody["changed"] != true || resumeBody["paused"] != false || resumeBody["hold_reason"] != "" {
		t.Fatalf("resume body = %v, want resumed/true/false", resumeBody)
	}
	g, ok, tr = collectControlMetrics(t, reader)
	if !ok || g != 0 || tr["paused"] != 1 || tr["resumed"] != 1 {
		t.Fatalf("metrics after resume = (gauge=%d/%v, transitions=%v), want 0 and paused=1/resumed=1", g, ok, tr)
	}

	// 6. Repeat resume is a safe no-op (not_paused, changed=false).
	resume2Rec := postJSON(mux, resumeNVDBaselinePath, map[string]any{
		"baseline_run_id": "run-1",
		"reason":          "noop",
		"actor":           "oncall-bob",
	})
	var resume2Body map[string]any
	_ = json.Unmarshal(resume2Rec.Body.Bytes(), &resume2Body)
	if resume2Rec.Code != http.StatusOK || resume2Body["status"] != "not_paused" || resume2Body["changed"] != false {
		t.Fatalf("repeat resume = (%d, %v), want 200 not_paused/false", resume2Rec.Code, resume2Body)
	}

	if len(aud.events) != 4 {
		t.Fatalf("audit events = %d, want 4", len(aud.events))
	}
	if aud.events[0].ReasonCode != "nvd_baseline_pause_applied" || aud.events[0].ScopeIDHash != audit.IdentityHash("nvd_baseline_control:run-1") {
		t.Fatalf("first audit event = %+v", aud.events[0])
	}
}

func TestAdminHandler_NVDBaselineControlValidationAuthAndErrors(t *testing.T) {
	t.Parallel()

	t.Run("unconfigured store returns 503", func(t *testing.T) {
		t.Parallel()
		mux := newAdminMux(&Handler{Store: &stubAdminStore{}})
		for _, path := range []string{pauseNVDBaselinePath, resumeNVDBaselinePath} {
			w := postJSON(mux, path, map[string]any{"baseline_run_id": "run-1", "reason": "r", "actor": "a"})
			if w.Code != http.StatusServiceUnavailable {
				t.Fatalf("POST %s without provider = %d, want 503", path, w.Code)
			}
		}
		req := httptest.NewRequest(http.MethodGet, statusNVDBaselinePath+"?baseline_run_id=run-1", nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("GET status without provider = %d, want 503", rec.Code)
		}
	})

	t.Run("missing fields return 400 and scoped token returns 403", func(t *testing.T) {
		t.Parallel()
		h := &Handler{
			Store: &controlAndTripAdminStore{
				tripAdminStore: &tripAdminStore{stubAdminStore: &stubAdminStore{}, latch: newFakeNVDBaselineTripLatchStore()},
				controls:       newFakeNVDBaselineControlStore(),
			},
		}
		mux := newAdminMux(h)

		for _, body := range []map[string]any{
			{"reason": "r", "actor": "a"},
			{"baseline_run_id": "run-1", "actor": "a"},
			{"baseline_run_id": "run-1", "reason": "r"},
		} {
			if w := postJSON(mux, pauseNVDBaselinePath, body); w.Code != http.StatusBadRequest {
				t.Fatalf("pause(%v) = %d, want 400", body, w.Code)
			}
		}

		// Missing baseline_run_id on status returns 400.
		req := httptest.NewRequest(http.MethodGet, statusNVDBaselinePath, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status without baseline_run_id = %d, want 400", rec.Code)
		}

		// Scoped (non-all-scopes) token is rejected with 403 on all three routes.
		scoped := auth.AuthContext{Mode: auth.AuthModeScoped, AllScopes: false}
		for _, path := range []string{pauseNVDBaselinePath, resumeNVDBaselinePath} {
			w := postJSONWithAuth(mux, path, scoped, map[string]any{"baseline_run_id": "run-1", "reason": "r", "actor": "a"})
			if w.Code != http.StatusForbidden {
				t.Fatalf("scoped POST %s = %d, want 403", path, w.Code)
			}
		}
		sReq := httptest.NewRequest(http.MethodGet, statusNVDBaselinePath+"?baseline_run_id=run-1", nil).
			WithContext(auth.ContextWithAuthContext(context.Background(), scoped))
		sRec := httptest.NewRecorder()
		mux.ServeHTTP(sRec, sReq)
		if sRec.Code != http.StatusForbidden {
			t.Fatalf("scoped GET status = %d, want 403", sRec.Code)
		}
	})

	t.Run("store error answers fixed 500 without leaking backend text", func(t *testing.T) {
		t.Parallel()
		controls := newFakeNVDBaselineControlStore()
		controls.pauseErr = errors.New("pq: relation secret_table failed")
		controls.resumeErr = errors.New("pq: relation secret_table failed")
		controls.readErr = errors.New("pq: relation secret_table failed")
		h := &Handler{
			Store: &controlAndTripAdminStore{
				tripAdminStore: &tripAdminStore{stubAdminStore: &stubAdminStore{}, latch: newFakeNVDBaselineTripLatchStore()},
				controls:       controls,
			},
		}
		mux := newAdminMux(h)

		for _, tc := range []struct {
			path string
			want string
		}{
			{pauseNVDBaselinePath, pauseNVDBaselineFailedMessage},
			{resumeNVDBaselinePath, resumeNVDBaselineFailedMessage},
		} {
			w := postJSON(mux, tc.path, map[string]any{"baseline_run_id": "run-1", "reason": "r", "actor": "a"})
			if w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), tc.want) || strings.Contains(w.Body.String(), "secret_table") {
				t.Fatalf("POST %s error = (%d, %s), want fixed 500 %q", tc.path, w.Code, w.Body.String(), tc.want)
			}
		}

		req := httptest.NewRequest(http.MethodGet, statusNVDBaselinePath+"?baseline_run_id=run-1", nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), statusNVDBaselineFailedMessage) || strings.Contains(rec.Body.String(), "secret_table") {
			t.Fatalf("GET status error = (%d, %s), want fixed 500", rec.Code, rec.Body.String())
		}
	})

	t.Run("MountNVDBaselineStatus enforces RequireSharedPrincipal", func(t *testing.T) {
		t.Parallel()
		h := &Handler{
			Store: &controlAndTripAdminStore{
				tripAdminStore: &tripAdminStore{stubAdminStore: &stubAdminStore{}, latch: newFakeNVDBaselineTripLatchStore()},
				controls:       newFakeNVDBaselineControlStore(),
			},
		}
		mux := http.NewServeMux()
		h.MountNVDBaselineStatus(mux)

		// No auth context -> 503.
		rec := serveMutation(t, mux, context.Background(), http.MethodGet, statusNVDBaselinePath+"?baseline_run_id=run-1", "")
		assertErrorAnswer(t, rec, http.StatusServiceUnavailable, sharedPrincipalUnconfiguredMessage)

		// Scoped -> 403.
		rec = serveMutation(t, mux, withAuth(auth.AuthContext{Mode: auth.AuthModeScoped, AllScopes: true}), http.MethodGet, statusNVDBaselinePath+"?baseline_run_id=run-1", "")
		assertErrorAnswer(t, rec, http.StatusForbidden, sharedPrincipalRequiredMessage)

		// Shared all-scopes -> 200.
		rec = serveMutation(t, mux, withAuth(sharedPrincipal()), http.MethodGet, statusNVDBaselinePath+"?baseline_run_id=run-1", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("shared MountNVDBaselineStatus = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
	})
}

func TestAdminHandler_PauseNVDBaseline(t *testing.T) {
	t.Parallel()
	mux := newAdminMux(&Handler{
		Store: &controlAndTripAdminStore{
			tripAdminStore: &tripAdminStore{stubAdminStore: &stubAdminStore{}, latch: newFakeNVDBaselineTripLatchStore()},
			controls:       newFakeNVDBaselineControlStore(),
		},
	})
	w := postJSON(mux, pauseNVDBaselinePath, map[string]any{
		"baseline_run_id": "run-pause-1",
		"reason":          "operator pause",
		"actor":           "oncall-alice",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("POST pause = %d, want 200; body=%s", w.Code, w.Body.String())
	}
}

func TestAdminHandler_ResumeNVDBaseline(t *testing.T) {
	t.Parallel()
	controls := newFakeNVDBaselineControlStore()
	_, _, _ = controls.PauseNVDBaseline(context.Background(), "run-resume-1", "soak", "oncall-alice")
	mux := newAdminMux(&Handler{
		Store: &controlAndTripAdminStore{
			tripAdminStore: &tripAdminStore{stubAdminStore: &stubAdminStore{}, latch: newFakeNVDBaselineTripLatchStore()},
			controls:       controls,
		},
	})
	w := postJSON(mux, resumeNVDBaselinePath, map[string]any{
		"baseline_run_id": "run-resume-1",
		"reason":          "operator resume",
		"actor":           "oncall-bob",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("POST resume = %d, want 200; body=%s", w.Code, w.Body.String())
	}
}

func TestAdminHandler_NVDBaselineStatus(t *testing.T) {
	t.Parallel()
	mux := newAdminMux(&Handler{
		Store: &controlAndTripAdminStore{
			tripAdminStore: &tripAdminStore{stubAdminStore: &stubAdminStore{}, latch: newFakeNVDBaselineTripLatchStore()},
			controls:       newFakeNVDBaselineControlStore(),
		},
	})
	req := httptest.NewRequest(http.MethodGet, statusNVDBaselinePath+"?baseline_run_id=run-status-1", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
}

func TestAdminHandler_NVDBaselineControlFieldLengthBounds(t *testing.T) {
	t.Parallel()
	at512 := strings.Repeat("a", 512)
	over512 := strings.Repeat("a", 513)
	aud := &recordingControlAudit{}
	mux := newAdminMux(&Handler{
		Store: &controlAndTripAdminStore{
			tripAdminStore: &tripAdminStore{stubAdminStore: &stubAdminStore{}, latch: newFakeNVDBaselineTripLatchStore()},
			controls:       newFakeNVDBaselineControlStore(),
		},
		Audit: aud,
	})
	for _, tc := range []struct {
		name string
		path string
		body map[string]any
		want int
	}{
		{"pause 512 ok", pauseNVDBaselinePath, map[string]any{"baseline_run_id": at512, "reason": at512, "actor": at512}, http.StatusOK},
		{"resume 512 ok", resumeNVDBaselinePath, map[string]any{"baseline_run_id": at512, "reason": at512, "actor": at512}, http.StatusOK},
		{"pause run_id 513", pauseNVDBaselinePath, map[string]any{"baseline_run_id": over512, "reason": "r", "actor": "a"}, http.StatusBadRequest},
		{"pause reason 513", pauseNVDBaselinePath, map[string]any{"baseline_run_id": "run-1", "reason": over512, "actor": "a"}, http.StatusBadRequest},
		{"pause actor 513", pauseNVDBaselinePath, map[string]any{"baseline_run_id": "run-1", "reason": "r", "actor": over512}, http.StatusBadRequest},
		{"resume reason 513", resumeNVDBaselinePath, map[string]any{"baseline_run_id": "run-1", "reason": over512, "actor": "a"}, http.StatusBadRequest},
	} {
		if w := postJSON(mux, tc.path, tc.body); w.Code != tc.want {
			t.Fatalf("%s = %d, want %d; body=%s", tc.name, w.Code, tc.want, w.Body.String())
		}
	}
	for _, tc := range []struct {
		id   string
		want int
	}{{at512, http.StatusOK}, {over512, http.StatusBadRequest}} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, statusNVDBaselinePath+"?baseline_run_id="+tc.id, nil))
		if rec.Code != tc.want {
			t.Fatalf("GET status len=%d = %d, want %d", len(tc.id), rec.Code, tc.want)
		}
	}
	if len(aud.events) != 6 || aud.events[2].Decision != governanceaudit.DecisionDenied {
		t.Fatalf("audit events = %d (3rd=%+v), want 6 with denied refusal", len(aud.events), aud.events)
	}
}
