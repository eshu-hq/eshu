// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"strings"
	"testing"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

func TestBuildReducerServiceWiresReducerClaimDomains(t *testing.T) {
	t.Parallel()

	env := map[string]string{
		reducerClaimDomainsEnv: strings.Join([]string{
			string(reducer.DomainSQLRelationshipMaterialization),
			string(reducer.DomainInheritanceMaterialization),
		}, ","),
	}
	getenv := obligationConsumerDisabledGetenv(func(key string) string { return env[key] })

	db := &fakeReducerTransactionalDB{}
	service, err := buildReducerService(
		context.Background(),
		db,
		stubGraphExecutor{},
		stubCypherExecutor{},
		postgres.NewSharedIntentStore(db),
		stubCypherReader{},
		stubCypherReader{},
		getenv,
		nil,
		nil,
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}

	queue, ok := service.WorkSource.(reducerqueue.ReducerQueue)
	if !ok {
		t.Fatalf("work source type = %T, want reducerqueue.ReducerQueue", service.WorkSource)
	}
	want := []reducercontract.Domain{
		reducer.DomainSQLRelationshipMaterialization,
		reducer.DomainInheritanceMaterialization,
	}
	if !domainSlicesEqual(queue.ClaimDomains, want) {
		t.Fatalf("claim domains = %#v, want %#v", queue.ClaimDomains, want)
	}
}

func domainSlicesEqual(left, right []reducercontract.Domain) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}
