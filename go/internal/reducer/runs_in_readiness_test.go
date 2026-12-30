// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"testing"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"

	"github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	worker "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/worker"
)

func TestRunsInReadinessGatesOnWorkloadMaterialization(t *testing.T) {
	t.Parallel()

	phase, gated := worker.ReadinessPhase(reducercontract.DomainRunsIn)
	if !gated {
		t.Fatalf("DomainRunsIn must be readiness-gated")
	}
	if phase != readiness.PhaseWorkloadMaterialization {
		t.Fatalf("readiness phase = %q, want %q", phase, readiness.PhaseWorkloadMaterialization)
	}
}

func TestRunsInReadinessKeyspaceMatchesWorkloadPublication(t *testing.T) {
	t.Parallel()

	// RUNS_IN binds the handler Function to the Workload its Repository DEFINES.
	// Workload nodes commit at the workload_materialization phase, which is
	// published under the service_uid keyspace (see WorkloadMaterializationHandler),
	// so the readiness gate must look it up under the same keyspace or the edge is
	// never drained — exactly like handles_route.
	if got := worker.ReadinessKeyspace(reducercontract.DomainRunsIn); got != readiness.KeyspaceServiceUID {
		t.Fatalf("runs_in readiness keyspace = %q, want %q", got, readiness.KeyspaceServiceUID)
	}
}

func TestRunsInDomainIsDrainedBySharedProjectionRunner(t *testing.T) {
	t.Parallel()

	found := false
	for _, domain := range worker.Domains() {
		if domain == reducercontract.DomainRunsIn {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("DomainRunsIn must be enumerated in worker.Domains() so it is drained")
	}
}
