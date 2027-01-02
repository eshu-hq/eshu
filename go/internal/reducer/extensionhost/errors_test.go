// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu-sdk/reducer"
	"github.com/eshu-hq/eshu-sdk/reducer/stream"
	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/reducer"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
)

func TestGrantDeniedErrorNamesTheSurfaceOnlyWhenThereIsOne(t *testing.T) {
	t.Parallel()
	named := &GrantDeniedError{
		Stage: StageEmission, Surface: reducercontract.ReducerSurfaceLabel, Name: "Workload",
		Reason: reducercontract.GrantReasonRevoked,
	}
	want := fmt.Sprintf("reducer extension grant denied at %s gate: %s %q: %s",
		StageEmission, reducercontract.ReducerSurfaceLabel, "Workload", reducercontract.GrantReasonRevoked)
	if got := named.Error(); got != want {
		t.Fatalf("named denial = %q, want %q", got, want)
	}
	bare := &GrantDeniedError{Stage: StageActivation, Reason: reducercontract.GrantReasonGrantsUnreadable}
	want = fmt.Sprintf("reducer extension grant denied at %s gate: %s", StageActivation, reducercontract.GrantReasonGrantsUnreadable)
	if got := bare.Error(); got != want {
		t.Fatalf("bare denial = %q, want %q", got, want)
	}
	if !errors.Is(named, ErrGrantDenied) || !errors.Is(bare, ErrGrantDenied) {
		t.Fatal("denials must match ErrGrantDenied")
	}
}

func TestRetryableClassifiesEveryFailureClass(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"write", fmt.Errorf("%w: %w", ErrWrite, errBoom), true},
		{"launch", fmt.Errorf("%w: %w", ErrLaunch, errBoom), true},
		{"timeout", fmt.Errorf("%w: %w", ErrExecutionTimeout, errBoom), true},
		{"plugin retryable", fmt.Errorf("run: %w", &PluginFailedError{State: reducer.StateRetryable}), true},
		{"plugin terminal", fmt.Errorf("run: %w", &PluginFailedError{State: reducer.StateTerminal}), false},
		{"protocol", fmt.Errorf("%w: %w", ErrProtocol, errBoom), false},
		{"grant", &GrantDeniedError{Stage: StageEmission, Reason: reducercontract.GrantReasonRevoked}, false},
		{"config", fmt.Errorf("%w: %w", ErrConfig, errBoom), false},
		{"collision", ErrIntentCollision, false},
		{"plain", errBoom, false},
	}
	for _, tt := range cases {
		if got := Retryable(tt.err); got != tt.want {
			t.Errorf("%s: Retryable = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestClassifyStreamErrorKeepsTheClassAndTheCause(t *testing.T) {
	t.Parallel()
	protocol := classifyStreamError(errBoom)
	if !errors.Is(protocol, ErrProtocol) || !errors.Is(protocol, errBoom) || errors.Is(protocol, ErrExecutionTimeout) {
		t.Fatalf("protocol class lost its cause or leaked into timeout: %v", protocol)
	}
	canceled := classifyStreamError(fmt.Errorf("read: %w", stream.ErrCanceled))
	if !errors.Is(canceled, ErrExecutionTimeout) || !errors.Is(canceled, stream.ErrCanceled) || errors.Is(canceled, ErrProtocol) {
		t.Fatalf("canceled class lost its cause or leaked into protocol: %v", canceled)
	}
}

func TestClaimBindingIsAnyOnlyWhenBothHalvesAreEmpty(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		binding claimBinding
		want    bool
	}{
		{claimBinding{}, true},
		{claimBinding{Domain: testDomain}, false},
		{claimBinding{ScopeKind: testScope}, false},
		{claimBinding{Domain: testDomain, ScopeKind: testScope}, false},
	} {
		if got := tt.binding.anyDomainScope(); got != tt.want {
			t.Errorf("%+v: anyDomainScope = %v, want %v", tt.binding, got, tt.want)
		}
	}
}

func TestGateWithNoSurfacesStillDeniesAnUnreadableStore(t *testing.T) {
	t.Parallel()
	producer := producerIdent{ID: testProducer, Version: testVersion}
	unreadable := grantGate{source: staticGrants{err: errBoom}}
	err := unreadable.check(StageActivation, producer, claimBinding{}, nil, testNow)
	assertDecision(t, err, StageActivation, reducercontract.GrantReasonGrantsUnreadable)

	readable := grantGate{source: staticGrants{}}
	if err := readable.check(StageActivation, producer, claimBinding{}, nil, testNow); err != nil {
		t.Fatalf("empty surface list on a readable store denied: %v", err)
	}
}

func TestReadGrantsWrapsTheStoreErrorAndRefusesAMissingSource(t *testing.T) {
	t.Parallel()
	_, err := grantGate{source: staticGrants{err: errBoom}}.readGrants()
	if !errors.Is(err, errBoom) || !strings.Contains(err.Error(), "read reducer grants") {
		t.Fatalf("store error not wrapped: %v", err)
	}
	if _, err := (grantGate{}).readGrants(); err == nil {
		t.Fatal("a nil grant source must not read as an empty store")
	}
}

// wrapsTwo reports whether err wraps exactly two causes, the shape of
// fmt.Errorf("%w: %w", ...).
func wrapsTwo(err error) bool {
	multi, ok := err.(interface{ Unwrap() []error })
	return ok && len(multi.Unwrap()) == 2
}

func TestNewHostConfigFailuresCarryErrConfigAndTheirCause(t *testing.T) {
	t.Parallel()
	rec := &recorder{}
	s := hostManifest()
	valid := func() Config {
		return Config{
			Manifest: testManifest(testProducer, s.labels, s.edges, s.findings),
			Runner:   runnerFunc(func(context.Context, []byte, io.Writer, io.Writer) error { return nil }),
			Grants:   allGrants(), Nodes: rec, Edges: rec,
		}
	}

	invalid := valid()
	invalid.Manifest.APIVersion = "wrong"
	_, err := NewHost(invalid)
	if !errors.Is(err, ErrConfig) || !wrapsTwo(err) || !strings.Contains(err.Error(), "apiVersion") {
		t.Fatalf("invalid manifest: %v", err)
	}

	for name, mutate := range map[string]func(*Config){
		"no runner":      func(c *Config) { c.Runner = nil },
		"no node writer": func(c *Config) { c.Nodes = nil },
		"no edge writer": func(c *Config) { c.Edges = nil },
	} {
		cfg := valid()
		mutate(&cfg)
		if _, err := NewHost(cfg); !errors.Is(err, ErrConfig) {
			t.Errorf("%s: err = %v, want ErrConfig", name, err)
		}
	}

	failing := valid()
	failing.Meter = failingMeter{}
	_, err = NewHost(failing)
	if !errors.Is(err, ErrConfig) || !errors.Is(err, errBoom) {
		t.Fatalf("instrument registration failure = %v, want ErrConfig wrapping the cause", err)
	}
}

// failingMeter refuses to create any counter.
type failingMeter struct{ noop.Meter }

func (failingMeter) Int64Counter(string, ...metric.Int64CounterOption) (metric.Int64Counter, error) {
	return nil, errBoom
}
