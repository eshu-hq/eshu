// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/correlation/drift/cloudruntime"
	"github.com/eshu-hq/eshu/go/internal/correlation/model"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/engine/cross/scope"
)

type failingUpsertReadinessWaitLedger struct {
	upsertErr error
}

func (f failingUpsertReadinessWaitLedger) GetReadinessWait(context.Context, string, reducercontract.Domain) (scope.ReadinessWait, bool, error) {
	return scope.ReadinessWait{}, false, nil
}

func (f failingUpsertReadinessWaitLedger) UpsertReadinessWait(context.Context, scope.ReadinessWait) error {
	return f.upsertErr
}

func (f failingUpsertReadinessWaitLedger) ClearReadinessWait(context.Context, scope.ReadinessWait) error {
	return nil
}

func TestApplyStatePendingWaitPostLoadPropagatesUpsertErrorWhenMissing(t *testing.T) {
	t.Parallel()

	wantErr := errors.New("ledger upsert failed")
	h := AWSCloudRuntimeDriftHandler{
		ReadinessWaits: failingUpsertReadinessWaitLedger{upsertErr: wantErr},
	}
	now := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	intent := reducercontract.Intent{
		ScopeID:        "aws:123456789012:us-east-1",
		GenerationID:   "gen-1",
		Domain:         reducercontract.DomainAWSCloudRuntimeDrift,
		CycleStartedAt: now,
	}
	admitted := []model.Candidate{
		{
			Evidence: []model.EvidenceAtom{
				{EvidenceType: cloudruntime.EvidenceTypeFindingKind, Value: string(cloudruntime.FindingKindOrphanedCloudResource)},
			},
		},
	}
	_, err := h.applyStatePendingWaitPostLoad(
		context.Background(),
		awsCloudRuntimeDriftReadinessSignal{pending: true},
		admitted,
		intent,
		now,
	)
	if !errors.Is(err, wantErr) {
		t.Fatalf("applyStatePendingWaitPostLoad error = %v, want %v", err, wantErr)
	}
}
