// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

func TestBuildReducerServiceWiresAdvisoryCatalogRollupMaintainerByDefault(t *testing.T) {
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
	m := service.AdvisoryCatalogRollupMaintainer
	if m == nil {
		t.Fatal("AdvisoryCatalogRollupMaintainer = nil, want enabled by default")
	}
	if m.Store == nil {
		t.Fatal("AdvisoryCatalogRollupMaintainer.Store = nil")
	}
	if m.LeaseManager != intentStore {
		t.Fatal("AdvisoryCatalogRollupMaintainer.LeaseManager is not the shared IntentStore")
	}
	if !strings.HasPrefix(m.LeaseOwner, "advisory-catalog-rollup-maintainer:") || strings.Count(m.LeaseOwner, ":") < 2 {
		t.Fatalf("LeaseOwner = %q, want advisory-catalog-rollup-maintainer:<host>:<pid>", m.LeaseOwner)
	}
}

func TestBuildReducerServiceDisablesAdvisoryCatalogRollupMaintainerOnKillSwitch(t *testing.T) {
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
		obligationConsumerDisabledGetenv(func(key string) string {
			if key == "ESHU_ADVISORY_CATALOG_ROLLUP_MAINTAINER_ENABLED" {
				return "false"
			}
			return ""
		}),
		nil,
		nil,
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v", err)
	}
	if service.AdvisoryCatalogRollupMaintainer != nil {
		t.Fatal("AdvisoryCatalogRollupMaintainer = non-nil, want nil when kill switch is false")
	}
}
