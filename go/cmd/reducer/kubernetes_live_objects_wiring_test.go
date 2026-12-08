// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/graphowner"
	kubeobjects "github.com/eshu-hq/eshu/go/internal/reducer/kubernetes/objects"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
	cyphertopology "github.com/eshu-hq/eshu/go/internal/storage/cypher/kubernetes/topology"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgkubernetes "github.com/eshu-hq/eshu/go/internal/storage/postgres/kubernetes"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestBuildReducerKubernetesHandlersWiresLiveObjectsStore proves the
// production reducer wires the kubernetes_live_objects_current projector over
// the Postgres store, with the instruments, on a database that can open the
// transaction the store requires (#12230).
func TestBuildReducerKubernetesHandlersWiresLiveObjectsStore(t *testing.T) {
	t.Parallel()

	database := &postgres.InstrumentedDB{Inner: postgres.SQLDB{}}
	inst := &telemetry.Instruments{}
	handlers := buildReducerKubernetesHandlers(database, canonicalGraphWriters{}, inst)

	projector, ok := handlers.KubernetesLiveObjectsProjector.(*kubeobjects.Projector)
	if !ok {
		t.Fatalf("KubernetesLiveObjectsProjector = %T, want *objects.Projector", handlers.KubernetesLiveObjectsProjector)
	}
	if projector.Instruments != inst {
		t.Fatal("projector instruments were not wired")
	}
	store, ok := projector.Writer.(*pgkubernetes.Store)
	if !ok {
		t.Fatalf("projector writer = %T, want *kubernetes.Store", projector.Writer)
	}
	if _, ok := store.DB.(db.Beginner); !ok {
		t.Fatalf("store database %T cannot begin a transaction", store.DB)
	}
}

// TestBuildReducerKubernetesHandlersWiresCorrelationReopenRecorder proves the
// production reducer records the OCI epoch of each claimed
// kubernetes_correlation_materialization run (#12231); without it every
// maintenance pass would re-open every item again.
func TestBuildReducerKubernetesHandlersWiresCorrelationReopenRecorder(t *testing.T) {
	t.Parallel()

	handlers := buildReducerKubernetesHandlers(postgres.SQLDB{}, canonicalGraphWriters{}, &telemetry.Instruments{})
	if _, ok := handlers.KubernetesCorrelationReopenRecorder.(postgres.IngestionStore); !ok {
		t.Fatalf("KubernetesCorrelationReopenRecorder = %T, want postgres.IngestionStore", handlers.KubernetesCorrelationReopenRecorder)
	}
}

// TestBuildReducerKubernetesHandlersWiresTopologyWriter proves the production
// reducer builds the kubernetes topology GraphWriter and hands that same
// writer to the kubernetes_topology_materialization handler (#12231); a nil
// writer leaves the domain unregistered and its intents unclaimed.
func TestBuildReducerKubernetesHandlersWiresTopologyWriter(t *testing.T) {
	t.Parallel()

	writers := newCanonicalGraphWriters(nil, nil, 0, (*graphowner.Gate)(nil), (*graphowner.LockOnlyGate)(nil), search.On)
	if writers.kubernetesTopology == nil {
		t.Fatal("newCanonicalGraphWriters().kubernetesTopology = nil, want non-nil")
	}
	handlers := buildReducerKubernetesHandlers(postgres.SQLDB{}, writers, &telemetry.Instruments{})
	got, ok := handlers.KubernetesTopologyWriter.(*cyphertopology.GraphWriter)
	if !ok {
		t.Fatalf("KubernetesTopologyWriter = %T, want *topology.GraphWriter", handlers.KubernetesTopologyWriter)
	}
	if got != writers.kubernetesTopology {
		t.Fatal("KubernetesTopologyWriter is not the canonical topology writer")
	}
}
