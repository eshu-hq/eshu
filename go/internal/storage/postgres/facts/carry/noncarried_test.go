// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package carry

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/factschema"
	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"

	"github.com/eshu-hq/eshu/go/internal/collector/extensionhost/awscarry"
	"github.com/eshu-hq/eshu/go/internal/facts/envelope"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type countFakeRows struct {
	rows    [][]int
	index   int
	scanErr error
	iterErr error
}

func (r *countFakeRows) Next() bool {
	if r.index >= len(r.rows) {
		return false
	}
	r.index++
	return true
}

func (r *countFakeRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	row := r.rows[r.index-1]
	*dest[0].(*int) = row[0]
	*dest[1].(*int) = row[1]
	return nil
}

func (r *countFakeRows) Err() error   { return r.iterErr }
func (r *countFakeRows) Close() error { return nil }

type scriptedCountQueryer struct {
	calls []struct {
		query string
		args  []any
	}
	byGen map[string]struct {
		rows db.Rows
		err  error
	}
}

func (q *scriptedCountQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	q.calls = append(q.calls, struct {
		query string
		args  []any
	}{query: query, args: args})
	genID := args[1].(string)
	res := q.byGen[genID]
	return res.rows, res.err
}

func ssmObserver(t *testing.T, service, region string) *awscarry.NonCarriedFailureObserver {
	t.Helper()
	svc, class := service, awsv1.ErrorClassThrottled
	payload, err := factschema.EncodeAWSWarning(awsv1.Warning{
		AccountID: "123456789012", Region: region, ServiceKind: &svc,
		WarningKind: awsv1.WarningKindLoaderFailed, ErrorClass: &class,
		Attributes: map[string]any{"operation": "Load", "resource": "region:" + region, "effect": "loader-failed"},
	})
	if err != nil {
		t.Fatalf("encode warning: %v", err)
	}
	env := factenvelope.InternalFromSDKFact(sdkcollector.Fact{
		Kind: cloud.AWSWarningFactKind, SchemaVersion: "1.0.0", StableKey: "warn:" + service + ":" + region,
		SourceConfidence: sdkcollector.SourceConfidenceReported, Payload: payload,
	}, factenvelope.InternalEnvelopeOptions{
		ComponentID: "collector-aws-cloud", ScopeID: "aws:123456789012:us-east-1", GenerationID: "gen-2", CollectorKind: "aws",
	})
	obs := awscarry.NewNonCarriedFailureObserver()
	obs.ObserveEnvelope(factenvelope.FactSchemaFromInternal(env))
	return obs
}

func TestCountNonCarriedPriorFactsQueryPinsIndexAndFilters(t *testing.T) {
	t.Parallel()
	for _, fragment := range []string{
		"WHERE fact.scope_id = $1",
		"AND fact.generation_id = $2",
		"AND fact.fact_kind = ANY($3::text[])",
		"fact.fact_kind = ANY($6::text[])",
		"unnest($4::text[], $5::text[])",
		"fact.payload ->> 'region' = target.region",
		"fact.fact_kind = 'aws_warning'",
	} {
		if !strings.Contains(CountNonCarriedPriorFactsQuery, fragment) {
			t.Errorf("CountNonCarriedPriorFactsQuery missing %q", fragment)
		}
	}
}

func TestCountNonCarriedPriorFactsValidationAndErrors(t *testing.T) {
	t.Parallel()
	ssmSlices := ssmObserver(t, awscarry.ServiceSSMHostInventory, "us-east-1").FailedSlices()

	if _, err := CountNonCarriedPriorFacts(context.Background(), nil, "s", "g", ssmSlices); err == nil {
		t.Fatal("nil queryer returned nil error")
	}
	if _, err := CountNonCarriedPriorFacts(context.Background(), &scriptedCountQueryer{}, "", "g", ssmSlices); err == nil {
		t.Fatal("blank scope returned nil error")
	}
	if _, err := CountNonCarriedPriorFacts(context.Background(), &scriptedCountQueryer{}, "s", "", ssmSlices); err == nil {
		t.Fatal("blank generation returned nil error")
	}

	boom := errors.New("boom")
	for name, res := range map[string]struct {
		rows db.Rows
		err  error
	}{
		"query": {err: boom},
		"scan":  {rows: &countFakeRows{rows: [][]int{{1, 0}}, scanErr: boom}},
		"iter":  {rows: &countFakeRows{rows: [][]int{{1, 0}}, iterErr: boom}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			q := &scriptedCountQueryer{byGen: map[string]struct {
				rows db.Rows
				err  error
			}{"gen-1": res}}
			_, err := CountNonCarriedPriorFacts(context.Background(), q, "scope-1", "gen-1", ssmSlices)
			if !errors.Is(err, boom) {
				t.Fatalf("err = %v, want wrapped %v", err, boom)
			}
		})
	}
}

func TestCountNonCarriedPriorFactsBuildsNonNilArrays(t *testing.T) {
	t.Parallel()
	obs := ssmObserver(t, awscarry.ServiceSSMHostInventory, "us-east-1")
	q := &scriptedCountQueryer{byGen: map[string]struct {
		rows db.Rows
		err  error
	}{"gen-1": {rows: &countFakeRows{rows: [][]int{{8, 1}}}}}}

	counts, err := CountNonCarriedPriorFacts(context.Background(), q, "scope-1", "gen-1", obs.FailedSlices())
	if err != nil {
		t.Fatalf("CountNonCarriedPriorFacts() error = %v", err)
	}
	if counts != (NonCarriedPriorCounts{Excluded: 8, Warnings: 1}) {
		t.Fatalf("counts = %+v, want {Excluded:8 Warnings:1}", counts)
	}
	args := q.calls[0].args
	if got := []string(args[2].(array.StringArray)); !slices.Equal(got, []string{"aws_ssm_host_application", "aws_ssm_host_platform", "aws_warning"}) {
		t.Fatalf("allKinds = %v", got)
	}
	if got := []string(args[3].(array.StringArray)); !slices.Equal(got, []string{"aws_ssm_host_application", "aws_ssm_host_platform"}) {
		t.Fatalf("regionalKinds = %v", got)
	}
	if got := []string(args[4].(array.StringArray)); !slices.Equal(got, []string{"us-east-1", "us-east-1"}) {
		t.Fatalf("regionalRegions = %v", got)
	}
	// Empty globalKinds must encode as "{}" (non-nil), never SQL NULL.
	globalVal, err := args[5].(array.StringArray).Value()
	if err != nil || globalVal != "{}" {
		t.Fatalf("globalKinds Value() = (%v, %v), want ({}, nil)", globalVal, err)
	}
}

func TestEvaluateNonCarriedGuardChecksSecondaryActiveSide(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name           string
		activeExcluded int
		wantAdjPrior   int
	}{
		{
			// gen-pending has 900 SSM + 100 EC2 = 1000; gen-active has 0 SSM + 500 EC2 = 500.
			// Successor has 100 EC2 + 1 warning = 101: passes against gen-pending, refuses against gen-active.
			name:           "zero excluded rows on gen-active",
			activeExcluded: 0,
			wantAdjPrior:   500,
		},
		{
			// gen-pending has 900 SSM + 100 EC2 = 1000; gen-active has 100 SSM + 400 EC2 = 500.
			// Successor has 100 EC2 + 1 warning = 101: passes against gen-pending, refuses against gen-active (100*2 < 400).
			name:           "non-zero excluded rows on gen-active still below half",
			activeExcluded: 100,
			wantAdjPrior:   400,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			obs := ssmObserver(t, awscarry.ServiceSSMHostInventory, "us-east-1")
			q := &scriptedCountQueryer{byGen: map[string]struct {
				rows db.Rows
				err  error
			}{
				"gen-pending": {rows: &countFakeRows{rows: [][]int{{900, 0}}}},
				"gen-active":  {rows: &countFakeRows{rows: [][]int{{tc.activeExcluded, 0}}}},
			}}
			outcome, err := EvaluateNonCarriedGuard(
				context.Background(), q, "scope-1",
				NonCarriedGuardSide{GenerationID: "gen-pending", Collector: 1000},
				&NonCarriedGuardSide{GenerationID: "gen-active", Collector: 500},
				101, obs,
			)
			if err != nil {
				t.Fatalf("EvaluateNonCarriedGuard() error = %v", err)
			}
			if !outcome.Refuse {
				t.Fatalf("outcome = %+v, want refusal against gen-active (excluded=%d, comparable prior=%d vs 100 surviving)",
					outcome, tc.activeExcluded, tc.wantAdjPrior)
			}
			if outcome.PriorExcluded != tc.activeExcluded || outcome.AdjustedPrior != tc.wantAdjPrior || outcome.AdjustedSuccessor != 100 {
				t.Fatalf("outcome counts = (excluded=%d, adjPrior=%d, adjSuccessor=%d), want (%d, %d, 100) from gen-active",
					outcome.PriorExcluded, outcome.AdjustedPrior, outcome.AdjustedSuccessor, tc.activeExcluded, tc.wantAdjPrior)
			}
			if len(q.calls) != 2 {
				t.Fatalf("probe calls = %d, want 2 (primary + secondary)", len(q.calls))
			}
			if outcome.FailedServices != awscarry.ServiceSSMHostInventory {
				t.Fatalf("FailedServices = %q, want %q", outcome.FailedServices, awscarry.ServiceSSMHostInventory)
			}
			// Ensure LogAttrs is well-formed and non-empty.
			if len(outcome.LogAttrs()) == 0 {
				t.Fatal("LogAttrs() is empty")
			}
		})
	}
}

func TestCountNonCarriedPriorFactsKeepsGlobalKinds(t *testing.T) {
	t.Parallel()
	obs := ssmObserver(t, awscarry.ServiceTrustedAdvisor, "us-east-1")
	q := &scriptedCountQueryer{byGen: map[string]struct {
		rows db.Rows
		err  error
	}{"gen-1": {rows: &countFakeRows{rows: [][]int{{3, 0}}}}}}

	if _, err := CountNonCarriedPriorFacts(context.Background(), q, "scope-1", "gen-1", obs.FailedSlices()); err != nil {
		t.Fatalf("CountNonCarriedPriorFacts() error = %v", err)
	}
	want := []string{cloud.TrustedAdvisorCheckFactKind, cloud.TrustedAdvisorResourceFactKind}
	slices.Sort(want)
	if got := []string(q.calls[0].args[5].(array.StringArray)); !slices.Equal(got, want) {
		t.Fatalf("globalKinds = %v, want %v", got, want)
	}
}

func TestEvaluateNonCarriedGuardSecondaryProbeConditions(t *testing.T) {
	t.Parallel()

	// The primary side passes when 900 of its 1000 rows are excluded and
	// refuses when none are. A 500-row secondary refuses the 101-row successor
	// on its raw collector ratio, so any skip below is the guard's choice.
	cases := []struct {
		name            string
		primaryExcluded int
		secondary       *NonCarriedGuardSide
		wantCalls       int
		wantRefuse      bool
		wantAdjPrior    int
	}{
		{
			name:         "primary refusal skips the secondary probe",
			secondary:    &NonCarriedGuardSide{GenerationID: "gen-active", Collector: 500},
			wantCalls:    1,
			wantRefuse:   true,
			wantAdjPrior: 1000,
		},
		{
			name:            "no secondary",
			primaryExcluded: 900,
			wantCalls:       1,
			wantAdjPrior:    100,
		},
		{
			name:            "blank secondary generation",
			primaryExcluded: 900,
			secondary:       &NonCarriedGuardSide{Collector: 500},
			wantCalls:       1,
			wantAdjPrior:    100,
		},
		{
			name:            "secondary is the primary generation",
			primaryExcluded: 900,
			secondary:       &NonCarriedGuardSide{GenerationID: "gen-pending", Collector: 500},
			wantCalls:       1,
			wantAdjPrior:    100,
		},
		{
			name:            "distinct secondary decides",
			primaryExcluded: 900,
			secondary:       &NonCarriedGuardSide{GenerationID: "gen-active", Collector: 500},
			wantCalls:       2,
			wantRefuse:      true,
			wantAdjPrior:    500,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			q := &scriptedCountQueryer{byGen: map[string]struct {
				rows db.Rows
				err  error
			}{
				"":            {rows: &countFakeRows{rows: [][]int{{0, 0}}}},
				"gen-pending": {rows: &countFakeRows{rows: [][]int{{tc.primaryExcluded, 0}}}},
				"gen-active":  {rows: &countFakeRows{rows: [][]int{{0, 0}}}},
			}}
			outcome, err := EvaluateNonCarriedGuard(
				context.Background(), q, "scope-1",
				NonCarriedGuardSide{GenerationID: "gen-pending", Collector: 1000},
				tc.secondary, 101, ssmObserver(t, awscarry.ServiceSSMHostInventory, "us-east-1"),
			)
			if err != nil {
				t.Fatalf("EvaluateNonCarriedGuard() error = %v", err)
			}
			if len(q.calls) != tc.wantCalls {
				t.Fatalf("probe calls = %d, want %d", len(q.calls), tc.wantCalls)
			}
			if outcome.Refuse != tc.wantRefuse || outcome.AdjustedPrior != tc.wantAdjPrior {
				t.Fatalf("outcome = %+v, want Refuse=%v AdjustedPrior=%d", outcome, tc.wantRefuse, tc.wantAdjPrior)
			}
		})
	}
}
