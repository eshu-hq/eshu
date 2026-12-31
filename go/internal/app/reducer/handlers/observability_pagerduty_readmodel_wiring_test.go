// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package handlers

import (
	"testing"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	appgraph "github.com/eshu-hq/eshu/go/internal/app/reducer/graph"

	incidentreadmodel "github.com/eshu-hq/eshu/go/internal/reducer/incident/readmodel"
	obsassets "github.com/eshu-hq/eshu/go/internal/reducer/observability/coverage/assets"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgobs "github.com/eshu-hq/eshu/go/internal/storage/postgres/observabilityassets"
	pgpd "github.com/eshu-hq/eshu/go/internal/storage/postgres/pagerdutyentities"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/serviceevidence"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestBuildReducerIncidentRoutingHandlersWiresReadModelProjector proves the
// production reducer wires the pagerduty_entities_current + incidents_current
// read-model projector over the Postgres store with instruments on a
// transaction-capable database (#12235).
func TestBuildReducerIncidentRoutingHandlersWiresReadModelProjector(t *testing.T) {
	t.Parallel()

	database := &postgres.InstrumentedDB{Inner: postgres.SQLDB{}}
	inst := &telemetry.Instruments{}
	handlers := BuildIncidentRoutingHandlers(database, factstore.FactStore{}, appgraph.CanonicalWriters{}, inst)

	if _, ok := handlers.IncidentRoutingEvidenceLoader.(serviceevidence.IncidentRoutingEvidenceLoader); !ok {
		t.Fatalf("IncidentRoutingEvidenceLoader = %T, want serviceevidence.IncidentRoutingEvidenceLoader", handlers.IncidentRoutingEvidenceLoader)
	}
	projector, ok := handlers.IncidentReadModelProjector.(*incidentreadmodel.Projector)
	if !ok {
		t.Fatalf("IncidentReadModelProjector = %T, want *readmodel.Projector", handlers.IncidentReadModelProjector)
	}
	if projector.Instruments != inst {
		t.Fatal("incident read-model projector instruments were not wired")
	}
	store, ok := projector.Writer.(*pgpd.Store)
	if !ok {
		t.Fatalf("incident read-model projector writer = %T, want *pagerdutyentities.Store", projector.Writer)
	}
	if _, ok := store.DB.(db.Beginner); !ok {
		t.Fatalf("store database %T cannot begin a transaction", store.DB)
	}
}

// TestObservabilityAssetsProjectorStoreRequiresBeginner proves the production
// constructor used in main.go binds observability_assets_current to a
// transaction-capable database handle and wires instruments (#12235).
func TestObservabilityAssetsProjectorStoreRequiresBeginner(t *testing.T) {
	t.Parallel()

	database := &postgres.InstrumentedDB{Inner: postgres.SQLDB{}}
	inst := &telemetry.Instruments{}
	projector := obsassets.NewProjector(pgobs.NewStore(database), inst)
	if projector.Instruments != inst {
		t.Fatal("observability assets projector instruments were not wired")
	}
	store, ok := projector.Writer.(*pgobs.Store)
	if !ok {
		t.Fatalf("observability assets projector writer = %T, want *observabilityassets.Store", projector.Writer)
	}
	if _, ok := store.DB.(db.Beginner); !ok {
		t.Fatalf("store database %T cannot begin a transaction", store.DB)
	}
}

func TestServiceMaterializationWiringUsesServiceEvidenceSubpackage(t *testing.T) {
	t.Parallel()

	database := &postgres.InstrumentedDB{Inner: postgres.SQLDB{}}
	if writer := ServiceMaterializationWriterFor(database); writer == nil {
		t.Fatal("ServiceMaterializationWriterFor() = nil, want non-nil writer")
	}
	if loader, ok := ServiceDocumentationEvidenceLoaderFor(database).(serviceevidence.ServiceDocumentationEvidenceLoader); !ok {
		t.Fatalf("ServiceDocumentationEvidenceLoaderFor() = %T, want serviceevidence.ServiceDocumentationEvidenceLoader", loader)
	}
	if loader, ok := ServiceIncidentEvidenceLoaderFor(database).(serviceevidence.ServiceIncidentEvidenceLoader); !ok {
		t.Fatalf("ServiceIncidentEvidenceLoaderFor() = %T, want serviceevidence.ServiceIncidentEvidenceLoader", loader)
	}
}
