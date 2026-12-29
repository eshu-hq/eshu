// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// quarantineTestError opts into per-generation quarantine.
type quarantineTestError struct{ class string }

func (e quarantineTestError) Error() string                  { return "repo collection failed: " + e.class }
func (quarantineTestError) Quarantine() bool                 { return true }
func (e quarantineTestError) QuarantineFailureClass() string { return e.class }

func TestIsQuarantinableClassifiesErrorChains(t *testing.T) {
	t.Parallel()

	q := quarantineTestError{class: QuarantineClassTerminalFailure}
	dbErr := errors.New("connection reset by peer")
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"plain", dbErr, false},
		{"direct", q, true},
		{"wrapped like the committer", fmt.Errorf("commit scope generation: %w", fmt.Errorf("read fact stream: %w", q)), true},
		{"joined with db error", errors.Join(q, dbErr), false},
		{"db error joined first", errors.Join(dbErr, q), false},
		{"wrapped join with db error", fmt.Errorf("commit scope generation: %w", errors.Join(dbErr, q)), false},
		{"two quarantinable", errors.Join(q, quarantineTestError{class: "x"}), true},
		{"context canceled", context.Canceled, false},
		{"quarantinable joined with cancel", errors.Join(q, context.Canceled), false},
		{"opted out", fmt.Errorf("w: %w", optedOutError{}), false},
	}
	for _, tc := range cases {
		if got := IsQuarantinable(tc.err); got != tc.want {
			t.Errorf("%s: IsQuarantinable() = %v, want %v", tc.name, got, tc.want)
		}
	}
}

type optedOutError struct{}

func (optedOutError) Error() string    { return "opted out" }
func (optedOutError) Quarantine() bool { return false }

func TestQuarantineFailureClassIsBounded(t *testing.T) {
	t.Parallel()

	if got := QuarantineFailureClass(fmt.Errorf("w: %w", quarantineTestError{class: QuarantineClassMissingTerminal})); got != QuarantineClassMissingTerminal {
		t.Fatalf("class = %q, want %q", got, QuarantineClassMissingTerminal)
	}
	for _, untrusted := range []string{"", "sat:/etc/passwd 12345", "totally_new_class"} {
		if got := QuarantineFailureClass(quarantineTestError{class: untrusted}); got != QuarantineClassOther {
			t.Fatalf("class(%q) = %q, want %q", untrusted, got, QuarantineClassOther)
		}
	}
	if got := QuarantineFailureClass(errors.New("x")); got != QuarantineClassOther {
		t.Fatalf("class(plain) = %q, want %q", got, QuarantineClassOther)
	}
}

// runQuarantineScenario feeds one generation per outcome through Service.Run
// and cancels after the last commit, so a nil error means Run kept going
// through every outcome.
func runQuarantineScenario(
	t *testing.T,
	outcomes []error,
	deadLetters GenerationDeadLetterSink,
	maxQuarantines int,
) (int, error) {
	t.Helper()
	scopeValue, generationValue, envelopes := testCollectedGeneration()
	collected := make([]CollectedGeneration, len(outcomes))
	for i := range collected {
		collected[i] = FactsFromSlice(scopeValue, generationValue, envelopes)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	service := Service{
		Source: &stubSource{collected: collected},
		Committer: &stubCommitter{
			commit: func(_ context.Context, _ scope.IngestionScope, _ scope.ScopeGeneration, stream <-chan facts.Envelope) error {
				for range stream {
				}
				err := outcomes[calls]
				calls++
				if calls == len(outcomes) {
					cancel()
				}
				return err
			},
		},
		DeadLetters:               deadLetters,
		PollInterval:              time.Millisecond,
		MaxConsecutiveQuarantines: maxQuarantines,
	}
	return calls, service.Run(ctx)
}

func TestServiceRunQuarantinesRepositoryAndContinues(t *testing.T) {
	t.Parallel()

	sink := &recordingDeadLetterSink{}
	calls, err := runQuarantineScenario(t, []error{quarantineTestError{class: QuarantineClassTerminalFailure}, nil}, sink, 0)
	if err != nil {
		t.Fatalf("Run() error = %v, want nil: the next repository must commit", err)
	}
	if calls != 2 {
		t.Fatalf("commit calls = %d, want 2 (quarantined repo then healthy repo)", calls)
	}
	if len(sink.records) != 1 {
		t.Fatalf("dead-letter records = %d, want 1", len(sink.records))
	}
}

func TestServiceRunQuarantinableErrorIsFatalWithoutDeadLetterSink(t *testing.T) {
	t.Parallel()

	q := quarantineTestError{class: QuarantineClassTerminalFailure}
	calls, err := runQuarantineScenario(t, []error{q, nil}, nil, 0)
	if !errors.Is(err, q) {
		t.Fatalf("Run() error = %v, want fatal %v", err, q)
	}
	if calls != 1 {
		t.Fatalf("commit calls = %d, want 1", calls)
	}
}

func TestServiceRunQuarantinableErrorIsFatalWhenDeadLetterStoreFails(t *testing.T) {
	t.Parallel()

	storeErr := errors.New("dead-letter table unavailable")
	sink := &recordingDeadLetterSink{err: storeErr}
	calls, err := runQuarantineScenario(t, []error{quarantineTestError{class: QuarantineClassTerminalFailure}, nil}, sink, 0)
	if !errors.Is(err, storeErr) {
		t.Fatalf("Run() error = %v, want wrapped %v", err, storeErr)
	}
	if calls != 1 {
		t.Fatalf("commit calls = %d, want 1", calls)
	}
}

func TestServiceRunInfrastructureErrorBesideQuarantinableIsFatal(t *testing.T) {
	t.Parallel()

	dbErr := errors.New("begin ingestion transaction: connection refused")
	mixed := errors.Join(dbErr, quarantineTestError{class: QuarantineClassTerminalFailure})
	sink := &recordingDeadLetterSink{}
	calls, err := runQuarantineScenario(t, []error{mixed, nil}, sink, 0)
	if !errors.Is(err, dbErr) {
		t.Fatalf("Run() error = %v, want fatal %v", err, dbErr)
	}
	if calls != 1 {
		t.Fatalf("commit calls = %d, want 1 (no quarantine of an infrastructure fault)", calls)
	}
}

func TestServiceRunCircuitBreakerTripsAfterCapPlusOneConsecutive(t *testing.T) {
	t.Parallel()

	q := quarantineTestError{class: QuarantineClassProcessExit}
	sink := &recordingDeadLetterSink{}
	// cap 3: three quarantines continue, the fourth trips.
	calls, err := runQuarantineScenario(t, []error{q, q, q, q, nil}, sink, 3)
	if !errors.Is(err, ErrQuarantineCircuitOpen) {
		t.Fatalf("Run() error = %v, want ErrQuarantineCircuitOpen", err)
	}
	if !errors.Is(err, q) {
		t.Fatalf("Run() error = %v, want the cause preserved", err)
	}
	if calls != 4 {
		t.Fatalf("commit calls = %d, want 4", calls)
	}
}

func TestServiceRunSuccessResetsConsecutiveQuarantines(t *testing.T) {
	t.Parallel()

	q := quarantineTestError{class: QuarantineClassProcessExit}
	sink := &recordingDeadLetterSink{}
	calls, err := runQuarantineScenario(t, []error{q, q, q, nil, q, q, q}, sink, 3)
	if err != nil {
		t.Fatalf("Run() error = %v, want nil: success must reset the counter", err)
	}
	if calls != 7 {
		t.Fatalf("commit calls = %d, want 7", calls)
	}
}

func TestServiceRunDefaultCircuitBreakerCap(t *testing.T) {
	t.Parallel()

	q := quarantineTestError{class: QuarantineClassTerminalFailure}
	outcomes := make([]error, DefaultMaxConsecutiveQuarantines+1)
	for i := range outcomes {
		outcomes[i] = q
	}
	calls, err := runQuarantineScenario(t, outcomes, &recordingDeadLetterSink{}, 0)
	if !errors.Is(err, ErrQuarantineCircuitOpen) || calls != DefaultMaxConsecutiveQuarantines+1 {
		t.Fatalf("Run() = (%v, %d calls), want breaker trip at cap+1=%d", err, calls, DefaultMaxConsecutiveQuarantines+1)
	}
}

func TestServiceRunNeverQuarantinesNonOptedInErrors(t *testing.T) {
	t.Parallel()

	for name, cause := range map[string]error{
		"context canceled": fmt.Errorf("gitsatellite: stream canceled: %w", context.Canceled),
		"deadline":         context.DeadlineExceeded,
		"spawn failure":    errors.New("gitsatellite: start collect: exec: not found"),
		"missing delta":    errors.New("git satellite omitted delta_incremental on incremental delta repository fact"),
		"database failure": errors.New("upsert scope generation: deadlock detected"),
		"opted out":        optedOutError{},
	} {
		sink := &recordingDeadLetterSink{}
		calls, err := runQuarantineScenario(t, []error{cause, nil}, sink, 0)
		if err == nil || calls != 1 {
			t.Errorf("%s: Run() = (%v, %d calls), want fatal after 1 call", name, err, calls)
		}
	}
}

func TestServiceRunRecordsQuarantineMetricWithBoundedLabels(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	scopeValue, generationValue, envelopes := testCollectedGeneration()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	service := Service{
		Source: &stubSource{collected: []CollectedGeneration{FactsFromSlice(scopeValue, generationValue, envelopes)}},
		Committer: &stubCommitter{commit: func(_ context.Context, _ scope.IngestionScope, _ scope.ScopeGeneration, s <-chan facts.Envelope) error {
			for range s {
			}
			cancel()
			return quarantineTestError{class: "sat:/home/user/secret path"}
		}},
		DeadLetters:  &recordingDeadLetterSink{},
		PollInterval: time.Millisecond,
		Instruments:  inst,
	}
	if err := service.Run(ctx); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	found := false
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_collector_generation_quarantined_total" {
				continue
			}
			sum := m.Data.(metricdata.Sum[int64])
			if len(sum.DataPoints) != 1 || sum.DataPoints[0].Value != 1 {
				t.Fatalf("data points = %+v, want exactly one count", sum.DataPoints)
			}
			class, _ := sum.DataPoints[0].Attributes.Value("failure_class")
			kind, _ := sum.DataPoints[0].Attributes.Value("collector_kind")
			if class.AsString() != QuarantineClassOther || kind.AsString() != "git" {
				t.Fatalf("labels = %v, want failure_class=other collector_kind=git", sum.DataPoints[0].Attributes)
			}
			found = true
		}
	}
	if !found {
		t.Fatal("eshu_dp_collector_generation_quarantined_total not recorded")
	}
}
