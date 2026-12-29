// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"database/sql"
	"reflect"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	searchembedruntime "github.com/eshu-hq/eshu/go/internal/search/engine"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	linkstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness/links"
)

// unwrapTestExecutor peels one wrapper layer (an exported Inner field) from
// an executor chain, or returns executor unchanged when it has none. Wiring
// tests walk service.Executor down to the reducer runtime with it.
func unwrapTestExecutor(executor reducer.Executor) reducer.Executor {
	v := reflect.ValueOf(executor)
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return executor
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return executor
	}
	field := v.FieldByName("Inner")
	if !field.IsValid() || !field.CanInterface() {
		return executor
	}
	inner, ok := field.Interface().(reducer.Executor)
	if !ok {
		return executor
	}
	return inner
}

const (
	activationObligationConsumerEnabledEnv = "ESHU_ACTIVATION_OBLIGATION_CONSUMER_ENABLED"
	activationObligationLeaseEnv           = "ESHU_ACTIVATION_OBLIGATION_LEASE"
	activationObligationPollIntervalEnv    = "ESHU_ACTIVATION_OBLIGATION_POLL_INTERVAL"
	activationObligationWorkersEnv         = "ESHU_ACTIVATION_OBLIGATION_WORKERS"
	crossRepoBackwardEvidenceMaxWaitEnv    = "ESHU_REDUCER_CROSS_REPO_BACKWARD_EVIDENCE_MAX_WAIT"
	producerActivationConsumerEnabledEnv   = "ESHU_PRODUCER_ACTIVATION_CONSUMER_ENABLED"
	repositoryRetirementRunnerEnabledEnv   = "ESHU_REPOSITORY_RETIREMENT_RUNNER_ENABLED"
	generationRetentionEnabledEnv          = "ESHU_GENERATION_RETENTION_ENABLED"
	generationRetentionBatchCooldownEnv    = "ESHU_GENERATION_RETENTION_BATCH_COOLDOWN"
	generationRetentionLeaseOwnerEnv       = "ESHU_GENERATION_RETENTION_LEASE_OWNER"
	generationRetentionLeaseTTLEnv         = "ESHU_GENERATION_RETENTION_LEASE_TTL"
	reducerMaintenanceEnabledEnv           = "ESHU_REDUCER_MAINTENANCE_ENABLED"
	supplyChainImpactWinnersEnabledEnv     = "ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_ENABLED"
	advisoryCatalogRollupEnabledEnv        = "ESHU_ADVISORY_CATALOG_ROLLUP_ENABLED"
	changedSinceLinkEnabledEnv             = linkstore.EnabledEnv
	poisonLivenessAutoRetryEnabledEnv      = "ESHU_POISON_LIVENESS_AUTO_RETRY_ENABLED"
	statusSummaryWriterEnabledEnv          = "ESHU_STATUS_SUMMARY_WRITER_ENABLED"
	envSemanticSearchLocalEmbedder         = searchembedruntime.EnvLocalEmbedder
)

type fakeReducerBeginnerDB struct{}

func (*fakeReducerBeginnerDB) ExecContext(_ context.Context, _ string, _ ...any) (sql.Result, error) {
	return nil, nil
}

func (*fakeReducerBeginnerDB) QueryContext(_ context.Context, _ string, _ ...any) (db.Rows, error) {
	return &fakeEmptyRows{}, nil
}

func (*fakeReducerBeginnerDB) Begin(context.Context) (db.Transaction, error) {
	return nil, nil
}

func staleWiringGetenv(mode string) func(string) string {
	return func(key string) string {
		if key == "ESHU_POSTGRES_READ_ROUTING" {
			return mode
		}
		return ""
	}
}

func extractFuncBody(source, signature string) (string, bool) {
	start := strings.Index(source, signature)
	if start == -1 {
		return "", false
	}
	rest := source[start+len(signature):]
	end := strings.Index(rest, "\nfunc ")
	if end == -1 {
		return rest, true
	}
	return rest[:end], true
}

type infraSearchKeyRecorder struct {
	calls []sourcecypher.Statement
}

func (r *infraSearchKeyRecorder) Execute(_ context.Context, stmt sourcecypher.Statement) error {
	r.calls = append(r.calls, stmt)
	return nil
}
