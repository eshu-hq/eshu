// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"maps"
	"slices"
	"testing"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

func serviceAttemptEnvelope(factID, service, outcome string) facts.Envelope {
	return facts.Envelope{
		FactID:        factID,
		FactKind:      cloud.AWSServiceAttemptFactKind,
		SchemaVersion: cloud.AWSServiceAttemptSchemaVersion,
		ScopeID:       warningScopeID,
		GenerationID:  warningGenID,
		Payload: map[string]any{
			"account_id":   "123456789012",
			"region":       "us-east-1",
			"service_kind": service,
			"outcome":      outcome,
		},
	}
}

func spanStringSliceAttr(spans []sdktrace.ReadOnlySpan, key string) []string {
	for _, sp := range spans {
		for _, attr := range sp.Attributes() {
			if string(attr.Key) == key {
				return attr.Value.AsStringSlice()
			}
		}
	}
	return nil
}

// TestServiceAttemptGuardDutyZeroDetectorsRetracts is the acceptance test for
// eshu-hq/eshu#12522: gen-1 materializes an ACTIVE GuardDuty finding, and gen-2
// emits only a succeeded aws_service_attempt for guardduty (no findings, no
// detector resource, no warning). GuardDuty must retract with active=0 and
// Complete=true in the finding store across dedicated, regional, and
// multi-service scopes while keeping #12543 prune parity.
func TestServiceAttemptGuardDutyZeroDetectorsRetracts(t *testing.T) {
	records := captureRetractionRecords(t)

	for _, tt := range []struct {
		name             string
		scopeID          string
		wantPruneSources []string
	}{
		{"dedicated guardduty slice", warningScopeID + ":guardduty", []string{"guardduty"}},
		{"unsliced regional scope", warningScopeID, nil},
		{"multi-service security slice", warningScopeID + ":security", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			recorder := tracetest.NewSpanRecorder()
			tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
			t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

			gen1 := scopedEnvelopes(tt.scopeID, []facts.Envelope{warningFindingEnvelope("gd-1", "guardduty")})
			gen1[0].GenerationID = "gen-1"
			handler, run := newWarningHandler(gen1, nil)
			intent1 := warningIntent(tt.scopeID)
			intent1.GenerationID = "gen-1"
			if _, err := handler.Handle(context.Background(), intent1); err != nil {
				t.Fatalf("gen-1 Handle() error = %v", err)
			}
			if len(run.writer.writes) != 1 || len(run.writer.writes[0]) != 1 {
				t.Fatalf("gen-1 wrote %+v, want 1 ACTIVE guardduty finding", run.writer.writes)
			}
			records()

			gen2 := scopedEnvelopes(tt.scopeID, []facts.Envelope{
				serviceAttemptEnvelope("att-gd-ok", "guardduty", awsv1.AttemptOutcomeSucceeded),
			})
			handler2, run2 := newWarningHandler(gen2, []string{"guardduty"})
			handler2.Tracer = tp.Tracer("test")
			if _, err := handler2.Handle(context.Background(), warningIntent(tt.scopeID)); err != nil {
				t.Fatalf("gen-2 Handle() error = %v", err)
			}

			retracted, active := run2.retractedSources()
			if !slices.Equal(retracted, []string{"guardduty"}) || active["guardduty"] != 0 {
				t.Fatalf("retracted=%v active=%v, want [guardduty] with active=0", retracted, active)
			}
			if len(run2.findings.writes) != 1 || !run2.findings.writes[0].Complete || len(run2.findings.writes[0].Rows) != 0 {
				t.Fatalf("finding store writes = %+v, want one Complete empty write", run2.findings.writes)
			}
			gotPrune := run2.findings.writes[0].PruneSourceServices
			if (gotPrune == nil) != (tt.wantPruneSources == nil) || !slices.Equal(gotPrune, tt.wantPruneSources) {
				t.Fatalf("PruneSourceServices = %#v, want %#v", gotPrune, tt.wantPruneSources)
			}
			if got, _ := records()["guardduty"]["coverage_reason"].(string); got != coverageReasonServiceAttempt {
				t.Fatalf("coverage_reason = %q, want %q", got, coverageReasonServiceAttempt)
			}
			if got := spanStringSliceAttr(recorder.Ended(), "attempt_observed_services"); !slices.Equal(got, []string{"guardduty"}) {
				t.Fatalf("span attempt_observed_services = %v, want [guardduty]", got)
			}
		})
	}
}

// TestServiceAttemptFailedAndDegradedKeepPriorFindings proves failed, degraded,
// and conflicting (succeeded + failed/degraded in either order) attempts alone
// add no coverage, so prior findings survive on dedicated, regional, and
// multi-service scopes.
func TestServiceAttemptFailedAndDegradedKeepPriorFindings(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		envelopes []facts.Envelope
	}{
		{"failed alone", []facts.Envelope{serviceAttemptEnvelope("att-gd", "guardduty", awsv1.AttemptOutcomeFailed)}},
		{"degraded alone", []facts.Envelope{serviceAttemptEnvelope("att-gd", "guardduty", awsv1.AttemptOutcomeDegraded)}},
		{"conflicting succeeded then failed", []facts.Envelope{
			serviceAttemptEnvelope("att-gd-ok", "guardduty", awsv1.AttemptOutcomeSucceeded),
			serviceAttemptEnvelope("att-gd-fail", "guardduty", awsv1.AttemptOutcomeFailed),
		}},
		{"conflicting degraded then succeeded", []facts.Envelope{
			serviceAttemptEnvelope("att-gd-deg", "guardduty", awsv1.AttemptOutcomeDegraded),
			serviceAttemptEnvelope("att-gd-ok", "guardduty", awsv1.AttemptOutcomeSucceeded),
		}},
	}
	for _, tc := range cases {
		for _, scopeID := range []string{warningScopeID + ":guardduty", warningScopeID, warningScopeID + ":security"} {
			t.Run(tc.name+"/"+scopeID, func(t *testing.T) {
				t.Parallel()
				handler, run := newWarningHandler(scopedEnvelopes(scopeID, tc.envelopes), []string{"guardduty"})
				if _, err := handler.Handle(context.Background(), warningIntent(scopeID)); err != nil {
					t.Fatalf("Handle() error = %v", err)
				}
				requireNoRetraction(t, run)
			})
		}
	}
}

// TestServiceAttemptFailedWithCoveringWarningPreservesWarningCoverage pins the
// combined behavior when a failed aws_service_attempt sits beside a #12520
// covering aws_warning (access_denied): the failed attempt adds no coverage of
// its own, while the warning covers guardduty (and retracts absent services on
// unsliced scopes per #12526).
func TestServiceAttemptFailedWithCoveringWarningPreservesWarningCoverage(t *testing.T) {
	records := captureRetractionRecords(t)

	for _, tt := range []struct {
		name             string
		scopeID          string
		wantRetracted    []string
		wantReasons      map[string]string
		wantPruneSources []string
	}{
		{
			"dedicated guardduty slice", warningScopeID + ":guardduty",
			[]string{"guardduty"},
			map[string]string{"guardduty": coverageReasonWarning},
			[]string{"guardduty"},
		},
		{
			"unsliced regional scope", warningScopeID,
			[]string{"guardduty", "securityhub"},
			map[string]string{"guardduty": coverageReasonWarning, "securityhub": coverageReasonAbsent},
			nil,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			recorder := tracetest.NewSpanRecorder()
			tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
			t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })
			records()

			envelopes := scopedEnvelopes(tt.scopeID, []facts.Envelope{
				serviceAttemptEnvelope("att-gd-fail", "guardduty", awsv1.AttemptOutcomeFailed),
				warningEnvelope("w-gd-denied", "guardduty", "loader_failed", "access_denied"),
			})
			handler, run := newWarningHandler(envelopes, []string{"guardduty", "securityhub"})
			handler.Tracer = tp.Tracer("test")
			if _, err := handler.Handle(context.Background(), warningIntent(tt.scopeID)); err != nil {
				t.Fatalf("Handle() error = %v", err)
			}

			retracted, active := run.retractedSources()
			if !slices.Equal(retracted, tt.wantRetracted) {
				t.Fatalf("retracted = %v, want %v", retracted, tt.wantRetracted)
			}
			for _, svc := range tt.wantRetracted {
				if active[svc] != 0 {
					t.Fatalf("active[%s] = %d, want 0", svc, active[svc])
				}
			}
			if len(run.findings.writes) != 1 || !run.findings.writes[0].Complete {
				t.Fatalf("finding writes = %+v, want one complete write", run.findings.writes)
			}
			gotPrune := run.findings.writes[0].PruneSourceServices
			if (gotPrune == nil) != (tt.wantPruneSources == nil) || !slices.Equal(gotPrune, tt.wantPruneSources) {
				t.Fatalf("PruneSourceServices = %#v, want %#v", gotPrune, tt.wantPruneSources)
			}
			logged := records()
			for svc, wantReason := range tt.wantReasons {
				if got, _ := logged[svc]["coverage_reason"].(string); got != wantReason {
					t.Fatalf("coverage_reason[%s] = %q, want %q", svc, got, wantReason)
				}
			}
			if got := spanStringSliceAttr(recorder.Ended(), "attempt_observed_services"); len(got) != 0 {
				t.Fatalf("span attempt_observed_services = %v, want none", got)
			}
		})
	}
}

// TestServiceAttemptDoesNotDisableAbsentServiceRetraction proves an ec2 (or
// config/health) aws_service_attempt beside a securityhub finding on an
// unsliced scope never disables #12526 absent-service retraction, #12531
// absent-Inspector2 posture retraction, or #12543 whole-scope Postgres pruning.
func TestServiceAttemptDoesNotDisableAbsentServiceRetraction(t *testing.T) {
	t.Parallel()

	priors := []string{"guardduty", "inspector2", "securityhub"}
	futureConfig := serviceAttemptEnvelope("att-cfg-v2", "config", awsv1.AttemptOutcomeSucceeded)
	futureConfig.SchemaVersion = "2.0.0"
	malformedHealth := without(serviceAttemptEnvelope("att-health-bad", "health", awsv1.AttemptOutcomeSucceeded), "region")
	envelopes := []facts.Envelope{
		serviceAttemptEnvelope("att-ec2", "ec2", awsv1.AttemptOutcomeSucceeded),
		futureConfig,
		malformedHealth,
		warningFindingEnvelope("sh-1", "securityhub"),
	}

	for _, shape := range writerShapes {
		if !shape.lists {
			continue
		}
		graphKept, pgKept := survivingPriorSources(t, shape, warningScopeID, envelopes, priors, false)
		if !slices.Equal(graphKept, pgKept) || len(graphKept) != 0 {
			t.Fatalf("%s: graphKept=%v pgKept=%v, want both empty", shape.name, graphKept, pgKept)
		}
	}

	handler, run := newWarningHandler(envelopes, priors)
	res, err := handler.Handle(context.Background(), warningIntent(warningScopeID))
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if res.SubSignals["input_invalid_facts"] != 0 {
		t.Fatalf("input_invalid_facts = %v, want 0", res.SubSignals["input_invalid_facts"])
	}
	retracted, active := run.retractedSources()
	if !slices.Equal(retracted, priors) || !maps.Equal(active, map[string]int{"guardduty": 0, "inspector2": 0, "securityhub": 1}) {
		t.Fatalf("retracted=%v active=%v, want all priors with securityhub=1", retracted, active)
	}
	if len(run.findings.writes) != 1 || run.findings.writes[0].PruneSourceServices != nil {
		t.Fatalf("finding writes = %+v, want whole-scope nil PruneSourceServices", run.findings.writes)
	}

	state := seedPosture(t, warningScopeID)
	reducePostureGeneration(t, state, warningScopeID, "gen-2", priors, envelopes...)
	if len(state.graph.nodes) != 0 || len(state.store.rows) != 0 || state.store.writes != 1 {
		t.Fatalf("graph=%v rows=%v writes=%d; want absent inspector2 postures retracted",
			state.graph.nodes, state.store.rows, state.store.writes)
	}
}

// TestServiceAttemptDedicatedSliceMismatchIgnored proves a dedicated slice
// skips attempts for other finding services before decode.
func TestServiceAttemptDedicatedSliceMismatchIgnored(t *testing.T) {
	t.Parallel()

	scopeID := warningScopeID + ":guardduty"
	t.Run("securityhub succeeded beside guardduty failed keeps both", func(t *testing.T) {
		t.Parallel()
		envelopes := scopedEnvelopes(scopeID, []facts.Envelope{
			serviceAttemptEnvelope("att-sh", "securityhub", awsv1.AttemptOutcomeSucceeded),
			serviceAttemptEnvelope("att-gd", "guardduty", awsv1.AttemptOutcomeFailed),
		})
		handler, run := newWarningHandler(envelopes, []string{"guardduty", "securityhub"})
		if _, err := handler.Handle(context.Background(), warningIntent(scopeID)); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		requireNoRetraction(t, run)
	})

	t.Run("securityhub v2 beside guardduty succeeded retracts only guardduty", func(t *testing.T) {
		t.Parallel()
		futureSH := serviceAttemptEnvelope("att-sh-v2", "securityhub", awsv1.AttemptOutcomeSucceeded)
		futureSH.SchemaVersion = "2.0.0"
		envelopes := scopedEnvelopes(scopeID, []facts.Envelope{
			futureSH,
			serviceAttemptEnvelope("att-gd", "guardduty", awsv1.AttemptOutcomeSucceeded),
		})
		handler, run := newWarningHandler(envelopes, []string{"guardduty", "securityhub"})
		if _, err := handler.Handle(context.Background(), warningIntent(scopeID)); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		retracted, _ := run.retractedSources()
		if !slices.Equal(retracted, []string{"guardduty"}) {
			t.Fatalf("retracted = %v, want [guardduty]", retracted)
		}
		if len(run.findings.writes) != 1 || !slices.Equal(run.findings.writes[0].PruneSourceServices, []string{"guardduty"}) {
			t.Fatalf("finding writes = %+v, want PruneSourceServices=[guardduty]", run.findings.writes)
		}
	})
}

// TestServiceAttemptQuarantineAndUnsupportedMajor proves malformed or
// foreign-account attempts quarantine as input_invalid without counting as
// coverage, while an unsupported schema major fails the work item.
func TestServiceAttemptQuarantineAndUnsupportedMajor(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		scopeID string
		env     facts.Envelope
	}{
		{"invalid outcome on dedicated slice", warningScopeID + ":guardduty", serviceAttemptEnvelope("att-bad-outcome", "guardduty", "partial")},
		{"missing region on unsliced scope", warningScopeID, without(serviceAttemptEnvelope("att-no-region", "guardduty", awsv1.AttemptOutcomeSucceeded), "region")},
		{"missing service_kind on dedicated slice", warningScopeID + ":guardduty", without(serviceAttemptEnvelope("att-no-svc", "guardduty", awsv1.AttemptOutcomeSucceeded), "service_kind")},
		{"other account on unsliced scope", warningScopeID, forAccount(serviceAttemptEnvelope("att-other-acct", "guardduty", awsv1.AttemptOutcomeSucceeded), otherAccountID)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			handler, run := newWarningHandler(scopedEnvelopes(tc.scopeID, []facts.Envelope{tc.env}), []string{"guardduty"})
			res, err := handler.Handle(context.Background(), warningIntent(tc.scopeID))
			if err != nil {
				t.Fatalf("Handle() error = %v, want non-fatal quarantine", err)
			}
			if res.SubSignals == nil || res.SubSignals["input_invalid_facts"] != 1 {
				t.Fatalf("SubSignals = %v, want input_invalid_facts=1", res.SubSignals)
			}
			requireNoRetraction(t, run)
		})
	}

	t.Run("unsupported schema major fails the work item", func(t *testing.T) {
		t.Parallel()
		skewed := serviceAttemptEnvelope("att-skew", "guardduty", awsv1.AttemptOutcomeSucceeded)
		skewed.SchemaVersion = "2.0.0"
		handler, run := newWarningHandler([]facts.Envelope{skewed}, []string{"guardduty"})
		if _, err := handler.Handle(context.Background(), warningIntent(warningScopeID)); err == nil {
			t.Fatal("Handle() error = nil, want fatal unsupported-major error")
		}
		requireNoRetraction(t, run)
	})
}

// TestServiceAttemptInspector2PostureConsistency proves Inspector2 posture
// retraction follows additive attempt coverage, posture-truncated warnings,
// and quarantine guards (including malformed Inspector2 attempts beside valid
// sibling findings on unsliced scopes).
func TestServiceAttemptInspector2PostureConsistency(t *testing.T) {
	records := capturePostureRetractionRecords(t)

	t.Run("succeeded inspector2 attempt with zero postures retracts prior postures", func(t *testing.T) {
		for _, scopeID := range []string{warningScopeID, warningScopeID + ":inspector2"} {
			state := seedPosture(t, scopeID)
			records()

			reducePostureGeneration(t, state, scopeID, "gen-2", []string{"inspector", "inspector2"},
				serviceAttemptEnvelope("att-i2", "inspector2", awsv1.AttemptOutcomeSucceeded),
			)
			if len(state.graph.nodes) != 0 || len(state.store.rows) != 0 || state.store.writes != 1 {
				t.Fatalf("scope %s: graph=%v rows=%v writes=%d; want empty postures and 1 write",
					scopeID, state.graph.nodes, state.store.rows, state.store.writes)
			}
			if logged := records(); len(logged) != 1 || logged[0]["coverage_reason"] != coverageReasonServiceAttempt {
				t.Fatalf("scope %s: posture logs = %v, want one coverage_reason=%q",
					scopeID, logged, coverageReasonServiceAttempt)
			}
		}
	})

	t.Run("failed, degraded, or quarantined inspector2 attempt alone keeps prior postures", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			scopeID string
			env     facts.Envelope
		}{
			{"failed on dedicated slice", warningScopeID + ":inspector2", serviceAttemptEnvelope("att-i2", "inspector2", awsv1.AttemptOutcomeFailed)},
			{"degraded on unsliced scope", warningScopeID, serviceAttemptEnvelope("att-i2", "inspector2", awsv1.AttemptOutcomeDegraded)},
			{"quarantined on dedicated slice", warningScopeID + ":inspector2", serviceAttemptEnvelope("att-i2-bad", "inspector2", "unknown")},
		} {
			t.Run(tc.name, func(t *testing.T) {
				state := seedPosture(t, tc.scopeID)
				records()

				reducePostureGeneration(t, state, tc.scopeID, "gen-2", []string{"guardduty", "inspector2"}, tc.env)
				if len(state.graph.nodes) != 1 || len(state.store.rows) != 1 || state.store.writes != 0 {
					t.Fatalf("graph=%v rows=%v writes=%d; want prior posture preserved",
						state.graph.nodes, state.store.rows, state.store.writes)
				}
				if logged := records(); len(logged) != 0 {
					t.Fatalf("posture logs = %v, want none", logged)
				}
			})
		}
	})

	t.Run("degraded inspector2 attempt with posture-truncated warning still replaces postures", func(t *testing.T) {
		for _, scopeID := range []string{warningScopeID, warningScopeID + ":inspector2"} {
			state := seedPosture(t, scopeID)
			records()

			cut := warningEnvelope("w-cut", "inspector2", "loader_failed", "network_timeout")
			cut.Payload["attributes"] = map[string]any{"effect": cloud.AWSWarningEffectPostureTruncated}
			reducePostureGeneration(t, state, scopeID, "gen-2", []string{"inspector2"},
				cut,
				serviceAttemptEnvelope("att-i2", "inspector2", awsv1.AttemptOutcomeDegraded),
			)
			if len(state.graph.nodes) != 0 || len(state.store.rows) != 0 || state.store.writes != 1 {
				t.Fatalf("scope %s: graph=%v rows=%v writes=%d; want posture set replaced",
					scopeID, state.graph.nodes, state.store.rows, state.store.writes)
			}
			if logged := records(); len(logged) != 1 || logged[0]["coverage_reason"] != coverageReasonPostureTruncated {
				t.Fatalf("scope %s: posture logs = %v, want one coverage_reason=%q", scopeID, logged, coverageReasonPostureTruncated)
			}
		}
	})

	t.Run("quarantined same-account inspector2 attempt beside securityhub finding keeps prior postures", func(t *testing.T) {
		sh := warningFindingEnvelope("sh-1", "securityhub")
		for _, tc := range []struct {
			name     string
			attempt  facts.Envelope
			wantKept bool
		}{
			{"same account invalid outcome inspector2", serviceAttemptEnvelope("att-i2-bad", "inspector2", "partial"), true},
			{"same account missing region legacy inspector", without(serviceAttemptEnvelope("att-i-bad", "inspector", awsv1.AttemptOutcomeSucceeded), "region"), true},
			{"other account invalid outcome inspector2", forAccount(serviceAttemptEnvelope("att-i2-other", "inspector2", "partial"), otherAccountID), false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				state := seedPosture(t, warningScopeID)
				records()

				reducePostureGeneration(t, state, warningScopeID, "gen-2", []string{"securityhub"}, sh, tc.attempt)
				wantPostures, wantWrites := 0, 1
				if tc.wantKept {
					wantPostures, wantWrites = 1, 0
				}
				if len(state.graph.nodes) != wantPostures || len(state.store.rows) != wantPostures || state.store.writes != wantWrites {
					t.Fatalf("graph=%v rows=%v writes=%d; want %d postures and %d writes",
						state.graph.nodes, state.store.rows, state.store.writes, wantPostures, wantWrites)
				}
			})
		}
	})
}

// TestServiceAttemptLegacyCompatibilityPreserved ensures a generation with zero
// aws_service_attempt facts keeps origin/main's retraction semantics unchanged.
func TestServiceAttemptLegacyCompatibilityPreserved(t *testing.T) {
	t.Parallel()

	handler, run := newWarningHandler(
		[]facts.Envelope{warningFindingEnvelope("sh-1", "securityhub")},
		[]string{"guardduty", "securityhub"},
	)
	intent := reducercontract.Intent{
		IntentID:     "intent-legacy",
		Domain:       reducercontract.DomainCloudSecurityFindingMaterialization,
		ScopeID:      warningScopeID,
		GenerationID: warningGenID,
	}
	if _, err := handler.Handle(context.Background(), intent); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	retracted, active := run.retractedSources()
	slices.Sort(retracted)
	if !slices.Equal(retracted, []string{"guardduty", "securityhub"}) || active["guardduty"] != 0 || active["securityhub"] != 1 {
		t.Fatalf("retracted=%v active=%v, want [guardduty securityhub] with guardduty=0 securityhub=1", retracted, active)
	}
	if len(run.findings.writes) != 1 || run.findings.writes[0].PruneSourceServices != nil {
		t.Fatalf("finding writes = %+v, want whole-scope nil PruneSourceServices", run.findings.writes)
	}
}
