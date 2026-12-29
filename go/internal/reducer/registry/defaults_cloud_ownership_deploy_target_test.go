// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"context"
	"testing"

	cloudownership "github.com/eshu-hq/eshu/go/internal/reducer/cloud/ownership"
	pgownership "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/ownership"
)

type deployTargetWiringEdgeWriter struct{}

func (deployTargetWiringEdgeWriter) WriteDerivedOwnershipEdges(
	_ context.Context, _ []map[string]any, _, _, _ string,
) (cloudownership.DerivedOwnershipWriteResult, error) {
	return cloudownership.DerivedOwnershipWriteResult{}, nil
}

func (deployTargetWiringEdgeWriter) RetractDerivedOwnershipEdges(
	_ context.Context, _ []string, _, _ string,
) (int, error) {
	return 0, nil
}

type deployTargetWiringLookup struct{}

func (deployTargetWiringLookup) ListActiveWorkflowLambdaDeployTargets(
	_ context.Context, _ []string,
) ([]pgownership.WorkflowDeployTargetRecord, bool, error) {
	return nil, false, nil
}

// TestCloudOwnershipDomainCarriesDeployTargetLookup pins the defaults wiring:
// the optional workflow Lambda deploy-target lookup reaches the cloud
// ownership handler, and the domain still registers without it.
func TestCloudOwnershipDomainCarriesDeployTargetLookup(t *testing.T) {
	t.Parallel()

	lookup := deployTargetWiringLookup{}
	defs := appendCloudResourceOwnershipCorrelationDomain(nil, DefaultHandlers{
		FactLoader:                               &stubFactLoader{},
		CloudResourceOwnershipEdgeWriter:         deployTargetWiringEdgeWriter{},
		CloudResourceOwnershipDeployTargetLookup: lookup,
	})
	if len(defs) != 1 {
		t.Fatalf("definitions = %d, want 1 cloud ownership domain", len(defs))
	}
	handler, ok := defs[0].Handler.(cloudownership.Handler)
	if !ok {
		t.Fatalf("handler type = %T, want cloudownership.Handler", defs[0].Handler)
	}
	if handler.DeployTargetLookup == nil {
		t.Fatal("DeployTargetLookup = nil, want wired lookup")
	}

	without := appendCloudResourceOwnershipCorrelationDomain(nil, DefaultHandlers{
		FactLoader:                       &stubFactLoader{},
		CloudResourceOwnershipEdgeWriter: deployTargetWiringEdgeWriter{},
	})
	if len(without) != 1 {
		t.Fatalf("definitions without lookup = %d, want 1 (lookup is optional)", len(without))
	}
	if got := appendCloudResourceOwnershipCorrelationDomain(nil, DefaultHandlers{}); len(got) != 0 {
		t.Fatalf("definitions without FactLoader/EdgeWriter = %d, want 0", len(got))
	}
}
