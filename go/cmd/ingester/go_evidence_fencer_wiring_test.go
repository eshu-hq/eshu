// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	projectorqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector"

	"github.com/eshu-hq/eshu/go/internal/collector/scannercomponent"
)

func TestBuildIngesterProjectorServiceWiresGoEvidenceFencer(t *testing.T) {
	t.Parallel()
	svc, err := buildIngesterProjectorService(queryErrorDB{}, &noopCanonicalWriter{}, func(string) string { return "" }, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildIngesterProjectorService() error = %v", err)
	}
	queue, ok := svc.WorkSource.(projectorqueue.ProjectorQueue)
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

func TestIngesterGoEvidenceFencerWiringHasNoSupportsReadinessGate(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("wiring.go")
	if err != nil {
		t.Fatalf("read wiring.go: %v", err)
	}
	source := string(raw)
	if strings.Contains(source, "WithSupportsReadiness") {
		t.Error("wiring.go still references WithSupportsReadiness (retired in #12921)")
	}
	for _, kept := range []string{
		"WithHolderReopener(supplyfanout.ReopenSupplyChainImpactHolderInTransaction)",
		"WithGoEvidenceLockObserver(",
	} {
		if !strings.Contains(source, kept) {
			t.Errorf("wiring.go lost Go-evidence fence wiring %q", kept)
		}
	}
}
