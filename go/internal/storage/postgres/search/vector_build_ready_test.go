// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package search

import (
	"context"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	_ "github.com/jackc/pgx/v5/stdlib"
)

var testSearchVectorReadyIdentityA = EshuSearchVectorBuildIdentity{
	ProviderProfileID:  "local",
	SourceClass:        "search_documents",
	EmbeddingModelID:   "local-hash-v1",
	VectorIndexVersion: "vector-v1",
}

// TestEshuSearchVectorBuildReadyStorePublishesWatermark proves
// PublishSearchVectorReady issues the identity-keyed upsert against
// search_vector_build_materialization exactly once, with the identity tuple
// bound as query parameters.
func TestEshuSearchVectorBuildReadyStorePublishesWatermark(t *testing.T) {
	t.Parallel()

	db := &fake.ExecQueryer{}
	store := NewEshuSearchVectorBuildReadyStore(db)

	if err := store.PublishSearchVectorReady(context.Background(), testSearchVectorReadyIdentityA); err != nil {
		t.Fatalf("PublishSearchVectorReady error = %v", err)
	}

	if len(db.Execs) != 1 {
		t.Fatalf("execs = %d, want 1", len(db.Execs))
	}
	if db.Execs[0].Query != upsertSearchVectorBuildReadyQuery {
		t.Fatalf("issued the wrong upsert query: %q", db.Execs[0].Query)
	}
	args := db.Execs[0].Args
	if len(args) != 5 {
		t.Fatalf("upsert args = %d, want 5 (identity tuple + materialized_at)", len(args))
	}
	if args[0] != testSearchVectorReadyIdentityA.ProviderProfileID ||
		args[1] != testSearchVectorReadyIdentityA.SourceClass ||
		args[2] != testSearchVectorReadyIdentityA.EmbeddingModelID ||
		args[3] != testSearchVectorReadyIdentityA.VectorIndexVersion {
		t.Fatalf("upsert identity args = %+v, want identity %+v", args[:4], testSearchVectorReadyIdentityA)
	}
}

// TestEshuSearchVectorBuildReadyStorePropagatesExecError proves a failed
// upsert is reported, not swallowed.
func TestEshuSearchVectorBuildReadyStorePropagatesExecError(t *testing.T) {
	t.Parallel()

	db := &fake.ExecQueryer{ExecErrors: []error{errors.New("write failed")}}
	store := NewEshuSearchVectorBuildReadyStore(db)

	if err := store.PublishSearchVectorReady(context.Background(), testSearchVectorReadyIdentityA); err == nil {
		t.Fatal("expected the exec error to propagate")
	}
}

// TestEshuSearchVectorBuildReadyStoreRequiresDB proves a nil database is a
// reported error rather than a panic.
func TestEshuSearchVectorBuildReadyStoreRequiresDB(t *testing.T) {
	t.Parallel()

	store := NewEshuSearchVectorBuildReadyStore(nil)
	if err := store.PublishSearchVectorReady(context.Background(), testSearchVectorReadyIdentityA); err == nil {
		t.Fatal("expected an error for a nil database")
	}
}
