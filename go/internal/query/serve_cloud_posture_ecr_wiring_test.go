// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"testing"
)

type stubServeGraphQuery struct{}

func (stubServeGraphQuery) Run(context.Context, string, map[string]any) ([]map[string]any, error) {
	return nil, nil
}

func (stubServeGraphQuery) RunSingle(context.Context, string, map[string]any) (map[string]any, error) {
	return nil, nil
}

// TestWireCoreCloudPostureSecurityHandlersWiresECRReferences proves issue
// #12550: when a graph reader is available the compute posture handler gets
// a non-nil ECRReferences reader (so list_compute_posture stops emitting
// ecr_runtime_exposure/enrichment_unconfigured), and when it is absent the
// handler keeps the safe nil degraded behavior.
func TestWireCoreCloudPostureSecurityHandlersWiresECRReferences(t *testing.T) {
	t.Parallel()

	withGraph := &APIRouter{}
	wireCoreCloudPostureSecurityHandlers(withGraph, nil, stubServeGraphQuery{}, ProfileProduction, nil, nil)
	if withGraph.ComputePosture == nil {
		t.Fatal("ComputePosture handler was not wired")
	}
	if withGraph.ComputePosture.ECRReferences == nil {
		t.Fatal("ECRReferences must be wired when a graph reader is available")
	}

	withoutGraph := &APIRouter{}
	wireCoreCloudPostureSecurityHandlers(withoutGraph, nil, nil, ProfileProduction, nil, nil)
	if withoutGraph.ComputePosture == nil {
		t.Fatal("ComputePosture handler was not wired without graph")
	}
	if withoutGraph.ComputePosture.ECRReferences != nil {
		t.Fatalf("ECRReferences must stay nil without a graph reader, got %#v", withoutGraph.ComputePosture.ECRReferences)
	}
}
