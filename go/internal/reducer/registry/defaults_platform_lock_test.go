// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"testing"

	reducercloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

func TestNewDefaultRegistryWiresPlatformGraphLocker(t *testing.T) {
	t.Parallel()

	locker := &recordingPlatformGraphLocker{}
	registry, err := NewDefaultRegistry(DefaultHandlers{
		PlatformMaterializationWriter:      &recordingPlatformMaterializationWriter{},
		FactLoader:                         &stubFactLoader{},
		InfrastructurePlatformMaterializer: reducercloud.NewInfrastructurePlatformMaterializer(&recordingCypherExecutor{}),
		PlatformGraphLocker:                locker,
	})
	if err != nil {
		t.Fatalf("NewDefaultRegistry() error = %v, want nil", err)
	}

	def, ok := registry.Definition(reducercontract.DomainPlatformInfraMaterialization)
	if !ok {
		t.Fatal("platform_infra_materialization definition missing")
	}
	handler, ok := def.Handler.(reducercloud.PlatformInfraMaterializationHandler)
	if !ok {
		t.Fatalf("handler type = %T, want reducercloud.PlatformInfraMaterializationHandler", def.Handler)
	}
	if handler.PlatformGraphLocker != locker {
		t.Fatal("platformfam.PlatformGraphLocker was not wired")
	}
}
