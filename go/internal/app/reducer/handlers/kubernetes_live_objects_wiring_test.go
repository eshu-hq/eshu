// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package handlers

import (
	"context"
	"testing"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	appgraph "github.com/eshu-hq/eshu/go/internal/app/reducer/graph"

	kubeobjects "github.com/eshu-hq/eshu/go/internal/reducer/kubernetes/objects"
	kubernetestopology "github.com/eshu-hq/eshu/go/internal/reducer/kubernetes/topology"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
	cyphertopology "github.com/eshu-hq/eshu/go/internal/storage/cypher/kubernetes/topology"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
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
	handlers := BuildKubernetesHandlers(database, &factstore.FactStore{}, appgraph.CanonicalWriters{}, nil, inst)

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

	handlers := BuildKubernetesHandlers(postgres.SQLDB{}, &factstore.FactStore{}, appgraph.CanonicalWriters{}, nil, &telemetry.Instruments{})
	if _, ok := handlers.KubernetesCorrelationReopenRecorder.(pgingestion.IngestionStore); !ok {
		t.Fatalf("KubernetesCorrelationReopenRecorder = %T, want pgingestion.IngestionStore", handlers.KubernetesCorrelationReopenRecorder)
	}
}

// TestBuildReducerKubernetesHandlersWiresTopologyWriter proves the production
// reducer builds the kubernetes topology GraphWriter and hands that same
// writer to the kubernetes_topology_materialization handler (#12231); a nil
// writer leaves the domain unregistered and its intents unclaimed.
func TestBuildReducerKubernetesHandlersWiresTopologyWriter(t *testing.T) {
	t.Parallel()

	writers := appgraph.NewCanonicalWriters(nil, nil, 0, nil, nil, search.On)
	if writers.KubernetesTopology == nil {
		t.Fatal("newCanonicalGraphWriters().kubernetesTopology = nil, want non-nil")
	}
	handlers := BuildKubernetesHandlers(postgres.SQLDB{}, &factstore.FactStore{}, writers, nil, &telemetry.Instruments{})
	got, ok := handlers.KubernetesTopologyWriter.(*cyphertopology.GraphWriter)
	if !ok {
		t.Fatalf("KubernetesTopologyWriter = %T, want *topology.GraphWriter", handlers.KubernetesTopologyWriter)
	}
	if got != writers.KubernetesTopology {
		t.Fatal("KubernetesTopologyWriter is not the canonical topology writer")
	}
}

// TestBuildReducerKubernetesHandlersWiresTopologyBridges proves the production
// reducer enables the cross-domain topology bridges (#12231): the cross-scope
// lookup reads AWS and DNS truth from Postgres, repositories from the fact
// store, and WorkloadInstance candidates from the graph, and the bridge writer
// is the same canonical topology writer. A nil CrossScope or BridgeWriter
// silently disables every bridge.
func TestBuildReducerKubernetesHandlersWiresTopologyBridges(t *testing.T) {
	t.Parallel()

	writers := appgraph.NewCanonicalWriters(nil, nil, 0, nil, nil, search.On)
	handlers := BuildKubernetesHandlers(postgres.SQLDB{}, &factstore.FactStore{}, writers, stubGraphReader{}, &telemetry.Instruments{})
	bridges := handlers.KubernetesTopologyBridges
	sources, ok := bridges.CrossScope.(kubernetestopology.CrossScopeSources)
	if !ok {
		t.Fatalf("CrossScope = %T, want topology.CrossScopeSources", bridges.CrossScope)
	}
	if _, ok := sources.CloudLookup.(*pgkubernetes.CrossScopeStore); !ok {
		t.Fatalf("CloudLookup = %T, want *kubernetes.CrossScopeStore", sources.CloudLookup)
	}
	if _, ok := sources.RepositoryLister.(*factstore.FactStore); !ok {
		t.Fatalf("RepositoryLister = %T, want *factstore.FactStore", sources.RepositoryLister)
	}
	if _, ok := sources.WorkloadInstanceLookup.(*cyphertopology.WorkloadInstanceReader); !ok {
		t.Fatalf("WorkloadInstanceLookup = %T, want *topology.WorkloadInstanceReader", sources.WorkloadInstanceLookup)
	}
	if _, ok := bridges.ReopenEpochProber.(*factstore.FactStore); !ok {
		t.Fatalf("ReopenEpochProber = %T, want *factstore.FactStore", bridges.ReopenEpochProber)
	}
	if _, ok := bridges.ReopenEpochRecorder.(pgingestion.IngestionStore); !ok {
		t.Fatalf("ReopenEpochRecorder = %T, want pgingestion.IngestionStore", bridges.ReopenEpochRecorder)
	}
	if got, ok := bridges.BridgeWriter.(*cyphertopology.GraphWriter); !ok || got != writers.KubernetesTopology {
		t.Fatalf("BridgeWriter = %T, want the canonical topology writer", bridges.BridgeWriter)
	}
	if _, ok := bridges.OwnershipWriter.(*pgkubernetes.Store); !ok {
		t.Fatalf("OwnershipWriter = %T, want *kubernetes.Store (#13488)", bridges.OwnershipWriter)
	}
}

// TestBuildReducerKubernetesHandlersLeavesBridgesOffWithoutGraphReader proves
// a reducer without a graph reader keeps topology intra-cluster rather than
// wiring a lookup that would fail on every intent.
func TestBuildReducerKubernetesHandlersLeavesBridgesOffWithoutGraphReader(t *testing.T) {
	t.Parallel()

	writers := appgraph.NewCanonicalWriters(nil, nil, 0, nil, nil, search.On)
	handlers := BuildKubernetesHandlers(postgres.SQLDB{}, &factstore.FactStore{}, writers, nil, &telemetry.Instruments{})
	if handlers.KubernetesTopologyBridges.CrossScope != nil {
		t.Fatalf("CrossScope = %T, want nil without a graph reader", handlers.KubernetesTopologyBridges.CrossScope)
	}
	// The epoch still records with bridges off, or every maintenance pass
	// would reopen every topology item.
	if handlers.KubernetesTopologyBridges.ReopenEpochRecorder == nil || handlers.KubernetesTopologyBridges.ReopenEpochProber == nil {
		t.Fatal("reopen epoch prober/recorder = nil, want them wired even with bridges off")
	}
}

// stubGraphReader is a non-nil graph reader the wiring tests never call.
type stubGraphReader struct{}

func (stubGraphReader) Run(context.Context, string, map[string]any) ([]map[string]any, error) {
	return nil, nil
}
