// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securityalert

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/crossscope"
	supplyreadmodel "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/readmodel"
)

// earlyDeferCountingLoader counts every evidence load the handler can make,
// so the #13034 early-defer proof can show a re-wake performs zero loads.
type earlyDeferCountingLoader struct {
	scopeFacts    []facts.Envelope
	activeFacts   []facts.Envelope
	triggerLoads  int
	activeLoads   int
	repoLoads     int
	manifestLoads int
}

func (l *earlyDeferCountingLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	l.triggerLoads++
	return append([]facts.Envelope(nil), l.scopeFacts...), nil
}

func (l *earlyDeferCountingLoader) ListFactsByKind(context.Context, string, string, []string) ([]facts.Envelope, error) {
	l.triggerLoads++
	return append([]facts.Envelope(nil), l.scopeFacts...), nil
}

func (l *earlyDeferCountingLoader) ListActiveSecurityAlertReconciliationFacts(
	context.Context,
	SecurityAlertReconciliationFactFilter,
) ([]facts.Envelope, error) {
	l.activeLoads++
	return append([]facts.Envelope(nil), l.activeFacts...), nil
}

func (l *earlyDeferCountingLoader) ListActiveRepositoryFacts(context.Context) ([]facts.Envelope, error) {
	l.repoLoads++
	return nil, nil
}

func (l *earlyDeferCountingLoader) ListActivePackageManifestDependencyFacts(
	context.Context,
	[]string,
	[]string,
) ([]facts.Envelope, error) {
	l.manifestLoads++
	return nil, nil
}

type earlyDeferCountingProjector struct {
	calls    int
	requests []supplyreadmodel.ScanningAlertsRequest
}

func (p *earlyDeferCountingProjector) ProjectScanningAlerts(
	_ context.Context,
	req supplyreadmodel.ScanningAlertsRequest,
) (supplyreadmodel.Result, error) {
	p.calls++
	p.requests = append(p.requests, req)
	return supplyreadmodel.Result{}, nil
}

func (p *earlyDeferCountingProjector) PurgeRetiredScopeScanningAlerts(
	_ context.Context,
	_, _ string,
) (supplyreadmodel.Result, error) {
	p.calls++
	return supplyreadmodel.Result{}, nil
}

func earlyDeferHandler(loader *earlyDeferCountingLoader, projector *earlyDeferCountingProjector, writer *recordingSecurityAlertReconciliationWriter, state ImpactProducerState, now time.Time) SecurityAlertReconciliationHandler {
	return SecurityAlertReconciliationHandler{
		FactLoader:                  loader,
		Writer:                      writer,
		ExtractManifestConsumptions: func([]ProviderSecurityAlert, []facts.Envelope) []SecurityAlertConsumption { return nil },
		ImpactProducerReadiness:     &stubOrgImpactReadiness{state: state},
		Now:                         func() time.Time { return now },
		ScanningAlertProjector:      projector,
	}
}

func earlyDeferLoader() *earlyDeferCountingLoader {
	const (
		scopeID = "security-alert:github-org:example-org"
		genID   = "gen-early-defer"
	)
	return &earlyDeferCountingLoader{
		scopeFacts: []facts.Envelope{
			makeOrgAlertEnvelope("alert-waiting", scopeID, genID, "security-alert:github:example-org/svc", "example-org/svc", "npm://registry.npmjs.org/waiting-lib", "waiting-lib", "CVE-2026-9001", "open", 1),
		},
		activeFacts: []facts.Envelope{
			makeOrgConsumptionEnvelope("cons-waiting", "repository:r_waiting", "example-org/svc", "npm://registry.npmjs.org/waiting-lib"),
		},
	}
}

func earlyDeferIntent(failure *reducercontract.FailureRecord, attempts int) reducercontract.Intent {
	return reducercontract.Intent{
		IntentID:     "intent-early-defer",
		ScopeID:      "security-alert:github-org:example-org",
		GenerationID: "gen-early-defer",
		SourceSystem: "security_alert",
		Domain:       reducercontract.DomainSecurityAlertReconciliation,
		Cause:        "provider security alert evidence observed",
		AttemptCount: attempts,
		Failure:      failure,
	}
}

// TestHandleEarlyDefersImpactNotReadyRewakeWithoutLoadingEvidence pins
// Design 2a (#13034): an impact_not_ready re-wake whose producer is still in
// flight inside the shared wait bound defers before any trigger, active,
// supports, repository, manifest, or scanning-projection load.
func TestHandleEarlyDefersImpactNotReadyRewakeWithoutLoadingEvidence(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	loader := earlyDeferLoader()
	projector := &earlyDeferCountingProjector{}
	writer := &recordingSecurityAlertReconciliationWriter{}
	handler := earlyDeferHandler(loader, projector, writer, ImpactProducerState{
		Pending:                  1,
		Total:                    1,
		NewestInFlightWorkableAt: now.Add(-5 * time.Minute),
	}, now)
	intent := earlyDeferIntent(&reducercontract.FailureRecord{FailureClass: ImpactNotReadyFailureClass}, 1)

	_, err := handler.Handle(context.Background(), intent)
	var inFlight impactInFlightError
	if !errors.As(err, &inFlight) {
		t.Fatalf("Handle() error = %v, want impactInFlightError deferral", err)
	}
	if got := inFlight.FailureClass(); got != ImpactNotReadyFailureClass {
		t.Fatalf("FailureClass() = %q, want %q", got, ImpactNotReadyFailureClass)
	}
	if loader.triggerLoads != 0 || loader.activeLoads != 0 || loader.repoLoads != 0 || loader.manifestLoads != 0 {
		t.Fatalf("evidence loads trigger=%d active=%d repo=%d manifest=%d, want all zero on early defer",
			loader.triggerLoads, loader.activeLoads, loader.repoLoads, loader.manifestLoads)
	}
	if projector.calls != 0 {
		t.Fatalf("scanning projector calls = %d, want 0 on early defer", projector.calls)
	}
	if writer.calls != 0 {
		t.Fatalf("writer calls = %d, want 0 on early defer", writer.calls)
	}
}

// TestHandleFirstAttemptRunsFullPassAndProjectsScanningAlerts pins the
// fall-through half of Design 2a: a first attempt (no failure record) runs
// the full pass, loads evidence, and projects scanning alerts before the
// in-flight deferral is decided.
func TestHandleFirstAttemptRunsFullPassAndProjectsScanningAlerts(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	loader := earlyDeferLoader()
	projector := &earlyDeferCountingProjector{}
	writer := &recordingSecurityAlertReconciliationWriter{}
	handler := earlyDeferHandler(loader, projector, writer, ImpactProducerState{
		Pending:                  1,
		Total:                    1,
		NewestInFlightWorkableAt: now.Add(-5 * time.Minute),
	}, now)

	_, err := handler.Handle(context.Background(), earlyDeferIntent(nil, 1))
	var inFlight impactInFlightError
	if !errors.As(err, &inFlight) {
		t.Fatalf("Handle() error = %v, want impactInFlightError deferral after the full pass", err)
	}
	if loader.triggerLoads == 0 || loader.activeLoads == 0 {
		t.Fatalf("evidence loads trigger=%d active=%d, want the full pass to load on a first attempt", loader.triggerLoads, loader.activeLoads)
	}
	if projector.calls != 1 {
		t.Fatalf("scanning projector calls = %d, want 1 on the first pass", projector.calls)
	}
}

// TestHandleSettledProbeRunsFullPass pins that a settled producer falls
// through to the full pass even on an impact_not_ready re-wake, writing its
// genuine no-match (producer_settled) instead of deferring.
func TestHandleSettledProbeRunsFullPass(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	loader := earlyDeferLoader()
	projector := &earlyDeferCountingProjector{}
	writer := &recordingSecurityAlertReconciliationWriter{}
	handler := earlyDeferHandler(loader, projector, writer, ImpactProducerState{
		Succeeded: 1,
		Total:     1,
	}, now)
	intent := earlyDeferIntent(&reducercontract.FailureRecord{FailureClass: ImpactNotReadyFailureClass}, 1)

	if _, err := handler.Handle(context.Background(), intent); err != nil {
		t.Fatalf("Handle() error = %v, want settled write", err)
	}
	if loader.triggerLoads == 0 || loader.activeLoads == 0 {
		t.Fatalf("evidence loads trigger=%d active=%d, want the full pass on a settled probe", loader.triggerLoads, loader.activeLoads)
	}
	if projector.calls != 1 {
		t.Fatalf("scanning projector calls = %d, want 1", projector.calls)
	}
	if writer.calls != 1 {
		t.Fatalf("writer calls = %d, want 1 settled write", writer.calls)
	}
}

// TestHandleBoundExceededProbeRunsFullPass pins that a re-wake past the
// shared wait bound falls through to the full pass and gives up with
// gave_up_bound_exceeded instead of deferring early.
func TestHandleBoundExceededProbeRunsFullPass(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	loader := earlyDeferLoader()
	projector := &earlyDeferCountingProjector{}
	writer := &recordingSecurityAlertReconciliationWriter{}
	handler := earlyDeferHandler(loader, projector, writer, ImpactProducerState{
		Pending:                  1,
		Total:                    1,
		NewestInFlightWorkableAt: now.Add(-crossscope.ProducerReadinessMaxWait - time.Minute),
	}, now)
	intent := earlyDeferIntent(&reducercontract.FailureRecord{FailureClass: ImpactNotReadyFailureClass}, pendingImpactSecurityAlertReconciliationMaxAttempts)

	if _, err := handler.Handle(context.Background(), intent); err != nil {
		t.Fatalf("Handle() error = %v, want bound-exceeded give-up write", err)
	}
	if loader.triggerLoads == 0 || loader.activeLoads == 0 {
		t.Fatalf("evidence loads trigger=%d active=%d, want the full pass when the bound is exceeded", loader.triggerLoads, loader.activeLoads)
	}
	if projector.calls != 1 {
		t.Fatalf("scanning projector calls = %d, want 1", projector.calls)
	}
	if writer.calls != 1 || writer.write.ImpactWaitOutcome != ImpactWaitGaveUpBoundExceeded {
		t.Fatalf("writer calls=%d outcome=%q, want 1 write with %q", writer.calls, writer.write.ImpactWaitOutcome, ImpactWaitGaveUpBoundExceeded)
	}
}

// TestHandleNonImpactNotReadyFailureRunsFullPass pins that a re-wake carrying
// a failure class other than ImpactNotReadyFailureClass falls through to the
// full pass and scanning projection (removing the class check must fail here).
func TestHandleNonImpactNotReadyFailureRunsFullPass(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	loader := earlyDeferLoader()
	projector := &earlyDeferCountingProjector{}
	writer := &recordingSecurityAlertReconciliationWriter{}
	handler := earlyDeferHandler(loader, projector, writer, ImpactProducerState{
		Pending:                  1,
		Total:                    1,
		NewestInFlightWorkableAt: now.Add(-5 * time.Minute),
	}, now)
	intent := earlyDeferIntent(&reducercontract.FailureRecord{FailureClass: "fact_load_transient"}, 2)

	_, err := handler.Handle(context.Background(), intent)
	var inFlight impactInFlightError
	if !errors.As(err, &inFlight) {
		t.Fatalf("Handle() error = %v, want impactInFlightError after full pass", err)
	}
	if loader.triggerLoads == 0 || loader.activeLoads == 0 {
		t.Fatalf("evidence loads trigger=%d active=%d, want full pass on non-impact_not_ready failure", loader.triggerLoads, loader.activeLoads)
	}
	if projector.calls != 1 {
		t.Fatalf("scanning projector calls = %d, want 1 on non-impact_not_ready failure", projector.calls)
	}
}

// TestHandleEarlyDefersWhenInFlightAnchorIsZero pins that an unknown (zero)
// NewestInFlightWorkableAt does not treat the wait bound as expired, so an
// impact_not_ready re-wake still defers early with zero evidence loads.
func TestHandleEarlyDefersWhenInFlightAnchorIsZero(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	loader := earlyDeferLoader()
	projector := &earlyDeferCountingProjector{}
	writer := &recordingSecurityAlertReconciliationWriter{}
	handler := earlyDeferHandler(loader, projector, writer, ImpactProducerState{
		Pending: 1,
		Total:   1,
	}, now)
	intent := earlyDeferIntent(&reducercontract.FailureRecord{FailureClass: ImpactNotReadyFailureClass}, 1)

	_, err := handler.Handle(context.Background(), intent)
	var inFlight impactInFlightError
	if !errors.As(err, &inFlight) {
		t.Fatalf("Handle() error = %v, want impactInFlightError", err)
	}
	if loader.triggerLoads != 0 || loader.activeLoads != 0 || loader.repoLoads != 0 || loader.manifestLoads != 0 {
		t.Fatalf("evidence loads trigger=%d active=%d repo=%d manifest=%d, want all 0 on zero-anchor early defer",
			loader.triggerLoads, loader.activeLoads, loader.repoLoads, loader.manifestLoads)
	}
}

// TestHandleExactWaitBoundBoundaryRunsFullPass pins the >= boundary on
// ProducerReadinessMaxWait: when elapsed == ProducerReadinessMaxWait exactly,
// the bound is exceeded and Handle falls through to the full pass.
func TestHandleExactWaitBoundBoundaryRunsFullPass(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	loader := earlyDeferLoader()
	projector := &earlyDeferCountingProjector{}
	writer := &recordingSecurityAlertReconciliationWriter{}
	handler := earlyDeferHandler(loader, projector, writer, ImpactProducerState{
		Pending:                  1,
		Total:                    1,
		NewestInFlightWorkableAt: now.Add(-crossscope.ProducerReadinessMaxWait),
	}, now)
	intent := earlyDeferIntent(&reducercontract.FailureRecord{FailureClass: ImpactNotReadyFailureClass}, pendingImpactSecurityAlertReconciliationMaxAttempts)

	if _, err := handler.Handle(context.Background(), intent); err != nil {
		t.Fatalf("Handle() error = %v, want exact-boundary give-up write", err)
	}
	if loader.triggerLoads == 0 || loader.activeLoads == 0 {
		t.Fatalf("evidence loads trigger=%d active=%d, want full pass at exact wait bound", loader.triggerLoads, loader.activeLoads)
	}
	if writer.calls != 1 || writer.write.ImpactWaitOutcome != ImpactWaitGaveUpBoundExceeded {
		t.Fatalf("writer calls=%d outcome=%q, want 1 write with %q", writer.calls, writer.write.ImpactWaitOutcome, ImpactWaitGaveUpBoundExceeded)
	}
}

func TestImpactProducerWaitBoundNotExceededWhenZeroInFlight(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	settled := ImpactProducerState{
		Total:                    1,
		NewestInFlightWorkableAt: now.Add(-2 * crossscope.ProducerReadinessMaxWait),
	}
	if impactProducerWaitBoundExceeded(settled, now) {
		t.Fatal("impactProducerWaitBoundExceeded() = true for zero in-flight work, want false")
	}
}

// TestHandleFirstPassProjectsWholeGenerationThenEarlyDefersRewake pins the
// combined #13034/#12785 contract: the first attempt runs scanning-alert
// projection with WholeGeneration=true before deferring on in-flight impact,
// and the subsequent impact_not_ready re-wake takes the early defer with zero
// additional scanning-projection or evidence loads.
func TestHandleFirstPassProjectsWholeGenerationThenEarlyDefersRewake(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	loader := earlyDeferLoader()
	projector := &earlyDeferCountingProjector{}
	writer := &recordingSecurityAlertReconciliationWriter{}
	handler := earlyDeferHandler(loader, projector, writer, ImpactProducerState{
		Pending:                  1,
		Total:                    1,
		NewestInFlightWorkableAt: now.Add(-5 * time.Minute),
	}, now)

	_, err := handler.Handle(context.Background(), earlyDeferIntent(nil, 1))
	var firstErr impactInFlightError
	if !errors.As(err, &firstErr) {
		t.Fatalf("first Handle() error = %v, want impactInFlightError", err)
	}
	if projector.calls != 1 || len(projector.requests) != 1 || !projector.requests[0].WholeGeneration {
		t.Fatalf("first pass projector calls=%d requests=%+v, want 1 call with WholeGeneration=true",
			projector.calls, projector.requests)
	}
	triggerAfterFirst := loader.triggerLoads
	activeAfterFirst := loader.activeLoads
	repoAfterFirst := loader.repoLoads
	manifestAfterFirst := loader.manifestLoads

	_, err = handler.Handle(context.Background(), earlyDeferIntent(&reducercontract.FailureRecord{
		FailureClass: ImpactNotReadyFailureClass,
	}, 2))
	var rewakeErr impactInFlightError
	if !errors.As(err, &rewakeErr) {
		t.Fatalf("rewake Handle() error = %v, want impactInFlightError", err)
	}
	if projector.calls != 1 {
		t.Fatalf("projector calls after rewake = %d, want 1 (0 new calls on early defer)", projector.calls)
	}
	if loader.triggerLoads != triggerAfterFirst || loader.activeLoads != activeAfterFirst ||
		loader.repoLoads != repoAfterFirst || loader.manifestLoads != manifestAfterFirst {
		t.Fatalf("rewake loads trigger=%d/%d active=%d/%d repo=%d/%d manifest=%d/%d, want zero new loads",
			loader.triggerLoads, triggerAfterFirst, loader.activeLoads, activeAfterFirst,
			loader.repoLoads, repoAfterFirst, loader.manifestLoads, manifestAfterFirst)
	}
}
