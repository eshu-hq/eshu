// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package control_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	pgcontainerimage "github.com/eshu-hq/eshu/go/internal/storage/postgres/containerimage"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/workflow/control"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/vulnconfig"
)

func TestScannerSourceRejectsGenericFactWithoutCanonicalObservation(t *testing.T) {
	source := vulnconfig.ScannerImageSourceBinding{
		SourceFactID:              "legacy-running-image-fact",
		SourceCollectorInstanceID: "source-instance",
		SourceScopeID:             "source-scope",
		SourceGenerationID:        "source-generation",
		Registry:                  "registry.example.invalid",
		Repository:                "team/service",
		RuntimeDigest:             "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		RuntimeDigestKind:         vulnconfig.ScannerRuntimeDigestManifest,
		RuntimeImageReference:     "registry.example.invalid/team/service:release",
	}
	_, err := proveScannerSource(context.Background(), nil,
		workflow.WorkItem{CollectorInstanceID: "scanner-instance"},
		vulnconfig.ScannerImageTarget{}, source,
		vulnconfig.RunningImageDiscoveryRequest{})
	if !errors.Is(err, control.ErrScannerTargetNotAuthorized) {
		t.Fatalf("generic fact without typed observation error = %v, want unauthorized", err)
	}
}

type fakeRunningImageRows struct {
	vals    []int64
	idx     int
	scanErr error
	iterErr error
}

func (r *fakeRunningImageRows) Next() bool {
	if r.idx >= len(r.vals) {
		return false
	}
	r.idx++
	return true
}

func (r *fakeRunningImageRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	*dest[0].(*int64) = r.vals[r.idx-1]
	return nil
}

func (r *fakeRunningImageRows) Err() error   { return r.iterErr }
func (r *fakeRunningImageRows) Close() error { return nil }

type fakeRunningImageQueryer struct {
	Queries []string
	rows    *fakeRunningImageRows
	err     error
}

func (q *fakeRunningImageQueryer) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	q.Queries = append(q.Queries, query)
	if q.err != nil {
		return nil, q.err
	}
	return q.rows, nil
}

func TestRunningImageSourceStoreSplitClaimPlaneRouting(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name            string
		splitClaimPlane bool
		wantStartFunc   string
		wantPublishFunc string
	}{
		{
			name:            "legacy_v1",
			splitClaimPlane: false,
			wantStartFunc:   "start_running_image_collection_v1",
			wantPublishFunc: "publish_running_image_generation_v1",
		},
		{
			name:            "split_claim_plane_v2",
			splitClaimPlane: true,
			wantStartFunc:   "start_running_image_collection_v2",
			wantPublishFunc: "publish_running_image_generation_v2",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			startQ := &fakeRunningImageQueryer{rows: &fakeRunningImageRows{vals: []int64{42}}}
			store := pgcontainerimage.RunningImageSourceStore{DB: startQ, SplitClaimPlane: tc.splitClaimPlane}
			fence, err := store.StartCollection(context.Background(), pgcontainerimage.RunningImageCollectionStart{
				ProducerInstanceID: "k8s-1",
				SourceScopeID:      "kubernetes://prod",
				FreshGenerationID:  "gen-1",
			})
			if err != nil || fence != 42 {
				t.Fatalf("StartCollection() = (%d, %v), want (42, nil)", fence, err)
			}
			if len(startQ.Queries) != 1 || !strings.Contains(startQ.Queries[0], tc.wantStartFunc) {
				t.Fatalf("StartCollection query = %v, want %q", startQ.Queries, tc.wantStartFunc)
			}

			pubQ := &fakeRunningImageQueryer{rows: &fakeRunningImageRows{vals: []int64{9}}}
			store.DB = pubQ
			epoch, err := store.PublishGeneration(context.Background(), pgcontainerimage.RunningImagePublication{
				ProducerInstanceID: "k8s-1",
				SourceScopeID:      "kubernetes://prod",
				SourceGenerationID: "gen-1",
				CollectionFence:    42,
			})
			if err != nil || epoch != 9 {
				t.Fatalf("PublishGeneration() = (%d, %v), want (9, nil)", epoch, err)
			}
			if len(pubQ.Queries) != 1 || !strings.Contains(pubQ.Queries[0], tc.wantPublishFunc) {
				t.Fatalf("PublishGeneration query = %v, want %q", pubQ.Queries, tc.wantPublishFunc)
			}
		})
	}
}
