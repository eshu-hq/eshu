// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"io"
	"log/slog"
	"maps"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
	testlogging "github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

// statefulPostureGraph keeps the :ResourceVulnerabilityPosture UIDs a scope
// holds, so a test reads what survives a pass instead of which calls ran.
type statefulPostureGraph struct {
	extendedRecordingGraphWriter
	nodes map[string]struct{}
}

func (g *statefulPostureGraph) WriteVulnerabilityPostures(_ context.Context, rows []secfinding.PostureRow, _, _ string) error {
	for _, row := range rows {
		g.nodes[row.UID] = struct{}{}
	}
	return nil
}

func (g *statefulPostureGraph) RetractVulnerabilityPostures(_ context.Context, _ []string, _ string, activeUIDs []string) error {
	maps.DeleteFunc(g.nodes, func(uid string, _ struct{}) bool { return !slices.Contains(activeUIDs, uid) })
	return nil
}

// statefulPostureStore keeps the posture rows of one scope by resource ID; a
// complete write replaces them.
type statefulPostureStore struct {
	rows   map[string]struct{}
	writes int
}

func (s *statefulPostureStore) ReplaceScopeGeneration(_ context.Context, write cloudposture.PostureGenerationWrite) (cloudposture.WriteResult, error) {
	s.writes++
	if write.Complete {
		clear(s.rows)
	}
	for _, row := range write.Rows {
		s.rows[row.ResourceID] = struct{}{}
	}
	return cloudposture.WriteResult{Upserted: int64(len(write.Rows))}, nil
}

type postureState struct {
	graph *statefulPostureGraph
	store *statefulPostureStore
}

// newPostureState returns a scope that holds no postures.
func newPostureState() postureState {
	return postureState{
		graph: &statefulPostureGraph{nodes: map[string]struct{}{}},
		store: &statefulPostureStore{rows: map[string]struct{}{}},
	}
}

// reducePostureGeneration reduces one generation of scopeID against state.
// listed is the finding sources the graph already holds for the scope.
func reducePostureGeneration(
	t *testing.T,
	state postureState,
	scopeID, generationID string,
	listed []string,
	envelopes ...facts.Envelope,
) {
	t.Helper()
	scoped := slices.Clone(envelopes)
	for i := range scoped {
		scoped[i].ScopeID, scoped[i].GenerationID = scopeID, generationID
	}
	state.graph.listedScopeSources = listed
	handler := Handler{
		FactLoader:   kindFilteringFactLoader{stubFactLoader{envelopes: scoped}},
		GraphWriter:  state.graph,
		PostureStore: state.store,
	}
	intent := warningIntent(scopeID)
	intent.GenerationID = generationID
	if _, err := handler.Handle(context.Background(), intent); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
}

// seedPosture commits one inspector2 posture on scopeID through the handler. No
// inspector2 finding comes with it, so the graph lists no inspector2 source for
// the posture.
func seedPosture(t *testing.T, scopeID string) postureState {
	t.Helper()
	state := newPostureState()
	reducePostureGeneration(t, state, scopeID, "gen-1", nil, postureFactEnvelope("p-1", "i-prior", false))
	if len(state.graph.nodes) != 1 || len(state.store.rows) != 1 {
		t.Fatalf("seed left %d graph postures and %d rows, want 1 and 1", len(state.graph.nodes), len(state.store.rows))
	}
	state.store.writes = 0
	return state
}

// capturePostureRetractionRecords captures the default logger and returns a
// function that drains the posture retraction records logged since the last
// call. A test that uses it cannot run parallel.
func capturePostureRetractionRecords(t *testing.T) func() []map[string]any {
	t.Helper()
	capture := &captureLogHandler{}
	_ = testlogging.CaptureSlogDefault(t, func(_ io.Writer) slog.Handler { return capture })

	return func() []map[string]any {
		capture.mu.Lock()
		defer capture.mu.Unlock()
		var out []map[string]any
		for _, record := range capture.records {
			if record.msg == "cloud vulnerability postures retracted" {
				out = append(out, record.attrs)
			}
		}
		capture.records = nil
		return out
	}
}

// TestAbsentInspector2RetractsPostures proves that a multi-service generation
// which retracts findings and names nothing for inspector2 also removes the
// scope's postures from the graph and the posture store. The graph lists
// findings only, so this must not depend on inspector2 having had a finding.
func TestAbsentInspector2RetractsPostures(t *testing.T) {
	records := capturePostureRetractionRecords(t)
	guardDuty := warningFindingEnvelope("gd-1", "guardduty")

	for _, tc := range []struct {
		name       string
		scopeID    string
		listed     []string
		envelopes  []facts.Envelope
		wantReason string
	}{
		{"never had inspector2 findings", warningScopeID, []string{"guardduty"}, []facts.Envelope{guardDuty}, "absent"},
		{"had inspector2 findings", warningScopeID, []string{"guardduty", "inspector2"}, []facts.Envelope{guardDuty}, "absent"},
		{"graph lists no source", warningScopeID, nil, []facts.Envelope{warningResourceEnvelope("det-1", "aws_guardduty_detector")}, "absent"},
		{"transient guardduty warning", warningScopeID, nil, []facts.Envelope{warningEnvelope("w-gd", "guardduty", "loader_failed", "throttled")}, "absent"},
		{"non-transient guardduty warning", warningScopeID, nil, []facts.Envelope{warningEnvelope("w-gd", "guardduty", "loader_failed", "access_denied")}, "absent"},
		{"beside a transient trusted advisor warning", warningScopeID, nil, []facts.Envelope{guardDuty, warningEnvelope("w-ta", "trustedadvisor", "loader_failed", "throttled")}, "absent"},
		{"empty generation", warningScopeID, nil, nil, "empty_generation"},
		{"multi-service core slice", warningScopeID + ":core", nil, []facts.Envelope{guardDuty}, "absent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := seedPosture(t, tc.scopeID)
			records()

			reducePostureGeneration(t, state, tc.scopeID, "gen-2", tc.listed, tc.envelopes...)

			if len(state.graph.nodes) != 0 {
				t.Fatalf("graph postures = %v, want none", state.graph.nodes)
			}
			if len(state.store.rows) != 0 || state.store.writes != 1 {
				t.Fatalf("posture rows = %v after %d writes, want none after 1", state.store.rows, state.store.writes)
			}
			logged := records()
			if len(logged) != 1 {
				t.Fatalf("posture retraction records = %v, want 1", logged)
			}
			if got := logged[0]["coverage_reason"]; got != tc.wantReason {
				t.Fatalf("coverage_reason = %v, want %q", got, tc.wantReason)
			}
			if logged[0]["source_service"] != "inspector2" || logged[0]["active_postures"] != int64(0) {
				t.Fatalf("record = %v, want source_service inspector2 and 0 active postures", logged[0])
			}
		})
	}
}

// TestAbsentInspector2WithoutPriorPosturesIsNoop proves the replace is safe on a
// scope that never held a posture.
func TestAbsentInspector2WithoutPriorPosturesIsNoop(t *testing.T) {
	t.Parallel()

	state := newPostureState()
	reducePostureGeneration(t, state, warningScopeID, "gen-1", nil, warningFindingEnvelope("gd-1", "guardduty"))

	if len(state.graph.nodes) != 0 || len(state.store.rows) != 0 || state.store.writes != 1 {
		t.Fatalf("graph = %v, rows = %v, writes = %d; want empty after one empty replace",
			state.graph.nodes, state.store.rows, state.store.writes)
	}
}

// TestPosturesSurvivePassesThatDoNotAnswerForInspector2 pins the negative side:
// a scope dedicated to another service, a generation that names inspector2
// through findings only, and a generation that retracts no findings all leave
// the postures alone.
func TestPosturesSurvivePassesThatDoNotAnswerForInspector2(t *testing.T) {
	records := capturePostureRetractionRecords(t)

	for _, tc := range []struct {
		name      string
		scopeID   string
		envelopes []facts.Envelope
	}{
		{"guardduty slice", warningScopeID + ":guardduty", []facts.Envelope{warningFindingEnvelope("gd-1", "guardduty")}},
		{"securityhub slice", warningScopeID + ":securityhub", []facts.Envelope{warningFindingEnvelope("sh-1", "securityhub")}},
		{"empty config slice", warningScopeID + ":config", nil},
		{"empty health slice", warningScopeID + ":health", nil},
		{"empty trustedadvisor slice", warningScopeID + ":trustedadvisor", nil},
		{"empty organizations slice", warningScopeID + ":organizations", nil},
		{"inspector2 findings only", warningScopeID, []facts.Envelope{warningFindingEnvelope("i-1", "inspector2")}},
		{"legacy inspector findings only", warningScopeID, []facts.Envelope{warningFindingEnvelope("i-1", "inspector")}},
		{"trusted advisor checks only", warningScopeID, []facts.Envelope{taCheckEnvelope("ta-1", "dedup-1")}},
		{"trusted advisor warning only", warningScopeID, []facts.Envelope{warningEnvelope("w-ta", "trustedadvisor", "service_skipped", "not_found")}},
		{"organizations account only", warningScopeID, []facts.Envelope{warningResourceEnvelope("org-1", "aws_organizations_account")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := seedPosture(t, tc.scopeID)
			records()

			reducePostureGeneration(t, state, tc.scopeID, "gen-2", []string{"inspector2"}, tc.envelopes...)

			if len(state.graph.nodes) != 1 || len(state.store.rows) != 1 || state.store.writes != 0 {
				t.Fatalf("graph = %v, rows = %v, writes = %d; want the prior posture untouched",
					state.graph.nodes, state.store.rows, state.store.writes)
			}
			if logged := records(); len(logged) != 0 {
				t.Fatalf("posture retraction records = %v, want none", logged)
			}
		})
	}
}

// TestPostureRetractionLogsCoverageReason proves a pass that replaces the
// posture set because inspector2 answered names which evidence did.
func TestPostureRetractionLogsCoverageReason(t *testing.T) {
	records := capturePostureRetractionRecords(t)
	inspectorFinding := warningFindingEnvelope("i-1", "inspector2")
	accountResource := warningResourceEnvelope("a-1", "aws_inspector2_account")
	inspectorWarning := warningEnvelope("w-i", "inspector2", "loader_failed", "access_denied")

	for _, tc := range []struct {
		name       string
		scopeID    string
		envelopes  []facts.Envelope
		wantReason string
		wantKind   any
		wantClass  any
		wantActive int64
	}{
		{"posture facts", warningScopeID, []facts.Envelope{postureFactEnvelope("p-2", "i-now", false)}, "facts", nil, nil, 1},
		{"account resource", warningScopeID, []facts.Envelope{accountResource}, "control_plane", nil, nil, 0},
		{"warning", warningScopeID, []facts.Envelope{inspectorWarning}, "warning", "loader_failed", "access_denied", 0},
		{"inspector2 slice", warningScopeID + ":inspector2", nil, "slice", nil, nil, 0},
		{"cut posture read", warningScopeID, []facts.Envelope{postureCutWarning("w-cut")}, "posture_truncated", nil, nil, 0},
		// Inspector2 findings do not cover postures, so they never make the
		// reason "facts".
		{"findings beside account resource", warningScopeID, []facts.Envelope{inspectorFinding, accountResource}, "control_plane", nil, nil, 0},
		{"findings beside warning", warningScopeID, []facts.Envelope{inspectorFinding, inspectorWarning}, "warning", "loader_failed", "access_denied", 0},
		{"findings on inspector2 slice", warningScopeID + ":inspector2", []facts.Envelope{inspectorFinding}, "slice", nil, nil, 0},
		{"findings beside cut posture read", warningScopeID, []facts.Envelope{inspectorFinding, postureCutWarning("w-cut")}, "posture_truncated", nil, nil, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := seedPosture(t, tc.scopeID)
			records()

			reducePostureGeneration(t, state, tc.scopeID, "gen-2", nil, tc.envelopes...)

			logged := records()
			if len(logged) != 1 {
				t.Fatalf("posture retraction records = %v, want 1", logged)
			}
			got := logged[0]
			if got["coverage_reason"] != tc.wantReason || got["warning_kind"] != tc.wantKind || got["error_class"] != tc.wantClass || got["active_postures"] != tc.wantActive {
				t.Fatalf("record = %v, want reason %q, warning_kind %v, error_class %v, active %d",
					got, tc.wantReason, tc.wantKind, tc.wantClass, tc.wantActive)
			}
			if int64(len(state.graph.nodes)) != tc.wantActive || int64(len(state.store.rows)) != tc.wantActive {
				t.Fatalf("graph = %v, rows = %v, want %d of each", state.graph.nodes, state.store.rows, tc.wantActive)
			}
		})
	}
}
