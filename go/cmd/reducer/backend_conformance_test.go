// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/backendconformance"
)

func TestReducerNeo4jExecutorRunsBackendConformanceWriteCorpus(t *testing.T) {
	t.Parallel()

	executor := newReducerNeo4jExecutor(&fakeNeo4jSession{}, nil)
	report, err := backendconformance.RunWriteCorpus(context.Background(), executor, backendconformance.DefaultWriteCorpus())
	if err != nil {
		t.Fatalf("RunWriteCorpus() error = %v", err)
	}
	if got, want := len(report.Results), len(backendconformance.DefaultWriteCorpus()); got != want {
		t.Fatalf("result count = %d, want %d", got, want)
	}
}
