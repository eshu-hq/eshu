// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"testing"

	runtimeprofile "github.com/eshu-hq/eshu/go/internal/runtime/profile"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

func TestBuildReducerServiceRejectsDisabledGenerationRetentionInProduction(t *testing.T) {
	t.Parallel()

	db := &fakeReducerTransactionalDB{}
	_, err := buildReducerService(
		context.Background(),
		db,
		stubGraphExecutor{},
		stubCypherExecutor{},
		postgres.NewSharedIntentStore(db),
		stubCypherReader{},
		stubCypherReader{},
		obligationConsumerDisabledGetenv(func(key string) string {
			if key == generationRetentionEnabledEnv {
				return "false"
			}
			return ""
		}),
		nil,
		nil,
		nil,
		nil,
	)
	if err == nil {
		t.Fatal("buildReducerService() error = nil, want production retention disable rejected")
	}
}

func TestBuildReducerServiceAllowsDisabledGenerationRetentionForLocalProfiles(t *testing.T) {
	t.Parallel()

	for _, profile := range []runtimeprofile.QueryProfile{
		runtimeprofile.ProfileLocalLightweight,
		runtimeprofile.ProfileLocalAuthoritative,
		runtimeprofile.ProfileLocalFullStack,
	} {
		profile := profile
		t.Run(string(profile), func(t *testing.T) {
			t.Parallel()

			db := &fakeReducerTransactionalDB{}
			service, err := buildReducerService(
				context.Background(),
				db,
				stubGraphExecutor{},
				stubCypherExecutor{},
				postgres.NewSharedIntentStore(db),
				stubCypherReader{},
				stubCypherReader{},
				func(key string) string {
					switch key {
					case generationRetentionEnabledEnv:
						return "false"
					case queryProfileEnv:
						return string(profile)
					case activationObligationConsumerEnabledEnv, producerActivationConsumerEnabledEnv:
						return "false"
					default:
						return ""
					}
				},
				nil,
				nil,
				nil,
				nil,
			)
			if err != nil {
				t.Fatalf("buildReducerService() error = %v, want nil for explicit local disable", err)
			}
			if service.GenerationRetentionRunner != nil {
				t.Fatal("GenerationRetentionRunner = non-nil, want local disable honored")
			}
		})
	}
}

func TestBuildReducerServiceRejectsDisabledGenerationRetentionWithProductionProfile(t *testing.T) {
	t.Parallel()

	db := &fakeReducerTransactionalDB{}
	_, err := buildReducerService(
		context.Background(),
		db,
		stubGraphExecutor{},
		stubCypherExecutor{},
		postgres.NewSharedIntentStore(db),
		stubCypherReader{},
		stubCypherReader{},
		func(key string) string {
			switch key {
			case generationRetentionEnabledEnv:
				return "false"
			case queryProfileEnv:
				return string(runtimeprofile.ProfileProduction)
			case activationObligationConsumerEnabledEnv, producerActivationConsumerEnabledEnv:
				return "false"
			default:
				return ""
			}
		},
		nil,
		nil,
		nil,
		nil,
	)
	if err == nil {
		t.Fatal("buildReducerService() error = nil, want production profile rejected")
	}
}

func TestBuildReducerServiceRejectsDisabledGenerationRetentionWithInvalidProfile(t *testing.T) {
	t.Parallel()

	db := &fakeReducerTransactionalDB{}
	_, err := buildReducerService(
		context.Background(),
		db,
		stubGraphExecutor{},
		stubCypherExecutor{},
		postgres.NewSharedIntentStore(db),
		stubCypherReader{},
		stubCypherReader{},
		func(key string) string {
			switch key {
			case generationRetentionEnabledEnv:
				return "false"
			case queryProfileEnv:
				return "definitely-not-a-profile"
			case activationObligationConsumerEnabledEnv, producerActivationConsumerEnabledEnv:
				return "false"
			default:
				return ""
			}
		},
		nil,
		nil,
		nil,
		nil,
	)
	if err == nil {
		t.Fatal("buildReducerService() error = nil, want invalid profile rejected")
	}
}
