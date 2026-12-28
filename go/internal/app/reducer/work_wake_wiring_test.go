// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

func TestBuildReducerServiceWorkWakeLeavesUntypedNilWhenDisabledOrEmptyDSN(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		env  map[string]string
	}{
		{
			name: "empty_dsn",
			env:  map[string]string{},
		},
		{
			name: "explicitly_disabled_with_dsn",
			env: map[string]string{
				"ESHU_POSTGRES_DSN":      "postgres://eshu:eshu@127.0.0.1:5432/eshu?sslmode=disable",
				"ESHU_WORK_WAKE_ENABLED": "false",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			database := &fakeReducerTransactionalDB{}
			service, err := buildReducerService(
				context.Background(),
				database,
				stubGraphExecutor{},
				stubCypherExecutor{},
				postgres.NewSharedIntentStore(database),
				stubCypherReader{},
				stubCypherReader{},
				obligationConsumerDisabledGetenv(func(key string) string { return tc.env[key] }),
				nil,
				nil,
				nil,
				nil,
			)
			if err != nil {
				t.Fatalf("buildReducerService() error = %v, want nil", err)
			}
			if service.WorkWake != nil {
				t.Fatalf("service.WorkWake = %#v (%T), want untyped nil", service.WorkWake, service.WorkWake)
			}
			if service.FallbackPollInterval != 0 {
				t.Fatalf("service.FallbackPollInterval = %v, want 0", service.FallbackPollInterval)
			}
		})
	}
}

func TestBuildReducerServiceWorkWakeWiredWhenEnabledWithDSN(t *testing.T) {
	t.Parallel()

	env := map[string]string{
		"ESHU_POSTGRES_DSN":      "postgres://eshu:eshu@127.0.0.1:5432/eshu?sslmode=disable",
		"ESHU_WORK_WAKE_ENABLED": "true",
	}
	database := &fakeReducerTransactionalDB{}
	service, err := buildReducerService(
		context.Background(),
		database,
		stubGraphExecutor{},
		stubCypherExecutor{},
		postgres.NewSharedIntentStore(database),
		stubCypherReader{},
		stubCypherReader{},
		obligationConsumerDisabledGetenv(func(key string) string { return env[key] }),
		nil,
		nil,
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}
	if service.WorkWake == nil {
		t.Fatal("service.WorkWake = nil, want non-nil listener")
	}
	if service.FallbackPollInterval != 3*time.Second {
		t.Fatalf("service.FallbackPollInterval = %v, want 3s", service.FallbackPollInterval)
	}
}
