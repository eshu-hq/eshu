// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package obscoverage

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

// stubCrossScopeTargetLoader is a recording cloudjoin.SiblingTargetLoader
// double: it captures every request and replays one canned snapshot (or error).
type stubCrossScopeTargetLoader struct {
	snapshot cloudjoin.SiblingTargetSnapshot
	err      error
	requests []cloudjoin.SiblingTargetRequest
}

func (s *stubCrossScopeTargetLoader) LoadSiblingTargets(
	_ context.Context,
	request cloudjoin.SiblingTargetRequest,
) (cloudjoin.SiblingTargetSnapshot, error) {
	s.requests = append(s.requests, request)
	if s.err != nil {
		return cloudjoin.SiblingTargetSnapshot{}, s.err
	}
	return s.snapshot, nil
}

const (
	crossScopeCloudWatchScope = "aws:111122223333:us-east-1:cloudwatch"
	crossScopeLambdaScope     = "aws:111122223333:us-east-1:lambda"
	crossScopeAlarmARN        = "arn:aws:cloudwatch:us-east-1:111122223333:alarm:lambda-errors-high"
	crossScopeFunctionName    = "orders-api"
)

// crossScopeAlarmEnvelopes builds the cloudwatch-slice facts: the alarm
// resource plus its cloudwatch_alarm_observes_metric relationship carrying a
// FunctionName dimension. The lambda target intentionally lives in another
// scope, so single-scope classification cannot resolve it.
func crossScopeAlarmEnvelopes() []facts.Envelope {
	return []facts.Envelope{
		awsResourceFact("alarm-res", "aws_cloudwatch_alarm", crossScopeAlarmARN, crossScopeAlarmARN, "lambda-errors-high", false),
		alarmObservesMetricFact("alarm-rel", crossScopeAlarmARN, "AWS/Lambda/Errors", []map[string]any{
			{"name": "FunctionName", "value": crossScopeFunctionName},
		}),
	}
}

// crossScopeLambdaEnvelope builds the sibling-scope lambda target the loader
// replays for the same (account_id, region) as the cloudwatch intent.
func crossScopeLambdaEnvelope(factID string) facts.Envelope {
	return awsResourceFact(
		factID,
		"aws_lambda_function",
		crossScopeFunctionName,
		"arn:aws:lambda:us-east-1:111122223333:function:"+crossScopeFunctionName,
		crossScopeFunctionName,
		false,
	)
}

func crossScopeLambdaUID() string {
	return payloadcore.CloudResourceUID(testCoverageAccount, testCoverageRegion, "aws_lambda_function", crossScopeFunctionName)
}

func crossScopeAlarmUID() string {
	return payloadcore.CloudResourceUID(testCoverageAccount, testCoverageRegion, "aws_cloudwatch_alarm", crossScopeAlarmARN)
}

// TestCorrelationHandlerResolvesSiblingLambdaTarget proves the #12977 fix: an
// aws_cloudwatch_alarm in aws:<acct>:<region>:cloudwatch whose
// cloudwatch_alarm_observes_metric dimensions name a FunctionName resolves
// exact against an aws_lambda_function loaded from the sibling
// aws:<acct>:<region>:lambda scope via CrossScopeTargets.
func TestCorrelationHandlerResolvesSiblingLambdaTarget(t *testing.T) {
	t.Parallel()

	loader := &stubCrossScopeTargetLoader{
		snapshot: cloudjoin.SiblingTargetSnapshot{
			Scopes: []cloudjoin.SiblingTargetScope{{
				ScopeID:            crossScopeLambdaScope,
				ActiveGenerationID: "gen-lambda",
				GenerationActive:   true,
				NodesCommitted:     true,
			}},
			Resources: map[string][]facts.Envelope{
				crossScopeLambdaScope: {crossScopeLambdaEnvelope("lambda-res")},
			},
		},
	}
	writer := &recordingObservabilityCoverageCorrelationWriter{}
	handler := ObservabilityCoverageCorrelationHandler{
		FactLoader:        &stubFactLoader{envelopes: crossScopeAlarmEnvelopes()},
		Writer:            writer,
		CrossScopeTargets: loader,
	}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-cross-scope",
		Domain:       reducercontract.DomainObservabilityCoverageCorrelation,
		ScopeID:      crossScopeCloudWatchScope,
		GenerationID: "gen-cloudwatch",
		SourceSystem: "aws_cloud",
		Cause:        "observability facts observed",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if result.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("result status = %q, want succeeded", result.Status)
	}
	if len(loader.requests) != 1 {
		t.Fatalf("sibling loader calls = %d, want 1", len(loader.requests))
	}
	request := loader.requests[0]
	if request.AccountID != testCoverageAccount || request.Region != testCoverageRegion {
		t.Fatalf("sibling request (account, region) = (%q, %q), want (%q, %q)",
			request.AccountID, request.Region, testCoverageAccount, testCoverageRegion)
	}
	if request.ExcludeScopeID != crossScopeCloudWatchScope {
		t.Fatalf("sibling request ExcludeScopeID = %q, want %q", request.ExcludeScopeID, crossScopeCloudWatchScope)
	}
	if !slices.Contains(request.TargetKeys, crossScopeFunctionName) {
		t.Fatalf("sibling request TargetKeys = %q, want to contain %q", request.TargetKeys, crossScopeFunctionName)
	}

	decision := observabilityCoverageDecisions(writer.write.Decisions)["alarm|"+crossScopeAlarmARN+"|"+crossScopeLambdaUID()]
	assertCoverageOutcome(t, decision, ObservabilityCoverageExact, "covered")
	if decision.ResolutionMode != "bare_id" {
		t.Fatalf("resolution_mode = %q, want bare_id", decision.ResolutionMode)
	}
}

// TestCorrelationHandlerNeverCrossLinksForeignAccountRegion proves the
// handler-side (account_id, region) fence: a sibling fact from another account
// (same region) and a sibling fact from another region (same account) are each
// dropped even when the loader replays them, so no exact or ambiguous coverage
// (and no edge) links across account or region boundaries. Each subtest replays
// ONLY its one foreign fact: under an ||→&& fence mutant the lone survivor
// would resolve exact, so asserting zero exact AND zero ambiguous kills it.
func TestCorrelationHandlerNeverCrossLinksForeignAccountRegion(t *testing.T) {
	t.Parallel()

	t.Run("foreign account same region", func(t *testing.T) {
		t.Parallel()
		foreign := crossScopeLambdaEnvelope("lambda-foreign-account")
		foreign.Payload["account_id"] = "999988887777"
		assertForeignSiblingProducesNoCoverage(t, "intent-cross-scope-foreign-account",
			"aws:999988887777:us-east-1:lambda", foreign)
	})

	t.Run("foreign region same account", func(t *testing.T) {
		t.Parallel()
		foreign := crossScopeLambdaEnvelope("lambda-foreign-region")
		foreign.Payload["region"] = "eu-west-1"
		assertForeignSiblingProducesNoCoverage(t, "intent-cross-scope-foreign-region",
			"aws:111122223333:eu-west-1:lambda", foreign)
	})
}

// assertForeignSiblingProducesNoCoverage runs the correlation handler with a
// stub loader replaying one foreign sibling fact and asserts the alarm keeps
// zero exact and zero ambiguous matches: the fence drops the fact, leaving the
// alarm unresolved with its target absent from this generation.
func assertForeignSiblingProducesNoCoverage(t *testing.T, intentID, foreignScopeID string, foreign facts.Envelope) {
	t.Helper()
	loader := &stubCrossScopeTargetLoader{
		snapshot: cloudjoin.SiblingTargetSnapshot{
			Scopes: []cloudjoin.SiblingTargetScope{{
				ScopeID:            foreignScopeID,
				ActiveGenerationID: "gen-foreign",
				GenerationActive:   true,
				NodesCommitted:     true,
			}},
			Resources: map[string][]facts.Envelope{
				foreignScopeID: {foreign},
			},
		},
	}
	writer := &recordingObservabilityCoverageCorrelationWriter{}
	handler := ObservabilityCoverageCorrelationHandler{
		FactLoader:        &stubFactLoader{envelopes: crossScopeAlarmEnvelopes()},
		Writer:            writer,
		CrossScopeTargets: loader,
	}

	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     intentID,
		Domain:       reducercontract.DomainObservabilityCoverageCorrelation,
		ScopeID:      crossScopeCloudWatchScope,
		GenerationID: "gen-cloudwatch",
	}); err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if len(loader.requests) != 1 {
		t.Fatalf("sibling loader calls = %d, want 1 (keys existed; the fence drops the fact)", len(loader.requests))
	}
	var sawUnresolved bool
	for _, decision := range writer.write.Decisions {
		if decision.ObservabilityObjectRef != crossScopeAlarmARN {
			continue
		}
		switch decision.Outcome {
		case ObservabilityCoverageExact, ObservabilityCoverageAmbiguous:
			t.Fatalf("foreign sibling produced %s coverage: %+v", decision.Outcome, decision)
		case ObservabilityCoverageUnresolved:
			sawUnresolved = true
		}
	}
	if !sawUnresolved {
		t.Fatalf("alarm has no unresolved decision after the fence dropped the foreign fact: %+v", writer.write.Decisions)
	}
}

// TestCorrelationHandlerSiblingAmbiguityStaysProvenanceOnly proves two
// same-(account_id, region) sibling facts sharing one dimension value keep the
// alarm ambiguous with both candidates recorded and no single pick.
func TestCorrelationHandlerSiblingAmbiguityStaysProvenanceOnly(t *testing.T) {
	t.Parallel()

	colliding := awsResourceFact("rds-colliding", "aws_rds_db_instance", crossScopeFunctionName, "arn:rds-colliding", "db-1", false)
	loader := &stubCrossScopeTargetLoader{
		snapshot: cloudjoin.SiblingTargetSnapshot{
			Resources: map[string][]facts.Envelope{
				crossScopeLambdaScope: {crossScopeLambdaEnvelope("lambda-res"), colliding},
			},
		},
	}
	writer := &recordingObservabilityCoverageCorrelationWriter{}
	handler := ObservabilityCoverageCorrelationHandler{
		FactLoader:        &stubFactLoader{envelopes: crossScopeAlarmEnvelopes()},
		Writer:            writer,
		CrossScopeTargets: loader,
	}

	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-cross-scope-ambiguous",
		Domain:       reducercontract.DomainObservabilityCoverageCorrelation,
		ScopeID:      crossScopeCloudWatchScope,
		GenerationID: "gen-cloudwatch",
	}); err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}

	var ambiguous *ObservabilityCoverageCorrelationDecision
	for i := range writer.write.Decisions {
		if writer.write.Decisions[i].ObservabilityObjectRef == crossScopeAlarmARN &&
			writer.write.Decisions[i].Outcome == ObservabilityCoverageAmbiguous {
			ambiguous = &writer.write.Decisions[i]
		}
	}
	if ambiguous == nil {
		t.Fatalf("expected ambiguous decision; decisions=%+v", writer.write.Decisions)
	}
	assertCoverageOutcome(t, *ambiguous, ObservabilityCoverageAmbiguous, "ambiguous")
	if len(ambiguous.CandidateTargetUIDs) != 2 {
		t.Fatalf("candidate_target_uids = %v, want 2 candidates", ambiguous.CandidateTargetUIDs)
	}
	if ambiguous.TargetUID != "" {
		t.Fatalf("ambiguous TargetUID = %q, want empty (no single pick)", ambiguous.TargetUID)
	}
}

// TestCorrelationHandlerNilSiblingLoaderKeepsSingleScopeBehavior proves a nil
// CrossScopeTargets keeps the pre-#12977 behavior: no loader call and no exact
// coverage for a target that lives outside the intent scope.
func TestCorrelationHandlerNilSiblingLoaderKeepsSingleScopeBehavior(t *testing.T) {
	t.Parallel()

	writer := &recordingObservabilityCoverageCorrelationWriter{}
	handler := ObservabilityCoverageCorrelationHandler{
		FactLoader: &stubFactLoader{envelopes: crossScopeAlarmEnvelopes()},
		Writer:     writer,
	}

	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-single-scope",
		Domain:       reducercontract.DomainObservabilityCoverageCorrelation,
		ScopeID:      crossScopeCloudWatchScope,
		GenerationID: "gen-cloudwatch",
	}); err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	for _, decision := range writer.write.Decisions {
		if decision.ObservabilityObjectRef == crossScopeAlarmARN && decision.Outcome == ObservabilityCoverageExact {
			t.Fatalf("nil loader produced exact coverage: %+v", decision)
		}
	}
}

// TestCorrelationHandlerSkipsSiblingLoadOutsideAWS scopes proves
// non-AWS scopes never call the sibling loader even when alarm dimension keys
// exist: cross-scope AWS joins are meaningless there.
func TestCorrelationHandlerSkipsSiblingLoadOutsideAWS(t *testing.T) {
	t.Parallel()

	loader := &stubCrossScopeTargetLoader{}
	handler := ObservabilityCoverageCorrelationHandler{
		FactLoader:        &stubFactLoader{envelopes: crossScopeAlarmEnvelopes()},
		Writer:            &recordingObservabilityCoverageCorrelationWriter{},
		CrossScopeTargets: loader,
	}

	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-obs-scope",
		Domain:       reducercontract.DomainObservabilityCoverageCorrelation,
		ScopeID:      "obs:graf-prod",
		GenerationID: "gen-1",
	}); err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if len(loader.requests) != 0 {
		t.Fatalf("sibling loader calls = %d, want 0 outside AWS scopes", len(loader.requests))
	}
}

// TestCorrelationHandlerSiblingLoaderErrorFails proves a sibling-loader
// storage failure fails the intent (retryable by the queue) instead of
// silently classifying against a partial target set.
func TestCorrelationHandlerSiblingLoaderErrorFails(t *testing.T) {
	t.Parallel()

	sentinelErr := errors.New("postgres unavailable")
	loader := &stubCrossScopeTargetLoader{err: sentinelErr}
	handler := ObservabilityCoverageCorrelationHandler{
		FactLoader:        &stubFactLoader{envelopes: crossScopeAlarmEnvelopes()},
		Writer:            &recordingObservabilityCoverageCorrelationWriter{},
		CrossScopeTargets: loader,
	}

	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-loader-error",
		Domain:       reducercontract.DomainObservabilityCoverageCorrelation,
		ScopeID:      crossScopeCloudWatchScope,
		GenerationID: "gen-cloudwatch",
	})
	if err == nil {
		t.Fatal("Handle() error = nil, want sibling loader failure")
	}
	if !errors.Is(err, sentinelErr) {
		t.Fatalf("Handle() error = %v, want it to wrap the loader failure", err)
	}
}

// TestMaterializationHandlerProjectsCrossScopeAlarmEdge proves the
// materialization handler projects the exact sibling-resolved alarm decision
// into one canonical COVERS edge row (observability alarm uid -> lambda
// target uid, coverage_signal alarm).
func TestMaterializationHandlerProjectsCrossScopeAlarmEdge(t *testing.T) {
	t.Parallel()

	loader := &stubCrossScopeTargetLoader{
		snapshot: cloudjoin.SiblingTargetSnapshot{
			Resources: map[string][]facts.Envelope{
				crossScopeLambdaScope: {crossScopeLambdaEnvelope("lambda-res")},
			},
		},
	}
	edgeWriter := &recordingObservabilityCoverageEdgeWriter{}
	handler := ObservabilityCoverageMaterializationHandler{
		FactLoader:        &stubFactLoader{envelopes: crossScopeAlarmEnvelopes()},
		EdgeWriter:        edgeWriter,
		CrossScopeTargets: loader,
	}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-materialize-cross-scope",
		Domain:       reducercontract.DomainObservabilityCoverageMaterialization,
		ScopeID:      crossScopeCloudWatchScope,
		GenerationID: "gen-cloudwatch",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if result.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("result status = %q, want succeeded", result.Status)
	}
	if len(edgeWriter.writtenRows) != 1 {
		t.Fatalf("written edge rows = %d, want 1: %+v", len(edgeWriter.writtenRows), edgeWriter.writtenRows)
	}
	row := edgeWriter.writtenRows[0]
	if row["coverage_signal"] != "alarm" {
		t.Fatalf("coverage_signal = %v, want alarm", row["coverage_signal"])
	}
	if row["observability_uid"] != crossScopeAlarmUID() {
		t.Fatalf("observability_uid = %v, want %q", row["observability_uid"], crossScopeAlarmUID())
	}
	if row["target_uid"] != crossScopeLambdaUID() {
		t.Fatalf("target_uid = %v, want %q", row["target_uid"], crossScopeLambdaUID())
	}
}

// TestMaterializationHandlerCrossScopeAmbiguityWritesNoEdge proves an
// ambiguous sibling resolution projects no edge: ambiguous coverage stays
// provenance-only.
func TestMaterializationHandlerCrossScopeAmbiguityWritesNoEdge(t *testing.T) {
	t.Parallel()

	colliding := awsResourceFact("rds-colliding", "aws_rds_db_instance", crossScopeFunctionName, "arn:rds-colliding", "db-1", false)
	loader := &stubCrossScopeTargetLoader{
		snapshot: cloudjoin.SiblingTargetSnapshot{
			Resources: map[string][]facts.Envelope{
				crossScopeLambdaScope: {crossScopeLambdaEnvelope("lambda-res"), colliding},
			},
		},
	}
	edgeWriter := &recordingObservabilityCoverageEdgeWriter{}
	handler := ObservabilityCoverageMaterializationHandler{
		FactLoader:        &stubFactLoader{envelopes: crossScopeAlarmEnvelopes()},
		EdgeWriter:        edgeWriter,
		CrossScopeTargets: loader,
	}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-materialize-ambiguous",
		Domain:       reducercontract.DomainObservabilityCoverageMaterialization,
		ScopeID:      crossScopeCloudWatchScope,
		GenerationID: "gen-cloudwatch",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if result.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("result status = %q, want succeeded", result.Status)
	}
	if len(edgeWriter.writtenRows) != 0 {
		t.Fatalf("written edge rows = %d, want 0 for ambiguous coverage", len(edgeWriter.writtenRows))
	}
}

// TestCorrelationHandlerIgnoresSiblingObservabilityObjects proves siblings are
// ingested strictly as target-only candidates: a log group and an X-Ray group
// replayed from sibling scopes never become observability objects in the
// cloudwatch scope (no log_group / trace_sampling decisions at all), while the
// sibling lambda target still resolves exact.
func TestCorrelationHandlerIgnoresSiblingObservabilityObjects(t *testing.T) {
	t.Parallel()

	logGroup := awsResourceFact(
		"sibling-log-group",
		"aws_cloudwatch_logs_log_group",
		"/aws/lambda/orders-api",
		"arn:aws:logs:us-east-1:111122223333:log-group:/aws/lambda/orders-api",
		"/aws/lambda/orders-api",
		false,
	)
	xrayGroup := awsResourceFact(
		"sibling-xray-group",
		"aws_xray_group",
		"orders-tracing",
		"arn:aws:xray:us-east-1:111122223333:group/orders-tracing/abc123",
		"orders-tracing",
		false,
	)
	loader := &stubCrossScopeTargetLoader{
		snapshot: cloudjoin.SiblingTargetSnapshot{
			Resources: map[string][]facts.Envelope{
				crossScopeLambdaScope: {crossScopeLambdaEnvelope("lambda-res"), logGroup, xrayGroup},
			},
		},
	}
	writer := &recordingObservabilityCoverageCorrelationWriter{}
	handler := ObservabilityCoverageCorrelationHandler{
		FactLoader:        &stubFactLoader{envelopes: crossScopeAlarmEnvelopes()},
		Writer:            writer,
		CrossScopeTargets: loader,
	}

	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-sibling-obs-objects",
		Domain:       reducercontract.DomainObservabilityCoverageCorrelation,
		ScopeID:      crossScopeCloudWatchScope,
		GenerationID: "gen-cloudwatch",
	}); err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	for _, decision := range writer.write.Decisions {
		if decision.CoverageSignal == "log_group" || decision.CoverageSignal == "trace_sampling" {
			t.Fatalf("sibling observability object leaked into cloudwatch decisions: %+v", decision)
		}
	}
	decision := observabilityCoverageDecisions(writer.write.Decisions)["alarm|"+crossScopeAlarmARN+"|"+crossScopeLambdaUID()]
	assertCoverageOutcome(t, decision, ObservabilityCoverageExact, "covered")
}

// TestCorrelationHandlerEmitsNoGapForUncoveredSiblingTarget proves sibling
// targets are flagged so the gap pass skips them: the stub replays one extra
// sibling lambda no alarm dimension references alongside the exactly-covered
// one, and the cloudwatch scope must emit zero gap findings for it.
func TestCorrelationHandlerEmitsNoGapForUncoveredSiblingTarget(t *testing.T) {
	t.Parallel()

	unreferenced := awsResourceFact(
		"lambda-unreferenced",
		"aws_lambda_function",
		"unreferenced-fn",
		"arn:aws:lambda:us-east-1:111122223333:function:unreferenced-fn",
		"unreferenced-fn",
		false,
	)
	loader := &stubCrossScopeTargetLoader{
		snapshot: cloudjoin.SiblingTargetSnapshot{
			Resources: map[string][]facts.Envelope{
				crossScopeLambdaScope: {crossScopeLambdaEnvelope("lambda-res"), unreferenced},
			},
		},
	}
	writer := &recordingObservabilityCoverageCorrelationWriter{}
	handler := ObservabilityCoverageCorrelationHandler{
		FactLoader:        &stubFactLoader{envelopes: crossScopeAlarmEnvelopes()},
		Writer:            writer,
		CrossScopeTargets: loader,
	}

	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-sibling-no-gap",
		Domain:       reducercontract.DomainObservabilityCoverageCorrelation,
		ScopeID:      crossScopeCloudWatchScope,
		GenerationID: "gen-cloudwatch",
	}); err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	decision := observabilityCoverageDecisions(writer.write.Decisions)["alarm|"+crossScopeAlarmARN+"|"+crossScopeLambdaUID()]
	assertCoverageOutcome(t, decision, ObservabilityCoverageExact, "covered")
	for _, d := range writer.write.Decisions {
		if d.CoverageStatus == "gap" {
			t.Fatalf("sibling target produced a gap finding in the cloudwatch scope: %+v", d)
		}
	}
}

// TestCorrelationHandlerDropsUndecodableSiblingEnvelope proves an undecodable
// sibling envelope is dropped at the fence rather than quarantined under the
// cloudwatch scope: its own scope already quarantines it, and undecodable
// bytes must never bypass the (account_id, region) fence into a foreign
// scope's input_invalid signal.
func TestCorrelationHandlerDropsUndecodableSiblingEnvelope(t *testing.T) {
	t.Parallel()

	broken := facts.Envelope{
		FactID:   "sibling-broken",
		FactKind: cloud.AWSResourceFactKind,
		Payload: map[string]any{
			"account_id": testCoverageAccount,
			"region":     testCoverageRegion,
		},
	}
	loader := &stubCrossScopeTargetLoader{
		snapshot: cloudjoin.SiblingTargetSnapshot{
			Resources: map[string][]facts.Envelope{
				crossScopeLambdaScope: {crossScopeLambdaEnvelope("lambda-res"), broken},
			},
		},
	}
	writer := &recordingObservabilityCoverageCorrelationWriter{}
	handler := ObservabilityCoverageCorrelationHandler{
		FactLoader:        &stubFactLoader{envelopes: crossScopeAlarmEnvelopes()},
		Writer:            writer,
		CrossScopeTargets: loader,
	}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-sibling-broken",
		Domain:       reducercontract.DomainObservabilityCoverageCorrelation,
		ScopeID:      crossScopeCloudWatchScope,
		GenerationID: "gen-cloudwatch",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if len(result.SubSignals) != 0 {
		t.Fatalf("SubSignals = %v, want none (undecodable sibling dropped, not quarantined)", result.SubSignals)
	}
	decision := observabilityCoverageDecisions(writer.write.Decisions)["alarm|"+crossScopeAlarmARN+"|"+crossScopeLambdaUID()]
	assertCoverageOutcome(t, decision, ObservabilityCoverageExact, "covered")
}

// TestCollectAlarmDimensionKeysSkipsNonAlarmAndMalformedRelationships proves
// key collection only reads cloudwatch_alarm_observes_metric relationships: a
// decodable non-alarm relationship carrying alarm-shaped dimension attributes
// contributes no keys (under an ||→&& mutant it would leak its dimensions
// into the sibling load), and a malformed relationship stays silent because
// the classifier quarantines it downstream.
func TestCollectAlarmDimensionKeysSkipsNonAlarmAndMalformedRelationships(t *testing.T) {
	t.Parallel()

	dims := []map[string]any{{"name": "FunctionName", "value": crossScopeFunctionName}}
	nonAlarm := alarmObservesMetricFact("rel-non-alarm", crossScopeAlarmARN, "AWS/Lambda/Errors", dims)
	nonAlarm.Payload["relationship_type"] = "xray_sampling_rule_matches_service"
	if keys := collectAlarmDimensionKeys([]facts.Envelope{nonAlarm}); len(keys) != 0 {
		t.Fatalf("collectAlarmDimensionKeys(non-alarm) = %q, want none", keys)
	}

	malformed := facts.Envelope{
		FactID:   "rel-malformed",
		FactKind: cloud.AWSRelationshipFactKind,
		Payload: map[string]any{
			"account_id": testCoverageAccount,
			"region":     testCoverageRegion,
		},
	}
	if keys := collectAlarmDimensionKeys([]facts.Envelope{malformed}); len(keys) != 0 {
		t.Fatalf("collectAlarmDimensionKeys(malformed) = %q, want none", keys)
	}

	control := alarmObservesMetricFact("rel-alarm", crossScopeAlarmARN, "AWS/Lambda/Errors", dims)
	if keys := collectAlarmDimensionKeys([]facts.Envelope{control}); !slices.Equal(keys, []string{crossScopeFunctionName}) {
		t.Fatalf("collectAlarmDimensionKeys(alarm) = %q, want [%q]", keys, crossScopeFunctionName)
	}
}

// TestCorrelationHandlerResolvesProductionShapeLambdaViaCorrelationAnchor
// proves the sibling join resolves the production Lambda fact shape: the
// scanner reports ResourceID as the full function ARN with the bare function
// name published as a correlation anchor, so the FunctionName dimension
// resolves exact with resolution_mode correlation_anchor rather than bare_id.
func TestCorrelationHandlerResolvesProductionShapeLambdaViaCorrelationAnchor(t *testing.T) {
	t.Parallel()

	functionARN := "arn:aws:lambda:us-east-1:111122223333:function:" + crossScopeFunctionName
	prod := awsResourceFact("lambda-prod-shape", "aws_lambda_function", functionARN, functionARN, crossScopeFunctionName, false)
	prod.Payload["correlation_anchors"] = []string{crossScopeFunctionName}
	loader := &stubCrossScopeTargetLoader{
		snapshot: cloudjoin.SiblingTargetSnapshot{
			Resources: map[string][]facts.Envelope{
				crossScopeLambdaScope: {prod},
			},
		},
	}
	writer := &recordingObservabilityCoverageCorrelationWriter{}
	handler := ObservabilityCoverageCorrelationHandler{
		FactLoader:        &stubFactLoader{envelopes: crossScopeAlarmEnvelopes()},
		Writer:            writer,
		CrossScopeTargets: loader,
	}

	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-prod-shape-anchor",
		Domain:       reducercontract.DomainObservabilityCoverageCorrelation,
		ScopeID:      crossScopeCloudWatchScope,
		GenerationID: "gen-cloudwatch",
	}); err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	wantUID := payloadcore.CloudResourceUID(testCoverageAccount, testCoverageRegion, "aws_lambda_function", functionARN)
	decision := observabilityCoverageDecisions(writer.write.Decisions)["alarm|"+crossScopeAlarmARN+"|"+wantUID]
	assertCoverageOutcome(t, decision, ObservabilityCoverageExact, "covered")
	if decision.ResolutionMode != "correlation_anchor" {
		t.Fatalf("resolution_mode = %q, want correlation_anchor", decision.ResolutionMode)
	}
}
