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
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

func TestNewGoEvidenceFencerWiresStore(t *testing.T) {
	t.Parallel()
	var _ pgstatus.GoEvidenceFencer = newGoEvidenceFencer(pgstatus.SQLDB{}, nil)
	res, err := newGoEvidenceFencer(pgstatus.SQLDB{}, nil).FenceStaleGoEvidence(
		context.Background(),
		[]scannercomponent.StaleEvidenceFence{},
		time.Now().UTC(),
	)
	if err != nil || res.Fenced != 0 || res.HoldersReopened != 0 {
		t.Fatalf("empty fence = (%+v, %v), want zero/nil", res, err)
	}
}

func TestGoEvidenceFencerWiringHasNoSupportsReadinessGate(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("wiring_env.go")
	if err != nil {
		t.Fatalf("read wiring_env.go: %v", err)
	}
	source := string(raw)
	if strings.Contains(source, "WithSupportsReadiness") {
		t.Error("wiring_env.go still references WithSupportsReadiness (retired in #12921)")
	}
	for _, kept := range []string{
		"WithHolderReopener(pgstatus.ReopenSupplyChainImpactHolderInTransaction)",
		"WithGoEvidenceLockObserver(",
	} {
		if !strings.Contains(source, kept) {
			t.Errorf("wiring_env.go lost Go-evidence fence wiring %q", kept)
		}
	}
}
