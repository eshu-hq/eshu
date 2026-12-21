// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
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
