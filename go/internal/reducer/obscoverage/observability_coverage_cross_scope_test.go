// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package obscoverage

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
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
// handler-side (account_id, region) fence: sibling facts from another account
// or region are dropped even when the loader replays them, so no exact
// coverage (and no edge) links across account or region boundaries.
func TestCorrelationHandlerNeverCrossLinksForeignAccountRegion(t *testing.T) {
	t.Parallel()

	foreignAccount := crossScopeLambdaEnvelope("lambda-foreign-account")
	foreignAccount.Payload["account_id"] = "999988887777"
	foreignRegion := crossScopeLambdaEnvelope("lambda-foreign-region")
	foreignRegion.Payload["region"] = "eu-west-1"
	loader := &stubCrossScopeTargetLoader{
		snapshot: cloudjoin.SiblingTargetSnapshot{
			Scopes: []cloudjoin.SiblingTargetScope{{
				ScopeID:            "aws:999988887777:us-east-1:lambda",
				ActiveGenerationID: "gen-foreign",
				GenerationActive:   true,
				NodesCommitted:     true,
			}},
			Resources: map[string][]facts.Envelope{
				"aws:999988887777:us-east-1:lambda": {foreignAccount, foreignRegion},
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
		IntentID:     "intent-cross-scope-foreign",
		Domain:       reducercontract.DomainObservabilityCoverageCorrelation,
		ScopeID:      crossScopeCloudWatchScope,
		GenerationID: "gen-cloudwatch",
	}); err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if len(loader.requests) != 1 {
		t.Fatalf("sibling loader calls = %d, want 1 (keys existed; the fence drops the facts)", len(loader.requests))
	}
	for _, decision := range writer.write.Decisions {
		if decision.ObservabilityObjectRef == crossScopeAlarmARN && decision.Outcome == ObservabilityCoverageExact {
			t.Fatalf("foreign sibling produced exact coverage: %+v", decision)
		}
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

	loader := &stubCrossScopeTargetLoader{err: errors.New("postgres unavailable")}
	handler := ObservabilityCoverageCorrelationHandler{
		FactLoader:        &stubFactLoader{envelopes: crossScopeAlarmEnvelopes()},
		Writer:            &recordingObservabilityCoverageCorrelationWriter{},
		CrossScopeTargets: loader,
	}

	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-loader-error",
		Domain:       reducercontract.DomainObservabilityCoverageCorrelation,
		ScopeID:      crossScopeCloudWatchScope,
		GenerationID: "gen-cloudwatch",
	}); err == nil {
		t.Fatal("Handle() error = nil, want sibling loader failure")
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
