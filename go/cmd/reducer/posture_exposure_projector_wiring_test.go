// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/internetexposure"
	pgcloudposture "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

type postureExposureGraphStub struct{}

func (postureExposureGraphStub) Run(context.Context, string, map[string]any) ([]map[string]any, error) {
	return nil, nil
}

func (postureExposureGraphStub) RunSingle(context.Context, string, map[string]any) (map[string]any, error) {
	return nil, nil
}

func TestCloudPostureExposureProjectorWiring(t *testing.T) {
	t.Parallel()

	txDB := txFakeReducerDB{fakeReducerDB: &fakeReducerDB{}}
	got := cloudPostureExposureProjector(postureExposureGraphStub{}, txDB)
	projector, ok := got.(internetexposure.GraphPostureExposureProjector)
	if !ok {
		t.Fatalf("projector type = %T, want internetexposure.GraphPostureExposureProjector", got)
	}
	if projector.Graph == nil {
		t.Fatal("projector graph reader was not wired")
	}
	store, ok := projector.Store.(*pgcloudposture.PostureStore)
	if !ok || store.DB != txDB {
		t.Fatalf("projector store = %#v, want a PostureStore over the reducer database", projector.Store)
	}

	if cloudPostureExposureProjector(nil, txDB) != nil {
		t.Fatal("projector wired without a graph reader")
	}
	if cloudPostureExposureProjector(postureExposureGraphStub{}, nil) != nil {
		t.Fatal("projector wired without a database")
	}
	if cloudPostureExposureProjector(postureExposureGraphStub{}, &fakeReducerDB{}) != nil {
		t.Fatal("projector wired over a non-transactional database")
	}
}
