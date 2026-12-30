// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/workload"
	reducercorr "github.com/eshu-hq/eshu/go/internal/reducer/workload/correlation"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

func TestNewDefaultRegistryWiresWorkloadMaterializationRepairQueue(t *testing.T) {
	t.Parallel()

	repairQueue := &recordingSemanticEntityRepairQueue{}
	registry, err := NewDefaultRegistry(DefaultHandlers{
		FactLoader:                    &stubFactLoader{},
		WorkloadMaterializer:          workload.NewWorkloadMaterializer(&recordingCypherExecutor{}),
		WorkloadProjectionInputLoader: &stubWorkloadProjectionInputLoader{},
		GraphProjectionRepairQueue:    repairQueue,
	})
	if err != nil {
		t.Fatalf("NewDefaultRegistry() error = %v", err)
	}

	def, ok := registry.Definition(reducercontract.DomainWorkloadMaterialization)
	if !ok {
		t.Fatal("workload materialization definition missing")
	}
	handler, ok := def.Handler.(reducercorr.WorkloadMaterializationHandler)
	if !ok {
		t.Fatalf("handler type = %T, want reducercorr.WorkloadMaterializationHandler", def.Handler)
	}
	if handler.RepairQueue != repairQueue {
		t.Fatalf("RepairQueue = %T, want %T", handler.RepairQueue, repairQueue)
	}
}
