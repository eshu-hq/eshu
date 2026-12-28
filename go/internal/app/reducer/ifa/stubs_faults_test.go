// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build ifafaultinjection

package ifa

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

type fakeNeo4jSession struct {
	calls      []fakeCypherCall
	err        error
	errs       []error
	probeFound bool
	probeErr   error
	probeCalls []fakeCypherCall
}

func (s *fakeNeo4jSession) RunCypher(_ context.Context, cypher string, params map[string]any) error {
	s.calls = append(s.calls, fakeCypherCall{Cypher: cypher, Parameters: params})
	if len(s.errs) > 0 {
		err := s.errs[0]
		s.errs = s.errs[1:]
		return err
	}
	return s.err
}

func (s *fakeNeo4jSession) RunCypherGroup(ctx context.Context, stmts []sourcecypher.Statement) error {
	for _, stmt := range stmts {
		if err := s.RunCypher(ctx, stmt.Cypher, stmt.Parameters); err != nil {
			return err
		}
	}
	return nil
}

func (s *fakeNeo4jSession) QueryCypherExists(_ context.Context, cypher string, params map[string]any) (bool, error) {
	s.probeCalls = append(s.probeCalls, fakeCypherCall{Cypher: cypher, Parameters: params})
	return s.probeFound, s.probeErr
}

func deadlockRetryCounterValue(t *testing.T, rm metricdata.ResourceMetrics) int64 {
	t.Helper()
	const name = "eshu_dp_neo4j_deadlock_retries_total"
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != name {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("metric %s is %T, want metricdata.Sum[int64]", name, m.Data)
			}
			var total int64
			for _, point := range sum.DataPoints {
				total += point.Value
			}
			return total
		}
	}
	t.Fatalf("metric %s not found in collected metrics", name)
	return 0
}
