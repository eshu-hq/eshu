// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"context"
	"io"
	"log/slog"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/eshu-hq/eshu/go/internal/reducer/cicdrun"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
)

// stubSupplyChainImpactFactLoader is the staying-root twin of the same-named
// double in supplychain/core's own test suite: the wiring test below only
// constructs it as a zero value to prove the registration carries the loader
// through, so this trimmed copy implements just the base loader surface.
// Each side keeps its own copy across the root/core seam (issue #6061).
type stubSupplyChainImpactFactLoader struct{}

func (*stubSupplyChainImpactFactLoader) ListFacts(
	context.Context,
	string,
	string,
) ([]facts.Envelope, error) {
	return nil, nil
}

func (*stubSupplyChainImpactFactLoader) ListFactsByKind(
	context.Context,
	string,
	string,
	[]string,
) ([]facts.Envelope, error) {
	return nil, nil
}

// recordingSupplyChainImpactWriter is the staying-root twin of the same-named
// double in supplychain/core's own test suite, trimmed to the zero-value
// construction the wiring test below needs (issue #6061).
type recordingSupplyChainImpactWriter struct{}

func (*recordingSupplyChainImpactWriter) WriteSupplyChainImpactFindings(
	context.Context,
	supplychaincore.SupplyChainImpactWrite,
) (supplychaincore.SupplyChainImpactWriteResult, error) {
	return supplychaincore.SupplyChainImpactWriteResult{}, nil
}

// TestCICDRunCorrelationRegistrationCarriesTheReadinessSeam guards the wiring,
// not the logic.
//
// The readiness floor is only worth anything if the registered handler actually
// carries the seam. A floor that is correct in isolation and unwired in
// DefaultHandlers ships inert: every unit test passes and production behaviour
// is unchanged. This test fails if the field is dropped from the registration.
func TestCICDRunCorrelationRegistrationCarriesTheReadinessSeam(t *testing.T) {
	t.Parallel()

	readiness := &fixedCrossScopeReadiness{ready: true}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	definitions := appendCorrelationCoreAdditiveDomains(nil, DefaultHandlers{
		FactLoader:               &stubCICDRunCorrelationFactLoader{},
		CICDRunCorrelationWriter: &recordingCICDRunCorrelationWriter{},
		CrossScopeHandlers: CrossScopeHandlers{
			CrossScopeProducerReadiness: readiness,
			CrossScopeReadinessLogger:   logger,
		},
	})

	var handler cicdrun.CICDRunCorrelationHandler
	found := false
	for _, definition := range definitions {
		if definition.Domain != reducercontract.DomainCICDRunCorrelation {
			continue
		}
		typed, ok := definition.Handler.(cicdrun.CICDRunCorrelationHandler)
		if !ok {
			t.Fatalf("handler for %s = %T, want cicdrun.CICDRunCorrelationHandler", definition.Domain, definition.Handler)
		}
		handler, found = typed, true
	}
	if !found {
		t.Fatalf("no %s registration found", reducercontract.DomainCICDRunCorrelation)
	}
	if handler.ProducerReadiness == nil {
		t.Fatal("ProducerReadiness is nil on the registered handler: the readiness floor would ship inert")
	}

	// Prove it is the seam we passed, not some other non-nil value, by
	// observing the call.
	if _, err := handler.ProducerReadiness.CrossScopeProducersReady(
		context.Background(), reducercontract.DomainCICDRunCorrelation, "scope:ci", "gen:ci",
	); err != nil {
		t.Fatalf("CrossScopeProducersReady() error = %v", err)
	}
	if readiness.calls != 1 {
		t.Fatalf("readiness lookup calls = %d, want 1: the registration wired a different seam", readiness.calls)
	}

	// The deferral log is the only signal that carries elapsed-versus-bound.
	// attempt_count is frozen for this failure class, so without the logger an
	// operator cannot tell how long a waiting consumer has left.
	if handler.Logger != logger {
		t.Fatal("Logger is not the one passed to DefaultHandlers: cross-scope deferrals would be invisible")
	}
}

// TestSupplyChainImpactRegistrationCarriesTheReadinessSeam is the same wiring
// guard for the SECOND registered cross-scope consumer.
//
// supply_chain_impact sat in the cross-scope catalog ungated for the whole life
// of the floor's first release, and nothing failed — because a nil seam means
// "no floor" on purpose. That is precisely why the wiring needs its own test:
// drop these two lines from the registration and every logic test above stays
// green while production reverts to committing whatever the cross-scope load
// happened to resolve.
func TestSupplyChainImpactRegistrationCarriesTheReadinessSeam(t *testing.T) {
	t.Parallel()

	readiness := &fixedCrossScopeReadiness{ready: true}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	definitions := appendSupplyChainCorrelationAdditiveDomains(nil, DefaultHandlers{
		FactLoader: &stubSupplyChainImpactFactLoader{},
		SupplyChainSecurityHandlers: SupplyChainSecurityHandlers{
			SupplyChainImpactWriter:             &recordingSupplyChainImpactWriter{},
			SupplyChainImpactFencingTokenIssuer: fixedSupplyChainImpactFencingTokenIssuer{token: 1},
		},
		CrossScopeHandlers: CrossScopeHandlers{
			CrossScopeProducerReadiness: readiness,
			CrossScopeReadinessLogger:   logger,
		},
	})

	var handler supplychaincore.SupplyChainImpactHandler
	found := false
	for _, definition := range definitions {
		if definition.Domain != reducercontract.DomainSupplyChainImpact {
			continue
		}
		typed, ok := definition.Handler.(supplychaincore.SupplyChainImpactHandler)
		if !ok {
			t.Fatalf("handler for %s = %T, want supplychaincore.SupplyChainImpactHandler", definition.Domain, definition.Handler)
		}
		handler, found = typed, true
	}
	if !found {
		t.Fatalf("no %s registration found", reducercontract.DomainSupplyChainImpact)
	}
	if handler.ProducerReadiness == nil {
		t.Fatal("ProducerReadiness is nil on the registered handler: the readiness floor would ship inert")
	}

	// Prove it is the seam we passed, not some other non-nil value, by
	// observing the call.
	if _, err := handler.ProducerReadiness.CrossScopeProducersReady(
		context.Background(), reducercontract.DomainSupplyChainImpact, "scope:vuln", "gen:vuln",
	); err != nil {
		t.Fatalf("CrossScopeProducersReady() error = %v", err)
	}
	if readiness.calls != 1 {
		t.Fatalf("readiness lookup calls = %d, want 1: the registration wired a different seam", readiness.calls)
	}
	if handler.Logger != logger {
		t.Fatal("Logger is not the one passed to DefaultHandlers: cross-scope deferrals would be invisible")
	}
}

// TestSupplyChainImpactRegistrationCarriesTheFanOutSeam guards the #9695 wire. A
// nil fan-out port means "no fan-out" on purpose, so every handler logic test
// stays green while production silently goes back to leaving stale copies in the
// scopes the pass did not rerun. Observing the call proves it is the port that
// was passed, not some other non-nil value.
func TestSupplyChainImpactRegistrationCarriesTheFanOutSeam(t *testing.T) {
	t.Parallel()

	port := &registrationFanOut{}
	triggers := &registrationAssetDirtyTriggers{}
	tracer := sdktrace.NewTracerProvider().Tracer("registration")
	definitions := appendSupplyChainCorrelationAdditiveDomains(nil, DefaultHandlers{
		Tracer:     tracer,
		FactLoader: &stubSupplyChainImpactFactLoader{},
		SupplyChainSecurityHandlers: SupplyChainSecurityHandlers{
			SupplyChainImpactWriter:             &recordingSupplyChainImpactWriter{},
			SupplyChainImpactFencingTokenIssuer: fixedSupplyChainImpactFencingTokenIssuer{token: 1},
			SupplyChainImpactFanOut:             port,
			SupplyChainImpactAssetDirtyTriggers: triggers,
		},
	})
	for _, definition := range definitions {
		if definition.Domain != reducercontract.DomainSupplyChainImpact {
			continue
		}
		handler, ok := definition.Handler.(supplychaincore.SupplyChainImpactHandler)
		if !ok {
			t.Fatalf("handler for %s = %T, want supplychaincore.SupplyChainImpactHandler", definition.Domain, definition.Handler)
		}
		if handler.FanOut == nil {
			t.Fatal("FanOut is nil on the registered handler: the holder fan-out would ship inert")
		}
		if handler.AssetDirtyTriggers == nil {
			t.Fatal("AssetDirtyTriggers is nil on the registered handler: the #11943 shadow dirty-trigger producer would ship inert")
		}
		if _, _, err := handler.AssetDirtyTriggers.EnqueueAssetDirtyTriggers(context.Background(), []supplychaincore.AssetDirtyTrigger{{AssetScopeID: "git-repository-scope:repository:r1"}}); err != nil {
			t.Fatalf("EnqueueAssetDirtyTriggers() error = %v", err)
		}
		if triggers.calls != 1 {
			t.Fatalf("asset dirty-trigger calls = %d, want 1: the registration wired a different port", triggers.calls)
		}
		if handler.Tracer != tracer {
			t.Fatal("Tracer on the registered handler is not the one passed: the supply_chain_impact.fanout span would never exist")
		}
		if _, err := handler.FanOut.FindHolderScopes(context.Background(), "own", []string{"CVE-1"}); err != nil {
			t.Fatalf("FindHolderScopes() error = %v", err)
		}
		if port.finds != 1 {
			t.Fatalf("fan-out port calls = %d, want 1: the registration wired a different port", port.finds)
		}
		return
	}
	t.Fatalf("no %s registration found", reducercontract.DomainSupplyChainImpact)
}

type registrationAssetDirtyTriggers struct{ calls int }

func (p *registrationAssetDirtyTriggers) EnqueueAssetDirtyTriggers(context.Context, []supplychaincore.AssetDirtyTrigger) (int64, int64, error) {
	p.calls++
	return 1, 0, nil
}

type registrationFanOut struct{ finds int }

func (p *registrationFanOut) FindHolderScopes(context.Context, string, []string) ([]string, error) {
	p.finds++
	return nil, nil
}

func (p *registrationFanOut) ReopenHolderDetailed(context.Context, string, supplychaincore.FanOutOrigin) (supplychaincore.FanOutReopen, error) {
	return supplychaincore.FanOutReopen{Outcome: supplychaincore.FanOutPendingNoop}, nil
}

func (p *registrationFanOut) FindQueuedHolderScopes(context.Context, []string, []string) ([]string, error) {
	return nil, nil
}

func (p *registrationFanOut) FindInFlightNonMarkerScopes(context.Context, string) ([]string, error) {
	return nil, nil
}

func (p *registrationFanOut) FindInFlightNonMarkerClaims(context.Context, string) ([]supplychaincore.InFlightClaim, error) {
	return nil, nil
}

func (p *registrationFanOut) SnapshotInFlightNonMarkerClaims(context.Context, string) ([]supplychaincore.InFlightClaim, error) {
	return nil, nil
}

func (p *registrationFanOut) FindPackageHolderCandidates(context.Context, string, supplychaincore.PackageHolderQuery) ([]supplychaincore.PackageHolderCandidate, error) {
	return nil, nil
}

func (p *registrationFanOut) FindRepositoryFindingHolders(context.Context, string, []string) ([]string, error) {
	return nil, nil
}

func (p *registrationFanOut) OwedRecorder(reducercontract.Intent) supplychaincore.FanOutOwedRecorder {
	return nil
}

func (p *registrationFanOut) UpdateFanOutState(context.Context, reducercontract.Intent, supplychaincore.FanOutState) error {
	return nil
}

func (p *registrationFanOut) ClearReplayFlagIfStampSeen(context.Context, reducercontract.Intent, map[string]any, bool) (bool, error) {
	return false, nil
}
