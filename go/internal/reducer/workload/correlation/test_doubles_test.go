// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package correlation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"
	"github.com/eshu-hq/eshu/go/internal/reducer/engine/admission/decision"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload"
)

type fakeNeo4jExecutor struct {
	calls     []fakeExecutorCall
	groups    [][]contractwrite.Statement
	errOnCall int
	err       error
}

type fakeExecutorCall struct {
	Cypher     string
	Parameters map[string]any
}

func (f *fakeNeo4jExecutor) Execute(_ context.Context, stmt contractwrite.Statement) error {
	f.calls = append(f.calls, fakeExecutorCall{Cypher: stmt.Cypher, Parameters: stmt.Parameters})
	if f.errOnCall > 0 && len(f.calls) == f.errOnCall {
		return f.err
	}
	return nil
}

func (f *fakeNeo4jExecutor) ExecuteGroup(ctx context.Context, statements []contractwrite.Statement) error {
	f.groups = append(f.groups, append([]contractwrite.Statement(nil), statements...))
	for _, statement := range statements {
		if err := f.Execute(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}

func containsCypher(calls []fakeExecutorCall, fragment string) bool {
	for _, call := range calls {
		if strings.Contains(call.Cypher, fragment) {
			return true
		}
	}
	return false
}

func rowsForCypher(t *testing.T, calls []fakeExecutorCall, fragment string) []map[string]any {
	t.Helper()
	for _, call := range calls {
		if !strings.Contains(call.Cypher, fragment) {
			continue
		}
		rows, ok := call.Parameters["rows"].([]map[string]any)
		if !ok {
			t.Fatalf("rows parameter for %q has type %T, want []map[string]any", fragment, call.Parameters["rows"])
		}
		return rows
	}
	t.Fatalf("missing cypher fragment %q", fragment)
	return nil
}

type recordingGraphProjectionPhasePublisher struct {
	calls [][]readiness.PhaseState
	err   error
}

func (r *recordingGraphProjectionPhasePublisher) PublishGraphProjectionPhases(_ context.Context, rows []readiness.PhaseState) error {
	cloned := make([]readiness.PhaseState, len(rows))
	copy(cloned, rows)
	r.calls = append(r.calls, cloned)
	return r.err
}

type staleRepoGenerationRetract struct {
	keyspace     readiness.Keyspace
	scopeID      string
	generationID string
	repoIDs      []string
}

type recordingPresenceWriter struct {
	upserts      [][]readiness.EndpointPresenceRow
	retracts     [][]string
	staleRetract []staleRepoGenerationRetract
	err          error
}

func (w *recordingPresenceWriter) Upsert(_ context.Context, rows []readiness.EndpointPresenceRow) error {
	if w.err != nil {
		return w.err
	}
	cp := make([]readiness.EndpointPresenceRow, len(rows))
	copy(cp, rows)
	w.upserts = append(w.upserts, cp)
	return nil
}

func (w *recordingPresenceWriter) Retract(_ context.Context, _ readiness.Keyspace, uids []string) error {
	if w.err != nil {
		return w.err
	}
	cp := make([]string, len(uids))
	copy(cp, uids)
	w.retracts = append(w.retracts, cp)
	return nil
}

func (w *recordingPresenceWriter) RetractScope(_ context.Context, _ []string) error {
	return w.err
}

func (w *recordingPresenceWriter) RetractStaleRepoGenerations(
	_ context.Context, keyspace readiness.Keyspace, scopeID, generationID string, repoIDs []string,
) error {
	if w.err != nil {
		return w.err
	}
	cp := make([]string, len(repoIDs))
	copy(cp, repoIDs)
	w.staleRetract = append(w.staleRetract, staleRepoGenerationRetract{
		keyspace: keyspace, scopeID: scopeID, generationID: generationID, repoIDs: cp,
	})
	return nil
}

type fakeRepoPathPresenceLookup struct {
	present map[string]struct{}
	err     error
	calls   int
}

func (l *fakeRepoPathPresenceLookup) MissingUIDs(_ context.Context, _ readiness.Keyspace, uids []string) ([]string, error) {
	l.calls++
	if l.err != nil {
		return nil, l.err
	}
	var missing []string
	for _, uid := range uids {
		if _, ok := l.present[uid]; !ok {
			missing = append(missing, uid)
		}
	}
	return missing, nil
}

type recordingAdmissionDecisionWriter struct {
	calls []admissionDecisionWriterCall
}

type admissionDecisionWriterCall struct {
	decisions []decision.AdmissionDecisionWrite
}

func (w *recordingAdmissionDecisionWriter) WriteAdmissionDecisions(_ context.Context, decisions []decision.AdmissionDecisionWrite) error {
	w.calls = append(w.calls, admissionDecisionWriterCall{
		decisions: append([]decision.AdmissionDecisionWrite(nil), decisions...),
	})
	return nil
}

type recordingSemanticEntityRepairQueue struct {
	calls [][]readiness.PhaseRepair
}

func (q *recordingSemanticEntityRepairQueue) Enqueue(_ context.Context, repairs []readiness.PhaseRepair) error {
	cloned := make([]readiness.PhaseRepair, len(repairs))
	copy(cloned, repairs)
	q.calls = append(q.calls, cloned)
	return nil
}

func (q *recordingSemanticEntityRepairQueue) ListDue(context.Context, time.Time, int) ([]readiness.PhaseRepair, error) {
	return nil, nil
}

func (q *recordingSemanticEntityRepairQueue) Delete(context.Context, []readiness.PhaseRepair) error {
	return nil
}

func (q *recordingSemanticEntityRepairQueue) MarkFailed(context.Context, readiness.PhaseRepair, time.Time, string) error {
	return nil
}

type staticReducerGraphDrain struct {
	uncommittedCanonical bool
	err                  error
}

func (s staticReducerGraphDrain) HasUncommittedCanonicalCodeScopes(context.Context) (bool, error) {
	return s.uncommittedCanonical, s.err
}

type probeScriptMaterializerExecutor struct {
	executedCyphers []string
	probeCalls      int
	probeCyphers    []string
	probePresent    bool
	probeErr        error
}

func (e *probeScriptMaterializerExecutor) Execute(_ context.Context, stmt contractwrite.Statement) error {
	e.executedCyphers = append(e.executedCyphers, stmt.Cypher)
	return nil
}

func (e *probeScriptMaterializerExecutor) ProbeGraphExists(_ context.Context, cypher string, _ map[string]any) (bool, error) {
	e.probeCalls++
	e.probeCyphers = append(e.probeCyphers, cypher)
	if e.probeErr != nil {
		return false, e.probeErr
	}
	return e.probePresent, nil
}

func executedDeploymentSource(executed []string) bool {
	for _, cypher := range executed {
		if strings.Contains(cypher, "DEPLOYMENT_SOURCE") {
			return true
		}
	}
	return false
}

type stubAffectedGraph struct {
	rows []map[string]any
	err  error
}

func (s *stubAffectedGraph) Run(_ context.Context, _ string, _ map[string]any) ([]map[string]any, error) {
	return s.rows, s.err
}

type fakeWorkloadDependencyGraphLookup struct {
	repoEdges               []workload.RepoDependencyEdge
	workloads               []workload.RepoWorkload
	workloadDependencyRows  []workload.ExistingWorkloadDependencyEdge
	repoEdgeRepoIDs         []string
	repoWorkloadRepoIDs     []string
	existingDependencyRepos []string
}

func (f *fakeWorkloadDependencyGraphLookup) ListRepoDependencyEdges(_ context.Context, repoIDs []string) ([]workload.RepoDependencyEdge, error) {
	f.repoEdgeRepoIDs = append([]string(nil), repoIDs...)
	return append([]workload.RepoDependencyEdge(nil), f.repoEdges...), nil
}

func (f *fakeWorkloadDependencyGraphLookup) ListRepoWorkloads(_ context.Context, repoIDs []string) ([]workload.RepoWorkload, error) {
	f.repoWorkloadRepoIDs = append([]string(nil), repoIDs...)
	return append([]workload.RepoWorkload(nil), f.workloads...), nil
}

func (f *fakeWorkloadDependencyGraphLookup) ListWorkloadDependencyEdges(_ context.Context, repoIDs []string, _ string) ([]workload.ExistingWorkloadDependencyEdge, error) {
	f.existingDependencyRepos = append([]string(nil), repoIDs...)
	return append([]workload.ExistingWorkloadDependencyEdge(nil), f.workloadDependencyRows...), nil
}

type fakeWorkloadInstanceRetractionLookup struct {
	instances     []workload.ExistingWorkloadInstance
	calledRepoIDs []string
	calledSource  string
	err           error
}

func (f *fakeWorkloadInstanceRetractionLookup) ListWorkloadInstances(_ context.Context, repoIDs []string, evidenceSource string) ([]workload.ExistingWorkloadInstance, error) {
	f.calledRepoIDs = append([]string(nil), repoIDs...)
	f.calledSource = evidenceSource
	if f.err != nil {
		return nil, f.err
	}
	return append([]workload.ExistingWorkloadInstance(nil), f.instances...), nil
}

func payloadStringAny(payload map[string]any, key string) string {
	if payload == nil {
		return ""
	}
	str, _ := payload[key].(string)
	return str
}

func stableAPIEndpointID(repoID, workloadID, path string) string {
	digest := sha256.Sum256([]byte(repoID + "|" + workloadID + "|" + path))
	return "endpoint:" + hex.EncodeToString(digest[:12])
}

func reducerExecutionFailureClass(err error) string {
	var classified interface{ FailureClass() string }
	if errors.As(err, &classified) {
		return classified.FailureClass()
	}
	return "unknown"
}

func reducerCounterValue(t *testing.T, rm metricdata.ResourceMetrics, metricName string, wantAttrs map[string]string) int64 {
	t.Helper()
	for _, scopeMetrics := range rm.ScopeMetrics {
		for _, m := range scopeMetrics.Metrics {
			if m.Name != metricName {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("metric %s data = %T, want metricdata.Sum[int64]", metricName, m.Data)
			}
			for _, dp := range sum.DataPoints {
				if hasAttrs(dp.Attributes.ToSlice(), wantAttrs) {
					return dp.Value
				}
			}
		}
	}
	t.Fatalf("metric %s with attrs %v not found", metricName, wantAttrs)
	return 0
}

func hasAttrs(actual []attribute.KeyValue, want map[string]string) bool {
	if len(actual) != len(want) {
		return false
	}
	for _, attr := range actual {
		if want[string(attr.Key)] != attr.Value.AsString() {
			return false
		}
	}
	return true
}
