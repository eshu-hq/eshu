// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/scannercomponent"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

func TestBuildProjectorServiceWiresGoEvidenceFencer(t *testing.T) {
	t.Parallel()
	svc, err := buildProjectorService(unreachableSQLDB(t), &noopCanonicalWriter{}, func(string) string { return "" }, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildProjectorService() error = %v", err)
	}
	queue, ok := svc.WorkSource.(postgres.ProjectorQueue)
	if !ok || queue.GoEvidenceFencer == nil || queue.GoStaleEvidenceFencer == nil {
		t.Fatalf("WorkSource = %T (GoEvidenceFencer=%v, GoStaleEvidenceFencer=%v), want ProjectorQueue with both fencers wired",
			svc.WorkSource, queue.GoEvidenceFencer, queue.GoStaleEvidenceFencer)
	}
	res, err := queue.GoEvidenceFencer.FenceStaleGoEvidence(
		context.Background(),
		[]scannercomponent.StaleEvidenceFence{},
		time.Now().UTC(),
	)
	if err != nil || res.Fenced != 0 {
		t.Fatalf("empty fence = (%+v, %v), want zero/nil", res, err)
	}
}

func TestProjectorGoEvidenceFencerWiringHasNoSupportsReadinessGate(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("runtime_wiring.go")
	if err != nil {
		t.Fatalf("read runtime_wiring.go: %v", err)
	}
	source := string(raw)
	if strings.Contains(source, "WithSupportsReadiness") {
		t.Error("runtime_wiring.go still references WithSupportsReadiness (retired in #12921)")
	}
	for _, kept := range []string{
		"WithHolderReopener(postgres.ReopenSupplyChainImpactHolderInTransaction)",
		"WithGoEvidenceLockObserver(",
	} {
		if !strings.Contains(source, kept) {
			t.Errorf("runtime_wiring.go lost Go-evidence fence wiring %q", kept)
		}
	}
}
