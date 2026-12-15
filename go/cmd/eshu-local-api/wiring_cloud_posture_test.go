// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

type stubLocalGraphQuery struct{}

func (stubLocalGraphQuery) Run(context.Context, string, map[string]any) ([]map[string]any, error) {
	return nil, nil
}

func (stubLocalGraphQuery) RunSingle(context.Context, string, map[string]any) (map[string]any, error) {
	return nil, nil
}

var _ querycontract.GraphQuery = stubLocalGraphQuery{}

func TestWireCloudPostureSecurityHandlersWiresECRRuntimeReferences(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	withGraph := &query.APIRouter{}
	wireCloudPostureSecurityHandlers(withGraph, nil, stubLocalGraphQuery{}, query.QueryProfile(""), nil, logger)
	if withGraph.ComputePosture == nil || withGraph.ComputePosture.ECRReferences == nil {
		t.Fatalf("ComputePosture.ECRReferences = %#v, want non-nil when graphReader is configured", withGraph.ComputePosture)
	}

	withoutGraph := &query.APIRouter{}
	wireCloudPostureSecurityHandlers(withoutGraph, nil, nil, query.QueryProfile(""), nil, logger)
	if withoutGraph.ComputePosture == nil || withoutGraph.ComputePosture.ECRReferences != nil {
		t.Fatalf("ComputePosture.ECRReferences = %#v, want nil when graphReader is nil", withoutGraph.ComputePosture)
	}
}

func TestNewSecurityHandlerWiresCloudTrailActivityStore(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	withReader := newSecurityHandler(refusingRouterReadStore{}, nil, nil, nil, query.QueryProfile(""), nil, logger)
	if withReader == nil || withReader.CloudTrailActivity == nil {
		t.Fatalf("CloudTrailActivity = %#v, want non-nil when reader is configured", withReader)
	}

	withoutReader := newSecurityHandler(nil, nil, nil, nil, query.QueryProfile(""), nil, logger)
	if withoutReader == nil || withoutReader.CloudTrailActivity != nil {
		t.Fatalf("CloudTrailActivity = %#v, want nil when reader is nil", withoutReader)
	}
}
