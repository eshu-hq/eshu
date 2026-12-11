// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

// orderedPostureExposureProjector records each projection and how many posture
// writes had committed when it ran, proving it runs after the posture write.
type orderedPostureExposureProjector struct {
	postures *fencedPostureStore
	calls    []string
	writesAt []int
	err      error
}

func (p *orderedPostureExposureProjector) ProjectPostureExposure(_ context.Context, accountID, region string) (cloudposture.ExposureReconcileResult, error) {
	p.calls = append(p.calls, accountID+"|"+region)
	if p.postures != nil {
		p.writesAt = append(p.writesAt, len(p.postures.table.results))
	}
	return cloudposture.ExposureReconcileResult{Candidates: 1}, p.err
}

func newPostureOnlyFencedStore() *fencedPostureStore {
	return &fencedPostureStore{table: newFencedTable(
		func(r cloudposture.PostureRow) string {
			return fmt.Sprintf("%s|%s|%s|%s|%s|%s|%s", r.ScopeID, r.Provider, r.SourceService, r.AccountID, r.Region, r.ResourceType, r.ResourceID)
		},
		func(r cloudposture.PostureRow) (int64, time.Time) { return r.FencingToken, r.ObservedAt },
	)}
}

func TestPersistPostgresStoresProjectsExposureAfterPostureWrite(t *testing.T) {
	t.Parallel()

	const scopeID = "aws:123456789012:us-east-1:inspector2"
	observed := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	envs := makeAllStoresReplayEnvelopes(scopeID, "gen-1", 10, observed, "CRITICAL", "ERROR", 2, "payments-prod")
	intent := reducercontract.Intent{
		IntentID: "intent-exposure-1", Domain: reducercontract.DomainCloudSecurityFindingMaterialization,
		ScopeID: scopeID, GenerationID: "gen-1", AttemptCount: 1,
	}

	postures := newPostureOnlyFencedStore()
	projector := &orderedPostureExposureProjector{postures: postures}
	h := Handler{
		FactLoader:               stubFactLoader{envelopes: envs},
		GraphWriter:              &extendedRecordingGraphWriter{},
		PostureStore:             postures,
		PostureExposureProjector: projector,
	}
	if _, err := h.Handle(context.Background(), intent); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if !slices.Equal(projector.calls, []string{"123456789012|us-east-1"}) {
		t.Fatalf("projector calls = %v, want one (account, region) projection", projector.calls)
	}
	if !slices.Equal(projector.writesAt, []int{1}) {
		t.Fatalf("projection ran with %v committed posture writes, want it after the single posture write", projector.writesAt)
	}

	// A projection failure fails the intent so the queue retries; the posture
	// upsert and the reconcile are both idempotent under that retry.
	boom := errors.New("reconcile failed")
	failing := h
	failing.PostureStore = newPostureOnlyFencedStore()
	failing.PostureExposureProjector = &orderedPostureExposureProjector{err: boom}
	if _, err := failing.Handle(context.Background(), intent); !errors.Is(err, boom) {
		t.Fatalf("Handle() err = %v, want wrapped %v", err, boom)
	}

	// A retry of the same intent after a failed projection must project again:
	// a same-generation posture replay is not superseded, so the posture write
	// committed by the failed attempt never suppresses the healing projection.
	retryStore := newPostureOnlyFencedStore()
	flaky := &orderedPostureExposureProjector{postures: retryStore, err: boom}
	retry := h
	retry.PostureStore = retryStore
	retry.PostureExposureProjector = flaky
	if _, err := retry.Handle(context.Background(), intent); !errors.Is(err, boom) {
		t.Fatalf("Handle(first attempt) err = %v, want wrapped %v", err, boom)
	}
	flaky.err = nil
	if _, err := retry.Handle(context.Background(), intent); err != nil {
		t.Fatalf("Handle(retry) error = %v", err)
	}
	if !slices.Equal(flaky.calls, []string{"123456789012|us-east-1", "123456789012|us-east-1"}) {
		t.Fatalf("projector calls = %v, want the retry to project again", flaky.calls)
	}
	if !slices.Equal(flaky.writesAt, []int{1, 2}) {
		t.Fatalf("projection ran with %v committed posture writes, want one per attempt", flaky.writesAt)
	}

	// Without a posture store there is nothing to project into.
	noStore := h
	noStore.PostureStore = nil
	idle := &orderedPostureExposureProjector{}
	noStore.PostureExposureProjector = idle
	if _, err := noStore.Handle(context.Background(), intent); err != nil {
		t.Fatalf("Handle(no posture store) error = %v", err)
	}
	if len(idle.calls) != 0 {
		t.Fatalf("projector ran without a posture store: %v", idle.calls)
	}
}

func TestPostureExposureTargetsAreDistinctAndSorted(t *testing.T) {
	t.Parallel()

	rows := []cloudposture.PostureRow{
		{AccountID: "222222222222", Region: "us-west-2"},
		{AccountID: "111111111111", Region: "us-east-1"},
		{AccountID: "111111111111", Region: "us-east-1"},
		{AccountID: " ", Region: "us-east-1"},
		{AccountID: "111111111111", Region: ""},
	}
	got := postureExposureTargets(rows)
	want := [][2]string{{"111111111111", "us-east-1"}, {"222222222222", "us-west-2"}}
	if !slices.Equal(got, want) {
		t.Fatalf("postureExposureTargets() = %v, want %v", got, want)
	}
}
