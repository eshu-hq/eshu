// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"testing"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	graphowner "github.com/eshu-hq/eshu/go/internal/graph/owner"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	cloudownership "github.com/eshu-hq/eshu/go/internal/reducer/cloud/ownership"
	"github.com/eshu-hq/eshu/go/internal/reducer/registry"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
	pgcloudownership "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/ownership"
)

// TestCloudOwnershipDeployTargetWiringReachesHandler pins the reducer main
// wiring contract: the workflow image store satisfies the Lambda
// deploy-target lookup the cloud ownership handler consumes, and the default
// registry carries it into that handler.
func TestCloudOwnershipDeployTargetWiringReachesHandler(t *testing.T) {
	t.Parallel()

	var _ cloudownership.WorkflowDeployTargetLookup = pgcloudownership.NewWorkflowImageStore(nil, 0)

	writers := NewCanonicalWritersWithGates(nil, nil, 0, (*graphowner.Gate)(nil), (*graphowner.LockOnlyGate)(nil), search.On)
	if writers.CloudResourceOwnership == nil {
		t.Fatal("NewCanonicalWritersWithGates().CloudResourceOwnership = nil, want non-nil")
	}

	reg, err := registry.NewDefaultRegistry(registry.DefaultHandlers{
		FactLoader:                               factstore.NewFactStore(nil),
		CloudResourceOwnershipEdgeWriter:         writers.CloudResourceOwnership,
		CloudResourceOwnershipWorkflowLookup:     pgcloudownership.NewWorkflowImageStore(nil, 0),
		CloudResourceOwnershipDeployTargetLookup: pgcloudownership.NewWorkflowImageStore(nil, 0),
	})
	if err != nil {
		t.Fatalf("NewDefaultRegistry: %v", err)
	}
	def, ok := reg.Definition(reducer.DomainCloudResourceOwnershipCorrelation)
	if !ok {
		t.Fatalf("missing domain %s from NewDefaultRegistry", reducer.DomainCloudResourceOwnershipCorrelation)
	}
	handler, ok := def.Handler.(cloudownership.Handler)
	if !ok {
		t.Fatalf("handler type = %T, want cloudownership.Handler", def.Handler)
	}
	if handler.DeployTargetLookup == nil {
		t.Fatal("cloud ownership handler DeployTargetLookup = nil, want wired store")
	}
	if handler.WorkflowLookup == nil {
		t.Fatal("cloud ownership handler WorkflowLookup = nil, want wired store")
	}
}

func TestNewCanonicalWritersWithGatesWiresGenericRulePackWriters(t *testing.T) {
	t.Parallel()

	writers := NewCanonicalWritersWithGates(nil, nil, 0, (*graphowner.Gate)(nil), (*graphowner.LockOnlyGate)(nil), search.On)
	if writers.GenericNode == nil {
		t.Fatal("GenericNode = nil, want non-nil")
	}
	if writers.GenericEdge == nil {
		t.Fatal("GenericEdge = nil, want non-nil")
	}
	if writers.GenericNodeProperty == nil {
		t.Fatal("GenericNodeProperty = nil, want non-nil")
	}
}
