// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"log/slog"
	"testing"

	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

func TestBuildReducerServiceLeavesProjectorDrainDisabledByDefault(t *testing.T) {
	t.Parallel()

	database := &fakeReducerTransactionalDB{}
	service, err := buildReducerService(context.Background(), database, stubGraphExecutor{}, stubCypherExecutor{}, postgres.NewSharedIntentStore(database), stubCypherReader{}, stubCypherReader{}, func(name string) string {
		if name == "ESHU_GRAPH_BACKEND" {
			return string(runtimecfg.GraphBackendNeo4j)
		}
		if name == activationObligationConsumerEnabledEnv || name == producerActivationConsumerEnabledEnv || name == repositoryRetirementRunnerEnabledEnv {
			return "false"
		}
		return ""
	}, nil, nil, slog.Default(), nil)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}
	if service.CodeCallProjectionRunner.ReducerGraphDrain != nil {
		t.Fatal("CodeCallProjectionRunner.ReducerGraphDrain != nil with default profile, want disabled drain")
	}
}
