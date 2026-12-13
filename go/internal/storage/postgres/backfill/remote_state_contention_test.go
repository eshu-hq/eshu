// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"reflect"
	"sync"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// TestRunAllRelationshipEvidenceRemoteStateConcurrentPassesAreIdempotent is
// the #12701 contention proof for the whole pass: several passes that load
// the same reader and owner index at once (the shape of an overlapping
// maintenance run) must not race on the shared index, return an error, or
// disagree on what they file. The evidence store dedupes on a content-addressed
// evidence_id (ON CONFLICT DO NOTHING), so identical facts from every pass are
// what keeps the table at one row per read.
func TestRunAllRelationshipEvidenceRemoteStateConcurrentPassesAreIdempotent(t *testing.T) {
	t.Parallel()

	const passes = 8
	index := appReadsInfraState()
	loader := func(context.Context) (relationships.TerraformRemoteStateIndex, error) { return index, nil }

	baseline := runRemoteStatePass(t, loader)
	if len(baseline["gen-app"]) != 1 {
		t.Fatalf("baseline remote-state facts = %#v, want exactly one under gen-app", baseline)
	}

	stores := make([]Store, passes)
	recorders := make([]*recordingEvidenceStore, passes)
	for i := range stores {
		stores[i], _ = newBlockPassStore(t)
		recorders[i] = &recordingEvidenceStore{}
		recorder := recorders[i]
		stores[i].NewEvidenceStore = func(db.Transaction) EvidenceStore { return recorder }
		stores[i].LoadTerraformRemoteState = loader
	}

	start := make(chan struct{})
	errs := make([]error, passes)
	var wg sync.WaitGroup
	for i := range stores {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, errs[i] = stores[i].RunAllRelationshipEvidence(context.Background(), nil, nil)
		}()
	}
	close(start)
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent pass %d error = %v, want nil", i, err)
		}
		if got := remoteStateFacts(recorders[i].calls); !reflect.DeepEqual(got, baseline) {
			t.Fatalf("concurrent pass %d filed %#v, want the serial baseline %#v", i, got, baseline)
		}
	}
}

// runRemoteStatePass runs one whole pass with loader and returns the
// remote-state facts it filed, by generation.
func runRemoteStatePass(t *testing.T, loader TerraformRemoteStateLoader) map[string][]relationships.EvidenceFact {
	t.Helper()

	store, _ := newBlockPassStore(t)
	recorder := &recordingEvidenceStore{}
	store.NewEvidenceStore = func(db.Transaction) EvidenceStore { return recorder }
	store.LoadTerraformRemoteState = loader
	if _, err := store.RunAllRelationshipEvidence(context.Background(), nil, nil); err != nil {
		t.Fatalf("serial RunAllRelationshipEvidence() error = %v", err)
	}
	return remoteStateFacts(recorder.calls)
}
