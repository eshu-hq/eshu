// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

func TestBuildReducerServiceRegistersTerraformCatalogProjectionDomain(t *testing.T) {
	t.Parallel()

	database := &fakeReducerTransactionalDB{}
	intentStore := postgres.NewSharedIntentStore(database)
	service, err := buildReducerService(
		context.Background(),
		database,
		stubGraphExecutor{},
		stubCypherExecutor{},
		intentStore,
		stubCypherReader{},
		stubCypherReader{},
		obligationConsumerDisabledGetenv(func(string) string { return "" }),
		nil,
		nil,
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v", err)
	}
	_, err = service.Executor.Execute(context.Background(), reducercontract.Intent{
		IntentID:        "intent-tf-cat-1",
		ScopeID:         "git:repo:tf-cat-wiring",
		GenerationID:    "gen-1",
		Domain:          reducer.DomainTerraformCatalogProjection,
		EntityKeys:      []string{"terraform_catalog:git:repo:tf-cat-wiring"},
		SourceSystem:    "git",
		RelatedScopeIDs: []string{"git:repo:tf-cat-wiring"},
	})
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "unregistered") {
		t.Fatalf("DomainTerraformCatalogProjection is unregistered: %v", err)
	}
}
