// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout_test

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	factwrite "github.com/eshu-hq/eshu/go/internal/reducer/facts/write"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/fanout"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	scwriter "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/trace"
)

// stubFanOut is an in-memory SupplyChainImpactFanOut. It records every call and
// mirrors the committing item's payload so a multi-claim drain can be replayed
// the way the queue would: the payload a claim sees is what the previous claim
// stored.
type stubFanOut struct {
	holders   []string
	findErr   error
	reopenErr map[string]error
	outcomes  map[string]fanout.FanOutOutcome
	// priorClasses is the dead-letter class ReopenHolderDetailed reports per
	// holder (#11147).
	priorClasses  map[string]string
	findCalls     [][]string
	findOwn       []string
	reopened      []string
	origins       []fanout.FanOutOrigin
	stateCalls    []fanout.FanOutState
	stateFailures []int // 1-based UpdateFanOutState call numbers that fail
	// clearCalls records the seen stamp of every ClearReplayFlagIfStampSeen
	// call and clearIgnoreTokens its compare mode (#11757); clearResult is
	// what the next call reports.
	clearCalls        []map[string]any
	clearIgnoreTokens []bool
	clearResult       bool
	clearErr          error
	payload           map[string]any
	inFlight          []string
	inFlightErr       error
	inFlightCalls     int
	// inFlightMarkers names in-flight scopes whose claimed item is a manifest
	// marker (#10972); FindInFlightNonMarkerScopes leaves them out.
	inFlightMarkers []string
	owedRecorded    int
	// queued names the holders whose active-generation item is already pending
	// or retrying with a covering next pass; queuedErr fails the prefilter
	// read; queuedCalls and queuedStampOuts record the holder list and the
	// stampOut of every FindQueuedHolderScopes call (#10972 PR-2).
	queued          map[string]bool
	queuedErr       error
	queuedCalls     [][]string
	queuedStampOuts [][]string
	// claimedAt is each in-flight scope's claim identity on the claim reads
	// (#10972 D4b); a scope not named claims at stubInFlightClaimTime.
	claimedAt map[string]time.Time
	// early, when earlySet, is what the load-end claim read (set A) returns;
	// unset, it returns the same claims as set B, so every claim is kept.
	// earlyErr fails that read; earlyCalls counts it.
	early      []fanout.InFlightClaim
	earlySet   bool
	earlyErr   error
	earlyCalls int
	// mu guards every recording append below: split holder reads run
	// concurrently, so unguarded appends race under -race.
	mu sync.Mutex
	// reads records the order of the two read calls.
	reads []string
	// candidates, candidateErr, candidateEcosystems, and candidateQueries
	// serve and record the #9874/#10061 package-keyed holder read.
	masses    map[string]int64
	massErr   error
	massCalls [][]string
	// routingMasses, routingMassErr, and routingMassCalls serve the #10972
	// H2 A2 routing-mass count: a probe-hot singleton's routing mass for
	// the key-range gate. Like the probe it reports every requested id,
	// zero-filled.
	routingMasses       map[string]int64
	routingMassErr      error
	routingMassCalls    [][]string
	candidates          []fanout.PackageHolderCandidate
	candidateErr        error
	candidateEcosystems [][]string
	candidateQueries    []fanout.PackageHolderQuery
	// repositoryHolders, repositoryErr, and repositoryReads serve and record
	// the #10059 repository-keyed holder read.
	repositoryHolders []string
	repositoryErr     error
	repositoryReads   [][]string
}

func (s *stubFanOut) FindPackageHolderCandidates(_ context.Context, _ string, query fanout.PackageHolderQuery) ([]fanout.PackageHolderCandidate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads = append(s.reads, "candidates")
	s.candidateEcosystems = append(s.candidateEcosystems, append([]string(nil), query.Ecosystems...))
	s.candidateQueries = append(s.candidateQueries, query)
	if s.candidateErr != nil {
		return nil, s.candidateErr
	}
	return append([]fanout.PackageHolderCandidate(nil), s.candidates...), nil
}

func (s *stubFanOut) FindRepositoryFindingHolders(_ context.Context, _ string, repositoryIDs []string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads = append(s.reads, "repository")
	s.repositoryReads = append(s.repositoryReads, append([]string(nil), repositoryIDs...))
	if s.repositoryErr != nil {
		return nil, s.repositoryErr
	}
	return append([]string(nil), s.repositoryHolders...), nil
}

// stubOwed is the recorder the fake writer runs the way the real writer does:
// inside the write, once the pass changed something.
type stubOwed struct{ port *stubFanOut }

func (r stubOwed) RecordFanOutOwed(context.Context, factwrite.Execer) error {
	r.port.mu.Lock()
	defer r.port.mu.Unlock()
	r.port.owedRecorded++
	if r.port.payload != nil {
		r.port.payload[evidence.PayloadKeyFanOutOwed] = true
	}
	return nil
}

func (s *stubFanOut) FindInFlightNonMarkerScopes(_ context.Context, _ string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inFlightCalls++
	s.reads = append(s.reads, "in-flight")
	if s.inFlightErr != nil {
		return nil, s.inFlightErr
	}
	var out []string
	for _, scope := range s.inFlight {
		if !slices.Contains(s.inFlightMarkers, scope) {
			out = append(out, scope)
		}
	}
	return out, nil
}

// FindQueuedHolderScopes serves the #10972 prefilter: it reports, in input
// order, the holders the test marked queued, and records the stampOut the
// handler passed.
func (s *stubFanOut) FindQueuedHolderScopes(_ context.Context, holders, stampOut []string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads = append(s.reads, "prefilter")
	s.queuedCalls = append(s.queuedCalls, append([]string(nil), holders...))
	s.queuedStampOuts = append(s.queuedStampOuts, append([]string(nil), stampOut...))
	if s.queuedErr != nil {
		return nil, s.queuedErr
	}
	var out []string
	for _, id := range holders {
		if s.queued[id] {
			out = append(out, id)
		}
	}
	return out, nil
}

func (s *stubFanOut) OwedRecorder(reducercontract.Intent) scwriter.FanOutOwedRecorder {
	return stubOwed{port: s}
}

func (s *stubFanOut) FindHolderScopes(_ context.Context, ownScopeID string, lookupIDs []string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads = append(s.reads, "rows")
	s.findOwn = append(s.findOwn, ownScopeID)
	s.findCalls = append(s.findCalls, append([]string(nil), lookupIDs...))
	if s.findErr != nil {
		return nil, s.findErr
	}
	return append([]string(nil), s.holders...), nil
}

// EstimateHolderMasses serves the #10643 mass probe. A nil masses map keeps
// the legacy shape (every requested id measures zero, so the chunk stays
// whole); an entry overrides that id's mass, and massErr fails the probe the
// way a timed-out read fails. It always reports every requested id, like the
// production probe's per-id LEFT JOIN.
func (s *stubFanOut) EstimateHolderMasses(_ context.Context, lookupIDs []string) (map[string]int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.massCalls = append(s.massCalls, append([]string(nil), lookupIDs...))
	if s.massErr != nil {
		return nil, s.massErr
	}
	out := make(map[string]int64, len(lookupIDs))
	for _, id := range lookupIDs {
		out[id] = s.masses[id]
	}
	return out, nil
}

// EstimateHolderRoutingMasses serves the #10972 H2 A2 routing-mass count.
// A nil routingMasses map keeps every requested id at zero (under the gate,
// so the singleton reads the shipped statement); an entry overrides that
// id's routing mass, and routingMassErr fails the count the way a timed-out
// read fails.
func (s *stubFanOut) EstimateHolderRoutingMasses(_ context.Context, lookupIDs []string) (map[string]int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.routingMassCalls = append(s.routingMassCalls, append([]string(nil), lookupIDs...))
	if s.routingMassErr != nil {
		return nil, s.routingMassErr
	}
	out := make(map[string]int64, len(lookupIDs))
	for _, id := range lookupIDs {
		out[id] = s.routingMasses[id]
	}
	return out, nil
}

func (s *stubFanOut) ReopenHolderDetailed(_ context.Context, holderScopeID string, origin fanout.FanOutOrigin) (fanout.FanOutReopen, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.reopenErr[holderScopeID]; err != nil {
		return fanout.FanOutReopen{}, err
	}
	s.reopened = append(s.reopened, holderScopeID)
	s.origins = append(s.origins, origin)
	if outcome, ok := s.outcomes[holderScopeID]; ok {
		return fanout.FanOutReopen{Outcome: outcome, PriorFailureClass: s.priorClasses[holderScopeID]}, nil
	}
	return fanout.FanOutReopen{Outcome: fanout.FanOutReopened}, nil
}

func (s *stubFanOut) ClearReplayFlagIfStampSeen(_ context.Context, _ reducercontract.Intent, seen map[string]any, ignoreToken bool) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clearCalls = append(s.clearCalls, seen)
	s.clearIgnoreTokens = append(s.clearIgnoreTokens, ignoreToken)
	if s.clearErr != nil {
		return false, s.clearErr
	}
	return s.clearResult, nil
}

func (s *stubFanOut) UpdateFanOutState(_ context.Context, _ reducercontract.Intent, state fanout.FanOutState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stateCalls = append(s.stateCalls, state)
	for _, call := range s.stateFailures {
		if call == len(s.stateCalls) {
			return errors.New("injected lease loss")
		}
	}
	if s.payload == nil {
		return nil
	}
	if state.ConsumeOrigin && stubStampSeen(s.payload[evidence.PayloadKeyFanOutOrigin], state.ExpectedOrigin, state.ExpectedOriginIgnoresToken) {
		delete(s.payload, evidence.PayloadKeyFanOutOrigin)
	}
	if state.ClearOwed {
		delete(s.payload, evidence.PayloadKeyFanOutOwed)
	}
	if !state.ReplaceRemaining {
		return nil
	}
	if len(state.Remaining) == 0 {
		delete(s.payload, finding.PayloadKeyFanOutRemaining)
		delete(s.payload, finding.PayloadKeyFanOutSBOMRemaining)
		return nil
	}
	list := make([]any, 0, len(state.Remaining))
	for _, id := range state.Remaining {
		list = append(list, id)
	}
	s.payload[finding.PayloadKeyFanOutRemaining] = list
	if len(state.SBOMRemaining) == 0 {
		delete(s.payload, finding.PayloadKeyFanOutSBOMRemaining)
	} else {
		sbomList := make([]any, 0, len(state.SBOMRemaining))
		for _, id := range state.SBOMRemaining {
			sbomList = append(sbomList, id)
		}
		s.payload[finding.PayloadKeyFanOutSBOMRemaining] = sbomList
	}
	return nil
}

// changeWriter returns a fixed write result and records each write it saw.
type changeWriter struct {
	result scwriter.SupplyChainImpactWriteResult
	writes []scwriter.SupplyChainImpactWrite
	// err, when set, fails the write before anything commits.
	err error
}

func (w *changeWriter) WriteSupplyChainImpactFindings(ctx context.Context, write scwriter.SupplyChainImpactWrite) (scwriter.SupplyChainImpactWriteResult, error) {
	w.writes = append(w.writes, write)
	if w.err != nil {
		return scwriter.SupplyChainImpactWriteResult{}, w.err
	}
	// Mirror the production writer: the marker is recorded when the commit
	// changed a CVE or touched an advisory group (#10411).
	if write.Owed != nil && (len(w.result.ChangedCVEIDs) > 0 || len(w.result.TouchedGroupIDs) > 0) {
		if err := write.Owed.RecordFanOutOwed(ctx, nil); err != nil {
			return scwriter.SupplyChainImpactWriteResult{}, err
		}
	}
	out := w.result
	out.FactsWritten = len(write.Findings)
	return out, nil
}

type fanOutTestRunner struct {
	FanOut      fanout.SupplyChainImpactFanOut
	Writer      scwriter.SupplyChainImpactWriter
	Instruments *telemetry.Instruments
	Logger      *slog.Logger
	Tracer      trace.Tracer
	token       int64
}

func (r *fanOutTestRunner) Handle(ctx context.Context, intent reducercontract.Intent) (reducercontract.Result, error) {
	runner := fanout.FanoutRunner{
		FanOut:      r.FanOut,
		Instruments: r.Instruments,
		Logger:      r.Logger,
		Tracer:      r.Tracer,
	}
	cause := fanout.FanOutCauseAdvisory
	r.token++
	early := runner.ReadInFlightAtLoadEnd(ctx, intent, cause)
	write := scwriter.SupplyChainImpactWrite{
		IntentID:     intent.IntentID,
		ScopeID:      intent.ScopeID,
		GenerationID: intent.GenerationID,
		SourceSystem: intent.SourceSystem,
		Cause:        intent.Cause,
		FencingToken: r.token,
		Recovery:     evidence.FanOutOwed(intent) && len(finding.FanOutRemaining(intent)) == 0,
		Owed:         runner.OwedRecorder(intent),
	}
	writeResult, err := r.Writer.WriteSupplyChainImpactFindings(ctx, write)
	if err != nil {
		return reducercontract.Result{}, err
	}
	writeResult.OriginToken = r.token
	fanOutRes, err := runner.FanOutHolders(ctx, intent, writeResult, cause, early)
	if err != nil {
		return reducercontract.Result{}, err
	}
	subSignals := map[string]float64{}
	fanOutRes.MergeSubSignals(subSignals)
	return reducercontract.Result{
		IntentID:   intent.IntentID,
		Domain:     reducercontract.DomainSupplyChainImpact,
		Status:     reducercontract.ResultStatusSucceeded,
		SubSignals: subSignals,
	}, nil
}

func fanOutHandler(port fanout.SupplyChainImpactFanOut, writer scwriter.SupplyChainImpactWriter, inst *telemetry.Instruments) *fanOutTestRunner {
	return &fanOutTestRunner{
		FanOut:      port,
		Writer:      writer,
		Instruments: inst,
	}
}

// fanOutIntent builds a claimed intent. The payload is copied, because a claim
// reads the item's payload as it was at claim time: the stub port plays the
// database, and a write inside the pass must not change what the pass already read.
func fanOutIntent(attempt int, payload map[string]any) reducercontract.Intent {
	if payload != nil {
		snapshot := make(map[string]any, len(payload))
		for key, value := range payload {
			snapshot[key] = value
		}
		payload = snapshot
	}
	return reducercontract.Intent{
		IntentID:     "intent-fanout",
		ScopeID:      "vuln-intel://nvd/cve",
		GenerationID: "generation-fanout",
		SourceSystem: "vulnerability_intelligence",
		Domain:       reducercontract.DomainSupplyChainImpact,
		Cause:        "vulnerability evidence observed",
		AttemptCount: attempt,
		Payload:      payload,
	}
}

func fanOutCount(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	out := map[string]int64{}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_supply_chain_impact_fanout_total" {
				continue
			}
			for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
				outcome, _ := dp.Attributes.Value("outcome")
				out[outcome.AsString()] += dp.Value
			}
		}
	}
	return out
}

// stubStampSeen is the stub's stamp-seen fence: the stored stamp equals seen
// exactly, or without the fencing token when ignoreToken is set (#11757), as
// the store's fanOutStampSeenSQL compares them.
func stubStampSeen(stored any, seen map[string]any, ignoreToken bool) bool {
	stamp, ok := stored.(map[string]any)
	if !ok || seen == nil {
		return false
	}
	if !ignoreToken {
		return reflect.DeepEqual(stamp, seen)
	}
	strip := func(in map[string]any) map[string]any {
		out := make(map[string]any, len(in))
		for key, value := range in {
			if key != fanout.FanOutStampFencingTokenKey {
				out[key] = value
			}
		}
		return out
	}
	return reflect.DeepEqual(strip(stamp), strip(seen))
}
