// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/kubernetes/crossplane"
)

type stubCrossplaneCompositionTargets struct{}

func (stubCrossplaneCompositionTargets) ReplaceScopeTargets(
	context.Context,
	string,
	string,
	[]crossplane.CompositionTargetKey,
) (bool, error) {
	return false, nil
}

func (stubCrossplaneCompositionTargets) UpdateConfirmedXRD(
	context.Context,
	string,
	string,
	crossplane.CompositionTargetKey,
	string,
) error {
	return nil
}

type stubCrossplaneFactLoader struct{}

func (stubCrossplaneFactLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	return nil, nil
}

type stubCrossplaneEdgeWriter struct {
	crossplane.CrossplaneSatisfiedByEdgeWriter
}

func TestAppendCrossplaneAdditiveDomainsWiresCompositionTargets(t *testing.T) {
	t.Parallel()

	targets := stubCrossplaneCompositionTargets{}
	defs := appendCrossplaneAdditiveDomains(nil, DefaultHandlers{
		FactLoader: stubCrossplaneFactLoader{},
		CrossplaneHandlers: CrossplaneHandlers{
			CrossplaneSatisfiedByEdgeWriter: stubCrossplaneEdgeWriter{},
			CrossplaneCompositionTargets:    targets,
		},
	})
	if len(defs) != 1 {
		t.Fatalf("len(defs) = %d, want 1", len(defs))
	}
	handler, ok := defs[0].Handler.(crossplane.CrossplaneSatisfiedByMaterializationHandler)
	if !ok {
		t.Fatalf("handler type = %T, want crossplane.CrossplaneSatisfiedByMaterializationHandler", defs[0].Handler)
	}
	if handler.CompositionTargets != targets {
		t.Fatalf("handler.CompositionTargets = %#v, want %#v", handler.CompositionTargets, targets)
	}
}
